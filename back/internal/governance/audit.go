package governance

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type auditRequestMetadataKey struct{}

// AuditRequestMetadata 描述请求边界可安全记录的客户端元数据。
type AuditRequestMetadata struct {
	RequestID string // 服务端生成的请求关联 UUID；非 HTTP/MCP 请求时为空。
	ActorID   string // 经身份校验的账号 UUID；匿名或无效凭证时为空。
	IP        string // 经 RemoteAddr 校验的客户端 IP；不能直接信任转发头。
	UserAgent string // 移除控制字符且限制为 512 字节的客户端标识。
	ActorType string // 可选认证主体类型；浏览器会话留空并按 user 记录。
	ActorRef  string // API Token 认证时使用 Token UUID，不是密钥或摘要。
	ActorName string // API Token 名称的安全审计快照，不包含凭证内容。
	SpaceID   string // 路由中的空间 UUID；写入前由存储层确认资源存在。
	KBID      string // 路由中的知识库 UUID；写入前按空间确认归属。
}

// WithAuditRequestMetadata 将已清理的 HTTP 来源信息放入当前请求上下文。
func WithAuditRequestMetadata(ctx context.Context, ip, userAgent string, requestIDs ...string) context.Context {
	if net.ParseIP(ip) == nil {
		ip = ""
	}
	var clean strings.Builder
	for _, r := range userAgent {
		if r < 0x20 || r == 0x7f || clean.Len()+utf8.RuneLen(r) > 512 {
			continue
		}
		clean.WriteRune(r)
	}
	metadata := AuditRequestMetadata{IP: ip, UserAgent: clean.String()}
	if len(requestIDs) > 0 && kbUUID(strings.ToLower(requestIDs[0])) {
		metadata.RequestID = strings.ToLower(requestIDs[0])
	}
	return context.WithValue(ctx, auditRequestMetadataKey{}, metadata)
}

// WithAuditRequestID 将服务端生成的有效请求 UUID 关联到当前业务上下文。
func WithAuditRequestID(ctx context.Context, requestID string) context.Context {
	metadata := AuditMetadataFromContext(ctx)
	requestID = strings.ToLower(strings.TrimSpace(requestID))
	if kbUUID(requestID) {
		metadata.RequestID = requestID
	}
	return context.WithValue(ctx, auditRequestMetadataKey{}, metadata)
}

// WithAuditRequestScope 记录路由提供的空间/知识库 UUID，存储时仍需核验其真实归属。
func WithAuditRequestScope(ctx context.Context, spaceID, kbID string) context.Context {
	metadata := AuditMetadataFromContext(ctx)
	metadata.SpaceID, metadata.KBID = "", ""
	spaceID, kbID = strings.ToLower(strings.TrimSpace(spaceID)), strings.ToLower(strings.TrimSpace(kbID))
	if kbUUID(spaceID) {
		metadata.SpaceID = spaceID
	}
	if kbUUID(kbID) {
		metadata.KBID = kbID
	}
	return context.WithValue(ctx, auditRequestMetadataKey{}, metadata)
}

// AuditMetadataFromContext 返回已验证元数据；非 HTTP/Worker 调用返回空值。
func AuditMetadataFromContext(ctx context.Context) AuditRequestMetadata {
	metadata, _ := ctx.Value(auditRequestMetadataKey{}).(AuditRequestMetadata)
	return metadata
}

// WithAuditIdentity 将已通过权威会话查询的 API Token 身份写入当前请求审计元数据。
func WithAuditIdentity(ctx context.Context, identity Identity) context.Context {
	if !kbUUID(identity.User.ID) {
		return ctx
	}
	metadata := AuditMetadataFromContext(ctx)
	metadata.ActorID = identity.User.ID
	if identity.AuthMethod == AuthMethodAPIToken && identity.APITokenID != "" {
		metadata.ActorType, metadata.ActorRef, metadata.ActorName = "api_token", identity.APITokenID, identity.APITokenName
	}
	return context.WithValue(ctx, auditRequestMetadataKey{}, metadata)
}

// WithAuditMCPIdentity 将已通过每次调用核权的 MCP Token 身份绑定到后续模型审计。
func WithAuditMCPIdentity(ctx context.Context, token MCPToken) context.Context {
	if token.ID == "" || token.Owner.ID == "" || token.Status != Active {
		return ctx
	}
	metadata := AuditMetadataFromContext(ctx)
	metadata.ActorID = token.Owner.ID
	metadata.ActorType, metadata.ActorRef, metadata.ActorName = "mcp_token", token.ID, token.Name
	return context.WithValue(ctx, auditRequestMetadataKey{}, metadata)
}

