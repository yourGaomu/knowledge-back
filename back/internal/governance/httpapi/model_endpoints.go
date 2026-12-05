package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

// modelEndpointResponse 是平台端点目录的脱敏响应结构。
type modelEndpointResponse struct {
	ID            string                        `json:"id"`             // 平台登记的模型端点 UUID。
	Name          string                        `json:"name"`           // 平台管理端显示名称。
	Adapter       string                        `json:"adapter"`        // 已注册 Provider 适配器标识。
	BaseURL       string                        `json:"base_url"`       // 经审核的 HTTPS Base URL。
	Host          string                        `json:"host"`           // URL 主机名，供管理员核对端点归属。
	Category      string                        `json:"category"`       // 网络区域：external 或 internal。
	Capabilities  []string                      `json:"capabilities"`   // 该适配器在此端点获准提供的能力。
	Version       int                           `json:"version"`        // 配置变更递增版本，供知识库绑定复核。
	Status        string                        `json:"status"`         // active 或 disabled。
	AllowedSpaces governance.EndpointSpaceScope `json:"allowed_spaces"` // 平台批准可选用此端点的空间范围。
	InternalCIDRs []string                      `json:"internal_cidrs"` // internal 端点的私有网段白名单。
	CreatedAt     time.Time                     `json:"created_at"`     // 首次登记时间。
	UpdatedAt     time.Time                     `json:"updated_at"`     // 最近配置更新时间。
}

// modelEndpointCreateRequest 描述平台管理员创建端点时的 HTTP JSON 契约。
type modelEndpointCreateRequest struct {
	Name          string                        `json:"name"`           // 必填，最多 80 个 Unicode 字符。
	Adapter       string                        `json:"adapter"`        // 必填，必须使用已注册的 Provider 适配器。
	BaseURL       string                        `json:"base_url"`       // 必填，受控 HTTPS Base URL。
	Category      string                        `json:"category"`       // 必填，external 或 internal。
	Capabilities  []string                      `json:"capabilities"`   // 必填，适配器已实现能力的非空子集。
	Status        string                        `json:"status"`         // 必填，active 或 disabled。
	AllowedSpaces governance.EndpointSpaceScope `json:"allowed_spaces"` // 必填，all 或 selected 空间范围。
	InternalCIDRs []string                      `json:"internal_cidrs"` // internal 必填私有 CIDR；external 必须为空。
	SharedAPIKey  string                        `json:"shared_api_key"` // 当前暂不支持；非空时返回 501，不保存密钥。
}

// modelEndpointPatchRequest 描述平台管理员 PATCH 端点时允许改变的 JSON 字段。
type modelEndpointPatchRequest struct {
	Name          *string                        `json:"name"`           // 可选的新显示名称。
	Adapter       *string                        `json:"adapter"`        // 可选的新 Provider 适配器。
	BaseURL       *string                        `json:"base_url"`       // 可选的新 HTTPS Base URL。
	Category      *string                        `json:"category"`       // 可选的新网络区域。
	Capabilities  *[]string                      `json:"capabilities"`   // 可选的新能力集合。
	Status        *string                        `json:"status"`         // 可选的新启停状态。
	AllowedSpaces *governance.EndpointSpaceScope `json:"allowed_spaces"` // 可选的新空间范围，须同时提供 mode 与 space_ids。
	InternalCIDRs *[]string                      `json:"internal_cidrs"` // 可选的新私有 CIDR 列表。
	SharedAPIKey  *string                        `json:"shared_api_key"` // 当前暂不支持；非空时返回 501，不保存密钥。
}

// governanceInput 将 HTTP 创建结构映射到不依赖 JSON 嵌套形式的领域输入。
func (request modelEndpointCreateRequest) governanceInput() governance.ModelEndpointInput {
	return governance.ModelEndpointInput{Name: request.Name, Adapter: request.Adapter, BaseURL: request.BaseURL,
		Category: request.Category, Capabilities: request.Capabilities, Status: request.Status,
		AllowedSpacesMode: request.AllowedSpaces.Mode, AllowedSpaceIDs: request.AllowedSpaces.SpaceIDs,
		InternalCIDRs: request.InternalCIDRs, SharedAPIKey: request.SharedAPIKey}
}

