package httpapi

import (
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/httpserver"
)

type batchCreateDTO struct {
	Type        string      `json:"type"`                       // upload、reparse 或 retry_failed。
	Total       *int        `json:"total"`                      // 上传批次声明的文件数。
	Meta        *uploadMeta `json:"meta"`                       // 上传默认标题及标签。
	Documents   []string    `json:"document_ids"`               // 重解析文档 UUID 列表。
	Versions    []string    `json:"version_ids"`                // 重试失败版本 UUID 列表。
	Acknowledge *bool       `json:"acknowledge_manual_changes"` // 确认整批旧版人工修改不继承。
}

type batchCountsVO struct {
	Total       int `json:"total"`       // 创建时声明数量。
	Pending     int `json:"pending"`     // 未开始的任务数；未关闭时包含尚未提交的文件。
	Running     int `json:"running"`     // 正在处理的任务数。
	Succeeded   int `json:"succeeded"`   // 解析成功数量。
	Failed      int `json:"failed"`      // 失败或取消数量，不含未提交文件。
	Skipped     int `json:"skipped"`     // 因同库重复跳过数量。
	Unsubmitted int `json:"unsubmitted"` // 关闭时未登记到服务端的文件数。
	Retryable   int `json:"retryable"`   // 终态批次中仍可重试的失败数量。
}

type batchVO struct {
	ID         string        `json:"id"`                        // 批次 UUID。
	KB         string        `json:"kb_id"`                     // 归属知识库 UUID。
	Type       string        `json:"type"`                      // 批次类型。
	Status     string        `json:"status"`                    // 批次状态。
	Parent     string        `json:"parent_batch_id,omitempty"` // 直接父批次 UUID。
	Counts     batchCountsVO `json:"counts"`                    // 基于实际尝试的汇总。
	Creator    userRef       `json:"created_by"`                // 批次发起人摘要。
	CreatedAt  time.Time     `json:"created_at"`                // 批次登记时间。
	FinishedAt *time.Time    `json:"finished_at"`               // 所有已登记项进入终态的时间。
}

type batchItemVO struct {
	ID        string           `json:"id"`                    // 批次明细 UUID。
	Batch     string           `json:"batch_id"`              // 批次 UUID。
	Filename  string           `json:"filename"`              // 文件显示名称。
	Document  string           `json:"document_id,omitempty"` // 对应文档 UUID。
	Version   string           `json:"version_id,omitempty"`  // 处理版本 UUID；跳过时不填。
	Status    string           `json:"status"`                // 当前明细关联的尝试状态。
	Error     *documentErrorVO `json:"error"`                 // 脱敏后的尝试失败说明。
	UpdatedAt time.Time        `json:"updated_at"`            // 最近的本次尝试状态变更时间。
}

type batchPage[T any] struct {
	Items []T     `json:"items"`       // 当前页列表。
	Next  *string `json:"next_cursor"` // 下一页游标；末页为 null。
}

// registerBatches 注册知识库作用域的批次写入和分页路由。
func (h *handler) registerBatches(kb *gin.RouterGroup) {
	kb.POST("/batches", h.createBatch)
	httpserver.Read(kb, "/batches", h.listBatches)
	httpserver.Read(kb, "/batches/:batch", h.readBatch)
	httpserver.Read(kb, "/batches/:batch/items", h.listBatchItems)
	kb.POST("/batches/:batch/close", h.closeBatch)
	kb.POST("/batches/:batch/retry-failed", h.retryBatch)
}

// createBatch 解析互斥的批次请求，返回 201 与批次登记状态。
func (h *handler) createBatch(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in batchCreateDTO
	if !h.decode(w, r, &in) {
		return
	}
	var b governance.BatchCreate
	b.Type = in.Type
	// 1. 拒绝与批次类型不对应的字段，避免部分生效。
	switch in.Type {
	case "upload":
		if in.Total == nil || in.Documents != nil || in.Versions != nil || in.Acknowledge != nil {
			h.fail(w, r, governance.ErrValidation)
			return
		}
		b.Total = *in.Total
		if in.Meta != nil {
			builtin, err := decodeMetadataValues(in.Meta.Builtin)
			if err != nil { h.fail(w, r, governance.ErrValidation); return }
			metadata, err := decodeMetadataValues(in.Meta.Metadata)
			if err != nil { h.fail(w, r, governance.ErrValidation); return }
			b.Meta = governance.BatchMeta{Title: in.Meta.Title, Tags: in.Meta.Tags, Builtin: builtin, Metadata: metadata}
		}
	case "reparse":
		if in.Total != nil || in.Meta != nil || in.Versions != nil {
			h.fail(w, r, governance.ErrValidation)
			return
		}
		b.IDs = in.Documents
		b.Acknowledge = in.Acknowledge != nil && *in.Acknowledge
	case "retry_failed":
		if in.Total != nil || in.Meta != nil || in.Documents != nil || in.Acknowledge != nil {
			h.fail(w, r, governance.ErrValidation)
			return
		}
		b.IDs = in.Versions
	}
	out, err := h.documents.CreateBatch(r.Context(), cookieSecret(r), docScope(c), b, r.Header.Get("Idempotency-Key"), requestID(r))
	h.writeBatch(c, 201, out, err)
}

