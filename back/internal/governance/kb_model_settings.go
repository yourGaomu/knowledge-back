package governance

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	ErrKBSettingsStale = errors.New("stale_settings_version")
	ErrCredentialInUse = errors.New("credential_in_use")
)

// CredentialInUseError 是无法吊销凭证时返回的受限知识库引用信息。
type CredentialInUseError struct {
	Bindings []string // 具备内容权的库显示名称，其余仅显示数量。
}

func (e CredentialInUseError) Error() string { return ErrCredentialInUse.Error() }

// KBModelBinding 描述知识库选择的模型、端点版本和凭证公开引用。
type KBModelBinding struct {
	EndpointID      string `json:"endpoint_id"`      // 平台批准的端点 UUID。
	EndpointVersion int    `json:"endpoint_version"` // 确认绑定时的端点版本。
	CredentialID    string `json:"credential_id"`    // 当前空间的凭证 UUID。
	ModelID         string `json:"model_id"`         // 远端模型标识。
}

// KBRerankSettings 保存单库重排配置。未配置的库使用版本 1 和关闭状态。
type KBRerankSettings struct {
	Version        int64           `json:"version"`                 // 乐观并发版本，首次读取为 1。
	Enabled        bool            `json:"enabled"`                 // 是否允许请求按此配置重排。
	Binding        *KBModelBinding `json:"binding"`                 // 明确选择的模型引用，空表示无绑定。
	CandidateLimit int             `json:"candidate_limit"`         // 最多外发候选数，1 至 50。
	MaxChars       int             `json:"max_chars_per_candidate"` // 每条候选的 Unicode 字符预算，64 至 1200。
	TimeoutMS      int             `json:"timeout_ms"`              // 单次重排期限，500 至 10000 毫秒。
}

// DefaultKBRerankSettings 返回未配置知识库的默认重排设置。
func DefaultKBRerankSettings() KBRerankSettings {
	return KBRerankSettings{Version: 1, CandidateLimit: 20, MaxChars: 800, TimeoutMS: 5000}
}

// KBModelSettingsReader 定义一致读快照中的知识库重排配置和凭证引用查询。
type KBModelSettingsReader interface {
	// KBRerankSettings 按空间和库 UUID 返回当前设置，缺省时返回版本 1。
	KBRerankSettings(ctx context.Context, space, kb string) (KBRerankSettings, error)
	// CredentialBindingKBs 按空间和凭证 UUID 返回引用的库，含暂停的模型配置。
	CredentialBindingKBs(ctx context.Context, space, credential string) ([]string, error)
}

// KBModelSettingsWriter 定义治理事务中更新知识库重排配置的方法。
type KBModelSettingsWriter interface {
	// SaveKBRerankSettings 按提供的旧版本保存新配置，旧版本过期时拒绝。
	SaveKBRerankSettings(ctx context.Context, space, kb string, settings KBRerankSettings, expected int64) error
}

// KBRerankSettings 返回目标库的重排设置。入参为会话、空间 UUID 和库 UUID。
func (s *Service) KBRerankSettings(ctx context.Context, secret, space, kb string) (out KBRerankSettings, err error) {
	err = s.readSpaceModels(ctx, secret, space, func(r KBReader, actor User) error {
		// 1. 重排配置同时要求管理身份和目标库内容权限。
		if _, err := scopedKB(ctx, r, space, kb, actor.ID, Viewer, false); err != nil {
			return err
		}
		out, err = r.KBRerankSettings(ctx, space, kb)
		return err
	})
	return
}

