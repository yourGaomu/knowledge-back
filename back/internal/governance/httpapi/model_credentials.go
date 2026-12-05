package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/httpserver"
)

type spaceEndpointVO struct {
	ID           string   `json:"id"`                          // 平台端点 UUID。
	Name         string   `json:"name"`                        // 当前批准的展示名称。
	Adapter      string   `json:"adapter"`                     // 供应商协议适配器。
	Host         string   `json:"host"`                        // 显示给空间管理员的目的主机。
	Category     string   `json:"category"`                    // internal 或 external。
	Capabilities []string `json:"capabilities"`                // 获平台批准的能力集合。
	Version      int      `json:"version"`                     // 目标端点版本。
	Status       string   `json:"status"`                      // 当前可选端点的 active 状态。
	Shared       bool     `json:"shared_credential_available"` // 是否已授权平台共享凭证。
}

type modelEgressGrantDTO struct {
	EndpointID      string   `json:"endpoint_id"`                // 已批准的外部端点 UUID。
	EndpointVersion int      `json:"endpoint_version,omitempty"` // 可选的端点版本确认。
	Capabilities    []string `json:"capabilities"`               // 允许使用的已登记模型能力。
}

type modelEgressRequest struct {
	ExternalEnabled *bool                  `json:"external_enabled"` // 必填，允许或暂停空间外发。
	Grants          *[]modelEgressGrantDTO `json:"grants"`           // 必填，完整替换授权集合，可传空数组。
}

type modelEgressVO struct {
	ExternalEnabled bool                  `json:"external_enabled"` // 当前空间的外发开关。
	Grants          []modelEgressGrantDTO `json:"grants"`           // 现行端点版本的有效授权列表。
	UpdatedBy       *userRef              `json:"updated_by"`       // 最近更新者，缺省为空。
	UpdatedAt       *time.Time            `json:"updated_at"`       // 最近更新时间，缺省为空。
}

type modelProbeRequest struct {
	Capability string `json:"capability,omitempty"` // 可选，显式指定获批的验证用途。
	ModelID    string `json:"model_id,omitempty"`   // 可选，指定供应商处的测试模型标识。
}

type modelKeyRequest struct {
	APIKey            string `json:"api_key"`                    // 必填，明文只用于本次验证和加密。
	Verify            bool   `json:"verify"`                     // 为 true 时写入前验证待保存的密钥。
	EndpointVersion   int    `json:"endpoint_version,omitempty"` // 可选的当前端点版本确认。
	modelProbeRequest        // 合成验证的可选用途与模型。
}

type createModelCredentialRequest struct {
	EndpointID      string `json:"endpoint_id"` // 批准的目标端点 UUID。
	Name            string `json:"name"`        // 凭证展示名称，最多 60 个字符。
	modelKeyRequest        // Key、版本确认及验证参数。
}

type modelCredentialVO struct {
	ID              string                      `json:"id"`               // 当前空间的凭证 UUID。
	Owner           string                      `json:"owner"`            // 凭证归属，空间自有为 space。
	EndpointID      string                      `json:"endpoint_id"`      // 绑定的批准端点 UUID。
	EndpointVersion int                         `json:"endpoint_version"` // 录入时所绑定的端点版本。
	EndpointName    string                      `json:"endpoint_name"`    // 端点展示名称。
	Name            string                      `json:"name"`             // 凭证展示名称。
	MaskedKey       string                      `json:"masked_key"`       // 脱敏标识。
	Status          string                      `json:"status"`           // active、invalid 或 revoked。
	LastVerifiedAt  *time.Time                  `json:"last_verified_at"` // 最近验证时间。
	LastVerify      *governance.CredentialCheck `json:"last_verify"`      // 最近一次完成的脱敏验证结果。
	BindingsCount   int                         `json:"bindings_count"`   // 当前各库配置中对本凭证的引用数。
	CreatedBy       userRef                     `json:"created_by"`       // 创建用户摘要。
	CreatedAt       time.Time                   `json:"created_at"`       // 创建时间。
	RotatedAt       *time.Time                  `json:"rotated_at"`       // 最近轮换时间，未轮换时为空。
}

