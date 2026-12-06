package governance

import (
	"context"
	"errors"
	"time"
)

var (
	ErrUnauthenticated            = errors.New("unauthenticated")
	ErrCredentials                = errors.New("invalid_credentials")
	ErrCurrentPassword            = errors.New("invalid_credentials")
	ErrForbidden                  = errors.New("forbidden")
	ErrNotFound                   = errors.New("not_found")
	ErrValidation                 = errors.New("validation_failed")
	ErrPassword                   = errors.New("password_policy")
	ErrInviteInvalid              = errors.New("invitation_invalid")
	ErrInviteReissue              = errors.New("invitation_reissue_required")
	ErrEmailMismatch              = errors.New("invitation_email_mismatch")
	ErrConflict                   = errors.New("conflict")
	ErrOwnerTransfer              = errors.New("owner_transfer_required")
	ErrSpacePending               = errors.New("space_pending_owner")
	ErrLastPlatformAdmin          = errors.New("last_platform_admin")
	ErrAlreadyMember              = errors.New("already_member")
	ErrInvitePending              = errors.New("invitation_pending")
	ErrMetadataSchemaStale        = errors.New("stale_schema_version")
	ErrDocumentMetadataStale      = errors.New("stale_metadata_version")
	ErrModelEndpointName          = errors.New("model_endpoint_name_taken")
	ErrModelCredentialUnavailable = errors.New("model_credentials_unavailable")
)

const (
	Active        = "active"
	PendingOwner  = "pending_owner"
	PlatformAdmin = "platform_admin"
	Owner         = "owner"
	Admin         = "admin"
	Editor        = "editor"
	Viewer        = "viewer"
)

type User struct {
	ID          string     // Account UUID.
	Email       string     // Canonical mailbox identity.
	DisplayName string     // Name displayed to other members.
	Status      string     // Account lifecycle state.
	Role        string     // Instance-level role, distinct from space roles.
	CreatedAt   time.Time  // Account creation time.
	LastLoginAt *time.Time // 最近一次成功登录时间；从未登录时为空。
}

type Account struct {
	User
	PasswordHash string // One-way password verifier; never serialized to HTTP.
}

type Space struct {
	ID          string    // Space UUID.
	Name        string    // Display name.
	Description string    // Optional display description.
	Status      string    // pending_owner, active, or archived.
	CreatedAt   time.Time // Initial creation time.
	UpdatedAt   time.Time // Most recent lifecycle update.
}

type SpaceMutation struct {
	Name        *string // 可选的新空间名称；未提供时保持原值。
	Description *string // 可选的新空间描述；空字符串表示清空描述。
	Status      *string // 可选的空间状态；仅允许 active 与 archived。
}

type AdminUserMutation struct {
	Status       *string // 可选的账号状态；仅允许 active 或 disabled。
	PlatformRole *string // 可选的平台角色；仅允许 platform_admin 或 none。
}

type ProfileMutation struct {
	DisplayName string // 必填的新显示名称；邮箱和平台角色不允许由个人资料接口修改。
}

type Membership struct {
	Space Space  // Joined space with lifecycle state.
	Role  string // Effective role in this space.
}

type Member struct {
	User     User      // Current account and lifecycle state.
	Role     string    // Current membership role, distinct from the platform role.
	JoinedAt time.Time // Time the account joined this space.
}

type Identity struct {
	User         User         // 当前认证的有效账号。
	Memberships  []Membership // 当前账号可见的活动空间及角色。
	Secret       string       // 当前会话或 API Token 原文，仅用于请求内复核，不序列化返回。
	AuthMethod   string       // 认证方式：session 或 api_token。
	APITokenID   string       // API Token 认证时使用的 Token UUID；会话认证时为空。
	APITokenName string       // API Token 认证时的 Token 名称；会话认证时为空。
}

const (
	AuthMethodSession  = "session"   // 浏览器会话 Cookie 认证。
	AuthMethodAPIToken = "api_token" // 个人管理 API Token 认证。
	APITokenActive     = "active"    // Token 可用且未撤销。
	APITokenRevoked    = "revoked"   // Token 已被持有人撤销。
	APITokenExpired    = "expired"   // Token 已超过有效期。
)