// UpdateKBRerankSettings 修改空间内目标库的重排配置。
// 入参为浏览器会话、空间/库/请求 UUID、当前预期版本和设置，出参为新设置版本。
func (s *Service) UpdateKBRerankSettings(ctx context.Context, secret, space, kb, requestID string, expected int64, input KBRerankSettings) (out KBRerankSettings, err error) {
	if expected < 1 || input.CandidateLimit < 1 || input.CandidateLimit > SearchMaxHits || input.MaxChars < 64 ||
		input.MaxChars > searchTextLimit || input.TimeoutMS < 500 || input.TimeoutMS > 10000 || (input.Enabled && input.Binding == nil) {
		return out, ErrValidation
	}
	err = s.writeSpaceModels(ctx, secret, space, func(tx Tx, actor User) error {
		// 1. 确认受限库内容授权、活动状态及旧版设置。
		target, err := scopedKB(ctx, tx, space, kb, actor.ID, Viewer, false)
		if err != nil {
			return err
		}
		if target.Status != Active {
			return ErrForbidden
		}
		prior, err := tx.KBRerankSettings(ctx, space, kb)
		if err != nil {
			return err
		}
		if prior.Version != expected {
			return ErrKBSettingsStale
		}
		// 2. 所选凭证必须归属同一空间、端点和用途。只有当前授权允许时才启用。
		if input.Binding != nil {
			binding := *input.Binding
			binding.EndpointID, binding.CredentialID = strings.ToLower(binding.EndpointID), strings.ToLower(binding.CredentialID)
			if !validKBModelBinding(binding) {
				return ErrValidation
			}
			if err := lockKBModelCredential(ctx, tx, space, binding.CredentialID); err != nil {
				return err
			}
			if input.Enabled || prior.Binding == nil || *prior.Binding != binding {
				if _, _, err := resolveKBModel(ctx, tx, space, binding, "rerank", input.Enabled, false); err != nil {
					return err
				}
			}
			input.Binding = &binding
		}
		// 3. 写入与审计同事务提交；审计记录版本、预算及端点引用摘要。
		input.Version = expected + 1
		if err := tx.SaveKBRerankSettings(ctx, space, kb, input, expected); err != nil {
			return err
		}
		out = input
		return tx.AuditKB(ctx, actor.ID, space, kb, requestID, "kb.rerank.update", kb,
			map[string]any{"version": out.Version, "enabled": out.Enabled, "candidate_limit": out.CandidateLimit,
				"max_chars_per_candidate": out.MaxChars, "timeout_ms": out.TimeoutMS})
	})
	return
}

func lockKBModelCredential(ctx context.Context, tx Tx, space, credentialID string) error {
	if err := tx.LockModelCredential(ctx, space, credentialID); errors.Is(err, ErrNotFound) {
		return ErrCredentialInvalid
	} else {
		return err
	}
}

func validKBModelBinding(binding KBModelBinding) bool {
	return kbUUID(binding.EndpointID) && kbUUID(binding.CredentialID) && binding.EndpointVersion > 0 &&
		utf8.ValidString(binding.ModelID) && len(binding.ModelID) > 0 && len(binding.ModelID) <= 200 &&
		binding.ModelID == strings.TrimSpace(binding.ModelID) && !strings.ContainsAny(binding.ModelID, "\x00\t\n\r")
}

func resolveKBModel(ctx context.Context, reader SpaceModelReader, space string, binding KBModelBinding, capability string, requireEgress, withEnvelope bool) (ModelEndpoint, StoredModelCredential, error) {
	// 1. 端点当前公开范围、能力及版本必须与绑定一致。
	endpoint, err := spaceModelEndpoint(ctx, reader, space, binding.EndpointID)
	if err != nil {
		return ModelEndpoint{}, StoredModelCredential{}, err
	}
	if endpoint.Version != binding.EndpointVersion {
		return ModelEndpoint{}, StoredModelCredential{}, ErrModelCredentialStale
	}
	if requireEgress {
		policy, err := reader.ModelEgressPolicy(ctx, space)
		if err != nil {
			return ModelEndpoint{}, StoredModelCredential{}, err
		}
		if !modelEgressAllowed(policy, endpoint, capability) {
			return ModelEndpoint{}, StoredModelCredential{}, ErrEgressNotAuthorized
		}
	} else if !slices.Contains(endpoint.Capabilities, capability) {
		return ModelEndpoint{}, StoredModelCredential{}, ErrEndpointNotApproved
	}
	// 2. 只查询同一空间的凭证，防止跨空间的 ID 被用作访问凭证。
	item, err := reader.ModelCredential(ctx, space, binding.CredentialID, withEnvelope)
	if errors.Is(err, ErrNotFound) {
		err = ErrCredentialInvalid
	}
	if err != nil {
		return ModelEndpoint{}, StoredModelCredential{}, err
	}
	if item.EndpointID != endpoint.ID || item.EndpointVersion != endpoint.Version || item.Status != CredentialActive {
		return ModelEndpoint{}, StoredModelCredential{}, ErrCredentialInvalid
	}
	return endpoint, item, nil
}
