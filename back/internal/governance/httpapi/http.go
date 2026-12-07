package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/ingest"
)

const sessionCookie = "mk_session"

type handler struct {
	service     *governance.Service
	documents   *governance.DocumentService
	search      *governance.SearchService
	parser      *ingest.ParserController
	health      HealthReporter
	runtime     RuntimeConfig
	searchSlots chan struct{}
	uploadSlots chan struct{}
	pdfSlots    chan struct{} // 有界 PDF 预览并发，保护对象读取及解析服务。
	modelSlots  chan struct{} // 仅限制需要联网的凭证合成验证。
	logger      *slog.Logger
	origin      string
	secure      bool
	limit       *rate.Limiter
	slots       chan struct{}
	healthMu    sync.Mutex
	healthState string
}

// Register 把治理接口注册到 router 的 /api/v1，使用 s 处理用例并用 logger 记录脱敏错误。
// docs、search 为空时对应能力关闭；origin 无效时不注册并返回错误；运行配置使用安全默认值。
func Register(router *gin.Engine, s *governance.Service, origin string, logger *slog.Logger, docs *governance.DocumentService, search *governance.SearchService, parserControllers ...*ingest.ParserController) error {
	return register(router, s, origin, logger, docs, search, RuntimeConfig{}, nil, parserControllers...)
}

// RegisterWithRuntimeConfig 注册治理接口并注入平台管理员可查看的脱敏运行配置。
// runtime 不得包含密码、Token、API Key 或完整内部连接串；普通用户不能访问该配置接口。
func RegisterWithRuntimeConfig(router *gin.Engine, s *governance.Service, origin string, logger *slog.Logger, docs *governance.DocumentService, search *governance.SearchService, runtime RuntimeConfig, parserControllers ...*ingest.ParserController) error {
	return register(router, s, origin, logger, docs, search, runtime, nil, parserControllers...)
}

// RegisterWithHealth 注册治理接口并注入真实依赖健康状态读取器。
// router、s、logger 分别为 Gin 路由、治理服务和脱敏日志器；origin 为唯一管理端 Origin。
// docs、search、health 和 parserControllers 为可选已装配服务；runtime 只能包含脱敏运行参数。
// health 为 nil 时不注册管理员健康接口；返回 nil 表示注册成功，Origin 无效时返回配置错误。
func RegisterWithHealth(router *gin.Engine, s *governance.Service, origin string, logger *slog.Logger, docs *governance.DocumentService, search *governance.SearchService, runtime RuntimeConfig, health HealthReporter, parserControllers ...*ingest.ParserController) error {
	return register(router, s, origin, logger, docs, search, runtime, health, parserControllers...)
}

