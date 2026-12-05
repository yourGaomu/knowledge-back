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

type kbPatchRequest struct {
	Name        *string   `json:"name"`        // 库名称，缺省不修改。
	Description *string   `json:"description"` // 库描述，缺省不修改。
	Tags        *[]string `json:"tags"`        // 标签列表，可传空数组清除。
	Visibility  *string   `json:"visibility"`  // 库可见性，缺省不修改。
}

type kbChannelRequest struct {
	BM25   *bool `json:"bm25"`   // 关键词通道开关，默认开启。
	Vector *bool `json:"vector"` // 向量通道开关，缺省关闭；开启前必须配置向量 Profile。
	Graph  bool  `json:"graph"`  // 图谱通道开关，默认关闭。
}

type kbCreateRequest struct {
	kbPatchRequest                  // 库基本资料，创建时名称必填。
	Channels       kbChannelRequest `json:"channels"` // 期望开启的召回通道。
}

type kbAccessResponse struct {
	Read     bool `json:"can_read_content"`   // 当前会话可读取内容。
	Download bool `json:"can_download"`       // 当前会话具备原件下载授权。
	Manage   bool `json:"can_manage"`         // 当前会话可管理库与名单。
	Explicit bool `json:"granted_explicitly"` // 当前会话有显式内容授权。
}

type kbManagementResponse struct {
	ID          string           `json:"id"`          // 知识库 UUID。
	SpaceID     string           `json:"space_id"`    // 所属空间 UUID。
	Name        string           `json:"name"`        // 库名称。
	Description string           `json:"description"` // 库描述。
	Tags        []string         `json:"tags"`        // 库分类标签。
	Status      string           `json:"status"`      // 库生命周期状态。
	Visibility  string           `json:"visibility"`  // 正文访问范围。
	Access      kbAccessResponse `json:"access"`      // 当前请求者的有效权限。
	Creator     userRef          `json:"created_by"`  // 创建人摘要。
	CreatedAt   time.Time        `json:"created_at"`  // 创建时间。
	UpdatedAt   time.Time        `json:"updated_at"`  // 基础资料更新时间。
}

type kbContentResponse struct {
	kbManagementResponse                  // 与管理视图共享的基础字段。
	Channels             map[string]bool  `json:"channels"`      // 三种已配置的通道开关。
	Readiness            map[string]bool  `json:"readiness"`     // 就绪状态；内容接入前均为 false。
	Stats                map[string]int64 `json:"stats"`         // 当前库聚合统计，仅普通内容视图返回。
	PublishedSeq         int64            `json:"published_seq"` // 内容发布序号，未发布时为零。
}

type kbPage[T any] struct {
	Items []T     `json:"items"`       // 当前页的库记录。
	Next  *string `json:"next_cursor"` // 下一页游标；末页为 null。
}

type kbGrantRequest struct {
	Content  *bool `json:"content_access"`     // 显式内容授权，必填。
	Download *bool `json:"download_original"`  // Viewer 独立下载授权，必填。
	Confirm  bool  `json:"confirm_self_grant"` // 确认显式自授。
}

type kbGrantResponse struct {
	User      userRef    `json:"user"`                 // 授权目标用户摘要。
	Role      string     `json:"role"`                 // 目标当前空间角色。
	Content   bool       `json:"content_access"`       // 显式内容授权，不是有效读权限。
	Download  bool       `json:"download_original"`    // 显式 Viewer 下载授权，不是有效下载权限。
	GrantedBy *userRef   `json:"granted_by,omitempty"` // 最近授权操作者，无授权时省略。
	GrantedAt *time.Time `json:"granted_at,omitempty"` // 最近授权时间，无授权时省略。
}

// kbTagsResponse 返回当前会话可读取知识库中的标签候选及文档数。
type kbTagsResponse struct {
	Tags []kbTagCountResponse `json:"tags"` // 标签数组；无匹配时返回空数组。
}

// kbTagCountResponse 描述一个标签候选及其非撤下文档覆盖数。
type kbTagCountResponse struct {
	Name  string `json:"name"`  // 标签规范文本。
	Count int    `json:"count"` // 当前知识库非撤下文档中的出现文档数。
}