// registerSpaceModels 在治理认证与同源写保护下注册空间 BYOK 用例。
func (h *handler) registerSpaceModels(api *gin.RouterGroup) {
	space := api.Group("/spaces/:space")
	space.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.Next()
	})
	httpserver.Read(space, "/model-endpoints", h.spaceModelEndpoints)
	httpserver.Read(space, "/egress-policy", h.getSpaceEgressPolicy)
	space.PUT("/egress-policy", h.setSpaceEgressPolicy)
	httpserver.Read(space, "/credentials", h.spaceModelCredentials)
	space.POST("/credentials", h.createSpaceModelCredential)
	space.POST("/credentials/:credential/verify", h.verifySpaceModelCredential)
	space.POST("/credentials/:credential/rotate", h.rotateSpaceModelCredential)
	space.DELETE("/credentials/:credential", h.revokeSpaceModelCredential)
}

// spaceModelEndpoints 接收空间 UUID，返回空间管理员可配置的端点摘要。
func (h *handler) spaceModelEndpoints(c *gin.Context) {
	r := c.Request
	items, err := h.service.SpaceModelEndpoints(r.Context(), cookieSecret(r), c.Param("space"))
	if err != nil {
		h.fail(c.Writer, r, err)
		return
	}
	out := make([]spaceEndpointVO, 0, len(items))
	for _, item := range items {
		out = append(out, spaceEndpointVO{ID: item.ID, Name: item.Name, Adapter: item.Adapter, Host: item.Host,
			Category: item.Category, Capabilities: item.Capabilities, Version: item.Version, Status: item.Status,
			Shared: item.SharedCredentialAvailable})
	}
	writeJSON(c.Writer, http.StatusOK, out)
}

// getSpaceEgressPolicy 接收空间 UUID，返回外发开关和当前有效授权。
func (h *handler) getSpaceEgressPolicy(c *gin.Context) {
	r := c.Request
	policy, err := h.service.SpaceEgressPolicy(r.Context(), cookieSecret(r), c.Param("space"))
	if err != nil {
		h.fail(c.Writer, r, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, modelEgressDTO(policy))
}

// setSpaceEgressPolicy 接收空间 UUID 和完整开关及授权列表，返回保存后的策略。
func (h *handler) setSpaceEgressPolicy(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in modelEgressRequest
	if !h.decodeLimited(w, r, &in, 128<<10) {
		return
	}
	if in.ExternalEnabled == nil || in.Grants == nil {
		h.fail(w, r, governance.ErrValidation)
		return
	}
	grants := make([]governance.ModelEgressGrant, 0, len(*in.Grants))
	for _, grant := range *in.Grants {
		grants = append(grants, governance.ModelEgressGrant{EndpointID: grant.EndpointID, EndpointVersion: grant.EndpointVersion, Capabilities: grant.Capabilities})
	}
	policy, err := h.service.UpdateSpaceEgressPolicy(r.Context(), cookieSecret(r), c.Param("space"), requestID(r), *in.ExternalEnabled, grants)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, modelEgressDTO(policy))
}

// spaceModelCredentials 接收空间 UUID，返回脱敏凭证列表。
func (h *handler) spaceModelCredentials(c *gin.Context) {
	r := c.Request
	items, err := h.service.SpaceModelCredentials(r.Context(), cookieSecret(r), c.Param("space"))
	if err != nil {
		h.fail(c.Writer, r, err)
		return
	}
	out := make([]modelCredentialVO, 0, len(items))
	for _, item := range items {
		out = append(out, modelCredentialDTO(item))
	}
	writeJSON(c.Writer, http.StatusOK, out)
}

// createSpaceModelCredential 接收新凭证表单和空间 UUID，成功返回 201 及脱敏元数据。
func (h *handler) createSpaceModelCredential(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in createModelCredentialRequest
	if !h.decode(w, r, &in) {
		return
	}
	if in.Verify {
		release, ok := h.modelProbeSlot(c)
		if !ok {
			return
		}
		defer release()
	}
	out, err := h.service.CreateSpaceModelCredential(r.Context(), cookieSecret(r), c.Param("space"), in.EndpointID, requestID(r), in.Name, in.modelKeyRequest.modelInput())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, modelCredentialDTO(out))
}