// register 完成参数校验、Handler 组装和治理路由注册。
func register(router *gin.Engine, s *governance.Service, origin string, logger *slog.Logger, docs *governance.DocumentService, search *governance.SearchService, runtime RuntimeConfig, health HealthReporter, parserControllers ...*ingest.ParserController) error {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.String() != origin {
		return errors.New("管理端 Origin 格式无效")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || ip.IsLoopback())) {
		return errors.New("非回环管理端 Origin 必须使用 HTTPS")
	}
	h := &handler{service: s, health: health, logger: logger, origin: origin, secure: u.Scheme == "https", runtime: runtimeConfigDefaults(runtime, docs, search, parserControllers), limit: rate.NewLimiter(1, 12), slots: make(chan struct{}, 4)}
	h.documents, h.uploadSlots = docs, make(chan struct{}, 4)
	h.pdfSlots = make(chan struct{}, 2)
	h.modelSlots = make(chan struct{}, 4)
	h.search, h.searchSlots = search, make(chan struct{}, 8)
	if len(parserControllers) > 0 {
		h.parser = parserControllers[0]
	}
	// 1. 只在治理路由使用会话写保护，登录入口单独豁免 CSRF，不豁免同源校验。
	api := router.Group("/api/v1", h.scope)
	api.POST("/auth/login", h.originGuard, h.login)
	api.Use(h.originGuard, h.csrfGuard)
	httpserver.Read(api, "/auth/me", h.me)
	api.POST("/auth/logout", h.logout)
	httpserver.Read(api, "/invitations/:token", h.invitation)
	api.POST("/invitations/:token/accept", h.accept)
	api.PATCH("/me", h.updateMe)
	api.POST("/me/password", h.changePassword)
	h.registerAPITokens(api)
	httpserver.Read(api, "/admin/spaces", h.listSpaces)
	api.POST("/admin/spaces", h.createSpace)
	api.PATCH("/admin/spaces/:space", h.updateAdminSpace)
	api.POST("/admin/spaces/:space/owner-invitation", h.reissue)
	httpserver.Read(api, "/admin/users", h.listAdminUsers)
	api.POST("/admin/users/invitations", h.inviteAdminUser)
	api.PATCH("/admin/users/:user", h.updateAdminUser)
	h.registerAdminModelEndpoints(api)
	if h.service.SpaceModelsEnabled() {
		h.registerSpaceModels(api)
	}
	httpserver.Read(api, "/spaces/:space", h.space)
	httpserver.Read(api, "/spaces/:space/overview", h.overview)
	h.registerMembers(api)
	h.registerKnowledgeBases(api)
	if docs != nil {
		h.registerDocuments(api)
	}
	if search != nil {
		api.POST("/spaces/:space/search", h.searchSpace)
	}
	if h.runtime.MCP.Configured {
		h.registerMCP(api)
	}
	h.registerAudit(api)
	if h.parser != nil {
		h.registerParser(api)
	}
	if h.health != nil {
		httpserver.Read(api, "/admin/health", h.adminHealth)
	}
	httpserver.Read(api, "/admin/runtime-config", h.runtimeConfigView)
	httpserver.Read(api, "/system/capabilities", h.capabilities)
	// 2. 未实现的治理接口仍返回现有错误结构，且写请求仍经过相同的安全校验。
	router.NoRoute(func(c *gin.Context) {
		if httpserver.Within(c.Request.URL.Path, "/api/v1") {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
			defer cancel()
			clientIP := ""
			if host, _, err := net.SplitHostPort(strings.TrimSpace(c.Request.RemoteAddr)); err == nil && net.ParseIP(host) != nil {
				clientIP = host
			}
			ctx = governance.WithAuditRequestMetadata(ctx, clientIP, c.Request.UserAgent(), httpserver.RequestID(ctx))
			c.Request.Pattern = "/api/v1/*unmatched"
			c.Request = c.Request.WithContext(ctx)
			// 1. 未匹配路由也记录有限审计摘要；不读取或保存原始 URL 查询串及请求体。
			defer h.auditHTTPFailure(c)
			if bearer := bearerSecret(c.Request); bearer != "" && sessionCookieSecret(c.Request) == "" {
				if identity, err := h.service.Identity(ctx, bearer); err == nil && identity.AuthMethod == governance.AuthMethodAPIToken {
					ctx = governance.WithAuditIdentity(ctx, identity)
					c.Request = c.Request.WithContext(ctx)
				}
			}
			c.Header("Referrer-Policy", "no-referrer")
			h.originGuard(c)
			if !c.IsAborted() {
				h.csrfGuard(c)
			}
			if !c.IsAborted() {
				h.fail(c.Writer, c.Request, governance.ErrNotFound)
			}
		}
	})
	return nil
}

