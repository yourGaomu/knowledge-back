package httpapi

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

type graphQueryRequest struct {
	Query string `json:"query"` // 实体名或带实体的自然语言问句，最多 1000 字符。
	Top   int    `json:"top_k"` // 返回证据上限，须为 1–50。
}

type graphQueryEvidence struct {
	RelationID    string    `json:"relation_id"`    // 图谱有向关系 UUID。
	Subject       string    `json:"subject"`        // 关系起点。
	Relation      string    `json:"relation"`       // 关系名称。
	Object        string    `json:"object"`         // 关系终点。
	DocumentID    string    `json:"document_id"`    // PostgreSQL 权威来源文档 UUID。
	DocumentTitle string    `json:"document_title"` // 当前文档标题。
	VersionID     string    `json:"version_id"`     // 当前生效版本 UUID。
	ChunkID       string    `json:"chunk_id"`       // 当前启用的切片 UUID。
	Revision      int       `json:"revision"`       // 权威切片正文修订号。
	Text          string    `json:"text"`           // 证据在权威原文中的摘录。
	Span          [2]int    `json:"span"`           // 在当前切片中的零基 Unicode 字符区间，右端不包含。
	Locator       locatorVO `json:"locator"`        // 来源文档定位信息。
}

type graphEvidencePageVO struct {
	Items      []graphQueryEvidence     `json:"items"`                   // 权威来源复核后的关系证据。
	NextCursor *string                  `json:"next_cursor"`             // 继续浏览时传回，末页为 null。
	Version    string                   `json:"version_id,omitempty"`    // 查询文档时当前生效版本。
	Status     string                   `json:"graph_status,omitempty"`  // 查询文档时当前任务状态。
	Failure    *governance.GraphFailure `json:"graph_failure,omitempty"` // 查询当前文档失败时的脱敏原因和暂停标记。
}

func (h *handler) graphBrowseEnabled() bool {
	if h.search == nil {
		return false
	}
	_, ok := h.search.Graph.(governance.GraphBrowseIndex)
	return ok
}

type graphStatusSummaryVO struct {
	Documents          map[string]int `json:"documents"`                  // 各图谱状态的逻辑文档计数。
	Calls              int            `json:"calls_today"`                // 当前知识库今日已预留的抽取调用数。
	InputBytes         int64          `json:"input_bytes_today"`          // 当前知识库今日已预留的正文 UTF-8 字节数。
	SettledCalls       int            `json:"settled_calls_today"`        // 当日预留且已有结算结果的调用数。
	UsageReportedCalls int            `json:"usage_reported_calls_today"` // 当日预留且有供应商用量的调用数。
	InputTokens        *int64         `json:"input_tokens_today"`         // 已报告输入合计，无报告时为 null。
	OutputTokens       *int64         `json:"output_tokens_today"`        // 已报告输出合计，无报告时为 null。
}

// graphStatusSummary 按路径空间和库 UUID 返回当前图谱状态和 UTC 日用量，只允许有库内容权的成员读取。
func (h *handler) graphStatusSummary(c *gin.Context) {
	w, r := c.Writer, c.Request
	w.Header().Set("Cache-Control", "private, no-store")
	out, err := h.search.GraphStatusSummary(r.Context(), cookieSecret(r), docScope(c))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, graphStatusSummaryVO{Documents: out.Documents, Calls: out.Calls, InputBytes: out.InputBytes,
		SettledCalls: out.SettledCalls, UsageReportedCalls: out.UsageReportedCalls, InputTokens: out.InputTokens, OutputTokens: out.OutputTokens})
}

// graphEvidenceList 接收知识库路径、可选文档、实体或关系过滤、页长及游标，返回经核权的证据分页。
func (h *handler) graphEvidenceList(c *gin.Context) {
	w, r := c.Writer, c.Request
	w.Header().Set("Cache-Control", "private, no-store")
	limit, err := strconv.Atoi(c.DefaultQuery("page_size", "25"))
	if err != nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	select {
	case h.searchSlots <- struct{}{}:
		defer func() { <-h.searchSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		h.replyError(w, r, http.StatusTooManyRequests, "rate_limited", "图谱请求较多，请稍后重试")
		return
	}
	page, err := h.search.BrowseGraph(r.Context(), cookieSecret(r), docScope(c), governance.GraphBrowse{
		After: c.Query("cursor"), Entity: c.Query("entity"), Relation: c.Query("relation_id"), Document: c.Param("doc"), Limit: limit})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, graphEvidencePageVO{Items: graphEvidenceDTOs(page.Items), NextCursor: page.Next, Version: page.Version, Status: page.Status, Failure: page.Failure})
}

// graphEntityList 接收库路径、可选规范名或别名子串、游标与页长，返回由当前来源支撑的实体分页。
func (h *handler) graphEntityList(c *gin.Context) {
	w, r := c.Writer, c.Request
	w.Header().Set("Cache-Control", "private, no-store")
	limit, err := strconv.Atoi(c.DefaultQuery("page_size", "25"))
	if err != nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	page, err := h.search.BrowseGraphEntities(r.Context(), cookieSecret(r), docScope(c), c.Query("cursor"), c.Query("q"), limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// queryKBGraph 接收路径作用域和自然语言问句。返回当前库的一跳关系和来源，越权返回统一错误。
func (h *handler) queryKBGraph(c *gin.Context) {
	w, r := c.Writer, c.Request
	w.Header().Set("Cache-Control", "private, no-store")
	var input graphQueryRequest
	if !h.decode(w, r, &input) {
		return
	}
	// 1. 共用检索并发限制，图谱外部请求不会挤占入库任务槽位。
	select {
	case h.searchSlots <- struct{}{}:
		defer func() { <-h.searchSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		h.replyError(w, r, http.StatusTooManyRequests, "rate_limited", "检索请求较多，请稍后重试")
		return
	}
	result, err := h.search.QueryGraph(r.Context(), cookieSecret(r), docScope(c), input.Query, input.Top)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	// 2. 只返回当前 PostgreSQL 来源确认过的实体关系和证据。
	writeJSON(w, http.StatusOK, map[string]any{"items": graphEvidenceDTOs(result.Matches), "truncated": result.Truncated})
}

func graphEvidenceDTOs(matches []governance.GraphMatch) []graphQueryEvidence {
	items := make([]graphQueryEvidence, 0, len(matches))
	for _, m := range matches {
		p := m.Passage
		items = append(items, graphQueryEvidence{RelationID: m.Relation, Subject: m.Subject, Relation: m.RelationType, Object: m.Object,
			DocumentID: p.Document, DocumentTitle: p.Title, VersionID: p.Version, ChunkID: p.ID, Revision: p.Revision, Text: p.Text,
			Span: [2]int{m.Start, m.End}, Locator: sourceDTO(p.Format, p.Source)})
	}
	return items
}
