package governance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/credentialcrypt"
)

// ModelCredentialInput 是模型凭证创建或轮换时的写入参数。
type ModelCredentialInput struct {
	APIKey                 string // 明文 Key，仅在本次请求内使用。
	Verify                 bool   // 是否先发出一条合成验证请求。
	EndpointVersion        int    // 可选的端点版本确认。向新版本轮换时必须显式确认。
	CredentialProbeOptions        // 可选的验证能力和模型。
}

// SpaceModelCredentials 返回当前空间的脱敏列表。入参为浏览器会话和空间 UUID。
func (s *Service) SpaceModelCredentials(ctx context.Context, secret, space string) (out []ModelCredential, err error) {
	err = s.readSpaceModels(ctx, secret, space, func(r KBReader, _ User) error {
		out, err = r.ModelCredentials(ctx, space)
		return err
	})
	return
}

// CreateSpaceModelCredential 保存批准端点下的新凭证。入参为浏览器会话、空间/端点/请求 UUID、
// 展示名称及写入参数。出参为不含密文的管理摘要；验证失败时不保存凭证。
func (s *Service) CreateSpaceModelCredential(ctx context.Context, secret, space, endpointID, requestID, name string, input ModelCredentialInput) (ModelCredential, error) {
	name = strings.TrimSpace(name)
	endpointID = strings.ToLower(endpointID)
	if !kbUUID(endpointID) || !validText(name, 60) {
		return ModelCredential{}, ErrValidation
	}
	draft := StoredModelCredential{ModelCredential: ModelCredential{
		ID: uuid.NewString(), Owner: "space", SpaceID: space, EndpointID: endpointID, Name: name, Status: CredentialActive, Revision: 1,
	}}
	return s.saveSpaceModelKey(ctx, secret, requestID, draft, true, input)
}

// RotateSpaceModelCredential 替换同一端点的密钥及加密包。
// 入参为浏览器会话、空间/凭证/请求 UUID 和新 Key；出参为同一凭证的新修订摘要。
func (s *Service) RotateSpaceModelCredential(ctx context.Context, secret, space, id, requestID string, input ModelCredentialInput) (ModelCredential, error) {
	if !kbUUID(id) {
		return ModelCredential{}, ErrNotFound
	}
	draft := StoredModelCredential{ModelCredential: ModelCredential{ID: id, SpaceID: space}}
	return s.saveSpaceModelKey(ctx, secret, requestID, draft, false, input)
}

func (s *Service) saveSpaceModelKey(ctx context.Context, secret, requestID string, draft StoredModelCredential, create bool, input ModelCredentialInput) (ModelCredential, error) {
	// 1. 确认当前端点版本和原凭证修订。轮换需要显式确认已变化的目标版本。
	if !validModelKey(input.APIKey) || input.EndpointVersion < 0 {
		return ModelCredential{}, ErrValidation
	}
	space := draft.SpaceID
	var endpoint ModelEndpoint
	var previousRevision int64
	err := s.readSpaceModels(ctx, secret, space, func(r KBReader, actor User) error {
		if !create {
			prior, err := r.ModelCredential(ctx, space, draft.ID, false)
			if err != nil {
				return err
			}
			if prior.Owner != "space" {
				return ErrForbidden
			}
			if prior.Status == CredentialRevoked {
				return ErrCredentialInvalid
			}
			draft, previousRevision = prior, prior.Revision
		} else {
			draft.CreatedBy, draft.CreatedAt = actor, now()
		}
		var err error
		endpoint, err = spaceModelEndpoint(ctx, r, space, draft.EndpointID)
		if err != nil {
			return err
		}
		if input.EndpointVersion > 0 && input.EndpointVersion != endpoint.Version ||
			!create && draft.EndpointVersion != endpoint.Version && input.EndpointVersion == 0 {
			return ErrModelCredentialStale
		}
		return nil
	})
	if err != nil {
		return ModelCredential{}, err
	}
	// 2. 先加密待写入值。合成验证失败时原凭证保持可用。
	draft.EndpointName, draft.EndpointVersion = endpoint.Name, endpoint.Version
	draft.MaskedKey, draft.Status, draft.LastVerify = maskedModelKey(input.APIKey), CredentialActive, nil
	raw := []byte(input.APIKey)
	envelope, err := s.credentialVault.Seal(modelKeyBinding(draft), raw)
	credentialcrypt.Erase(raw)
	if err != nil {
		return ModelCredential{}, err
	}
	draft.Envelope = &envelope
	probe := credentialProbe{credential: draft, endpoint: endpoint, expectedRevision: previousRevision, candidate: true}
	if input.Verify {
		probe, err = s.prepareCredentialProbe(ctx, secret, probe, input.CredentialProbeOptions)
		if err != nil {
			return ModelCredential{}, err
		}
		result := s.runCredentialProbe(ctx, secret, probe)
		if !result.OK {
			if err := s.auditCredentialProbe(ctx, secret, requestID, probe, result); err != nil {
				return ModelCredential{}, err
			}
			return ModelCredential{}, credentialCheckError(result.Code)
		}
		draft.LastVerify = &result
	}
	// 3. 在短事务复核端点、权限和当前修订，再原子写入密文及审计。
	err = s.writeSpaceModels(ctx, secret, space, func(tx Tx, actor User) error {
		current, err := spaceModelEndpoint(ctx, tx, space, endpoint.ID)
		if err != nil {
			return err
		}
		if current.Version != endpoint.Version {
			return ErrModelCredentialStale
		}
		if draft.LastVerify != nil {
			if err := verifyCurrentProbePolicy(ctx, tx, probe, current); err != nil {
				return err
			}
		}
		action := "model.credential.create"
		if create {
			count, err := tx.ActiveModelCredentialCount(ctx, space)
			if err != nil {
				return err
			}
			if count >= modelCredentialLimit {
				return ErrModelCredentialLimit
			}
			if err := tx.InsertModelCredential(ctx, draft); err != nil {
				return err
			}
		} else {
			if err := tx.LockModelCredential(ctx, space, draft.ID); err != nil {
				return err
			}
			current, err := tx.ModelCredential(ctx, space, draft.ID, false)
			if err != nil {
				return err
			}
			if current.EndpointVersion != draft.EndpointVersion && current.BindingsCount > 0 {
				return credentialInUse(ctx, tx, actor, current.ModelCredential)
			}
			draft.BindingsCount = current.BindingsCount
			at := now()
			draft.Revision, draft.RotatedAt = previousRevision+1, &at
			if err := tx.UpdateModelCredential(ctx, draft, previousRevision); err != nil {
				return err
			}
			action = "model.credential.rotate"
		}
		if draft.LastVerify != nil {
			if err := recordCredentialProbe(ctx, tx, actor, requestID, probe, *draft.LastVerify); err != nil {
				return err
			}
		}
		return tx.AuditSpaceModel(ctx, actor.ID, space, requestID, action, draft.ID, "success",
			map[string]any{"endpoint_id": endpoint.ID, "endpoint_version": endpoint.Version, "revision": draft.Revision})
	})
	return draft.ModelCredential, err
}

