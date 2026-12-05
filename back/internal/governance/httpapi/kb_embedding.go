package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/httpserver"
)

// kbEmbeddingChangeRequest 提交完整目标绑定与配置版本。
type kbEmbeddingChangeRequest struct {
	ExpectedVersion int64                     `json:"expected_settings_version"` // GET 返回的当前 Embedding 配置版本，须大于 0。
	Binding         governance.KBModelBinding `json:"binding"`                   // 当前空间凭证、模型、平台端点及版本。
	ModelVersion    string                    `json:"model_version"`             // 必填的模型权重版本或部署代次。
	Dimensions      int                       `json:"dimensions"`                // 向量长度，1 至 4096。
	Distance        string                    `json:"distance"`                  // cosinesimil 或 l2。
	Normalization   string                    `json:"normalization"`             // none 或 unit_l2。
}

// kbEmbeddingCancelRequest 指定取消操作所见的配置版本。
type kbEmbeddingCancelRequest struct {
	ExpectedVersion int64 `json:"expected_settings_version"` // GET 返回的当前配置版本，冲突时返回 409。
}

// kbEmbeddingSettingsVO 返回管理端可见的活动绑定与重建状态。
type kbEmbeddingSettingsVO struct {
	Version int64                 `json:"version"` // 当前 Embedding 配置版本，独立于重排配置。
	Active  *kbEmbeddingRebuildVO `json:"active"`  // 生效的空间模型，缺省使用部署配置或未启用。
	Pending *kbEmbeddingRebuildVO `json:"pending"` // 仍占有待切换指针的任务；完成切换或取消后为空。
}

// kbEmbeddingRebuildVO 返回脱敏模型、重建状态及进度。
type kbEmbeddingRebuildVO struct {
	ID            string                    `json:"id"`                     // 重建任务 UUID。
	Binding       governance.KBModelBinding `json:"binding"`                // 空间凭证和批准端点引用。
	ModelVersion  string                    `json:"model_version"`          // 模型权重版本或部署代次。
	Dimensions    int                       `json:"dimensions"`             // 向量长度。
	Distance      string                    `json:"distance"`               // cosinesimil 或 l2。
	Normalization string                    `json:"normalization"`          // none 或 unit_l2。
	ProfileHash   string                    `json:"profile_hash"`           // 完整 Profile SHA-256 摘要。
	Status        string                    `json:"status"`                 // pending、running、ready、completed、failed 或 cancelled。
	BaseWritten   int64                     `json:"base_written"`           // 已经确认的基线切片数，含停用切片。
	FailureCode   string                    `json:"failure_code,omitempty"` // 可重试错误的脱敏原因。
	CreatedAt     time.Time                 `json:"created_at"`             // 任务受理时间。
	FinishedAt    *time.Time                `json:"finished_at"`            // 终态确认时间，未结束时为空。
}

func (h *handler) embeddingRebuildEnabled() bool {
	return h.service != nil && h.service.SpaceModelsEnabled() && h.documents != nil && h.documents.EmbeddingRebuildEnabled &&
		h.search != nil && h.search.VectorFactory != nil
}

func (h *handler) registerKBEmbedding(kbs *gin.RouterGroup) {
	httpserver.Read(kbs, "/:kb/embedding", h.getKBEmbedding)
	kbs.PUT("/:kb/embedding", h.putKBEmbedding)
	kbs.POST("/:kb/embedding/cancel", h.cancelKBEmbedding)
}

// getKBEmbedding 按空间和库 UUID 读取活动指针及待重建任务。仅当前具有库内容权限的空间管理员可调用。
func (h *handler) getKBEmbedding(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	r := c.Request
	out, err := h.service.KBEmbeddingSettings(r.Context(), cookieSecret(r), embeddingScope(c))
	if err != nil {
		h.fail(c.Writer, r, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, embeddingSettingsDTO(out))
}

// putKBEmbedding 接收目标模型、向量参数及当前设置版本。成功返回 202 及待重建配置，冲突返回 409。
func (h *handler) putKBEmbedding(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	w, r := c.Writer, c.Request
	var in kbEmbeddingChangeRequest
	if !h.decode(w, r, &in) {
		return
	}
	out, err := h.service.RequestKBEmbeddingRebuild(r.Context(), cookieSecret(r), embeddingScope(c), requestID(r), in.ExpectedVersion,
		governance.KBEmbeddingInput{Binding: in.Binding, ModelVersion: in.ModelVersion, Dimensions: in.Dimensions, Distance: in.Distance, Normalization: in.Normalization})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, embeddingSettingsDTO(out))
}

// cancelKBEmbedding 接收当前设置版本，取消仍待切换的任务。成功返回配置，过期版本返回 409。
func (h *handler) cancelKBEmbedding(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	w, r := c.Writer, c.Request
	var in kbEmbeddingCancelRequest
	if !h.decode(w, r, &in) {
		return
	}
	out, err := h.service.CancelKBEmbeddingRebuild(r.Context(), cookieSecret(r), embeddingScope(c), requestID(r), in.ExpectedVersion)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, embeddingSettingsDTO(out))
}

func embeddingScope(c *gin.Context) governance.DocumentScope {
	return governance.DocumentScope{Space: c.Param("space"), KB: c.Param("kb")}
}

func embeddingSettingsDTO(in governance.KBEmbeddingSettings) kbEmbeddingSettingsVO {
	return kbEmbeddingSettingsVO{Version: in.Version, Active: embeddingRebuildDTO(in.Active), Pending: embeddingRebuildDTO(in.Pending)}
}

func embeddingRebuildDTO(in *governance.KBEmbeddingRebuild) *kbEmbeddingRebuildVO {
	if in == nil {
		return nil
	}
	return &kbEmbeddingRebuildVO{ID: in.ID, Binding: in.Binding, ModelVersion: in.Profile.ModelVersion, Dimensions: in.Profile.Dimensions,
		Distance: in.Profile.Distance, Normalization: in.Profile.Normalization, ProfileHash: in.ProfileHash, Status: in.Status,
		BaseWritten: in.BaseWritten, FailureCode: in.FailureCode, CreatedAt: in.CreatedAt, FinishedAt: in.FinishedAt}
}
