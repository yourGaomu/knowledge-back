package governance

import (
	"context"
	"errors"
	"time"
)

var (
	ErrUnauthenticated = errors.New("unauthenticated")
	ErrCredentials     = errors.New("invalid_credentials")
	ErrForbidden       = errors.New("forbidden")
	ErrNotFound        = errors.New("not_found")
	ErrValidation      = errors.New("validation_failed")
	ErrPassword        = errors.New("password_policy")
	ErrInviteInvalid   = errors.New("invitation_invalid")
	ErrInviteReissue   = errors.New("invitation_reissue_required")
	ErrEmailMismatch   = errors.New("invitation_email_mismatch")
	ErrConflict        = errors.New("conflict")
	ErrOwnerTransfer   = errors.New("owner_transfer_required")
	ErrAlreadyMember   = errors.New("already_member")
	ErrInvitePending   = errors.New("invitation_pending")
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
	ID          string    // Account UUID.
	Email       string    // Canonical mailbox identity.
	DisplayName string    // Name displayed to other members.
	Status      string    // Account lifecycle state.
	Role        string    // Instance-level role, distinct from space roles.
	CreatedAt   time.Time // Account creation time.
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
	User        User         // Authenticated active account.
	Memberships []Membership // Active spaces visible to this account.
	Secret      string       // Session secret returned only at successful authentication.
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

const (
	MCPToolListKnowledgeBases = "list_knowledge_bases" // 列出当前 Token 可访问的知识库。
	MCPToolSearchKnowledge    = "search_knowledge"     // 在授权知识库中检索证据。
	MCPToolReadSource         = "read_source"          // 读取单个当前有效 Chunk 的来源正文。
	MCPToolReadChunkContext   = "read_chunk_context"   // 读取单个 Chunk 的有限邻接上下文。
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

// Store defines read operations and the transaction boundary the use cases need.
type Store interface {
	// ReadKB 在同一个只读快照执行授权和查询；返回回调或数据库错误。
	ReadKB(ctx context.Context, fn func(KBReader) error) error
	// InWrite serializes governance writes; fn receives the transaction view and an error rolls it back.
	InWrite(ctx context.Context, fn func(Tx) error) error
	// FindAccount reads the account for a canonical email, or returns ErrNotFound.
	FindAccount(ctx context.Context, email string) (Account, error)
	// Session reads the active identity for a digest at the supplied time, or ErrUnauthenticated.
	Session(ctx context.Context, digest []byte, now time.Time) (Identity, error)
	// EndSession removes the digest; a missing session is already ended.
	EndSession(ctx context.Context, digest []byte) error
	// Invite reads an invitation and its current issuer, space, and account existence by digest.
	Invite(ctx context.Context, digest []byte) (Invite, error)
	// ListSpaces returns up to limit spaces above UUID after with a name or UUID matching query.
	ListSpaces(ctx context.Context, after, query string, limit int) ([]AdminSpace, error)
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
	// Bootstrap inserts the trusted first administrator only when no accounts exist.
	Bootstrap(ctx context.Context, account Account) error
	// FindAccount reads the account for a canonical email, or returns ErrNotFound.
	FindAccount(ctx context.Context, email string) (Account, error)
	// CreateSession persists a digest for the user until expiry; it handles no cookie data.
	CreateSession(ctx context.Context, user string, digest []byte, expiry time.Time) error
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