// RevokeSpaceModelCredential 吊销当前空间的凭证，并在同一事务删除密文。
// 入参为浏览器会话和空间/凭证/请求 UUID，出参为已吊销的脱敏摘要。
func (s *Service) RevokeSpaceModelCredential(ctx context.Context, secret, space, id, requestID string) (out ModelCredential, err error) {
	if !kbUUID(id) {
		return out, ErrNotFound
	}
	err = s.writeSpaceModels(ctx, secret, space, func(tx Tx, actor User) error {
		// 1. 只在当前空间查找目标。重复撤销复用既有结果。
		if err := tx.LockModelCredential(ctx, space, id); err != nil {
			return err
		}
		item, err := tx.ModelCredential(ctx, space, id, false)
		if err != nil {
			return err
		}
		if item.Owner != "space" {
			return ErrForbidden
		}
		if item.Status != CredentialRevoked {
			if item.BindingsCount > 0 {
				return credentialInUse(ctx, tx, actor, item.ModelCredential)
			}
			previous := item.Revision
			item.Status, item.MaskedKey, item.Revision = CredentialRevoked, "****", previous+1
			if err := tx.UpdateModelCredential(ctx, item, previous); err != nil {
				return err
			}
			if err := tx.AuditSpaceModel(ctx, actor.ID, space, requestID, "model.credential.revoke", id, "success",
				map[string]any{"endpoint_id": item.EndpointID, "revision": item.Revision}); err != nil {
				return err
			}
		}
		out = item.ModelCredential
		return nil
	})
	return
}

func credentialInUse(ctx context.Context, tx Tx, actor User, item ModelCredential) error {
	// 1. 引用保护只公开当前成员有权看到的库名。
	ids, err := tx.CredentialBindingKBs(ctx, item.SpaceID, item.ID)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(ids))
	hidden := 0
	for _, id := range ids {
		kb, err := scopedKB(ctx, tx, item.SpaceID, id, actor.ID, Viewer, false)
		if errors.Is(err, ErrNotFound) {
			hidden++
			continue
		}
		if err != nil {
			return err
		}
		names = append(names, kb.Name)
	}
	if hidden > 0 {
		names = append(names, fmt.Sprintf("%d 个其他知识库", hidden))
	}
	return CredentialInUseError{Bindings: names}
}

func validModelKey(key string) bool {
	if len(key) < 1 || len(key) > credentialcrypt.MaxSecretBytes {
		return false
	}
	for _, c := range key {
		if c < 33 || c > 126 {
			return false
		}
	}
	return true
}

func maskedModelKey(key string) string {
	if len(key) < 12 {
		return "****"
	}
	return "****" + key[len(key)-4:]
}