// registerKnowledgeBases 在经过同源与会话写保护的 API 下注册知识库路由。
func (h *handler) registerKnowledgeBases(api *gin.RouterGroup) {
	kbs := api.Group("/spaces/:space/knowledge-bases")
	if h.documents != nil && h.documents.MetadataFilteringEnabled {
		h.registerMetadataSchema(kbs)
	}
	httpserver.Read(kbs, "", h.listKBs)
	kbs.POST("", h.createKB)
	httpserver.Read(kbs, "/:kb", h.getKB)
	kbs.PATCH("/:kb", h.updateKB)
	httpserver.Read(kbs, "/:kb/access-grants", h.listKBGrants)
	httpserver.Read(kbs, "/:kb/tags", h.listKBTags)
	kbs.PUT("/:kb/access-grants/:user", h.setKBGrant)
	if h.service.SpaceModelsEnabled() {
		httpserver.Read(kbs, "/:kb/settings", h.getKBSettings)
		kbs.PUT("/:kb/settings", h.updateKBSettings)
	}
	if h.embeddingRebuildEnabled() {
		h.registerKBEmbedding(kbs)
	}
	if h.graphProjectionEnabled() {
		httpserver.Read(kbs, "/:kb/graph/settings", h.getKBGraphSettings)
		kbs.PUT("/:kb/graph/settings", h.putKBGraphSettings)
	}
	if h.search != nil && h.search.Graph != nil {
		kbs.POST("/:kb/graph/query", h.queryKBGraph)
	}
	if h.graphBrowseEnabled() {
		httpserver.Read(kbs, "/:kb/graph/evidence", h.graphEvidenceList)
		httpserver.Read(kbs, "/:kb/graph/entities", h.graphEntityList)
		httpserver.Read(kbs, "/:kb/graph/status", h.graphStatusSummary)
	}
}

// listKBTags 接收路径 space/kb 与查询 q，返回 {tags:[{name,count}]}；会话必须拥有该库正文读取权限。
func (h *handler) listKBTags(c *gin.Context) {
	// 1. 应用层在同一 PostgreSQL 快照复核库内容权限，再按最多 100 条候选查询标签。
	tags, err := h.service.ListKBTags(c.Request.Context(), cookieSecret(c.Request), c.Param("space"), c.Param("kb"), c.Query("q"))
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	result := kbTagsResponse{Tags: make([]kbTagCountResponse, 0, len(tags))}
	for _, tag := range tags {
		result.Tags = append(result.Tags, kbTagCountResponse{Name: tag.Name, Count: tag.Count})
	}
	writeJSON(c.Writer, http.StatusOK, result)
}

// listKBs 接收空间、视图及筛选游标，返回内容或管理摘要分页。
func (h *handler) listKBs(c *gin.Context) {
	w, r := c.Writer, c.Request
	q := r.URL.Query()
	limit, err := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	view := q.Get("view")
	if err != nil || (view != "" && view != "management") {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	f := governance.KBFilter{Limit: limit, Management: view == "management", After: q.Get("cursor"), Query: strings.TrimSpace(q.Get("q")), Sort: q.Get("sort"), Status: q.Get("status")}
	items, err := h.service.ListKBs(r.Context(), cookieSecret(r), c.Param("space"), f)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var next *string
	if len(items) > limit {
		next = &items[limit-1].ID
		items = items[:limit]
	}
	// 1. 管理列表独立序列化，不发送统计、发布序号或索引就绪字段。
	if f.Management {
		page := kbPage[kbManagementResponse]{Items: make([]kbManagementResponse, 0, len(items)), Next: next}
		for _, k := range items {
			page.Items = append(page.Items, kbManagementDTO(k))
		}
		writeJSON(w, 200, page)
		return
	}
	page := kbPage[kbContentResponse]{Items: make([]kbContentResponse, 0, len(items)), Next: next}
	for _, k := range items {
		page.Items = append(page.Items, kbContentDTO(k))
	}
	writeJSON(w, 200, page)
}

// getKB 接收空间、库 UUID 和可选管理视图，返回匹配视图的单个库。
func (h *handler) getKB(c *gin.Context) {
	w, r := c.Writer, c.Request
	view := c.Query("view")
	if view != "" && view != "management" {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	k, err := h.service.GetKB(r.Context(), cookieSecret(r), c.Param("space"), c.Param("kb"), view == "management")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if view == "management" {
		writeJSON(w, 200, kbManagementDTO(k))
		return
	}
	writeJSON(w, 200, kbContentDTO(k))
}

// createKB 接收库基本资料、可见性和通道配置，返回 201 与新知识库。
func (h *handler) createKB(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in kbCreateRequest
	if !h.decode(w, r, &in) {
		return
	}
	ch := governance.KBChannels{BM25: in.Channels.BM25 == nil || *in.Channels.BM25, Vector: in.Channels.Vector != nil && *in.Channels.Vector, Graph: in.Channels.Graph}
	k, err := h.service.CreateKB(r.Context(), cookieSecret(r), c.Param("space"), requestID(r), governance.KBMutation(in.kbPatchRequest), ch)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 201, kbContentDTO(k))
}

// updateKB 接收空间、库 UUID 和基础资料变更，成功时只返回管理字段。
func (h *handler) updateKB(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in kbPatchRequest
	if !h.decode(w, r, &in) {
		return
	}
	k, err := h.service.UpdateKB(r.Context(), cookieSecret(r), c.Param("space"), c.Param("kb"), requestID(r), governance.KBMutation(in))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, kbManagementDTO(k))
}