var ErrAuditCursor = errors.New("invalid_audit_cursor")

// AuditEvent 是审计查询的脱敏视图；不包含正文、密码、API Key 或令牌原文。
type AuditEvent struct {
	ID           int64          // 单调递增的审计记录编号。
	At           time.Time      // 事件记录时间，按 UTC 返回。
	ActorType    string         // 操作者类型：user、mcp_token、api_token 或 system。
	ActorID      *string        // 操作者 UUID；系统事件为空。
	ActorName    string         // 记录时的展示名称，缺省时由权威账号/Token 名称补齐。
	SpaceID      *string        // 所属空间 UUID；平台级事件为空。
	KBID         *string        // 所属知识库 UUID；非知识库事件为空。
	Action       string         // 稳定动作编码，对应 AuditActionDef.Action。
	ResourceType string         // 受影响资源类别。
	ResourceID   *string        // 资源 UUID；无具体目标时为空。
	ResourceName *string        // 可安全展示的资源名称，无名称时为空。
	Result       string         // 执行结果：success、denied 或 failed。
	IP           *string        // 经过数据库 inet 校验的客户端 IP。
	UserAgent    *string        // 已限制长度并清理控制字符的客户端标识。
	Details      map[string]any // 脱敏后的字段变更或工具执行摘要。
}

// AuditActionDef 是审计筛选器使用的稳定动作字典项。
type AuditActionDef struct {
	Action string `json:"action"` // 可用于过滤的稳定动作编码。
	Label  string `json:"label"`  // 简体中文展示名称。
	Group  string `json:"group"`  // 简体中文动作分组。
}

// AuditFilter 描述审计列表查询；授权范围由治理服务覆盖，不能由请求扩大。
type AuditFilter struct {
	SpaceID      string     // 空间审计固定范围；平台查询可为空。
	From         *time.Time // 起始时间，包含该时刻。
	To           *time.Time // 结束时间，不包含该时刻。
	ActorType    string     // 操作者类型筛选。
	ActorID      string     // 操作者 UUID 筛选。
	Actions      []string   // 动作编码筛选，同字段多值取并集。
	Results      []string   // 结果筛选，同字段多值取并集。
	ResourceType string     // 资源类别筛选。
	KBID         string     // 知识库 UUID 筛选。
	Cursor       string     // 服务端签发且绑定本次筛选条件的游标。
	PageSize     int        // 每页返回 1–100 条记录。
	AfterAt      time.Time  // 从 Cursor 解码出的最后一条记录时间，仅存储层使用。
	AfterID      int64      // 从 Cursor 解码出的最后一条记录编号，仅存储层使用。
}

// AuditPage 是审计查询结果；末页的 NextCursor 为空。
type AuditPage struct {
	Items      []AuditEvent // 当前页的审计记录，按时间和编号倒序。
	NextCursor *string      // 存在下一页时返回；否则为空。
}

// MCPCallStats 是一个 Token 在统计窗口内的持久化调用聚合。
type MCPCallStats struct {
	Calls       int            // 已持久化的只读工具调用总数。
	Errors      int            // 失败调用数，不包含授权拒绝。
	Denied      int            // 权限或凭证拒绝数。
	RateLimited int            // 被单 Token 速率限制拒绝的调用数。
	ByTool      map[string]int // 固定只读工具名到调用数的映射。
}