func modelKeyBinding(item StoredModelCredential) credentialcrypt.Binding {
	scope := item.SpaceID
	if item.Owner == "platform_shared" {
		scope = "platform"
	}
	return credentialcrypt.Binding{SpaceID: scope, EndpointID: item.EndpointID, CredentialID: item.ID}
}

// savePlatformModelCredential 在端点治理事务内创建或轮换平台共享密钥；明文只用于本次加密。
func savePlatformModelCredential(ctx context.Context, tx Tx, vault interface {
	Seal(credentialcrypt.Binding, []byte) (credentialcrypt.Envelope, error)
}, actor User, endpoint ModelEndpoint, key string, _ *CredentialCheck) error {
	// 1. 校验密钥并读取该端点唯一的平台凭证；空间 BYOK 凭证保持完全独立。
	if vault == nil || !validModelKey(key) {
		return ErrValidation
	}
	items, err := tx.ModelCredentials(ctx, "platform")
	if err != nil {
		return err
	}
	var item StoredModelCredential
	for _, candidate := range items {
		if candidate.EndpointID == endpoint.ID {
			item = StoredModelCredential{ModelCredential: candidate}
			break
		}
	}
	previousRevision := int64(0)
	if item.ID == "" {
		item = StoredModelCredential{ModelCredential: ModelCredential{ID: uuid.NewString(), Owner: "platform_shared", SpaceID: "platform",
			EndpointID: endpoint.ID, Name: "平台共享凭据", Status: CredentialActive, Revision: 1, CreatedBy: actor, CreatedAt: now()}}
	} else {
		if err := tx.LockModelCredential(ctx, "platform", item.ID); err != nil {
			return err
		}
		item, err = tx.ModelCredential(ctx, "platform", item.ID, false)
		if err != nil {
			return err
		}
		previousRevision = item.Revision
		item.Revision++
		item.RotatedAt = timePointer(now())
	}
	item.Owner, item.SpaceID, item.EndpointID = "platform_shared", "platform", endpoint.ID
	item.EndpointName, item.EndpointVersion, item.Status = endpoint.Name, endpoint.Version, CredentialActive
	item.MaskedKey, item.LastVerify = maskedModelKey(key), nil
	// 2. 密文的 AAD 固定为 platform/endpoint/credential，阻止复制到租户凭证或其他端点。
	raw := []byte(key)
	envelope, err := vault.Seal(modelKeyBinding(item), raw)
	credentialcrypt.Erase(raw)
	if err != nil {
		return err
	}
	item.Envelope = &envelope
	if previousRevision == 0 {
		return tx.InsertModelCredential(ctx, item)
	}
	return tx.UpdateModelCredential(ctx, item, previousRevision)
}

// RevokePlatformModelCredential 删除端点共享密文；仍被任何空间知识库引用时拒绝吊销。
func (s *Service) RevokePlatformModelCredential(ctx context.Context, secret, endpointID, requestID string) error {
	if !kbUUID(endpointID) {
		return ErrNotFound
	}
	digest, valid := digestSecret(secret)
	if !valid {
		return ErrUnauthenticated
	}
	return s.store.InWrite(ctx, func(tx Tx) error {
		// 1. 在事务内重新确认平台管理员，避免权限变化后继续修改凭证。
		identity, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		if identity.User.Role != PlatformAdmin {
			return ErrForbidden
		}
		endpoint, err := tx.ModelEndpoint(ctx, endpointID)
		if err != nil {
			return err
		}
		items, err := tx.ModelCredentials(ctx, "platform")
		if err != nil {
			return err
		}
		var item StoredModelCredential
		for _, candidate := range items {
			if candidate.EndpointID == endpointID {
				item = StoredModelCredential{ModelCredential: candidate}
				break
			}
		}
		if item.ID == "" || item.Status == CredentialRevoked {
			return ErrNotFound
		}
		if err := tx.LockModelCredential(ctx, "platform", item.ID); err != nil {
			return err
		}
		item, err = tx.ModelCredential(ctx, "platform", item.ID, false)
		if err != nil {
			return err
		}
		if item.Status == CredentialRevoked {
			return ErrNotFound
		}
		// 2. 凭证引用可能来自多个空间；无内容权限的库名不会被暴露给平台操作响应。
		bindings, err := tx.CredentialBindingKBs(ctx, "", item.ID)
		if err != nil {
			return err
		}
		if len(bindings) > 0 {
			return ErrCredentialInUse
		}
		previous := item.Revision
		item.Revision++
		item.Status, item.MaskedKey, item.Envelope = CredentialRevoked, "****", nil
		if err := tx.UpdateModelCredential(ctx, item, previous); err != nil {
			return err
		}
		return tx.AuditModelEndpoint(ctx, identity.User.ID, endpoint.ID, requestID, "model.endpoint.shared_credential.revoke",
			map[string]any{"credential_id": item.ID, "revision": item.Revision})
	})
}

func timePointer(value time.Time) *time.Time { return &value }

var (
	ErrModelProbeFailed = errors.New("model_probe_failed")
	ErrModelProbeBusy   = errors.New("model_probe_busy")
)
