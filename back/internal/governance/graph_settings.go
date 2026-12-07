package governance

import (
	"context"
	"strings"

	"myai-knowledge/internal/modelruntime"
)

// KBGraphSettings 是知识库的图谱抽取设置；首次配置前版本为 1。
type KBGraphSettings struct {
	Version int64           `json:"version"` // 乐观并发版本，保存后递增。
	Enabled bool            `json:"enabled"` // 是否从有效切片抽取证据。
	Binding *KBModelBinding `json:"binding"` // 已选端点版本、凭证、模型，禁用时为空。
}

// KBGraphSettingsReader 提供同一治理快照中的图谱设置查询。
type KBGraphSettingsReader interface {
	// KBGraphSettings 按空间和库 UUID 返回设置；缺省返回关闭的版本 1。
	KBGraphSettings(context.Context, DocumentScope) (KBGraphSettings, error)
}

// KBGraphSettingsWriter 保存设置并调度已发布来源的追补或清理。
type KBGraphSettingsWriter interface {
	// SaveKBGraphSettings 按空间、库和预期版本保存；过期时返回 ErrKBSettingsStale。
	SaveKBGraphSettings(context.Context, DocumentScope, KBGraphSettings, int64) error
}

// KBGraphSettings 接收浏览器会话和库范围，返回 Owner/Admin 可管理且可读的库的设置。
func (s *Service) KBGraphSettings(ctx context.Context, secret string, scope DocumentScope) (out KBGraphSettings, err error) {
	err = s.readSpaceModels(ctx, secret, scope.Space, func(r KBReader, actor User) error {
		if _, err := scopedKB(ctx, r, scope.Space, scope.KB, actor.ID, Viewer, false); err != nil {
			return err
		}
		out, err = r.KBGraphSettings(ctx, scope)
		return err
	})
	return
}

// UpdateKBGraphSettings 接收浏览器会话、库范围、请求 UUID 和预期版本，返回已保存的设置。
// 只有能读取目标库的 Owner/Admin 可修改。授权变更、图谱追补和审计在同一事务提交。
func (s *Service) UpdateKBGraphSettings(ctx context.Context, secret string, scope DocumentScope, requestID string, expected int64, input KBGraphSettings) (out KBGraphSettings, err error) {
	if expected < 1 || input.Enabled != (input.Binding != nil) {
		return out, ErrValidation
	}
	err = s.writeSpaceModels(ctx, secret, scope.Space, func(tx Tx, actor User) error {
		// 1. 确认库当前可管理和读取，再检查预期设置版本。
		kb, err := scopedKB(ctx, tx, scope.Space, scope.KB, actor.ID, Viewer, false)
		if err != nil {
			return err
		}
		if kb.Status != Active || (input.Enabled && !kb.Channels.BM25) {
			return ErrValidation
		}
		prior, err := tx.KBGraphSettings(ctx, scope)
		if err != nil {
			return err
		}
		if prior.Version != expected {
			return ErrKBSettingsStale
		}
		// 2. 绑定同空间的批准模型，在启用前验证当前图谱外发授权。
		if input.Binding != nil {
			binding := *input.Binding
			binding.EndpointID, binding.CredentialID = strings.ToLower(binding.EndpointID), strings.ToLower(binding.CredentialID)
			if !validKBModelBinding(binding) {
				return ErrValidation
			}
			if err := lockKBModelCredential(ctx, tx, scope.Space, binding.CredentialID); err != nil {
				return err
			}
			if _, _, err := resolveKBModel(ctx, tx, scope.Space, binding, string(modelruntime.Graph), true, false); err != nil {
				return err
			}
			input.Binding = &binding
		}
		if (prior.Binding == nil && input.Binding == nil) || (prior.Binding != nil && input.Binding != nil && *prior.Binding == *input.Binding) {
			out = prior
			return nil
		}
		// 3. 设置与既有来源的重投、审计一并提交。
		input.Version = expected + 1
		if err := tx.SaveKBGraphSettings(ctx, scope, input, expected); err != nil {
			return err
		}
		out = input
		return tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, requestID, "kb.graph.update", scope.KB,
			map[string]any{"version": out.Version, "enabled": out.Enabled})
	})
	return
}

// RetryGraph 将当前生效版本的失败图谱任务重新排队，沿用已确认的切片游标。
// 入参为浏览器会话、空间和库、版本与请求 UUID；出参为更新后的版本状态或权限/状态错误。
func (s *DocumentService) RetryGraph(ctx context.Context, secret string, scope DocumentScope, versionID, requestID string) (out DocumentVersion, err error) {
	if !kbUUID(versionID) {
		return out, ErrNotFound
	}
	err = s.write(ctx, secret, scope, false, func(tx Tx, actor User) error {
		// 1. 读取当前作用域的版本，只允许重试仍生效且已经失败的抽取。
		version, err := tx.DocumentVersion(ctx, scope, versionID)
		if err != nil {
			return err
		}
		if version.GraphStatus != "failed" {
			return ErrDocumentState
		}
		// 1.1 先复核当前凭证与外发授权，防止错误配置重新进入自动重试。
		settings, err := tx.KBGraphSettings(ctx, scope)
		if err != nil {
			return err
		}
		if !settings.Enabled || settings.Binding == nil {
			return ErrDocumentState
		}
		if _, _, err := resolveKBModel(ctx, tx, scope.Space, *settings.Binding, string(modelruntime.Graph), true, false); err != nil {
			return err
		}
		count, err := tx.ResumeGraphProjection(ctx, scope, version.ID)
		if err != nil {
			return err
		}
		if count == 0 {
			return ErrDocumentState
		}
		// 2. 返回准确的当前状态，并在重排事务中记录操作。
		out, err = tx.DocumentVersion(ctx, scope, version.ID)
		if err != nil {
			return err
		}
		return tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, requestID, "doc.graph.retry", version.ID,
			map[string]any{"resumed_tasks": count})
	})
	return
}
