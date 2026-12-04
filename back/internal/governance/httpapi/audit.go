package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/httpserver"
)

type auditActorResponse struct {
	Type string  `json:"type"` // 操作者类型：user、mcp_token、api_token 或 system。
	ID   *string `json:"id"`   // 操作者 UUID；系统事件为空。
	Name string  `json:"name"` // 脱敏后的操作者展示名称。
}

type auditResourceResponse struct {
	Type string  `json:"type"` // 资源类别编码。
	ID   *string `json:"id"`   // 资源 UUID；无具体目标时为空。
	Name *string `json:"name"` // 可安全展示的资源名称；无名称时为空。
}

type auditLogResponse struct {
	ID        string                `json:"id"`                 // 审计记录的十进制编号。
	At        time.Time             `json:"at"`                 // 事件记录时间，使用 UTC。
	Actor     auditActorResponse    `json:"actor"`              // 操作者类型、标识和名称。
	SpaceID   *string               `json:"space_id,omitempty"` // 空间 UUID；平台级事件为空。
	KBID      *string               `json:"kb_id,omitempty"`    // 知识库 UUID；非知识库事件为空。
	Action    string                `json:"action"`             // 稳定动作编码。
	Resource  auditResourceResponse `json:"resource"`           // 被操作资源的脱敏摘要。
	Result    string                `json:"result"`             // success、denied 或 failed。
	IP        *string               `json:"ip"`                 // 可选客户端 IP。
	UserAgent *string               `json:"user_agent"`         // 可选客户端标识。
	Details   map[string]any        `json:"details,omitempty"`  // 脱敏变更或执行摘要，不包含正文和凭证。
}

type auditPageResponse struct {
	Items      []auditLogResponse `json:"items"`       // 当前页记录，按时间和编号倒序。
	NextCursor *string            `json:"next_cursor"` // 下一页游标；末页为 null。
}

// registerAudit 注册空间、平台审计查询及只含稳定动作编码的公开字典。
func (h *handler) registerAudit(api *gin.RouterGroup) {
	httpserver.Read(api, "/spaces/:space/audit-logs", h.listSpaceAuditLogs)
	httpserver.Read(api, "/admin/audit-logs", h.listAdminAuditLogs)
	httpserver.Read(api, "/audit-actions", h.listAuditActions)
}

// listSpaceAuditLogs 接收空间 UUID 和审计筛选条件；仅空间 Owner/Admin 可查询。
func (h *handler) listSpaceAuditLogs(c *gin.Context) {
	filter, ok := auditFilterFromRequest(c.Request, false)
	if !ok {
		h.fail(c.Writer, c.Request, governance.ErrValidation)
		return
	}
	page, err := h.service.ListSpaceAuditLogs(c.Request.Context(), cookieSecret(c.Request), c.Param("space"), filter)
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, auditPageDTO(page))
}

// listAdminAuditLogs 接收平台级筛选条件；仅有效平台管理员可查询，可选 space_id 缩小范围。
func (h *handler) listAdminAuditLogs(c *gin.Context) {
	filter, ok := auditFilterFromRequest(c.Request, true)
	if !ok {
		h.fail(c.Writer, c.Request, governance.ErrValidation)
		return
	}
	page, err := h.service.ListAdminAuditLogs(c.Request.Context(), cookieSecret(c.Request), filter)
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, auditPageDTO(page))
}

// listAuditActions 无请求体，返回筛选器可用的稳定动作编码和简体中文名称。
func (h *handler) listAuditActions(c *gin.Context) {
	writeJSON(c.Writer, http.StatusOK, governance.AuditActionDefinitions())
}

func auditFilterFromRequest(r *http.Request, admin bool) (governance.AuditFilter, bool) {
	q := r.URL.Query()
	f := governance.AuditFilter{Cursor: q.Get("cursor"), ActorType: q.Get("actor_type"), ActorID: strings.ToLower(q.Get("actor_id")),
		Actions: q["action"], Results: q["result"], ResourceType: q.Get("resource_type"), KBID: strings.ToLower(q.Get("kb_id")), PageSize: 20}
	if admin {
		f.SpaceID = strings.ToLower(q.Get("space_id"))
	}
	if value := q.Get("page_size"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return governance.AuditFilter{}, false
		}
		f.PageSize = parsed
	}
	var ok bool
	if value := q.Get("from"); value != "" {
		if f.From, ok = parseAuditTime(value); !ok {
			return governance.AuditFilter{}, false
		}
	}
	if value := q.Get("to"); value != "" {
		if f.To, ok = parseAuditTime(value); !ok {
			return governance.AuditFilter{}, false
		}
	}
	if !admin && q.Get("space_id") != "" || (!admin && f.KBID != "" && !governance.ValidUUID(f.KBID)) {
		return governance.AuditFilter{}, false
	}
	if admin && f.SpaceID != "" && !governance.ValidUUID(f.SpaceID) {
		return governance.AuditFilter{}, false
	}
	if f.ActorID != "" && !governance.ValidUUID(f.ActorID) || f.KBID != "" && !governance.ValidUUID(f.KBID) {
		return governance.AuditFilter{}, false
	}
	return f, true
}

func parseAuditTime(value string) (*time.Time, bool) {
	at, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return nil, false
	}
	utc := at.UTC()
	return &utc, true
}

func auditPageDTO(page governance.AuditPage) auditPageResponse {
	items := make([]auditLogResponse, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, auditEventDTO(item))
	}
	return auditPageResponse{Items: items, NextCursor: page.NextCursor}
}

func auditEventDTO(item governance.AuditEvent) auditLogResponse {
	return auditLogResponse{ID: strconv.FormatInt(item.ID, 10), At: item.At.UTC(),
		Actor: auditActorResponse{Type: item.ActorType, ID: item.ActorID, Name: item.ActorName}, SpaceID: item.SpaceID, KBID: item.KBID,
		Action: item.Action, Resource: auditResourceResponse{Type: item.ResourceType, ID: item.ResourceID, Name: item.ResourceName},
		Result: item.Result, IP: item.IP, UserAgent: item.UserAgent, Details: item.Details}
}