// listKBGrants 接收空间和库 UUID，返回授权名单数组，不返回内容或统计。
func (h *handler) listKBGrants(c *gin.Context) {
	w, r := c.Writer, c.Request
	items, err := h.service.ListKBGrants(r.Context(), cookieSecret(r), c.Param("space"), c.Param("kb"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	result := make([]kbGrantResponse, 0, len(items))
	for _, g := range items {
		result = append(result, kbGrantDTO(g))
	}
	writeJSON(w, 200, result)
}

// setKBGrant 接收目标用户和两项显式授权，返回写入后的成员授权。
func (h *handler) setKBGrant(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in kbGrantRequest
	if !h.decode(w, r, &in) {
		return
	}
	if in.Content == nil || in.Download == nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	g, err := h.service.SetKBGrant(r.Context(), cookieSecret(r), c.Param("space"), c.Param("kb"), c.Param("user"), requestID(r), *in.Content, *in.Download, in.Confirm)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, kbGrantDTO(g))
}

func kbManagementDTO(k governance.KnowledgeBase) kbManagementResponse {
	return kbManagementResponse{ID: k.ID, SpaceID: k.SpaceID, Name: k.Name, Description: k.Description, Tags: k.Tags, Status: k.Status, Visibility: k.Visibility,
		Access: kbAccessResponse(k.Access), Creator: userRef{ID: k.Creator.ID, DisplayName: k.Creator.DisplayName}, CreatedAt: k.CreatedAt.UTC(), UpdatedAt: k.UpdatedAt.UTC()}
}

func kbContentDTO(k governance.KnowledgeBase) kbContentResponse {
	return kbContentResponse{kbManagementResponse: kbManagementDTO(k), Channels: map[string]bool{"bm25": k.Channels.BM25, "vector": k.Channels.Vector, "graph": k.Channels.Graph},
		PublishedSeq: k.PublishedSeq,
		Readiness:    map[string]bool{"embedding_profile_configured": k.VectorProfileHash != "", "graph_extractor_configured": k.Channels.Graph, "reindexing": k.Reindexing},
		Stats:        map[string]int64{"documents": k.Stats.Count, "published_documents": k.Stats.Published, "processing": k.Stats.Processing, "failed": k.Stats.Failed, "withdrawn": k.Stats.Withdrawn, "chunks": k.Stats.Chunks, "storage_bytes": k.Stats.Bytes}}
}

func kbGrantDTO(g governance.KBGrant) kbGrantResponse {
	u := g.Member.User
	out := kbGrantResponse{User: userRef{ID: u.ID, DisplayName: u.DisplayName, Email: u.Email}, Role: g.Member.Role, Content: g.ContentAccess, Download: g.DownloadOriginal}
	if !g.GrantedAt.IsZero() {
		at := g.GrantedAt.UTC()
		out.GrantedAt = &at
		out.GrantedBy = &userRef{ID: g.GrantedBy.ID, DisplayName: g.GrantedBy.DisplayName}
	}
	return out
}
