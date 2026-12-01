package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

type uploadProgressVO struct {
	ID        string    `json:"id"`         // 同一发起人可继续写入的会话 UUID。
	Parts     []int     `json:"parts"`      // 存储端已确认的分片序号。
	ExpiresAt time.Time `json:"expires_at"` // 续传和完成会话的截止时间。
}

// startUploadSession 接收文件大小、分片摘要和登记参数，返回会话和已确认进度。
func (h *handler) startUploadSession(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in governance.UploadManifest
	if !h.decode(w, r, &in) {
		return
	}
	out, err := h.documents.StartUpload(r.Context(), cookieSecret(r), docScope(c), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, uploadProgressVO{ID: out.ID, Parts: out.Received, ExpiresAt: out.ExpiresAt.UTC()})
}

// uploadSessionPart 接收一个二进制分片及 URL 中的序号，校验并写入后返回 204。
func (h *handler) uploadSessionPart(c *gin.Context) {
	w, r := c.Writer, c.Request
	number, err := strconv.Atoi(c.Param("part"))
	if err != nil {
		h.fail(w, r, governance.ErrUploadPart)
		return
	}
	// 1. 实例级并发控制将浏览器同时上传时的分片缓冲限制在固定范围内。
	select {
	case h.uploadSlots <- struct{}{}:
		defer func() { <-h.uploadSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		h.replyError(w, r, http.StatusTooManyRequests, "rate_limited", "当前上传分片较多，请稍后再试")
		return
	}
	body := http.MaxBytesReader(w, r.Body, governance.UploadPartBytes+1)
	if err := h.documents.UploadPart(r.Context(), cookieSecret(r), docScope(c), c.Param("upload"), number, body); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// completeUploadSession 接收会话 UUID 和空 JSON 对象，登记成功返回 202 以及文档和版本。
func (h *handler) completeUploadSession(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in struct{}
	if !h.decode(w, r, &in) {
		return
	}
	scope := docScope(c)
	// 1. 合并和原件哈希校验共用实例级并发预算。
	select {
	case h.uploadSlots <- struct{}{}:
		defer func() { <-h.uploadSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		h.replyError(w, r, http.StatusTooManyRequests, "rate_limited", "当前提交任务较多，请稍后再试")
		return
	}
	doc, version, err := h.documents.CompleteUpload(r.Context(), cookieSecret(r), scope, c.Param("upload"), requestID(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/api/v1/spaces/%s/knowledge-bases/%s/versions/%s", scope.Space, scope.KB, version.ID))
	writeJSON(w, http.StatusAccepted, uploadVO{Document: h.docDTO(doc), Version: versionDTO(version)})
}