// APIToken 是个人管理 REST API 凭证的脱敏管理视图，不包含摘要或完整密钥。
type APIToken struct {
	ID         string     `json:"id"`           // API Token UUID。
	Name       string     `json:"name"`         // 用户设置的 Token 说明名称。
	Prefix     string     `json:"prefix"`       // 可用于识别 Token 的固定前缀，不含完整密钥。
	CreatedAt  time.Time  `json:"created_at"`   // 创建时间，按 UTC 返回。
	ExpiresAt  *time.Time `json:"expires_at"`   // 到期时间；永不过期时为空。
	LastUsedAt *time.Time `json:"last_used_at"` // 最近一次成功认证时间；从未使用时为空。
	Status     string     `json:"status"`       // active、revoked 或 expired。
}

// APITokenMutation 描述创建个人管理 API Token 时允许的字段。
type APITokenMutation struct {
	Name          string // 必填的管理名称，最多 80 个 Unicode 字符。
	ExpiresInDays *int   // 允许 30、90、365 或 nil（永不过期）。
}

// APITokenSecret 仅在创建成功响应中返回一次完整 API Token。
type APITokenSecret struct {
	Token  APIToken `json:"token"`  // 不含完整凭证的管理视图。
	Secret string   `json:"secret"` // 完整 Bearer Token，仅本次创建响应可见。
}

type Invite struct {
	ID               string    // Invitation UUID, safe to display separately from its secret.
	Space            Space     // Space referenced by the invitation.
	Inviter          User      // Issuing account, with its current platform role.
	IssuerRole       string    // Issuer's current space role; empty when not a member.
	Role             string    // Target space role. Owner is reserved for initial activation.
	Email            string    // Canonical target mailbox.
	State            string    // pending, accepted, revoked, or superseded.
	RevocationReason string    // Empty, manual, or issuer (loss of signing authority).
	CreatedAt        time.Time // Issuance time.
	ExpiresAt        time.Time // Exclusive expiry time.
	Existing         bool      // True when the target mailbox already has an account.
	Secret           string    // One-time handoff secret; populated only on issue.
}

type InviteResult struct {
	Email  string // Requested mailbox, whether valid or invalid.
	Invite Invite // Created invitation on success, including the one-time secret.
	Err    error  // Public per-recipient rejection, nil on success.
}

type AuditTarget struct {
	ID           string // UUID of the affected membership user or invitation.
	PreviousRole string // Previous effective role, empty for a new subject.
	NewRole      string // New role, empty on removal.
}

type AdminSpace struct {
	Space
	Owner   *User   // The only owner, or nil while pending.
	Pending *Invite // Pending handoff metadata; never includes the secret.
	Members int     // Count of members in this space.
	KBs     int     // 空间内未删除的知识库数量。
}

type AdminUserSpace struct {
	SpaceID   string `json:"space_id"`   // 用户所属空间 UUID。
	SpaceName string `json:"space_name"` // 用户所属空间名称。
	Role      string `json:"role"`       // 用户在该空间中的当前角色。
}

type AdminUser struct {
	User
	Spaces []AdminUserSpace // 当前用户的全部空间成员关系；无成员关系时为空数组。
}

type SpaceRef struct {
	ID   string `json:"id"`   // 需要完成 Owner 交接的空间 UUID。
	Name string `json:"name"` // 需要完成 Owner 交接的空间名称。
}

type OwnerTransferRequiredError struct {
	Spaces []SpaceRef // 账号停用前必须先完成交接的活动空间。
}

func (e OwnerTransferRequiredError) Error() string { return ErrOwnerTransfer.Error() }

func (e OwnerTransferRequiredError) Unwrap() error { return ErrOwnerTransfer }

const (
	MCPToolListKnowledgeBases = "list_knowledge_bases" // 列出当前 Token 可访问的知识库。
	MCPToolSearchKnowledge    = "search_knowledge"     // 在授权知识库中检索证据。
	MCPToolReadSource         = "read_source"          // 读取单个当前有效 Chunk 的来源正文。
	MCPToolReadChunkContext   = "read_chunk_context"   // 读取单个 Chunk 的有限邻接上下文。
	MCPToolQueryGraph         = "query_graph"          // 查询单库有向关系与权威来源。
)

var MCPReadOnlyTools = []string{MCPToolListKnowledgeBases, MCPToolSearchKnowledge, MCPToolReadSource, MCPToolReadChunkContext}

type MCPTokenScope struct {
	Mode  string   `json:"mode"`   // all 或 selected；all 按调用时的当前授权计算。
	KBIDs []string `json:"kb_ids"` // selected 模式下允许访问的知识库 UUID。
}

