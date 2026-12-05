package governance

import (
	"context"
	"errors"
	"time"

	"myai-knowledge/internal/credentialcrypt"
)

var (
	ErrEgressNotAuthorized  = errors.New("egress_not_authorized")
	ErrEndpointNotApproved  = errors.New("endpoint_not_approved")
	ErrCredentialInvalid    = errors.New("credential_invalid")
	ErrModelCredentialStale = errors.New("stale_model_credential")
	ErrModelCredentialLimit = errors.New("model_credential_limit")
)

const (
	CredentialActive     = "active"
	CredentialInvalid    = "invalid"
	CredentialRevoked    = "revoked"
	modelCredentialLimit = 200 // 空间内可解包凭证上限，保留历史审计。
)

// ModelEgressGrant 描述空间允许外发到指定端点版本的模型能力。
type ModelEgressGrant struct {
	EndpointID      string   `json:"endpoint_id"`      // 平台端点 UUID。
	EndpointVersion int      `json:"endpoint_version"` // 授权所绑定的端点版本，写入时可提供预期版本。
	Capabilities    []string `json:"capabilities"`     // 允许用途的非空子集。
}

// ModelEgressPolicy 保存当前空间的权威外发配置，缺省为关闭。
type ModelEgressPolicy struct {
	ExternalEnabled bool               // 是否允许空间对已批准的外部端点使用指定能力。
	Grants          []ModelEgressGrant // 当前保存的按端点授权列表。
	Version         int64              // 策略修订号，缺省 0。
	UpdatedBy       User               // 最后修改者的账号摘要，缺省为空。
	UpdatedAt       *time.Time         // 最近修改时间，缺省为 nil。
}

// CredentialCheck 是脱敏的凭证验证结果；不保存供应商响应。
type CredentialCheck struct {
	OK        bool      `json:"ok"`             // 此次合成调用通过。
	LatencyMS int64     `json:"latency_ms"`     // 调用耗时，单位毫秒。
	Code      string    `json:"code,omitempty"` // 稳定失败分类，成功时为空。
	Message   string    `json:"message"`        // 脱敏中文提示。
	CheckedAt time.Time `json:"checked_at"`     // 验证完成时间。
}

// ModelCredential 描述空间拥有的单个模型凭证的管理视图。
type ModelCredential struct {
	ID              string           // 凭证 UUID。
	Owner           string           // space 或 platform_shared，决定密钥归属和审计边界。
	SpaceID         string           // 所属空间 UUID，不从浏览器请求体接收。
	EndpointID      string           // 批准的模型端点 UUID。
	EndpointName    string           // 当前端点展示名称。
	EndpointVersion int              // 签发凭证时明确授权的端点版本。
	Revision        int64            // 凭证修订号，用于防止验证覆盖轮换或撤销。
	Name            string           // 凭证展示名称。
	MaskedKey       string           // 有界掩码，只可能包含长密钥末尾四位。
	Status          string           // active、invalid 或 revoked。
	LastVerify      *CredentialCheck // 最近一次完成的脱敏验证结果，未验证时为空。
	CreatedBy       User             // 凭证创建者。
	CreatedAt       time.Time        // 凭证登记时间。
	RotatedAt       *time.Time       // 最近一次替换 Key 的时间。
	BindingsCount   int              // 当前空间内引用该凭证的库数量。
}

// StoredModelCredential 是持久化对象，凭证密文不得序列化到 HTTP 响应。
type StoredModelCredential struct {
	ModelCredential
	Envelope *credentialcrypt.Envelope // 仅内部验证或原子写入加载，列表和已撤销凭证为空。
}

// CredentialProbeOptions 允许使用目标服务实际安装的模型发起合成验证。
type CredentialProbeOptions struct {
	Capability string // 可选，空时使用当前已授权的首个能力。
	ModelID    string // 可选，空时使用适配器的默认测试模型。
}

// SpaceModelReader 在一致的治理快照内读取凭证和外发策略。
type SpaceModelReader interface {
	ModelEndpointReader
	// PlatformModelCredential 按平台批准端点读取其唯一共享凭证；withEnvelope 控制是否加载密文。
	PlatformModelCredential(ctx context.Context, endpointID string, withEnvelope bool) (StoredModelCredential, error)
	// ModelEgressPolicy 按空间读取策略，未登记时返回关闭状态。
	ModelEgressPolicy(ctx context.Context, space string) (ModelEgressPolicy, error)
	// ModelCredentials 按空间列出脱敏凭证；列表从不读取密文列。
	ModelCredentials(ctx context.Context, space string) ([]ModelCredential, error)
	// ActiveModelCredentialCount 返回当前空间未撤销凭证的数量。
	ActiveModelCredentialCount(ctx context.Context, space string) (int64, error)
	// ModelCredential 按空间和凭证 UUID 读取指定记录，withEnvelope 控制是否加载密文。
	ModelCredential(ctx context.Context, space, id string, withEnvelope bool) (StoredModelCredential, error)
}

// SpaceModelWriter 只在治理写事务内实现状态变更。
type SpaceModelWriter interface {
	// LockModelCredential 在知识库绑定或凭证变更事务内串行化同一凭证，避免吊销与新绑定并发穿透。
	LockModelCredential(ctx context.Context, space, id string) error
	// SaveModelEgressPolicy 保存一个空间的完整策略新版本。
	SaveModelEgressPolicy(ctx context.Context, space string, policy ModelEgressPolicy) error
	// InsertModelCredential 新建一条当前空间的加密凭证。
	InsertModelCredential(ctx context.Context, credential StoredModelCredential) error
	// UpdateModelCredential 按当前修订号原子更新凭证，包括轮换、撤销和验证结果。
	UpdateModelCredential(ctx context.Context, credential StoredModelCredential, expectedRevision int64) error
	// AuditSpaceModel 记录授权或凭证变更及合成验证结果，只接收脱敏摘要。
	AuditSpaceModel(ctx context.Context, actor, space, requestID, action, target, result string, changes map[string]any) error
}
