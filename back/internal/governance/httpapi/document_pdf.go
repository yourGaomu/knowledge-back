package httpapi

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

type pdfPreviewVO struct {
	VersionID string `json:"version_id"` // 当前已授权查看的文档版本 UUID。
	PageCount uint32 `json:"page_count"` // PDF 的实际总页数，包含空白页。
}

// pdfPreview 返回 PDF 总页数。入参为空间、库及版本路径 UUID，出参为 PdfPreview JSON。
func (h *handler) pdfPreview(c *gin.Context) {
	h.renderPDF(c, 0)
}

// pdfPreviewPage 返回一个派生 PNG。入参含从 1 开始的 page；越界返回 404。
func (h *handler) pdfPreviewPage(c *gin.Context) {
	page, err := strconv.ParseUint(c.Param("page"), 10, 32)
	if err != nil || page == 0 {
		h.fail(c.Writer, c.Request, governance.ErrValidation)
		return
	}
	h.renderPDF(c, uint32(page))
}

func (h *handler) renderPDF(c *gin.Context, page uint32) {
	w, r := c.Writer, c.Request
	w.Header().Set("Cache-Control", "private, no-store")
	// 1. 限制并发对象读取与渲染；达到预算时允许客户端切换 IR。
	select {
	case h.pdfSlots <- struct{}{}:
		defer func() { <-h.pdfSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		h.replyError(w, r, http.StatusTooManyRequests, "rate_limited", "PDF 预览请求较多，请稍后重试")
		return
	}
	// 2. 由治理服务校验当前授权，按需返回总页数或派生 PNG。
	versionID, result, err := h.documents.PreviewPDF(r.Context(), cookieSecret(r), docScope(c), c.Param("version"), page)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if page == 0 {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			return
		}
		writeJSON(w, http.StatusOK, pdfPreviewVO{VersionID: versionID, PageCount: result.PageCount})
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(result.PNG)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		if _, err := w.Write(result.PNG); err != nil {
			h.logger.Warn("PDF 页图传输中断", "event", "documents.pdf_preview_interrupted", "request_id", requestID(r), "version_id", versionID, "cause_type", fmt.Sprintf("%T", err))
		}
	}
}
