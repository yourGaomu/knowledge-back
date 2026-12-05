package httpapi

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

type mcpTokenScopeDTO struct {
	Mode  string   `json:"mode"`   // all 或 selected。
	KBIDs []string `json:"kb_ids"` // selected 模式下的知识库 UUID。
}

type mcpTokenCreateRequest struct {
	Name               string           `json:"name"`                  // Token 管理名称。
	ExpiresInDays      *int             `json:"expires_in_days"`       // 可选过期天数。
	KBScope            mcpTokenScopeDTO `json:"kb_scope"`              // 知识库声明范围。
	Tools              []string         `json:"tools"`                 // 允许调用的只读工具。
	RateLimitPerMinute int              `json:"rate_limit_per_minute"` // 每分钟调用上限。
	MaxResponseTokens  int              `json:"max_response_tokens"`   // 单次响应预算。
}

type mcpTokenResponse struct {
	ID                 string           `json:"id"`                    // Token UUID。
	SpaceID            string           `json:"space_id"`              // 空间 UUID。
	Name               string           `json:"name"`                  // Token 管理名称。
	Prefix             string           `json:"prefix"`                // 脱敏前缀。
	Scope              mcpTokenScopeDTO `json:"kb_scope"`              // 知识库声明范围。
	Tools              []string         `json:"tools"`                 // 工具白名单。
	RateLimitPerMinute int              `json:"rate_limit_per_minute"` // 每分钟调用上限。
	MaxResponseTokens  int              `json:"max_response_tokens"`   // 单次响应预算。
	Status             string           `json:"status"`                // active、revoked 或 expired。
	ExpiresAt          *time.Time       `json:"expires_at"`            // 过期时间。
	LastUsedAt         *time.Time       `json:"last_used_at"`          // 最近使用时间。
	Owner              userRef          `json:"owner"`                 // Token 权限主体。
	CreatedBy          userRef          `json:"created_by"`            // Token 签发人。
	CreatedAt          time.Time        `json:"created_at"`            // 创建时间。
}

type mcpTokenSecretResponse struct {
	Token       mcpTokenResponse `json:"token"`        // 不含完整密钥的 Token。
	Secret      string           `json:"secret"`       // 仅创建或轮换时返回一次。
	EndpointURL string           `json:"endpoint_url"` // MCP Streamable HTTP 地址。
}

func (h *handler) registerMCP(api *gin.RouterGroup) {
	httpserverRead(api, "/spaces/:space/mcp-tokens", h.listMCPToken)
	api.POST("/spaces/:space/mcp-tokens", h.createMCPToken)
	api.PATCH("/spaces/:space/mcp-tokens/:id", h.updateMCPToken)
	api.POST("/spaces/:space/mcp-tokens/:id/rotate", h.rotateMCPToken)
	api.POST("/spaces/:space/mcp-tokens/:id/revoke", h.revokeMCPToken)
	httpserverRead(api, "/spaces/:space/mcp-tokens/:id/usage", h.mcpUsage)
}

// httpserverRead 保持 MCP 管理接口与其余治理只读接口使用同样的 GET/HEAD 语义。
func httpserverRead(api *gin.RouterGroup, path string, handler gin.HandlerFunc) {
	api.GET(path, handler)
	api.HEAD(path, handler)
}

func (h *handler) listMCPToken(c *gin.Context) {
	items, err := h.service.MCPListTokens(c.Request.Context(), cookieSecret(c.Request), c.Param("space"), c.DefaultQuery("scope", governance.MCPManagementScopeMine))
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	out := make([]mcpTokenResponse, 0, len(items))
	for _, item := range items {
		out = append(out, mcpTokenDTO(item))
	}
	writeJSON(c.Writer, http.StatusOK, out)
}

func (h *handler) createMCPToken(c *gin.Context) {
	var in mcpTokenCreateRequest
	if !h.decode(c.Writer, c.Request, &in) {
		return
	}
	if slices.Contains(in.Tools, governance.MCPToolQueryGraph) && (h.search == nil || h.search.Graph == nil) {
		h.fail(c.Writer, c.Request, governance.ErrValidation)
		return
	}
	result, err := h.service.MCPCreateToken(c.Request.Context(), cookieSecret(c.Request), c.Param("space"), requestID(c.Request), governance.MCPTokenMutation{
		Name: in.Name, Scope: governance.MCPTokenScope{Mode: in.KBScope.Mode, KBIDs: in.KBScope.KBIDs}, Tools: in.Tools, RateLimitPerMinute: in.RateLimitPerMinute, MaxResponseTokens: in.MaxResponseTokens, ExpiresInDays: in.ExpiresInDays,
	})
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, http.StatusCreated, mcpTokenSecretDTO(result))
}