type MCPToken struct {
	ID                 string        `json:"id"`                     // MCP Token UUID。
	SpaceID            string        `json:"space_id"`               // 固定归属的空间 UUID。
	Name               string        `json:"name"`                   // 管理端显示名称。
	Prefix             string        `json:"prefix"`                 // 脱敏后的 Token 前缀。
	Scope              MCPTokenScope `json:"kb_scope"`               // 服务端计算知识库范围的声明。
	Tools              []string      `json:"tools"`                  // 允许调用的只读工具名。
	RateLimitPerMinute int           `json:"rate_limit_per_minute"`  // 单 Token 每分钟调用上限。
	MaxResponseTokens  int           `json:"max_response_tokens"`    // 单次响应预算。
	Status             string        `json:"status"`                 // active、revoked 或 expired。
	ExpiresAt          *time.Time    `json:"expires_at,omitempty"`   // 可选过期时间。
	LastUsedAt         *time.Time    `json:"last_used_at,omitempty"` // 最近一次成功认证时间。
	Owner              User          `json:"owner"`                  // Token 实际权限主体。
	CreatedBy          User          `json:"created_by"`             // 签发人，V1 与 Owner 相同。
	CreatedAt          time.Time     `json:"created_at"`             // 创建时间。
	UpdatedAt          time.Time     `json:"updated_at"`             // 最近一次配置或状态变化时间。
}

type MCPTokenMutation struct {
	Name               string        // Token 名称。
	Scope              MCPTokenScope // 知识库范围声明。
	Tools              []string      // 只读工具白名单。
	RateLimitPerMinute int           // 每分钟调用上限。
	MaxResponseTokens  int           // 单次响应预算。
	ExpiresInDays      *int          // 创建时使用；nil 表示不设置过期时间。
}

type MCPTokenSecret struct {
	Token       MCPToken `json:"token"`        // 不含完整密钥的 Token 元数据。
	Secret      string   `json:"secret"`       // 仅创建或轮换响应返回一次。
	EndpointURL string   `json:"endpoint_url"` // MCP Streamable HTTP 地址。
}

// Store 定义身份、Token 与治理用例所需的只读查询及事务边界。
type Store interface {
	// ReadKB 在同一个只读快照执行授权和查询；返回回调或数据库错误。
	ReadKB(ctx context.Context, fn func(KBReader) error) error
	// InWrite serializes governance writes; fn receives the transaction view and an error rolls it back.
	InWrite(ctx context.Context, fn func(Tx) error) error
	// FindAccount reads the account for a canonical email, or returns ErrNotFound.
	FindAccount(ctx context.Context, email string) (Account, error)
	// Session 按会话摘要或 API Token 摘要解析当前有效身份及活动空间；过期、撤销或账号停用时返回 ErrUnauthenticated。
	Session(ctx context.Context, digest []byte, now time.Time) (Identity, error)
	// EndSession 删除浏览器会话摘要；摘要缺失时视为已结束。
	EndSession(ctx context.Context, digest []byte) error
	// APITokens 根据持有人 UUID 和当前时间列出 Token 脱敏元数据；不返回密钥摘要。
	APITokens(ctx context.Context, owner string, at time.Time) ([]APIToken, error)
	// Invite reads an invitation and its current issuer, space, and account existence by digest.
	Invite(ctx context.Context, digest []byte) (Invite, error)
	// ListSpaces returns up to limit spaces above UUID after with a name or UUID matching query.
	ListSpaces(ctx context.Context, after, query string, limit int) ([]AdminSpace, error)
	// ListAdminUsers 返回按 UUID 游标分页、可按邮箱/昵称和账号状态筛选的平台账号。
	ListAdminUsers(ctx context.Context, after, query, status string, limit int) ([]AdminUser, error)
	// ListMembers returns a scoped, filtered keyset page ordered by account UUID.
	ListMembers(ctx context.Context, space, after, query, role string, limit int) ([]Member, error)
	// ListMemberInvites returns management metadata scoped to the allowed non-owner roles.
	ListMemberInvites(ctx context.Context, space string, roles []string) ([]Invite, error)
	// MCPTokenByDigest 通过 Bearer Token 摘要读取状态，不返回明文密钥。
	MCPTokenByDigest(ctx context.Context, digest []byte, at time.Time) (MCPToken, error)
	// MCPTokenByID 读取指定空间的 Token 管理信息。
	MCPTokenByID(ctx context.Context, space, id string) (MCPToken, error)
	// MCPTokens 列出当前空间的 Token，mine 为 true 时只返回签发人自己的 Token。
	MCPTokens(ctx context.Context, space, user string, mine bool) ([]MCPToken, error)
}

