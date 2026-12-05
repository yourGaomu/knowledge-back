package httpapi

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

type textImportRequest struct {
	Title   string     `json:"title"`   // 必填文档标题，最多 255 个 Unicode 字符。
	Format  string     `json:"format"`  // 必填正文格式：markdown 或 text。
	Content string     `json:"content"` // 必填正文，最多 MaxTextImportChars 个 Unicode 字符。
	Meta    uploadMeta `json:"meta"`    // 可选标题、标签、内置元数据和自定义属性。
}

// importDocumentText 接收标题、格式、文本和可选标签；成功登记后返回 202 及文档/首版。
// 请求使用会话 Cookie、X-CSRF-Token 和可选 Idempotency-Key；仅有目标知识库写权限的成员可调用。
func (h *handler) importDocumentText(c *gin.Context) {
	w, r := c.Writer, c.Request
	secret, scope := cookieSecret(r), docScope(c)
	// 1. 在读取正文前校验知识库写权限，并复用文件导入并发上限。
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

	// 2. 限制 JSON 字节数；正文按字符数再次校验，并解析类型化元数据值。
	var in textImportRequest
	limit := int64(governance.MaxTextImportChars*6 + 16*1024)
	if !h.decodeLimited(w, r, &in, limit) {
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	metaTitle := strings.TrimSpace(in.Meta.Title)
	if in.Title != "" && metaTitle != "" && metaTitle != in.Title {
		h.fail(w, r, governance.ErrValidation)
		return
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
	if in.Title == "" {
		in.Title = metaTitle
	}
	// 3. 服务层完成内容/格式校验、幂等核对、对象保存及权威事务登记。
	doc, version, err := h.documents.ImportText(r.Context(), secret, scope, requestID(r), governance.TextImportRequest{
		Title: in.Title, Format: in.Format, Content: in.Content, Tags: in.Meta.Tags, Builtin: builtin, Metadata: metadata, Key: r.Header.Get("Idempotency-Key"),
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/v1/spaces/%s/knowledge-bases/%s/documents/%s", scope.Space, scope.KB, doc.ID))
	writeJSON(w, http.StatusAccepted, uploadVO{Document: h.docDTO(doc), Version: versionDTO(version)})
}