// readBatch 返回同库指定批次的当前状态。
func (h *handler) readBatch(c *gin.Context) {
	r := c.Request
	b, err := h.documents.ReadBatch(r.Context(), cookieSecret(r), docScope(c), c.Param("batch"))
	h.writeBatch(c, 200, b, err)
}

// closeBatch 停止上传批次接收文件，返回更新后的汇总。
func (h *handler) closeBatch(c *gin.Context) {
	r := c.Request
	b, err := h.documents.CloseUploadBatch(r.Context(), cookieSecret(r), docScope(c), c.Param("batch"), requestID(r))
	h.writeBatch(c, 200, b, err)
}

// retryBatch 返回只含合格失败项的新子批次，重复请求仍返回该子批次。
func (h *handler) retryBatch(c *gin.Context) {
	r := c.Request
	b, err := h.documents.RetryBatch(r.Context(), cookieSecret(r), docScope(c), c.Param("batch"), requestID(r))
	h.writeBatch(c, 202, b, err)
}

// listBatches 按状态、类型和游标返回当前知识库的批次页。
func (h *handler) listBatches(c *gin.Context) {
	w, r := c.Writer, c.Request
	f := batchFilter(c)
	items, err := h.documents.ListBatches(r.Context(), cookieSecret(r), docScope(c), f)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p := batchPage[batchVO]{Items: make([]batchVO, 0, len(items))}
	if len(items) > f.Limit {
		p.Next = &items[f.Limit-1].ID
		items = items[:f.Limit]
	}
	for _, b := range items {
		p.Items = append(p.Items, batchDTO(b))
	}
	writeJSON(w, 200, p)
}

// listBatchItems 按状态和游标返回指定批次的具体执行明细。
func (h *handler) listBatchItems(c *gin.Context) {
	w, r := c.Writer, c.Request
	f := batchFilter(c)
	items, err := h.documents.ListBatchItems(r.Context(), cookieSecret(r), docScope(c), c.Param("batch"), f)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p := batchPage[batchItemVO]{Items: make([]batchItemVO, 0, len(items))}
	if len(items) > f.Limit {
		p.Next = &items[f.Limit-1].ID
		items = items[:f.Limit]
	}
	for _, i := range items {
		p.Items = append(p.Items, batchItemVO{ID: i.ID, Batch: i.BatchID, Filename: i.Filename, Document: i.DocumentID, Version: i.VersionID, Status: i.Status, Error: documentErrorDTO(i.ErrorCode), UpdatedAt: i.UpdatedAt.UTC()})
	}
	writeJSON(w, 200, p)
}

func batchFilter(c *gin.Context) governance.BatchFilter {
	n, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	return governance.BatchFilter{Status: c.Query("status"), Type: c.Query("type"), After: c.Query("cursor"), Limit: n}
}

func (h *handler) writeBatch(c *gin.Context, status int, b governance.Batch, err error) {
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, status, batchDTO(b))
}

func batchDTO(b governance.Batch) batchVO {
	c := batchCountsVO{Total: b.Total, Pending: b.Pending, Running: b.Running, Succeeded: b.Succeeded, Failed: b.Failed, Skipped: b.Skipped}
	if b.ClosedAt != nil {
		c.Unsubmitted = b.Total - b.Registered
	}
	if b.FinishedAt != nil {
		c.Retryable = b.Retryable
	}
	return batchVO{ID: b.ID, KB: b.Scope.KB, Type: b.Type, Status: b.Status, Parent: b.Parent, Counts: c, Creator: userDTORef(b.Creator), CreatedAt: b.CreatedAt.UTC(), FinishedAt: b.FinishedAt}
}