// scope 设置治理请求期限和禁止引用来源的响应头，然后执行后续处理。
func (h *handler) scope(c *gin.Context) {
	timeout := 10 * time.Second
	if strings.Contains(c.FullPath(), "/upload-sessions") {
		timeout = 55 * time.Second
	} else if strings.HasSuffix(c.FullPath(), "/documents/url") {
		timeout = 50 * time.Second
	} else if strings.HasSuffix(c.FullPath(), "/documents/text") {
		timeout = 25 * time.Second
	} else if path := c.FullPath(); c.Request.Method == http.MethodPost && (strings.HasSuffix(path, "/credentials") ||
		strings.HasSuffix(path, "/credentials/:credential/rotate") || strings.HasSuffix(path, "/credentials/:credential/verify") || strings.HasSuffix(path, "/shared-credential/verify")) {
		timeout = 72 * time.Second // 给图谱合成探测和结果归档留出时间。
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()
	clientIP := ""
	if host, _, err := net.SplitHostPort(strings.TrimSpace(c.Request.RemoteAddr)); err == nil && net.ParseIP(host) != nil {
		clientIP = host
	}
	ctx = governance.WithAuditRequestMetadata(ctx, clientIP, c.Request.UserAgent(), httpserver.RequestID(ctx))
	ctx = governance.WithAuditRequestScope(ctx, c.Param("space"), c.Param("kb"))
	c.Request = c.Request.WithContext(ctx)
	// 1. 在响应完成后统一审计本路由的 HTTP 错误；不读取或记录请求体。
	defer h.auditHTTPFailure(c)
	// 1. Bearer 管理 Token 在请求入口解析并绑定审计主体；Cookie 与 Bearer 并存时拒绝歧义身份。
	bearer := bearerSecret(c.Request)
	if c.Request.URL.Path != "/api/v1/auth/login" && governance.IsAPITokenSecret(sessionCookieSecret(c.Request)) {
		h.fail(c.Writer, c.Request, governance.ErrUnauthenticated)
		return
	}
	if bearer != "" && c.Request.URL.Path != "/api/v1/auth/login" {
		if sessionCookieSecret(c.Request) != "" {
			h.fail(c.Writer, c.Request, governance.ErrValidation)
			return
		}
		identity, err := h.service.Identity(ctx, bearer)
		if err != nil || identity.AuthMethod != governance.AuthMethodAPIToken {
			if err == nil {
				err = governance.ErrUnauthenticated
			}
			h.fail(c.Writer, c.Request, err)
			return
		}
		ctx = governance.WithAuditIdentity(ctx, identity)
		c.Request = c.Request.WithContext(ctx)
	}
	c.Header("Referrer-Policy", "no-referrer")
	c.Next()
}

// auditHTTPFailure 将已认证请求的失败/拒绝保存到治理审计；匿名请求不伪造操作者身份。
func (h *handler) auditHTTPFailure(c *gin.Context) {
	status := c.Writer.Status()
	if status < http.StatusBadRequest || status > 599 || h.service == nil {
		return
	}
	r := c.Request
	ctx := context.WithoutCancel(r.Context())
	metadata := governance.AuditMetadataFromContext(ctx)
	if metadata.ActorID == "" {
		// 1. 浏览器会话在路由用例中核权；仅在失败后补查一次有效身份。
		secret := sessionCookieSecret(r)
		if secret == "" {
			// Bearer 鉴权已在 scope 前段执行；无 ActorID 即为无效/缺失凭证。
			return
		}
		lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		identity, err := h.service.Identity(lookupCtx, secret)
		cancel()
		if err != nil {
			return
		}
		ctx = governance.WithAuditIdentity(ctx, identity)
	}
	metadata = governance.AuditMetadataFromContext(ctx)
	if metadata.ActorID == "" {
		return
	}
	route := c.FullPath()
	if route == "" {
		route = r.Pattern
	}
	// 2. 持久化只含受限路由模板、方法、状态和已验证资源范围的失败摘要。
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := h.service.RecordHTTPFailure(ctx, metadata.ActorID, r.Method, route, status); err != nil {
		h.logger.Warn("REST 失败审计未确认", "event", "governance.http_failure_audit_failed",
			"request_id", requestID(r), "route_pattern", route, "status", status, "cause_type", fmt.Sprintf("%T", err))
	}
}

// originGuard 拒绝跨源浏览器写请求；无 Origin 的服务端 Bearer 请求由 Token 鉴权保护。
func (h *handler) originGuard(c *gin.Context) {
	if isWrite(c.Request) && c.Request.Header.Get("Origin") != h.origin {
		if c.Request.Header.Get("Origin") == "" && bearerSecret(c.Request) != "" && sessionCookieSecret(c.Request) == "" {
			return
		}
		c.Abort()
		h.fail(c.Writer, c.Request, governance.ErrForbidden)
	}
}

// csrfGuard 校验带会话的写请求，失败时停止处理并返回安全错误。
func (h *handler) csrfGuard(c *gin.Context) {
	r := c.Request
	if secret := sessionCookieSecret(r); isWrite(r) && secret != "" && !csrfMatches(r, secret) {
		c.Abort()
		h.fail(c.Writer, r, governance.ErrForbidden)
	}
}

func isWrite(r *http.Request) bool { return r.Method != http.MethodGet && r.Method != http.MethodHead }

// login 接收邮箱和密码；成功返回 Me 和新会话 Cookie，失败返回安全错误。
func (h *handler) login(c *gin.Context) {
	w, r := c.Writer, c.Request
	// 1. 限制认证请求大小、速率和并发，再校验账号密码。
	var in loginRequest
	if !h.decode(w, r, &in) || !h.reserveAuth(w, r) {
		return
	}
	defer h.releaseAuth()
	result, err := h.service.Login(r.Context(), in.Email, in.Password)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	// 2. 下发受保护的会话 Cookie，并返回账号和可用空间。
	h.setSession(w, result.Secret)
	writeJSON(w, 200, meDTO(result, h.documents != nil, h.search != nil, h.runtime.MCP.Configured, h.documents != nil && h.documents.MetadataFilteringEnabled, h.service.SpaceModelsEnabled()))
}

// me 接收浏览器会话 Cookie 或管理 API Bearer Token，返回有效账号、空间成员关系和适用的 CSRF 令牌。
func (h *handler) me(c *gin.Context) {
	w, r := c.Writer, c.Request
	result, err := h.service.Identity(r.Context(), cookieSecret(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, meDTO(result, h.documents != nil, h.search != nil, h.runtime.MCP.Configured, h.documents != nil && h.documents.MetadataFilteringEnabled, h.service.SpaceModelsEnabled()))
}

// updateMe 接收新的显示名称；成功返回当前用户摘要，邮箱和平台权限保持不变。
func (h *handler) updateMe(c *gin.Context) {
	w, r := c.Writer, c.Request
	// 1. 解码受限资料字段；应用层在事务内复核会话并记录脱敏审计。
	var in profilePatchRequest
	if !h.decode(w, r, &in) {
		return
	}
	identity, err := h.service.UpdateProfile(r.Context(), sessionCookieSecret(r), requestID(r), governance.ProfileMutation{DisplayName: in.DisplayName})
	if err != nil {
		h.fail(w, r, err)
		return
	}

	// 2. 使用认证接口相同的用户视图格式返回已持久化资料，不暴露凭证摘要。
	writeJSON(w, 200, meDTO(identity, h.documents != nil, h.search != nil, h.runtime.MCP.Configured, h.documents != nil && h.documents.MetadataFilteringEnabled, h.service.SpaceModelsEnabled()).User)
}

// changePassword 接收当前密码和新密码；成功保留当前会话、撤销其他设备会话并返回 204。
func (h *handler) changePassword(c *gin.Context) {
	w, r := c.Writer, c.Request
	// 1. 解析请求后由应用层验证当前密码，并在事务外完成新密码哈希。
	var in changePasswordRequest
	if !h.decode(w, r, &in) {
		return
	}
	if err := h.service.ChangePassword(r.Context(), sessionCookieSecret(r), requestID(r), in.CurrentPassword, in.NewPassword); err != nil {
		h.fail(w, r, err)
		return
	}

	// 2. 成功响应不回显密码或其他凭证材料。
	w.WriteHeader(http.StatusNoContent)
}

// logout 接收会话 Cookie，无请求体；退出后清除 Cookie 并返回 204。
func (h *handler) logout(c *gin.Context) {
	w, r := c.Writer, c.Request
	if bearerSecret(r) != "" && sessionCookieSecret(r) == "" {
		h.fail(w, r, governance.ErrForbidden)
		return
	}
	if err := h.service.Logout(r.Context(), sessionCookieSecret(r)); err != nil {
		h.fail(w, r, err)
		return
	}
	h.setSession(w, "")
	w.WriteHeader(http.StatusNoContent)
}

// invitation 读取路径中的一次性令牌，只返回公开邀请预览；失效时返回 410。
func (h *handler) invitation(c *gin.Context) {
	w, r := c.Writer, c.Request
	i, err := h.service.Invitation(r.Context(), c.Param("token"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, publicInvitationResponse{Email: i.Email, SpaceName: i.Space.Name, Role: i.Role, InviterName: i.Inviter.DisplayName, ExpiresAt: i.ExpiresAt.UTC(), Existing: i.Existing})
}

// accept 核销路径中的邀请令牌，新账号须提供昵称与密码；成功返回 Me 和会话 Cookie。
func (h *handler) accept(c *gin.Context) {
	w, r := c.Writer, c.Request
	if bearerSecret(r) != "" {
		h.fail(w, r, governance.ErrForbidden)
		return
	}
	// 1. 限制输入和认证并发；核销和成员写入由应用层在同一事务执行。
	var in acceptRequest
	if !h.decode(w, r, &in) || !h.reserveAuth(w, r) {
		return
	}
	defer h.releaseAuth()
	result, err := h.service.Accept(r.Context(), c.Param("token"), sessionCookieSecret(r), requestID(r), in.DisplayName, in.Password)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.setSession(w, result.Secret)
	writeJSON(w, 200, meDTO(result, h.documents != nil, h.search != nil, h.runtime.MCP.Configured, h.documents != nil && h.documents.MetadataFilteringEnabled, h.service.SpaceModelsEnabled()))
}

// createSpace 接收空间名称、描述及首位 Owner 邮箱；仅平台管理员可创建并得到 201 和邀请链接。
func (h *handler) createSpace(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in spaceCreateRequest
	if !h.decode(w, r, &in) {
		return
	}
	i, err := h.service.CreateSpace(r.Context(), cookieSecret(r), requestID(r), in.Name, in.Description, in.OwnerEmail)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 201, createSpaceResponse{Space: adminSpaceDTO(governance.AdminSpace{Space: i.Space, Pending: &i}), OwnerInvitation: h.issuedDTO(i)})
}

// reissue 接收待激活空间 ID 和受邀邮箱；成功返回 201 和替代链接。
func (h *handler) reissue(c *gin.Context) {
	w, r := c.Writer, c.Request
	var in reissueRequest
	if !h.decode(w, r, &in) {
		return
	}
	i, err := h.service.Reissue(r.Context(), cookieSecret(r), requestID(r), c.Param("space"), in.OwnerEmail)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 201, h.issuedDTO(i))
}

// listSpaces 接收 cursor、q 和 page_size；返回平台管理员可见的空间分页列表。
func (h *handler) listSpaces(c *gin.Context) {
	w, r := c.Writer, c.Request
	q := r.URL.Query()
	limit := 20
	if v := q.Get("page_size"); v != "" {
		parsed, err := strconv.Atoi(v)
		if err != nil {
			h.fail(w, r, governance.ErrValidation)
			return
		}
		limit = parsed
	}
	spaces, err := h.service.ListSpaces(r.Context(), cookieSecret(r), q.Get("cursor"), q.Get("q"), limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	response := spacePage{Items: make([]adminSpaceResponse, 0, len(spaces))}
	if len(spaces) > limit {
		cursor := spaces[limit-1].ID
		response.Next = &cursor
		spaces = spaces[:limit]
	}
	for _, space := range spaces {
		response.Items = append(response.Items, adminSpaceDTO(space))
	}
	writeJSON(w, 200, response)
}

// space 接收空间 UUID；返回当前会话所属的活动空间，不可访问时返回 404。
func (h *handler) space(c *gin.Context) {
	w, r := c.Writer, c.Request
	s, err := h.service.SpaceForMember(r.Context(), cookieSecret(r), c.Param("space"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, spaceDTO(s))
}

// overview 按空间 ID 验证成员权限，只汇总其有权访问的知识库和文档。
func (h *handler) overview(c *gin.Context) {
	w, r := c.Writer, c.Request
	count, stats, err := h.service.ReadableSpaceStats(r.Context(), cookieSecret(r), c.Param("space"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"kb_count": count, "document_count": stats.Count, "published_document_count": stats.Published, "processing_count": stats.Processing,
		"failed_count": stats.Failed, "withdrawn_count": stats.Withdrawn, "chunk_count": stats.Chunks, "storage_bytes": stats.Bytes,
		"recent_batches": []any{}, "recent_failures": []any{},
		"mcp":    map[string]int{"active_tokens": 0, "calls_24h": 0, "denied_24h": 0},
		"egress": map[string]bool{"external_enabled": false},
	})
}

// capabilities 无入参，返回公开的登录和邀请设置以及已接通的功能开关。
func (h *handler) capabilities(c *gin.Context) {
	// 1. 未接通能力统一返回 false，避免客户端把缺省值误判为已可用。
	features := map[string]bool{
		"auth": true, "spaces": true, "members": true, "kb_crud": true, "platform_admin": true,
		"upload": false, "text_import": false, "url_import": false, "versions": false,
		"reparse": false, "withdraw": false, "restore": false, "retry": false,
		"cancel": false, "chunk_edit": false, "chunk_toggle": false, "ir_preview": false,
		"pdf_preview": false, "batches": false, "metadata_schema": false, "search": false,
		"rerank": false, "graph": false, "mcp_tokens": h.runtime.MCP.Configured, "byok": false, "embedding_rebuild": false,
		"audit": true, "password_reset": false, "invite_email": false,
	}
	// 2. 搜索及 URL 抓取仅在对应服务和适配器真实装配时开放。
	features["search"] = h.search != nil
	features["metadata_schema"] = h.documents != nil && h.documents.MetadataFilteringEnabled && h.search != nil
	features["url_import"] = h.documents != nil && h.documents.URLFetcher != nil
	features["pdf_preview"] = h.documents != nil && h.documents.PDFRenderer != nil
	features["byok"] = h.service != nil && h.service.SpaceModelsEnabled()
	features["rerank"] = h.search != nil && h.search.Reranker != nil && features["byok"]
	features["embedding_rebuild"] = h.embeddingRebuildEnabled()
	features["graph_projection"] = h.graphProjectionEnabled()
	features["graph_query"] = h.search != nil && h.search.Graph != nil
	features["graph_browse"] = h.graphBrowseEnabled()
	var urlMaxBytes, urlHTMLBytes int64
	if features["url_import"] {
		urlMaxBytes, urlHTMLBytes = h.documents.FileLimit(), h.documents.URLHTMLBytes
	}
	upload := map[string]any{"max_file_bytes": 0, "allowed_extensions": []string{}, "max_files_per_batch": 0, "max_concurrent_uploads": 0}
	if h.documents != nil {
		features["upload"], features["ir_preview"], features["retry"] = true, true, true
		features["text_import"] = true
		features["versions"], features["withdraw"] = true, true
		features["reparse"], features["batches"] = true, true
		features["chunk_edit"], features["chunk_toggle"] = true, true
		features["restore"] = h.documents.RestoreTarget != ""
		upload = h.documentUploadCaps()
	}
	textMaxChars := 0
	if features["text_import"] {
		textMaxChars = governance.MaxTextImportChars
	}
	// 3. 响应完整的能力矩阵及已启用功能的限制，供前端按真实后端状态渲染。
	writeJSON(c.Writer, 200, map[string]any{
		"invitation":      map[string]int{"expires_in_hours": int(governance.InviteTTL.Hours())},
		"password_policy": map[string]int{"min_length": governance.MinPasswordLength, "require_classes": governance.PasswordClasses},
		"features":        features,
		"upload":          upload,
		"text_import":     map[string]int{"max_chars": textMaxChars}, "url_import": map[string]any{"enabled": features["url_import"], "max_bytes": urlMaxBytes, "max_html_bytes": urlHTMLBytes, "max_url_length": governance.MaxImportURLLength},
		"metadata": map[string]int{"max_fields_per_kb": metadataFieldsLimit(features["metadata_schema"]), "max_attrs_per_doc": metadataAttrsLimit(features["metadata_schema"]), "max_value_length": governance.MaxMetadataValueLength, "max_tags_per_doc": 30},
		"mcp":      map[string]any{"tools": h.runtime.MCP.Tools, "endpoint_url": h.runtime.MCP.EndpointURL, "max_rate_limit_per_minute": h.runtime.MCP.MaxRateLimitPerMinute, "max_response_tokens": h.runtime.MCP.MaxResponseTokens},
	})
}

func metadataFieldsLimit(enabled bool) int {
	if !enabled {
		return 0
	}
	return governance.MaxMetadataFieldsPerKB
}

func metadataAttrsLimit(enabled bool) int {
	if !enabled {
		return 0
	}
	return governance.MaxMetadataAttributesPerDocument
}

func (h *handler) issuedDTO(i governance.Invite) invitationResult {
	record := inviteDTO(i)
	return invitationResult{Email: i.Email, OK: true, InviteURL: h.origin + "/invite/" + i.Secret, Invitation: &record}
}

func (h *handler) decode(w http.ResponseWriter, r *http.Request, v any) bool {
	return h.decodeLimited(w, r, v, 8<<10)
}

func (h *handler) decodeLimited(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		h.fail(w, r, governance.ErrValidation)
		return false
	}
	if err := d.Decode(new(any)); err != io.EOF {
		h.fail(w, r, governance.ErrValidation)
		return false
	}
	return true
}

func (h *handler) reserveAuth(w http.ResponseWriter, r *http.Request) bool {
	if h.limit.Allow() {
		select {
		case h.slots <- struct{}{}:
			return true
		default:
		}
	}
	w.Header().Set("Retry-After", "1")
	h.replyError(w, r, 429, "rate_limited", "请求过于频繁，请稍后重试")
	return false
}

func (h *handler) releaseAuth() { <-h.slots }

func (h *handler) setSession(w http.ResponseWriter, secret string) {
	maxAge := int(governance.SessionTTL.Seconds())
	if secret == "" {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: secret, Path: "/api/v1", MaxAge: maxAge, HttpOnly: true, Secure: h.secure, SameSite: http.SameSiteLaxMode})
}

// cookieSecret 优先读取浏览器 Cookie；没有 Cookie 时读取 Authorization Bearer 管理 Token。
func cookieSecret(r *http.Request) string {
	if secret := sessionCookieSecret(r); secret != "" {
		return secret
	}
	return bearerSecret(r)
}

// sessionCookieSecret 仅提取浏览器会话 Cookie；凭证管理接口使用它拒绝 Bearer Token 自我提权。
func sessionCookieSecret(r *http.Request) string {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		return cookie.Value
	}
	return ""
}

