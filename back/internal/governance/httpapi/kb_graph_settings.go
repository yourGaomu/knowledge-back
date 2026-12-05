package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

type kbGraphSettingsRequest struct {
	ExpectedVersion int64                      `json:"expected_settings_version"` // GET 返回的当前配置版本。
	Enabled         *bool                      `json:"enabled"`                   // 必填。关闭时解除模型绑定并调度清理。
	Binding         *governance.KBModelBinding `json:"binding"`                   // 启用时必填，引用同空间图谱模型和凭证。
}

func (h *handler) graphProjectionEnabled() bool {
	return h.service != nil && h.service.SpaceModelsEnabled() && h.documents != nil && h.documents.GraphProjectionEnabled
}

// getKBGraphSettings 按路径空间和知识库 UUID 返回图谱配置及版本，只允许拥有该库内容权的空间管理者读取。
func (h *handler) getKBGraphSettings(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	r := c.Request
	out, err := h.service.KBGraphSettings(r.Context(), cookieSecret(r), docScope(c))
	if err != nil {
		h.fail(c.Writer, r, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, out)
}

// putKBGraphSettings 接收路径作用域和设置，返回已保存版本和脱敏模型绑定。已有来源随后异步投影。
func (h *handler) putKBGraphSettings(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	w, r := c.Writer, c.Request
	var input kbGraphSettingsRequest
	if !h.decode(w, r, &input) {
		return
	}
	if input.Enabled == nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	out, err := h.service.UpdateKBGraphSettings(r.Context(), cookieSecret(r), docScope(c), requestID(r), input.ExpectedVersion,
		governance.KBGraphSettings{Enabled: *input.Enabled, Binding: input.Binding})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