func (h *handler) updateMCPToken(c *gin.Context) {
	var in mcpTokenCreateRequest
	if !h.decode(c.Writer, c.Request, &in) {
		return
	}
	if in.ExpiresInDays != nil || (slices.Contains(in.Tools, governance.MCPToolQueryGraph) && (h.search == nil || h.search.Graph == nil)) {
		h.fail(c.Writer, c.Request, governance.ErrValidation)
		return
	}
	result, err := h.service.MCPUpdateToken(c.Request.Context(), cookieSecret(c.Request), c.Param("space"), c.Param("id"), requestID(c.Request), governance.MCPTokenMutation{
		Name: in.Name, Scope: governance.MCPTokenScope{Mode: in.KBScope.Mode, KBIDs: in.KBScope.KBIDs}, Tools: in.Tools, RateLimitPerMinute: in.RateLimitPerMinute, MaxResponseTokens: in.MaxResponseTokens,
	})
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, mcpTokenDTO(result))
}

func (h *handler) rotateMCPToken(c *gin.Context) {
	result, err := h.service.MCPRotateToken(c.Request.Context(), cookieSecret(c.Request), c.Param("space"), c.Param("id"), requestID(c.Request))
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, mcpTokenSecretDTO(result))
}

func (h *handler) revokeMCPToken(c *gin.Context) {
	result, err := h.service.MCPRevokeToken(c.Request.Context(), cookieSecret(c.Request), c.Param("space"), c.Param("id"), requestID(c.Request))
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	writeJSON(c.Writer, http.StatusOK, mcpTokenDTO(result))
}

// mcpUsage 返回当前阶段的稳定空计数；调用审计接入后再填充统计，不伪造历史数据。
func (h *handler) mcpUsage(c *gin.Context) {
	window := c.DefaultQuery("window", "24h")
	if window != "24h" && window != "7d" {
		h.fail(c.Writer, c.Request, governance.ErrValidation)
		return
	}
	usage, err := h.service.MCPTokenUsage(c.Request.Context(), cookieSecret(c.Request), c.Param("space"), c.Param("id"), window)
	if err != nil {
		h.fail(c.Writer, c.Request, err)
		return
	}
	recent := make([]auditLogResponse, 0, len(usage.Recent))
	for _, item := range usage.Recent {
		recent = append(recent, auditEventDTO(item))
	}
	writeJSON(c.Writer, http.StatusOK, map[string]any{"window": window, "calls": usage.Stats.Calls, "errors": usage.Stats.Errors,
		"denied": usage.Stats.Denied, "rate_limited": usage.Stats.RateLimited, "by_tool": usage.Stats.ByTool, "recent": recent})
}

func mcpTokenDTO(token governance.MCPToken) mcpTokenResponse {
	return mcpTokenResponse{ID: token.ID, SpaceID: token.SpaceID, Name: token.Name, Prefix: token.Prefix, Scope: mcpTokenScopeDTO{Mode: token.Scope.Mode, KBIDs: token.Scope.KBIDs}, Tools: token.Tools, RateLimitPerMinute: token.RateLimitPerMinute, MaxResponseTokens: token.MaxResponseTokens, Status: token.Status, ExpiresAt: token.ExpiresAt, LastUsedAt: token.LastUsedAt, Owner: userDTORef(token.Owner), CreatedBy: userDTORef(token.CreatedBy), CreatedAt: token.CreatedAt.UTC()}
}

func mcpTokenSecretDTO(secret governance.MCPTokenSecret) mcpTokenSecretResponse {
	return mcpTokenSecretResponse{Token: mcpTokenDTO(secret.Token), Secret: secret.Secret, EndpointURL: "/mcp"}
}

func normalizeMCPTools(tools []string) []string {
	out := make([]string, 0, len(tools))
	for _, tool := range tools {
		if value := strings.TrimSpace(tool); value != "" {
			out = append(out, value)
		}
	}
	return out
}