var auditActions = []AuditActionDef{
	{Action: "account.update", Label: "账号设置变更", Group: "平台管理"},
	{Action: "api.request.denied", Label: "REST 请求拒绝", Group: "安全事件"},
	{Action: "api.request.failed", Label: "REST 请求失败", Group: "安全事件"},
	{Action: "api_token.create", Label: "创建管理 API Token", Group: "个人安全"},
	{Action: "api_token.revoke", Label: "撤销管理 API Token", Group: "个人安全"},
	{Action: "batch.close", Label: "关闭批次", Group: "文档管理"},
	{Action: "batch.create", Label: "创建批次", Group: "文档管理"},
	{Action: "batch.retry_failed", Label: "重试失败批次", Group: "文档管理"},
	{Action: "chunk.disable", Label: "停用切片", Group: "切片管理"},
	{Action: "chunk.edit", Label: "修订切片", Group: "切片管理"},
	{Action: "chunk.enable", Label: "启用切片", Group: "切片管理"},
	{Action: "doc.import_text", Label: "粘贴文本导入文档", Group: "文档管理"},
	{Action: "doc.import_url", Label: "通过链接导入文档", Group: "文档管理"},
	{Action: "doc.metadata.update", Label: "修改文档元数据", Group: "文档管理"},
	{Action: "doc.new_version", Label: "创建文档新版本", Group: "文档管理"},
	{Action: "doc.reparse", Label: "重新解析文档", Group: "文档管理"},
	{Action: "doc.restore", Label: "恢复文档", Group: "文档管理"},
	{Action: "doc.retry", Label: "重试文档处理", Group: "文档管理"},
	{Action: "doc.graph.retry", Label: "重试文档图谱抽取", Group: "文档管理"},
	{Action: "doc.upload", Label: "上传文档", Group: "文档管理"},
	{Action: "doc.withdraw", Label: "撤下文档", Group: "文档管理"},
	{Action: "doc.delete", Label: "删除文档", Group: "文档管理"},
	{Action: "kb.access.self_grant", Label: "管理员自授知识库权限", Group: "知识库管理"},
	{Action: "kb.access.update", Label: "更新知识库授权", Group: "知识库管理"},
	{Action: "kb.create", Label: "创建知识库", Group: "知识库管理"},
	{Action: "kb.metadata_schema.update", Label: "修改元数据字段定义", Group: "知识库管理"},
	{Action: "kb.rerank.update", Label: "修改知识库重排", Group: "知识库管理"},
	{Action: "kb.graph.update", Label: "修改知识库图谱抽取", Group: "知识库管理"},
	{Action: "kb.graph.reserve", Label: "授权图谱抽取并预留预算", Group: "模型与外发"},
	{Action: "kb.graph.call", Label: "图谱抽取模型调用结果", Group: "模型与外发"},
	{Action: "kb.embedding.rebuild.request", Label: "提交向量索引重建", Group: "知识库管理"},
	{Action: "kb.embedding.rebuild.cancel", Label: "取消向量索引重建", Group: "知识库管理"},
	{Action: "kb.embedding.rebuild.activate", Label: "切换向量索引", Group: "知识库管理"},
	{Action: "kb.rerank.call", Label: "调用知识库重排模型", Group: "模型与外发"},
	{Action: "kb.embedding.call", Label: "调用知识库向量模型", Group: "模型与外发"},
	{Action: "kb.visibility.update", Label: "修改知识库可见性", Group: "知识库管理"},
	{Action: "member.invite", Label: "邀请空间成员", Group: "成员管理"},
	{Action: "member.invite.platform_admin", Label: "平台管理员邀请空间成员", Group: "成员管理"},
	{Action: "member.invite.reissue", Label: "重新发送成员邀请", Group: "成员管理"},
	{Action: "member.invite.revoke", Label: "撤销成员邀请", Group: "成员管理"},
	{Action: "member.remove", Label: "移除空间成员", Group: "成员管理"},
	{Action: "member.role_change", Label: "变更成员角色", Group: "成员管理"},
	{Action: "model.endpoint.create", Label: "登记模型端点", Group: "模型与外发"},
	{Action: "model.endpoint.update", Label: "修改模型端点", Group: "模型与外发"},
	{Action: "model.credential.create", Label: "创建空间模型凭证", Group: "模型与外发"},
	{Action: "model.credential.rotate", Label: "轮换空间模型凭证", Group: "模型与外发"},
	{Action: "model.credential.revoke", Label: "吊销空间模型凭证", Group: "模型与外发"},
	{Action: "model.credential.verify", Label: "验证空间模型凭证", Group: "模型与外发"},
	{Action: "model.egress.update", Label: "更新空间模型外发授权", Group: "模型与外发"},
	{Action: "mcp.tool_call", Label: "调用只读 MCP 工具", Group: "MCP"},
	{Action: "mcp.token.create", Label: "创建 MCP 令牌", Group: "MCP"},
	{Action: "mcp.token.revoke", Label: "撤销 MCP 令牌", Group: "MCP"},
	{Action: "mcp.token.rotate", Label: "轮换 MCP 令牌", Group: "MCP"},
	{Action: "mcp.token.update", Label: "修改 MCP 令牌", Group: "MCP"},
	{Action: "space.create", Label: "创建空间", Group: "平台管理"},
	{Action: "space.member_invitation.accept", Label: "接受空间邀请", Group: "成员管理"},
	{Action: "space.owner_invitation.accept", Label: "接受 Owner 邀请", Group: "成员管理"},
	{Action: "space.owner_invitation.reissue", Label: "重新邀请空间 Owner", Group: "平台管理"},
	{Action: "space.ownership_transfer", Label: "转让空间所有权", Group: "成员管理"},
	{Action: "space.update", Label: "修改空间设置", Group: "平台管理"},
}