// bearerSecret 仅接受单段 Bearer Authorization 值，不接受空白或多段凭证。
func bearerSecret(r *http.Request) string {
	value := r.Header.Get("Authorization")
	if len(value) < len("Bearer ") || !strings.EqualFold(value[:len("Bearer ")], "Bearer ") {
		return ""
	}
	secret := value[len("Bearer "):]
	if secret == "" || strings.TrimSpace(secret) != secret || strings.ContainsAny(secret, " \t\r\n") {
		return ""
	}
	return secret
}

func csrfMatches(r *http.Request, secret string) bool {
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(governance.CSRFToken(secret))) == 1
}

func requestID(r *http.Request) string {
	return httpserver.RequestID(r.Context())
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, governance.ErrCredentialInUse) {
		writeJSON(w, http.StatusConflict, errorBody{Error: apiError{Code: governance.ErrCredentialInUse.Error(),
			Message: "凭证仍被知识库使用，请先解除绑定", RequestID: requestID(r)}})
		return
	}
	var inUse governance.CredentialInUseError
	if errors.As(err, &inUse) {
		writeJSON(w, http.StatusConflict, errorBody{Error: apiError{Code: governance.ErrCredentialInUse.Error(),
			Message: "凭证仍被知识库使用，请先解除绑定", RequestID: requestID(r), Details: map[string]any{"bindings": inUse.Bindings}}})
		return
	}
	var ownerTransfer governance.OwnerTransferRequiredError
	if errors.As(err, &ownerTransfer) {
		writeJSON(w, 409, errorBody{Error: apiError{Code: governance.ErrOwnerTransfer.Error(), Message: "停用该账号前，必须先转让其负责的活动空间所有权", RequestID: requestID(r), Details: map[string]any{"spaces": ownerTransfer.Spaces}}})
		return
	}
	var manual governance.ManualChangeError
	if errors.As(err, &manual) {
		writeJSON(w, 409, map[string]any{"error": map[string]any{"code": manual.Error(), "message": "旧版本存在人工修改，请确认后再提交", "request_id": requestID(r), "details": map[string]any{"documents": manual.Documents}}})
		return
	}
	var duplicate governance.DuplicateDocumentError
	if errors.As(err, &duplicate) {
		writeJSON(w, 409, map[string]any{"error": map[string]any{"code": "duplicate_document", "message": "当前知识库已存在同一文件", "request_id": requestID(r), "details": map[string]string{"existing_document_id": duplicate.DocumentID}}})
		return
	}
	status, code, message := publicFailure(err)
	if status >= 500 {
		// 1. 只记录关联标识、路由模板和错误类型，不写入邀请链接、邮箱或驱动错误原文。
		h.logger.Error("治理请求处理失败", "event", "governance.request_failed", "request_id", requestID(r), "route_pattern", r.Pattern, "code", code, "cause_type", fmt.Sprintf("%T", err))
	}
	h.replyError(w, r, status, code, message)
}

