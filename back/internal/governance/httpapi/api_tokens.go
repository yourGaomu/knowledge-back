package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

// apiTokenCreateRequest 是个人管理 API Token 创建请求结构。
type apiTokenCreateRequest struct {
	Name          string          `json:"name"`            // 必填说明名称，最多 80 个 Unicode 字符。
	ExpiresInDays json.RawMessage `json:"expires_in_days"` // 必填 JSON 数字 30/90/365 或显式 null（永不过期）；不接受省略。
}

// governanceMutation 将 HTTP 请求转换为领域入参，并区分显式 null 与字段缺失。
func (request apiTokenCreateRequest) governanceMutation() (governance.APITokenMutation, error) {
	if len(request.ExpiresInDays) == 0 {
		return governance.APITokenMutation{}, governance.ErrValidation
	}
	trimmed := bytes.TrimSpace(request.ExpiresInDays)
	if bytes.Equal(trimmed, []byte("null")) {
		return governance.APITokenMutation{Name: request.Name, ExpiresInDays: nil}, nil
	}
	var days int
	if err := json.Unmarshal(trimmed, &days); err != nil || strconv.Itoa(days) != string(trimmed) {
		return governance.APITokenMutation{}, governance.ErrValidation
	}
	return governance.APITokenMutation{Name: request.Name, ExpiresInDays: &days}, nil
}

// apiTokenResponse 是不含摘要及完整密钥的个人 Token 管理响应。
type apiTokenResponse struct {
	ID         string     `json:"id"`           // API Token UUID。
	Name       string     `json:"name"`         // 用户设置的 Token 说明名称。
	Prefix     string     `json:"prefix"`       // 不足以还原密钥的识别前缀。
	CreatedAt  time.Time  `json:"created_at"`   // 创建时间，RFC3339 UTC。
	ExpiresAt  *time.Time `json:"expires_at"`   // 到期时间；永不过期时为 null。
	LastUsedAt *time.Time `json:"last_used_at"` // 最近成功认证时间；从未使用时为 null。
	Status     string     `json:"status"`       // active、revoked 或 expired。
}

// apiTokenSecretResponse 仅用于创建成功响应，包含一次性完整密钥。
type apiTokenSecretResponse struct {
	Token  apiTokenResponse `json:"token"`  // 不含密钥的 Token 管理视图。
	Secret string           `json:"secret"` // 仅本次创建响应可见的完整 Bearer Token。
}

// registerAPITokens 注册个人管理 API Token 的列表、创建和撤销接口。
func (h *handler) registerAPITokens(api *gin.RouterGroup) {
	httpserverRead(api, "/me/api-tokens", h.listAPITokens)
	api.POST("/me/api-tokens", h.createAPIToken)
	api.DELETE("/me/api-tokens/:id", h.revokeAPIToken)
}

// listAPITokens 仅接受浏览器会话，返回当前用户所有 Token 的脱敏元数据。
func (h *handler) listAPITokens(c *gin.Context) {
	items, err := h.service.ListAPITokens(c.Request.Context(), sessionCookieSecret(c.Request))
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	out := make([]apiTokenResponse, 0, len(items))
	for _, item := range items {
		out = append(out, apiTokenDTO(item))
	}
	writeJSON(c.Writer, http.StatusOK, out)
}

// createAPIToken 接收名称及有效期，返回 201 和仅显示一次的完整 Bearer Token。
func (h *handler) createAPIToken(c *gin.Context) {
	var in apiTokenCreateRequest
	if !h.decode(c.Writer, c.Request, &in) {
		return
	}
	mutation, err := in.governanceMutation()
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	created, err := h.service.CreateAPIToken(c.Request.Context(), sessionCookieSecret(c.Request), requestID(c.Request), mutation)
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, http.StatusCreated, apiTokenSecretResponse{Token: apiTokenDTO(created.Token), Secret: created.Secret})
}

// revokeAPIToken 按路径 UUID 撤销当前用户的 Token，成功不返回响应正文。
func (h *handler) revokeAPIToken(c *gin.Context) {
	if err := h.service.RevokeAPIToken(c.Request.Context(), sessionCookieSecret(c.Request), requestID(c.Request), c.Param("id")); err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// apiTokenDTO 统一将领域 Token 转成脱敏 JSON 视图。
func apiTokenDTO(token governance.APIToken) apiTokenResponse {
	var expires, lastUsed *time.Time
	if token.ExpiresAt != nil {
		value := token.ExpiresAt.UTC()
		expires = &value
	}
	if token.LastUsedAt != nil {
		value := token.LastUsedAt.UTC()
		lastUsed = &value
	}
	return apiTokenResponse{ID: token.ID, Name: token.Name, Prefix: token.Prefix, CreatedAt: token.CreatedAt.UTC(),
		ExpiresAt: expires, LastUsedAt: lastUsed, Status: token.Status}
}