// AuditActionDefinitions 返回稳定动作字典的副本，避免调用方修改全局契约。
func AuditActionDefinitions() []AuditActionDef { return slices.Clone(auditActions) }

// RecordHTTPFailure 记录已认证操作者遇到的 REST 拒绝或失败；匿名错误不从此用例写入用户审计。
func (s *Service) RecordHTTPFailure(ctx context.Context, actor, method, route string, status int) error {
	metadata := AuditMetadataFromContext(ctx)
	if !kbUUID(actor) || metadata.ActorID != actor || !kbUUID(metadata.RequestID) || !validText(method, 12) || !validText(route, 256) ||
		!strings.HasPrefix(route, "/api/v1/") || status < 400 || status > 599 {
		return ErrValidation
	}
	var action, outcome string
	switch status {
	case 401, 403, 404, 429:
		action, outcome = "api.request.denied", "denied"
	default:
		action, outcome = "api.request.failed", "failed"
	}
	return s.store.InWrite(ctx, func(tx Tx) error {
		return tx.AuditHTTPFailure(ctx, actor, metadata.RequestID, action, method, route, status, outcome, metadata)
	})
}

// AuditResourceType 将稳定动作编码映射到审计资源类别。
func AuditResourceType(action string) string {
	switch {
	case strings.HasPrefix(action, "account."):
		return "account"
	case action == "space.create" || action == "space.update" || action == "space.ownership_transfer":
		return "space"
	case strings.Contains(action, "invitation") || strings.HasPrefix(action, "member.invite"):
		return "invitation"
	case strings.HasPrefix(action, "member."):
		return "membership"
	case action == "kb.graph.reserve" || action == "kb.graph.call":
		return "chunk"
	case strings.HasPrefix(action, "kb."):
		return "knowledge_base"
	case strings.HasPrefix(action, "doc."):
		return "document"
	case strings.HasPrefix(action, "chunk."):
		return "chunk"
	case strings.HasPrefix(action, "batch."):
		return "batch"
	case strings.HasPrefix(action, "mcp.token.") || action == "mcp.tool_call":
		return "mcp_token"
	case strings.HasPrefix(action, "api_token."):
		return "api_token"
	case strings.HasPrefix(action, "api.request."):
		return "api_request"
	case strings.HasPrefix(action, "model.endpoint."):
		return "model_endpoint"
	case strings.HasPrefix(action, "model.credential."):
		return "model_credential"
	default:
		return "space"
	}
}

// ListSpaceAuditLogs 要求调用者是空间 Owner/Admin，并在同一只读事务内授权和查询。
func (s *Service) ListSpaceAuditLogs(ctx context.Context, secret, space string, filter AuditFilter) (AuditPage, error) {
	filter.SpaceID = strings.ToLower(space)
	if !kbUUID(filter.SpaceID) {
		return AuditPage{}, ErrNotFound
	}
	if err := validateAuditFilter(&filter); err != nil {
		return AuditPage{}, err
	}
	var page AuditPage
	err := s.store.ReadKB(ctx, func(r KBReader) error {
		digest, ok := digestSecret(secret)
		if !ok {
			return ErrUnauthenticated
		}
		identity, err := r.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		membership, err := membershipFor(identity, filter.SpaceID)
		if err != nil {
			return err
		}
		if membership.Role != Owner && membership.Role != Admin {
			return ErrForbidden
		}
		page, err = readAuditPage(ctx, r, filter)
		return err
	})
	return page, err
}

// ListAdminAuditLogs 要求当前会话属于有效平台管理员，查询范围仍仅限审计元数据。
func (s *Service) ListAdminAuditLogs(ctx context.Context, secret string, filter AuditFilter) (AuditPage, error) {
	if filter.SpaceID != "" && !kbUUID(filter.SpaceID) {
		return AuditPage{}, ErrValidation
	}
	filter.SpaceID = strings.ToLower(filter.SpaceID)
	if err := validateAuditFilter(&filter); err != nil {
		return AuditPage{}, err
	}
	var page AuditPage
	err := s.store.ReadKB(ctx, func(r KBReader) error {
		digest, ok := digestSecret(secret)
		if !ok {
			return ErrUnauthenticated
		}
		identity, err := r.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		if identity.User.Role != PlatformAdmin {
			return ErrForbidden
		}
		page, err = readAuditPage(ctx, r, filter)
		return err
	})
	return page, err
}