func publicFailure(err error) (status int, code, message string) {
	for _, entry := range publicErrors {
		if errors.Is(err, entry.err) {
			return entry.status, entry.err.Error(), entry.message
		}
	}
	return 500, "internal", "服务暂时不可用，请稍后重试"
}

func (h *handler) replyError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	writeJSON(w, status, errorBody{Error: apiError{Code: code, Message: message, RequestID: requestID(r)}})
}

var publicErrors = []struct {
	err     error
	status  int
	message string
}{
	{governance.ErrUnauthenticated, 401, "请先登录"},
	{governance.ErrCredentials, 401, "邮箱或密码错误"},
	{governance.ErrCurrentPassword, 403, "当前密码不正确"},
	{governance.ErrForbidden, 403, "没有权限执行该操作"},
	{governance.ErrNotFound, 404, "资源不存在或不可访问"},
	{governance.ErrValidation, 422, "请求参数不符合要求"},
	{governance.ErrAuditCursor, 422, "审计分页游标无效或与当前筛选条件不匹配"},
	{governance.ErrPassword, 422, "密码至少 10 字符，最多 72 字节，需包含至少三类字符"},
	{governance.ErrInviteInvalid, 410, "邀请链接无效、已过期或已使用"},
	{governance.ErrInviteReissue, 410, "请联系现任管理员重新发出邀请"},
	{governance.ErrEmailMismatch, 409, "请使用受邀邮箱对应的账号登录"},
	{governance.ErrConflict, 409, "当前状态不允许执行此操作"},
	{governance.ErrOwnerTransfer, 409, "请通过所有权转让操作变更 Owner"},
	{governance.ErrSpacePending, 409, "首位 Owner 接受邀请前不能手动切换空间状态"},
	{governance.ErrLastPlatformAdmin, 409, "平台至少需要保留一位有效的平台管理员"},
	{governance.ErrAlreadyMember, 409, "该用户已是当前空间成员"},
	{governance.ErrInvitePending, 409, "该邮箱已有待接受邀请，可在邀请列表重发"},
	{governance.ErrNameTaken, 409, "该空间下已存在同名知识库"},
	{governance.ErrMetadataSchemaStale, 409, "元数据字段定义已被其他管理员修改，请刷新后重试"},
	{governance.ErrDocumentMetadataStale, 409, "文档元数据已被其他成员修改，请刷新后重试"},
	{governance.ErrModelEndpointName, 409, "平台已存在同名模型端点"},
	{governance.ErrModelCredentialUnavailable, 503, "模型凭证加密能力未配置，当前无法安全保存或使用模型密钥"},
	{governance.ErrEgressNotAuthorized, 403, "请先为当前端点版本和所需用途配置外发授权"},
	{governance.ErrEndpointNotApproved, 404, "目标模型端点未向此空间开放"},
	{governance.ErrCredentialInvalid, 422, "模型凭证无效或已吊销"},
	{governance.ErrModelCredentialStale, 409, "端点版本或凭证已变化，请刷新后重新确认"},
	{governance.ErrKBSettingsStale, 409, "配置已被修改，请刷新后重试"},
	{governance.ErrModelCredentialLimit, 409, "本空间的未吊销凭证已达上限，请先吊销闲置凭证"},
	{governance.ErrModelProbeFailed, 502, "模型连接验证失败，请检查端点与测试模型"},
	{governance.ErrModelProbeBusy, 429, "模型验证暂时限流，请稍后重试"},
	{governance.ErrSelfGrant, 409, "为自己授予受限库内容访问权前需要确认"},
	{governance.ErrDocumentState, 409, "当前版本状态不允许此操作"},
	{governance.ErrPDFPreviewUnavailable, 503, "PDF 页图暂不可用，可查看结构化文本"},
	{governance.ErrChunkRevision, 409, "切片已被修改，请刷新后重试"},
	{governance.ErrChunkReadOnly, 422, "当前切片或版本不允许此操作"},
	{governance.ErrBatchState, 409, "批次已满、已关闭或尚未处理完毕"},
	{governance.ErrNoFailedItems, 409, "批次中没有仍可重试的失败项"},
	{governance.ErrOperationKey, 409, "同一操作键不可用于不同的提交内容"},
	{governance.ErrSearchScope, 409, "所选检索通道未在知识库启用，或向量 Profile 与索引配置不匹配"},
	{governance.ErrSearchChanged, 409, "检索期间知识库的发布状态或索引发生变化，请重试"},
	{governance.ErrSearchUnavailable, 503, "检索暂时不可用，请稍后重试"},
	{governance.ErrVectorUnavailable, 503, "向量检索尚未配置可用的嵌入模型和物理索引"},
	{governance.ErrFileFormat, 415, "仅支持 TXT、Markdown、DOCX、XLSX 和文本版 PDF"},
	{governance.ErrFileSize, 413, "文件超过当前入口允许的大小"},
	{governance.ErrURLHTMLSize, 413, "网页响应超过部署配置允许的大小"},
	{governance.ErrUploadIncomplete, 409, "还有分片未上传完成"},
	{governance.ErrUploadPart, 422, "分片与文件校验信息不符"},
	{governance.ErrUploadExpired, 410, "上传会话已失效，请重新选择文件"},
	{governance.ErrUploadCapacity, 429, "未完成上传会话达到上限"},
	{governance.ErrMultipartGone, 409, "分片会话已完成或失效，请重新读取上传进度"},
	{governance.ErrURLBlocked, 422, "仅允许标准 HTTP/HTTPS 端口的公开地址，请检查链接及跳转目标"},
	{governance.ErrURLEmpty, 422, "链接没有可解析的文件或网页正文"},
	{governance.ErrURLFetch, 502, "抓取链接失败，请检查链接是否可公开访问后重试"},
}
