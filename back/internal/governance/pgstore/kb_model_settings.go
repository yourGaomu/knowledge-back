package pgstore

import (
	"context"
	"database/sql"
	"errors"

	"myai-knowledge/internal/governance"
)

// KBRerankSettings 读取指定空间和库的权威设置，缺省返回关闭的版本 1。
func (t txStore) KBRerankSettings(ctx context.Context, space, kb string) (governance.KBRerankSettings, error) {
	var out governance.KBRerankSettings
	var endpoint, credential, model sql.NullString
	var version sql.NullInt64
	err := t.db.WithContext(ctx).Raw(`SELECT settings_version,enabled,endpoint_id::text,endpoint_version,credential_id::text,model_id,
	    candidate_limit,max_chars_per_candidate,timeout_ms FROM knowledge_kb_rerank_settings WHERE space_id=? AND kb_id=?`, space, kb).
		Row().Scan(&out.Version, &out.Enabled, &endpoint, &version, &credential, &model, &out.CandidateLimit, &out.MaxChars, &out.TimeoutMS)
	if errors.Is(err, sql.ErrNoRows) {
		return governance.DefaultKBRerankSettings(), nil
	}
	if err != nil {
		return out, err
	}
	if endpoint.Valid {
		out.Binding = &governance.KBModelBinding{EndpointID: endpoint.String, EndpointVersion: int(version.Int64),
			CredentialID: credential.String, ModelID: model.String}
	}
	return out, nil
}

// SaveKBRerankSettings 在短事务中以预期旧版本更新模型配置。
func (t txStore) SaveKBRerankSettings(ctx context.Context, space, kb string, settings governance.KBRerankSettings, expected int64) error {
	var endpoint, version, credential, model any
	if b := settings.Binding; b != nil {
		endpoint, version, credential, model = b.EndpointID, b.EndpointVersion, b.CredentialID, b.ModelID
	}
	result := t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_kb_rerank_settings(space_id,kb_id,settings_version,enabled,
	    endpoint_id,endpoint_version,credential_id,model_id,candidate_limit,max_chars_per_candidate,timeout_ms)
	    VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(space_id,kb_id) DO UPDATE SET settings_version=excluded.settings_version,
	    enabled=excluded.enabled,endpoint_id=excluded.endpoint_id,endpoint_version=excluded.endpoint_version,credential_id=excluded.credential_id,
	    model_id=excluded.model_id,candidate_limit=excluded.candidate_limit,max_chars_per_candidate=excluded.max_chars_per_candidate,
	    timeout_ms=excluded.timeout_ms WHERE knowledge_kb_rerank_settings.settings_version=?`,
		space, kb, settings.Version, settings.Enabled, endpoint, version, credential, model,
		settings.CandidateLimit, settings.MaxChars, settings.TimeoutMS, expected)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrKBSettingsStale
	}
	return nil
}

// CredentialBindingKBs 按当前空间与凭证返回有引用的知识库 UUID，不读取内容。
func (t txStore) CredentialBindingKBs(ctx context.Context, space, credential string) ([]string, error) {
	var ids []string
	query, args := `SELECT kb_id FROM knowledge_model_credential_kb_bindings WHERE space_id=? AND credential_id=? ORDER BY kb_id`, []any{space, credential}
	if space == "" {
		query, args = `SELECT kb_id FROM knowledge_model_credential_kb_bindings WHERE credential_id=? ORDER BY kb_id`, []any{credential}
	}
	err := t.db.WithContext(ctx).Raw(query, args...).Scan(&ids).Error
	return ids, err
}