// governancePatch 将可选 HTTP 字段映射到领域 PATCH；缺失字段保持 nil。
func (request modelEndpointPatchRequest) governancePatch() governance.ModelEndpointPatch {
	patch := governance.ModelEndpointPatch{Name: request.Name, Adapter: request.Adapter, BaseURL: request.BaseURL,
		Category: request.Category, Capabilities: request.Capabilities, Status: request.Status,
		InternalCIDRs: request.InternalCIDRs, SharedAPIKey: request.SharedAPIKey}
	if request.AllowedSpaces != nil {
		mode, ids := request.AllowedSpaces.Mode, request.AllowedSpaces.SpaceIDs
		patch.AllowedSpacesMode, patch.AllowedSpaceIDs = &mode, &ids
	}
	return patch
}

// registerAdminModelEndpoints 注册只允许平台管理员实际调用的批准端点目录接口。
func (h *handler) registerAdminModelEndpoints(api *gin.RouterGroup) {
	api.GET("/admin/model-endpoints", h.listAdminModelEndpoints)
	api.POST("/admin/model-endpoints", h.createAdminModelEndpoint)
	api.PATCH("/admin/model-endpoints/:endpoint", h.updateAdminModelEndpoint)
}

// listAdminModelEndpoints 无查询参数；仅平台管理员可读取不含凭证的端点目录。
func (h *handler) listAdminModelEndpoints(c *gin.Context) {
	items, err := h.service.ListModelEndpoints(c.Request.Context(), cookieSecret(c.Request))
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	response := make([]modelEndpointResponse, 0, len(items))
	for _, endpoint := range items {
		response = append(response, modelEndpointDTO(endpoint))
	}
	writeJSON(c.Writer, http.StatusOK, response)
}

// createAdminModelEndpoint 接收 Provider、HTTPS Base URL、能力及空间和私网目的白名单并返回 201 端点摘要。
// 仅平台管理员可调用；当前平台共享 API Key 管理未接通，非空密钥请求会明确返回 501。
func (h *handler) createAdminModelEndpoint(c *gin.Context) {
	var request modelEndpointCreateRequest
	if !h.decode(c.Writer, c.Request, &request) {
		return
	}
	in := request.governanceInput()
	endpoint, err := h.service.CreateModelEndpoint(c.Request.Context(), cookieSecret(c.Request), requestID(c.Request), in)
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, http.StatusCreated, modelEndpointDTO(endpoint))
}

// updateAdminModelEndpoint 接收端点 UUID 和部分配置字段；安全字段变更会递增端点版本。
func (h *handler) updateAdminModelEndpoint(c *gin.Context) {
	var request modelEndpointPatchRequest
	if !h.decode(c.Writer, c.Request, &request) {
		return
	}
	patch := request.governancePatch()
	endpoint, err := h.service.UpdateModelEndpoint(c.Request.Context(), cookieSecret(c.Request), requestID(c.Request), c.Param("endpoint"), patch)
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, modelEndpointDTO(endpoint))
}

// modelEndpointDTO 将领域端点映射为不含凭证材料的 HTTP 响应。
func modelEndpointDTO(endpoint governance.ModelEndpoint) modelEndpointResponse {
	return modelEndpointResponse{ID: endpoint.ID, Name: endpoint.Name, Adapter: endpoint.Adapter, BaseURL: endpoint.BaseURL,
		Host: endpoint.Host, Category: endpoint.Category, Capabilities: endpoint.Capabilities, Version: endpoint.Version,
		Status: endpoint.Status, AllowedSpaces: endpoint.AllowedSpaces, InternalCIDRs: endpoint.InternalCIDRs,
		CreatedAt: endpoint.CreatedAt.UTC(), UpdatedAt: endpoint.UpdatedAt.UTC()}
}