// Tx is the repository view available inside a governance write transaction.
type Tx interface {
	PublicationWriter
	WithdrawalCleanupStore
	ModelEndpointWriter
	SpaceModelWriter
	KBModelSettingsWriter
	KBEmbeddingSettingsWriter
	EmbeddingBackfillWriter
	KBGraphSettingsWriter
	GraphProjectionWriter
	MetadataSchemaWriter
	DocumentMetadataProjectionStore
	DocumentDeletionStore
	KBReader
	DocumentWriter
	BatchWriter
	ChunkWriter
	ChunkProjectionStore
	// SaveKB 插入或更新指定空间的库，重名时返回 ErrNameTaken。
	SaveKB(ctx context.Context, kb KnowledgeBase, create bool) error
	// SaveGrant 替换同一成员的两项授权；均为 false 时删除授权。
	SaveGrant(ctx context.Context, space, kb string, grant KBGrant) error
	// AuditKB 按空间、库和请求标识记录变更；失败时回滚事务。
	AuditKB(ctx context.Context, actor, space, kb, requestID, action, target string, changes map[string]any) error
	// AuditKBResult 记录成功、失败或拒绝的知识库模型调用及脱敏摘要。
	AuditKBResult(ctx context.Context, actor, space, kb, requestID, action, target, result string, changes map[string]any) error
	// AuditEmbeddingCall 记录一次可覆盖多个授权知识库的 Embedding 操作及已报告用量，不保存正文或向量。
	AuditEmbeddingCall(ctx context.Context, actor, space, requestID, outcome string, kbIDs []string, details map[string]any) error
	// AuditHTTPFailure 记录已认证操作者的 REST 失败/拒绝，不保存请求体；不存在或越空间的路由资源作为空范围处理。
	AuditHTTPFailure(ctx context.Context, actor, requestID, action, method, route string, status int, outcome string, scope AuditRequestMetadata) error
	// AuditMCPCall 在确认 Token 状态后记录只读工具执行结果和不含正文的摘要。
	AuditMCPCall(ctx context.Context, token MCPToken, requestID, tool, kb, result, ip, userAgent string, details map[string]any) error
	// Bootstrap inserts the trusted first administrator only when no accounts exist.
	Bootstrap(ctx context.Context, account Account) error
	// FindAccount reads the account for a canonical email, or returns ErrNotFound.
	FindAccount(ctx context.Context, email string) (Account, error)
	// CreateSession persists a digest for the user until expiry; it handles no cookie data.
	CreateSession(ctx context.Context, user string, digest []byte, expiry time.Time) error
	// CreateAPIToken 在同一事务内保存 Token 元数据与不可逆摘要。
	CreateAPIToken(ctx context.Context, token APIToken, owner string, digest []byte) error
	// RevokeAPIToken 按持有人和 UUID 撤销 Token；不存在或不属于该用户时返回 ErrNotFound。
	RevokeAPIToken(ctx context.Context, owner, id string, at time.Time) error
	// RevokeUserAPITokens 在账号停用时撤销其全部活动 API Token。
	RevokeUserAPITokens(ctx context.Context, owner string, at time.Time) error
	// AuditAPIToken 在 Token 创建或撤销事务内记录脱敏变更摘要。
	AuditAPIToken(ctx context.Context, actor, token, requestID, action string, changes map[string]any) error
	// CreateMCPToken 在 Token 元数据与独立会话摘要之间建立原子绑定。
	CreateMCPToken(ctx context.Context, token MCPToken, digest []byte) error
	// UpdateMCPToken 修改 Token 声明范围和展示配置。
	UpdateMCPToken(ctx context.Context, token MCPToken) error
	// RotateMCPToken 替换摘要并立即删除旧的 MCP 会话。
	RotateMCPToken(ctx context.Context, space, id string, digest []byte, token MCPToken) error
	// RevokeMCPToken 吊销 Token 并删除其独立会话。
	RevokeMCPToken(ctx context.Context, space, id string, at time.Time) error
	// TouchMCPToken 更新最近使用时间，不改变权限事实。
	TouchMCPToken(ctx context.Context, id string, at time.Time) error
	// MCPTokenByID 在写事务内读取指定空间的 Token 管理信息。
	MCPTokenByID(ctx context.Context, space, id string) (MCPToken, error)
	// Space reads a space by UUID or returns ErrNotFound.
	Space(ctx context.Context, id string) (Space, error)
	// AccountByID 在事务中读取指定账号，不返回密码校验值。
	AccountByID(ctx context.Context, id string) (User, error)
	// ActivePlatformAdminCount 统计当前仍可登录的平台管理员数量。
	ActivePlatformAdminCount(ctx context.Context) (int, error)
	// ActiveOwnedSpaces 返回账号担任唯一 Owner 的活动空间。
	ActiveOwnedSpaces(ctx context.Context, user string) ([]SpaceRef, error)
	// UpdateAccountState 更新账号状态和平台角色；调用方须在同一事务校验保护约束。
	UpdateAccountState(ctx context.Context, user, status, role string) error
	// RevokeUserSessions 删除账号的所有网页会话摘要。
	RevokeUserSessions(ctx context.Context, user string) error
	// RevokeUserMCPTokens 吊销账号签发的全部活动 MCP Token 及其凭证会话。
	RevokeUserMCPTokens(ctx context.Context, user string) error
	// RevokeUserInvites 撤销账号签发的全部待接受邀请。
	RevokeUserInvites(ctx context.Context, user string) error
	// RevokeOwnerInvites 撤销账号签发的待接受首位 Owner 邀请。
	RevokeOwnerInvites(ctx context.Context, user string) error
	// UpdateLastLogin 记录账号最近一次成功登录时间。
	UpdateLastLogin(ctx context.Context, user string, at time.Time) error
	// UpdateProfile 更新账号显示名称；调用方须已验证当前有效会话。
	UpdateProfile(ctx context.Context, user, displayName string) error
	// UpdatePassword 仅在密码摘要仍等于 expectedHash 时替换为 newHash，避免并发改密覆盖。
	UpdatePassword(ctx context.Context, user, expectedHash, newHash string) error
	// RevokeOtherSessions 删除该用户除 keepDigest 外的全部会话摘要。
	RevokeOtherSessions(ctx context.Context, user string, keepDigest []byte) error
	// AuditAccount 记录平台管理员对账号的变更，不包含密码或凭证内容。
	AuditAccount(ctx context.Context, actor, target, requestID string, changes map[string]any) error
	// AuditModelEndpoint 在同一事务内记录模型端点目录的脱敏配置变更。
	AuditModelEndpoint(ctx context.Context, actor, endpoint, requestID, action string, changes map[string]any) error
	// UpdateSpace 更新空间名称、描述及生命周期状态，并写入更新时间。
	UpdateSpace(ctx context.Context, space Space) error
	// HasActiveOwner 检查指定空间是否存在状态有效的唯一 Owner。
	HasActiveOwner(ctx context.Context, space string) (bool, error)
	// AuditSpace 在同一事务内记录平台管理员对空间的非正文变更摘要。
	AuditSpace(ctx context.Context, actor, space, requestID string, changes map[string]any) error
	// CreateSpace inserts a pending space or returns a database error.
	CreateSpace(ctx context.Context, space Space) error
	// Supersede marks pending initial-owner invites for the space unusable.
	Supersede(ctx context.Context, spaceID string) error
	// CreateInvite inserts an invite and digest without persisting its raw secret.
	CreateInvite(ctx context.Context, invite Invite, digest []byte) error
	// Invite reads the invitation and its current dependencies again before consumption.
	Invite(ctx context.Context, digest []byte) (Invite, error)
	// CreateAccount inserts a new verified mailbox account and one-way verifier.
	CreateAccount(ctx context.Context, account Account) error
	// Consume records a matching membership and consumes the invite; only an Owner invite activates its space.
	Consume(ctx context.Context, invite Invite, member User) error
	// Member reads one scoped membership or ErrNotFound.
	Member(ctx context.Context, space, user string) (Member, error)
	// SetMemberRole updates the scoped user to the supplied role or returns ErrNotFound.
	SetMemberRole(ctx context.Context, space, user, role string) error
	// DeleteMember removes one scoped membership or returns ErrNotFound.
	DeleteMember(ctx context.Context, space, user string) error
	// RevokeIssuerInvites revokes still-pending invitations for the roles the issuer lost authority to grant.
	RevokeIssuerInvites(ctx context.Context, space, issuer string, roles []string) error
	// MemberInvite loads a non-Owner invitation by its UUID within the supplied space.
	MemberInvite(ctx context.Context, space, id string) (Invite, error)
	// RetireMemberInvite makes an eligible old link unusable before manual revocation or replacement.
	RetireMemberInvite(ctx context.Context, space, id, state, reason string) error
	// PrepareMemberInvite rejects an already joined member or valid pending link, and retires an expired pending link.
	PrepareMemberInvite(ctx context.Context, space, email string, at time.Time) error
	// Audit records a governance event for actor, space, and request correlation; errors abort the transaction.
	Audit(ctx context.Context, action, actor, space, requestID string, target AuditTarget) error
}
