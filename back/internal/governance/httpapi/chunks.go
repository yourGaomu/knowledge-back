package httpapi

import (
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/httpserver"
)

type chunkDisabledVO struct {
	Code   string    `json:"reason_code"`      // 停用原因分类。
	Reason string    `json:"reason,omitempty"` // 操作者的备注。
	By     userRef   `json:"by"`               // 停用操作者摘要。
	At     time.Time `json:"at"`               // 停用时间。
}

type editChunkDTO struct {
	Text     string `json:"text"`              // 修订正文，上限 4000 字。
	Reason   string `json:"reason"`            // 可选修订原因。
	Expected int    `json:"expected_revision"` // 前端读到的修订号。
}

type disableChunkDTO struct {
	Code   string `json:"reason_code"` // 策略白名单内的停用原因。
	Reason string `json:"reason"`      // 可选停用备注。
}

type chunkRevisionVO struct {
	Number int       `json:"revision"`         // 版本内切片的修订号。
	Kind   string    `json:"kind"`             // 原始、编辑、停用或恢复。
	Text   *string   `json:"text,omitempty"`   // 原始或编辑正文。
	Reason string    `json:"reason,omitempty"` // 当次操作备注。
	Actor  *userRef  `json:"by"`               // 操作人，原始切片没有修改人。
	At     time.Time `json:"at"`               // 记录时间。
}

type chunkContextVO struct {
	Target    chunkVO   `json:"target"`    // 生效且启用的目标切片。
	Before    []chunkVO `json:"before"`    // 目标前的同版本切片。
	After     []chunkVO `json:"after"`     // 目标后的同版本切片。
	Truncated bool      `json:"truncated"` // 响应预算截断标记。
}

type manualChunkVO struct {
	ID       string    `json:"chunk_id"`         // 旧版切片 UUID。
	Ordinal  int       `json:"ordinal"`          // 旧版切片序号。
	Kind     string    `json:"kind"`             // edited 或 disabled。
	Heading  []string  `json:"heading_path"`     // 原始标题路径。
	Excerpt  string    `json:"excerpt"`          // 当前正文的限长摘要。
	Revision int       `json:"revision"`         // 当前切片修订号。
	Reason   string    `json:"reason,omitempty"` // 停用备注。
	By       userRef   `json:"by"`               // 操作者摘要。
	At       time.Time `json:"at"`               // 操作时间。
}

type manualChangesVO struct {
	Version   string          `json:"version_id"`     // 检查的文档版本 UUID。
	Number    int             `json:"version_number"` // 文档内版本号。
	Items     []manualChunkVO `json:"items"`          // 人工修改清单。
	Truncated bool            `json:"truncated"`      // 是否超过展示上限。
}

// registerChunks 注册同库切片详情、修订、启停及历史确认接口。
func (h *handler) registerChunks(kb *gin.RouterGroup) {
	httpserver.Read(kb, "/chunks/:chunk", h.readChunk)
	httpserver.Read(kb, "/chunks/:chunk/revisions", h.chunkRevisions)
	httpserver.Read(kb, "/chunks/:chunk/context", h.chunkContext)
	httpserver.Read(kb, "/documents/:doc/manual-changes", h.manualChanges)
	kb.PATCH("/chunks/:chunk", h.editChunk)
	kb.POST("/chunks/:chunk/disable", h.disableChunk)
	kb.POST("/chunks/:chunk/enable", func(c *gin.Context) { h.changeChunk(c, governance.ChunkChange{Kind: "enable"}) })
}

// readChunk 返回当前授权库内指定切片的详细状态。
func (h *handler) readChunk(c *gin.Context) {
	r := c.Request
	out, err := h.documents.ReadChunk(r.Context(), cookieSecret(r), docScope(c), c.Param("chunk"))
	if err != nil {
		h.fail(c.Writer, r, err)
		return
	}
	writeJSON(c.Writer, 200, chunkDTO(out))
}

// editChunk 读取有界修订正文及预期修订号，返回更新后的切片。
func (h *handler) editChunk(c *gin.Context) {
	var in editChunkDTO
	if !h.decodeLimited(c.Writer, c.Request, &in, 52<<10) {
		return
	}
	h.changeChunk(c, governance.ChunkChange{Kind: "edit", Text: in.Text, Reason: in.Reason, Expected: in.Expected})
}

// disableChunk 读取停用原因，返回停用后的切片和同步状态。
func (h *handler) disableChunk(c *gin.Context) {
	var in disableChunkDTO
	if !h.decode(c.Writer, c.Request, &in) {
		return
	}
	h.changeChunk(c, governance.ChunkChange{Kind: "disable", Code: in.Code, Reason: in.Reason})
}

