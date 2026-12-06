package governance

import (
	"context"
	"reflect"

	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/modelruntime"
)

// VectorMaintenanceIndex 汇集对已绑定向量索引的发布、清理和过滤字段更新能力。
type VectorMaintenanceIndex interface {
	VectorPublicationIndex
	VectorMetadataProjectionIndex
}

// VectorMaintenanceFactory 只打开任务已绑定的物理索引，不创建或切换目标。
type VectorMaintenanceFactory interface {
	// OpenVectorMaintenance 按权威目标、完整 Profile 及可选出站模型构造写入端口。
	OpenVectorMaintenance(ctx context.Context, target string, profile embeddingprofile.Profile, embedder modelprovider.EmbeddingProvider) (VectorMaintenanceIndex, error)
}

func activeVectorBinding(ctx context.Context, r KBEmbeddingSettingsReader, kb KnowledgeBase) (*KBEmbeddingRebuild, error) {
	// 1. 已完成的任务才允许作为读写目标。空库的物理目标保存在活动绑定记录中。
	settings, err := r.KBEmbeddingSettings(ctx, DocumentScope{Space: kb.SpaceID, KB: kb.ID})
	if err != nil || settings.Active == nil {
		return nil, err
	}
	active := settings.Active
	hash, err := active.Profile.Hash()
	if !kb.Channels.Vector || active.Status != "completed" || err != nil || hash != kb.VectorProfileHash || hash != active.ProfileHash ||
		active.ShadowTarget == "" || (kb.PublishedSeq > 0 && kb.VectorTarget != active.ShadowTarget) {
		return nil, ErrVectorUnavailable
	}
	return active, nil
}

func activeVectorForTask(ctx context.Context, auth *Service, factory VectorMaintenanceFactory, scope DocumentScope, target, hash string) (*KBEmbeddingRebuild, error) {
	// 1. 系统投影只打开仍与任务的固定目标匹配的活动索引，不读取凭证或业务正文。
	var active *KBEmbeddingRebuild
	err := auth.store.ReadKB(ctx, func(r KBReader) error {
		kb, err := r.KB(ctx, scope.Space, scope.KB)
		if err != nil {
			return err
		}
		active, err = activeVectorBinding(ctx, r, kb)
		return err
	})
	if err != nil || active == nil {
		return nil, err
	}
	if factory == nil || active.ShadowTarget != target || active.ProfileHash != hash {
		return nil, ErrVectorUnavailable
	}
	return active, nil
}

func openActiveVectorMaintenance(ctx context.Context, auth *Service, factory VectorMaintenanceFactory, scope DocumentScope, target, hash string) (VectorMaintenanceIndex, error) {
	active, err := activeVectorForTask(ctx, auth, factory, scope, target, hash)
	if active == nil || err != nil {
		return nil, err
	}
	index, err := factory.OpenVectorMaintenance(ctx, target, active.Profile, nil)
	if err != nil {
		return nil, err
	}
	if index == nil || index.Destination() != target || index.ProfileHash() != hash {
		return nil, ErrVectorUnavailable
	}
	return index, nil
}

type vectorWriteCallKey struct{}

type vectorWriteCall struct {
	auth      *Service                              // 权威治理与空间凭证读取入口。
	scope     DocumentScope                         // 任务账本内的空间和库 UUID。
	active    KBEmbeddingRebuild                    // 任务获准使用的活动模型和固定物理目标。
	check     func(context.Context, KBReader) error // 在一致读取快照中核对租约及即将发送的来源正文。
	requestID string                                // 触发投影的原始请求 UUID，仅用于审计关联。
	flow      string                                // 固定业务阶段标识，不来自请求参数。
}

func (c vectorWriteCall) verify(ctx context.Context, expected *modelruntime.Binding) (binding modelruntime.Binding, key string, err error) {
	err = c.auth.store.ReadKB(ctx, func(r KBReader) error {
		// 1. 复核空间、任务和当前活动绑定，旧索引代次不能取得现行模型凭证。
		space, err := r.Space(ctx, c.scope.Space)
		if err != nil {
			return err
		}
		kb, err := r.KB(ctx, c.scope.Space, c.scope.KB)
		if err != nil {
			return err
		}
		if space.Status != Active || kb.Status != Active || !kb.Channels.BM25 {
			return ErrEgressNotAuthorized
		}
		current, err := activeVectorBinding(ctx, r, kb)
		if err != nil {
			return err
		}
		if current == nil || current.ID != c.active.ID || current.Binding != c.active.Binding || current.ProfileHash != c.active.ProfileHash || current.ShadowTarget != c.active.ShadowTarget {
			return ErrEgressNotAuthorized
		}
		if err := c.check(ctx, r); err != nil {
			return err
		}
		// 2. 只有实时许可的同版本端点才能获得用于此批请求的密钥。
		b := current.Binding
		endpoint, item, err := resolveKBModel(ctx, r, c.scope.Space, b, string(modelruntime.Embed), true, expected != nil)
		if err != nil {
			return err
		}
		if endpoint.Adapter != current.Profile.Provider {
			return ErrEgressNotAuthorized
		}
		nets, err := validateEndpointNetworks(endpoint.Category, endpoint.InternalCIDRs)
		if err != nil {
			return err
		}
		binding = modelruntime.Binding{SpaceID: c.scope.Space, KBID: c.scope.KB, EndpointID: endpoint.ID, Version: endpoint.Version,
			CredentialID: b.CredentialID, Adapter: endpoint.Adapter, BaseURL: endpoint.BaseURL, InternalNets: nets, Model: b.ModelID, Dimensions: current.Profile.Dimensions}
		if expected == nil {
			return nil
		}
		if item.Envelope == nil || !reflect.DeepEqual(binding, *expected) {
			return ErrEgressNotAuthorized
		}
		raw, err := c.auth.credentialVault.Open(modelKeyBinding(item), *item.Envelope)
		if err != nil {
			return err
		}
		key = string(raw)
		credentialcrypt.Erase(raw)
		return nil
	})
	return binding, key, err
}

func (c vectorWriteCall) open(ctx context.Context, factory VectorMaintenanceFactory) (context.Context, VectorMaintenanceIndex, error) {
	// 1. 在绑定目标前先确认可以访问模型。实际输入发送前，出站 Gate 再进行同样的检查。
	if factory == nil || !c.auth.SpaceModelsEnabled() {
		return ctx, nil, ErrVectorUnavailable
	}
	binding, _, err := c.verify(ctx, nil)
	if err != nil {
		return ctx, nil, err
	}
	provider, err := c.auth.kbModelRuntime.Embedding(ctx, binding)
	if err != nil {
		return ctx, nil, err
	}
	ctx = WithAuditRequestID(ctx, c.requestID)
	ctx, _ = withEmbeddingUsageAudit(ctx, c.auth, nil, c.scope.Space, []string{c.scope.KB}, binding, c.active.ProfileHash, c.flow)
	index, err := factory.OpenVectorMaintenance(ctx, c.active.ShadowTarget, c.active.Profile, provider)
	if err != nil {
		return ctx, nil, err
	}
	if index == nil || index.Destination() != c.active.ShadowTarget || index.ProfileHash() != c.active.ProfileHash {
		return ctx, nil, ErrVectorUnavailable
	}
	return context.WithValue(ctx, vectorWriteCallKey{}, c), index, nil
}