// verifySpaceModelCredential 接收空间和凭证 UUID、可选探测参数，返回脱敏的验证结果。
func (h *handler) verifySpaceModelCredential(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in modelProbeRequest
	if r.ContentLength != 0 && !h.decode(w, r, &in) {
		return
	}
	release, ok := h.modelProbeSlot(c)
	if !ok {
		return
	}
	defer release()
	out, err := h.service.VerifySpaceModelCredential(r.Context(), cookieSecret(r), c.Param("space"), c.Param("credential"), requestID(r), in.modelProbeOptions())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// rotateSpaceModelCredential 接收新 Key、可选验证参数和空间/凭证 UUID，返回轮换后的摘要。
func (h *handler) rotateSpaceModelCredential(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in modelKeyRequest
	if !h.decode(w, r, &in) {
		return
	}
	if in.Verify {
		release, ok := h.modelProbeSlot(c)
		if !ok {
			return
		}
		defer release()
	}
	out, err := h.service.RotateSpaceModelCredential(r.Context(), cookieSecret(r), c.Param("space"), c.Param("credential"), requestID(r), in.modelInput())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, modelCredentialDTO(out))
}

// revokeSpaceModelCredential 接收空间和凭证 UUID，返回已撤销且密文已删除的摘要。
func (h *handler) revokeSpaceModelCredential(c *gin.Context) {
	r := c.Request
	out, err := h.service.RevokeSpaceModelCredential(r.Context(), cookieSecret(r), c.Param("space"), c.Param("credential"), requestID(r))
	if err != nil {
		h.fail(c.Writer, r, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, modelCredentialDTO(out))
}

func (h *handler) modelProbeSlot(c *gin.Context) (func(), bool) {
	// 1. 为部署中的合成模型验证限制并发，不影响仅本地加密的管理请求。
	select {
	case h.modelSlots <- struct{}{}:
		return func() { <-h.modelSlots }, true
	default:
		c.Header("Retry-After", "1")
		h.fail(c.Writer, c.Request, governance.ErrModelProbeBusy)
		return nil, false
	}
}

func (in modelProbeRequest) modelProbeOptions() governance.CredentialProbeOptions {
	return governance.CredentialProbeOptions{Capability: in.Capability, ModelID: in.ModelID}
}

func (in modelKeyRequest) modelInput() governance.ModelCredentialInput {
	return governance.ModelCredentialInput{APIKey: in.APIKey, Verify: in.Verify, EndpointVersion: in.EndpointVersion,
		CredentialProbeOptions: in.modelProbeOptions()}
}

func modelEgressDTO(policy governance.ModelEgressPolicy) modelEgressVO {
	out := modelEgressVO{ExternalEnabled: policy.ExternalEnabled, Grants: make([]modelEgressGrantDTO, 0, len(policy.Grants)), UpdatedAt: policy.UpdatedAt}
	for _, grant := range policy.Grants {
		out.Grants = append(out.Grants, modelEgressGrantDTO{EndpointID: grant.EndpointID, EndpointVersion: grant.EndpointVersion, Capabilities: grant.Capabilities})
	}
	if policy.UpdatedBy.ID != "" {
		actor := userDTORef(policy.UpdatedBy)
		out.UpdatedBy = &actor
	}
	return out
}

func modelCredentialDTO(item governance.ModelCredential) modelCredentialVO {
	owner := item.Owner
	if owner == "" {
		owner = "space"
	}
	out := modelCredentialVO{ID: item.ID, Owner: owner, EndpointID: item.EndpointID, EndpointName: item.EndpointName,
		EndpointVersion: item.EndpointVersion, Name: item.Name, MaskedKey: item.MaskedKey, Status: item.Status,
		LastVerify: item.LastVerify, CreatedAt: item.CreatedAt.UTC(), RotatedAt: item.RotatedAt, CreatedBy: userDTORef(item.CreatedBy),
		BindingsCount: item.BindingsCount}
	if item.LastVerify != nil {
		out.LastVerifiedAt = &item.LastVerify.CheckedAt
	}
	return out
}