func (h *handler) changeChunk(c *gin.Context, change governance.ChunkChange) {
	r := c.Request
	out, err := h.documents.ChangeChunk(r.Context(), cookieSecret(r), docScope(c), c.Param("chunk"), requestID(r), change)
	if err != nil {
		h.fail(c.Writer, r, err)
		return
	}
	writeJSON(c.Writer, 200, chunkDTO(out))
}

// chunkRevisions 返回原始正文和最近的人工修订历史。
func (h *handler) chunkRevisions(c *gin.Context) {
	r := c.Request
	items, err := h.documents.ChunkRevisions(r.Context(), cookieSecret(r), docScope(c), c.Param("chunk"))
	if err != nil {
		h.fail(c.Writer, r, err)
		return
	}
	out := make([]chunkRevisionVO, 0, len(items))
	for _, i := range items {
		out = append(out, chunkRevisionVO{Number: i.Number, Kind: i.Kind, Text: i.Text, Reason: i.Reason, Actor: optionalUser(i.Actor), At: i.At.UTC()})
	}
	writeJSON(c.Writer, 200, out)
}

// chunkContext 返回生效目标和指定数量的未停用邻块。
func (h *handler) chunkContext(c *gin.Context) {
	r := c.Request
	b, e1 := strconv.Atoi(c.DefaultQuery("before", "2"))
	a, e2 := strconv.Atoi(c.DefaultQuery("after", "2"))
	if e1 != nil || e2 != nil {
		h.fail(c.Writer, r, governance.ErrValidation)
		return
	}
	out, err := h.documents.ReadChunkContext(r.Context(), cookieSecret(r), docScope(c), c.Param("chunk"), b, a)
	if err != nil {
		h.fail(c.Writer, r, err)
		return
	}
	writeJSON(c.Writer, 200, chunkContextVO{Target: chunkDTO(out.Target), Before: chunksDTO(out.Before), After: chunksDTO(out.After), Truncated: out.Truncated})
}

// manualChanges 返回同库同文档的旧版人工修订或停用清单，不修改状态。
func (h *handler) manualChanges(c *gin.Context) {
	r := c.Request
	v, items, err := h.documents.ReadManualChanges(r.Context(), cookieSecret(r), docScope(c), c.Param("doc"), c.Query("version_id"))
	if err != nil {
		h.fail(c.Writer, r, err)
		return
	}
	out := manualChangesVO{Version: v.ID, Number: v.Number, Items: []manualChunkVO{}, Truncated: len(items) > 200}
	// 1. 原文只作有限摘要；完整修订从单切片历史读取。
	for _, i := range items[:min(200, len(items))] {
		msg := []rune(i.Text)
		item := manualChunkVO{ID: i.ID, Ordinal: i.Ordinal, Kind: "edited", Heading: headingDTO(i.Source), Excerpt: string(msg[:min(160, len(msg))]), Revision: i.Revision, By: userDTORef(i.UpdatedBy), At: i.UpdatedAt.UTC()}
		if i.Disabled != nil {
			item.Kind, item.Reason, item.By, item.At = "disabled", i.Disabled.Reason, userDTORef(i.Disabled.By), i.Disabled.At.UTC()
		}
		out.Items = append(out.Items, item)
	}
	writeJSON(c.Writer, 200, out)
}

func optionalUser(u governance.User) *userRef {
	if u.ID == "" {
		return nil
	}
	out := userDTORef(u)
	return &out
}

func chunksDTO(items []governance.Chunk) []chunkVO {
	out := make([]chunkVO, 0, len(items))
	for _, i := range items {
		out = append(out, chunkDTO(i))
	}
	return out
}

func chunkDTO(c governance.Chunk) chunkVO {
	loc := sourceDTO(c.Version.Format(), c.Source)
	if len(c.Spans) > 0 {
		loc.BlockRange = &[2]int{c.Spans[0].BlockOrdinal, c.Spans[len(c.Spans)-1].BlockOrdinal}
	}
	out := chunkVO{ID: c.ID, Version: c.Version.ID, Document: c.Version.DocumentID, Ordinal: c.Ordinal, Text: c.Text, Chars: utf8.RuneCountInString(c.Text), Heading: headingDTO(c.Source), Locator: loc, Revision: c.Revision, Edited: c.Edited, Editable: c.Editable, Status: "enabled", IndexSync: map[string]string{"bm25": c.BM25, "vector": "n/a", "graph": "n/a"}, UpdatedAt: c.UpdatedAt.UTC(), UpdatedBy: optionalUser(c.UpdatedBy)}
	if d := c.Disabled; d != nil {
		out.Status = "disabled"
		out.Disabled = &chunkDisabledVO{Code: d.Code, Reason: d.Reason, By: userDTORef(d.By), At: d.At.UTC()}
	}
	return out
}