func validateAuditFilter(filter *AuditFilter) error {
	if filter.PageSize == 0 {
		filter.PageSize = 20
	}
	if filter.PageSize < 1 || filter.PageSize > 100 || len(filter.Actions) > 50 || len(filter.Results) > 3 || len(filter.Cursor) > 512 {
		return ErrValidation
	}
	if filter.From != nil && filter.To != nil && !filter.From.Before(*filter.To) {
		return ErrValidation
	}
	if filter.ActorType != "" && !slices.Contains([]string{"user", "mcp_token", "api_token", "system"}, filter.ActorType) {
		return ErrValidation
	}
	if filter.ActorID != "" && !kbUUID(filter.ActorID) {
		return ErrValidation
	}
	if filter.KBID != "" && !kbUUID(filter.KBID) {
		return ErrValidation
	}
	if filter.ResourceType != "" && !slices.Contains([]string{"account", "space", "membership", "invitation", "knowledge_base", "document", "chunk", "batch", "mcp_token", "model_endpoint", "model_credential"}, filter.ResourceType) {
		return ErrValidation
	}
	known := make(map[string]bool, len(auditActions))
	for _, item := range auditActions {
		known[item.Action] = true
	}
	for _, action := range filter.Actions {
		if !known[action] {
			return ErrValidation
		}
	}
	for _, result := range filter.Results {
		if !slices.Contains([]string{"success", "denied", "failed"}, result) {
			return ErrValidation
		}
	}
	filter.Actions = slices.Compact(slices.Sorted(slices.Values(filter.Actions)))
	filter.Results = slices.Compact(slices.Sorted(slices.Values(filter.Results)))
	if filter.Cursor == "" {
		return nil
	}
	var cursor auditCursor
	data, err := base64.RawURLEncoding.DecodeString(filter.Cursor)
	if err != nil || json.Unmarshal(data, &cursor) != nil || cursor.ID < 1 || cursor.At.IsZero() || cursor.FilterHash != auditFilterHash(*filter) {
		return ErrAuditCursor
	}
	filter.AfterAt, filter.AfterID = cursor.At.UTC(), cursor.ID
	return nil
}

type auditCursor struct {
	At         time.Time `json:"at"`          // 当前页末条事件的 UTC 时间。
	ID         int64     `json:"id"`          // 当前页末条事件的数据库编号。
	FilterHash string    `json:"filter_hash"` // 防止将游标用于不同筛选条件。
}

func auditFilterHash(filter AuditFilter) string {
	filter.Cursor, filter.AfterAt, filter.AfterID = "", time.Time{}, 0
	body, _ := json.Marshal(struct {
		SpaceID      string     `json:"space_id"`
		From         *time.Time `json:"from"`
		To           *time.Time `json:"to"`
		ActorType    string     `json:"actor_type"`
		ActorID      string     `json:"actor_id"`
		Actions      []string   `json:"actions"`
		Results      []string   `json:"results"`
		ResourceType string     `json:"resource_type"`
		KBID         string     `json:"kb_id"`
		PageSize     int        `json:"page_size"`
	}{filter.SpaceID, filter.From, filter.To, filter.ActorType, filter.ActorID, filter.Actions, filter.Results, filter.ResourceType, filter.KBID, filter.PageSize})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:12])
}

func readAuditPage(ctx context.Context, reader KBReader, filter AuditFilter) (AuditPage, error) {
	query := filter
	query.PageSize++
	items, err := reader.AuditLogs(ctx, query)
	if err != nil {
		return AuditPage{}, err
	}
	page := AuditPage{Items: items}
	if len(items) > filter.PageSize {
		page.Items = items[:filter.PageSize]
		last := page.Items[len(page.Items)-1]
		encoded, err := json.Marshal(auditCursor{At: last.At.UTC(), ID: last.ID, FilterHash: auditFilterHash(filter)})
		if err != nil {
			return AuditPage{}, fmt.Errorf("审计游标编码失败: %w", err)
		}
		cursor := base64.RawURLEncoding.EncodeToString(encoded)
		page.NextCursor = &cursor
	}
	return page, nil
}
