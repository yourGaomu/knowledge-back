package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/ingest"
)

type kbSettingsVO struct {
	Version  int64      `json:"version"` // 当前持久化配置版本。
	Rerank   kbRerankVO `json:"rerank"`  // 当前已保存的重排设置。
	Analyzer struct {
		ID    string `json:"id"`    // 部署级只读分词标识。
		Label string `json:"label"` // 管理端展示名称。
	} `json:"analyzer_profile"` // 当前部署采用的分词配置。
	Chunking struct {
		Max     int `json:"max_chars"`     // 内置切片策略的字符上限。
		Overlap int `json:"overlap_chars"` // 内置重叠字符上限。
	} `json:"chunking"` // 当前只读切片预算。
}

type kbSettingsUpdateRequest struct {
	ExpectedVersion int64          `json:"expected_settings_version"` // 客户端读取的当前设置版本。
	Rerank          *kbRerankInput `json:"rerank"`                    // 必填，完整替换当前库的重排设置。
}

type kbRerankInput struct {
	Enabled        *bool                      `json:"enabled"`                 // 必填，是否允许自动重排。
	Binding        *governance.KBModelBinding `json:"binding"`                 // 模型公开标识；空表示解除绑定。
	CandidateLimit int                        `json:"candidate_limit"`         // 单次外发最多候选数。
	MaxChars       int                        `json:"max_chars_per_candidate"` // 每条外发候选字符上限。
	TimeoutMS      int                        `json:"timeout_ms"`              // 重排超时，单位毫秒。
}

type kbRerankVO struct {
	Version        int64                      `json:"version"`                 // 权威设置版本。
	Enabled        bool                       `json:"enabled"`                 // 当前是否启用单库自动重排。
	Binding        *governance.KBModelBinding `json:"binding"`                 // 已保存模型引用。
	CandidateLimit int                        `json:"candidate_limit"`         // 单次外发最多候选数。
	MaxChars       int                        `json:"max_chars_per_candidate"` // 每条候选字符上限。
	TimeoutMS      int                        `json:"timeout_ms"`              // 重排超时，单位毫秒。
}

type kbSettingsUpdateVO struct {
	Settings kbSettingsVO `json:"settings"` // 保存后设置摘要。
	Warnings []string     `json:"warnings"` // 此次设置更新的非阻塞提示。
}

// getKBSettings 接收空间和知识库 UUID，返回管理员可管理的重排设置及只读索引摘要。
func (h *handler) getKBSettings(c *gin.Context) {
	r := c.Request
	c.Header("Cache-Control", "private, no-store")
	settings, err := h.service.KBRerankSettings(r.Context(), cookieSecret(r), c.Param("space"), c.Param("kb"))
	if err != nil {
		h.fail(c.Writer, r, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, kbSettingsDTO(settings))
}

// updateKBSettings 接收完整重排设置和预期版本，返回更新结果或 409 版本冲突。
func (h *handler) updateKBSettings(c *gin.Context) {
	w, r := c.Writer, c.Request
	c.Header("Cache-Control", "private, no-store")
	var input kbSettingsUpdateRequest
	if !h.decode(w, r, &input) {
		return
	}
	if input.Rerank == nil || input.Rerank.Enabled == nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	form := input.Rerank
	settings, err := h.service.UpdateKBRerankSettings(r.Context(), cookieSecret(r), c.Param("space"),
		c.Param("kb"), requestID(r), input.ExpectedVersion, governance.KBRerankSettings{Enabled: *form.Enabled,
			Binding: form.Binding, CandidateLimit: form.CandidateLimit, MaxChars: form.MaxChars, TimeoutMS: form.TimeoutMS})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, kbSettingsUpdateVO{Settings: kbSettingsDTO(settings), Warnings: []string{}})
}

func kbSettingsDTO(settings governance.KBRerankSettings) kbSettingsVO {
	out := kbSettingsVO{Version: settings.Version, Rerank: kbRerankVO{Version: settings.Version, Enabled: settings.Enabled,
		Binding: settings.Binding, CandidateLimit: settings.CandidateLimit, MaxChars: settings.MaxChars, TimeoutMS: settings.TimeoutMS}}
	out.Analyzer.ID, out.Analyzer.Label = "cjk", "CJK（部署配置）"
	out.Chunking.Max, out.Chunking.Overlap = ingest.StructuredChunkLimits()
	return out
}
