package httpapi

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

type urlImportRequest struct {
	URL   string     `json:"url"`   // 必填。公开 HTTP/HTTPS 地址。
	Title string     `json:"title"` // 可选。为空时从网页或文件名提取。
	Meta  uploadMeta `json:"meta"`  // 可选。复用上传元数据 DTO，包含标题、标签和 Schema 字段值。
}

// importDocumentURL 接收空间、库、JSON 地址与可选 Idempotency-Key，经授权后抓取并登记。
// 返回 202、文档与首版；地址禁止、抓取失败、重复原件、超限等错误走统一响应。
func (h *handler) importDocumentURL(c *gin.Context) {
	w, r := c.Writer, c.Request
	secret, scope := cookieSecret(r), docScope(c)
	// 1. 请求需先有库写权限，再与文件上传共用并发和内存预算。
	if err := h.documents.CheckUpload(r.Context(), secret, scope); err != nil {
		h.fail(w, r, err)
		return
	}
	select {
	case h.uploadSlots <- struct{}{}:
		defer func() { <-h.uploadSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		h.replyError(w, r, http.StatusTooManyRequests, "rate_limited", "当前文档导入任务较多，请稍后再试")
		return
	}
	var in urlImportRequest
	if !h.decode(w, r, &in) {
		return
	}
	if in.Title == "" {
		in.Title = in.Meta.Title
	}
	builtin, err := decodeMetadataValues(in.Meta.Builtin)
	if err != nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	metadata, err := decodeMetadataValues(in.Meta.Metadata)
	if err != nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	// 2. 抓取成功并完成事务登记后返回排队版本。后续解析由 Worker 执行。
	doc, version, err := h.documents.ImportURL(r.Context(), secret, scope, requestID(r), governance.URLImportRequest{
		URL: in.URL, Title: in.Title, Tags: in.Meta.Tags, Builtin: builtin, Metadata: metadata, Key: r.Header.Get("Idempotency-Key"),
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/v1/spaces/%s/knowledge-bases/%s/documents/%s", scope.Space, scope.KB, doc.ID))
	writeJSON(w, http.StatusAccepted, uploadVO{Document: h.docDTO(doc), Version: versionDTO(version)})
}
