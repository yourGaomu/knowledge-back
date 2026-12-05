package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/governance"
)

// ModelEgressPolicy 按空间读取当前批准策略；缺少记录代表关闭且没有授权。
func (t txStore) ModelEgressPolicy(ctx context.Context, space string) (governance.ModelEgressPolicy, error) {
	var policy governance.ModelEgressPolicy
	var grants []byte
	err := t.db.WithContext(ctx).Raw(`SELECT p.external_enabled,p.grants,p.version,u.id,u.display_name,p.updated_at
	    FROM knowledge_space_model_policies p JOIN knowledge_accounts u ON u.id=p.updated_by WHERE p.space_id=?`, space).
		Row().Scan(&policy.ExternalEnabled, &grants, &policy.Version, &policy.UpdatedBy.ID, &policy.UpdatedBy.DisplayName, &policy.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return governance.ModelEgressPolicy{Grants: []governance.ModelEgressGrant{}}, nil
	}
	if err != nil {
		return policy, err
	}
	return policy, json.Unmarshal(grants, &policy.Grants)
}

// SaveModelEgressPolicy 在治理事务内保存指定空间的完整策略与修订号。
func (t txStore) SaveModelEgressPolicy(ctx context.Context, space string, policy governance.ModelEgressPolicy) error {
	grants, err := json.Marshal(policy.Grants)
	if err != nil {
		return err
	}
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_space_model_policies(space_id,external_enabled,grants,version,updated_by,updated_at)
	    VALUES(?,?,?::jsonb,?,?,?) ON CONFLICT(space_id) DO UPDATE SET external_enabled=excluded.external_enabled,
	    grants=excluded.grants,version=excluded.version,updated_by=excluded.updated_by,updated_at=excluded.updated_at`,
		space, policy.ExternalEnabled, string(grants), policy.Version, policy.UpdatedBy.ID, policy.UpdatedAt).Error
}

const modelCredentialColumns = `c.id,c.space_id,c.endpoint_id,e.name,c.endpoint_version,c.revision,c.name,c.masked_key,c.status,
	c.last_verify,u.id,u.display_name,c.created_at,c.rotated_at,
	(SELECT count(*) FROM knowledge_model_credential_kb_bindings b WHERE b.space_id=c.space_id AND b.credential_id=c.id)`
const modelCredentialJoin = ` FROM knowledge_model_credentials c
	JOIN knowledge_model_endpoints e ON e.id=c.endpoint_id JOIN knowledge_accounts u ON u.id=c.created_by`

// ModelCredentials 按空间列出管理元数据，查询不读取密文列。
func (t txStore) ModelCredentials(ctx context.Context, space string) ([]governance.ModelCredential, error) {
	rows, err := t.db.WithContext(ctx).Raw(`SELECT `+modelCredentialColumns+modelCredentialJoin+
		` WHERE c.space_id=? ORDER BY (c.status='revoked'),c.created_at DESC,c.id LIMIT 300`, space).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	credentials := make([]governance.ModelCredential, 0)
	for rows.Next() {
		row, err := scanModelCredential(rows, false)
		if err != nil {
			return nil, err
		}
		credentials = append(credentials, row.ModelCredential)
	}
	return credentials, rows.Err()
}

// ActiveModelCredentialCount 返回本空间仍持有密文的凭证数，用于事务内额度检查。
func (t txStore) ActiveModelCredentialCount(ctx context.Context, space string) (int64, error) {
	var count int64
	err := t.db.WithContext(ctx).Raw(`SELECT count(*) FROM knowledge_model_credentials WHERE space_id=? AND status<>'revoked'`, space).Row().Scan(&count)
	return count, err
}

// ModelCredential 根据空间和凭证 UUID 读取记录。仅当前调用需要解包时选择密文列。
func (t txStore) ModelCredential(ctx context.Context, space, id string, withEnvelope bool) (governance.StoredModelCredential, error) {
	columns := modelCredentialColumns
	if withEnvelope {
		columns += ",c.envelope"
	}
	return scanModelCredential(t.db.WithContext(ctx).Raw(`SELECT `+columns+modelCredentialJoin+
		` WHERE c.space_id=? AND c.id=?`, space, id).Row(), withEnvelope)
}

func scanModelCredential(row scanner, withEnvelope bool) (item governance.StoredModelCredential, err error) {
	var lastVerify, envelope []byte
	fields := []any{&item.ID, &item.SpaceID, &item.EndpointID, &item.EndpointName, &item.EndpointVersion, &item.Revision,
		&item.Name, &item.MaskedKey, &item.Status, &lastVerify, &item.CreatedBy.ID, &item.CreatedBy.DisplayName, &item.CreatedAt, &item.RotatedAt, &item.BindingsCount}
	if withEnvelope {
		fields = append(fields, &envelope)
	}
	if err := row.Scan(fields...); err != nil {
		return item, notFound(err)
	}
	if len(lastVerify) != 0 {
		if err := json.Unmarshal(lastVerify, &item.LastVerify); err != nil {
			return item, err
		}
	}
	if len(envelope) != 0 {
		if err := json.Unmarshal(envelope, &item.Envelope); err != nil {
			return item, err
		}
	}
	return item, nil
}

// InsertModelCredential 在当前治理写事务中保存信封加密后的新凭证。
func (t txStore) InsertModelCredential(ctx context.Context, item governance.StoredModelCredential) error {
	envelope, result, err := modelCredentialJSON(item.Envelope, item.LastVerify)
	if err != nil {
		return err
	}
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_model_credentials
	    (id,space_id,endpoint_id,endpoint_version,revision,name,masked_key,envelope,status,last_verify,created_by,created_at)
	    VALUES(?,?,?,?,?,?,?,?::jsonb,?,?::jsonb,?,?)`, item.ID, item.SpaceID, item.EndpointID, item.EndpointVersion, item.Revision,
		item.Name, item.MaskedKey, envelope, item.Status, result, item.CreatedBy.ID, item.CreatedAt).Error
}

// UpdateModelCredential 原子更新当前凭证修订。修订过期时保留较新的凭证并返回冲突。
func (t txStore) UpdateModelCredential(ctx context.Context, item governance.StoredModelCredential, expectedRevision int64) error {
	envelope, verification, err := modelCredentialJSON(item.Envelope, item.LastVerify)
	if err != nil {
		return err
	}
	result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_model_credentials SET endpoint_version=?,revision=?,masked_key=?,envelope=?::jsonb,
	    status=?,last_verify=?::jsonb,rotated_at=? WHERE space_id=? AND id=? AND revision=?`, item.EndpointVersion,
		item.Revision, item.MaskedKey, envelope, item.Status, verification, item.RotatedAt, item.SpaceID, item.ID, expectedRevision)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrModelCredentialStale
	}
	return nil
}

func modelCredentialJSON(envelope *credentialcrypt.Envelope, verification *governance.CredentialCheck) (sql.NullString, sql.NullString, error) {
	secretJSON, err := json.Marshal(envelope)
	if err != nil {
		return sql.NullString{}, sql.NullString{}, err
	}
	verifyJSON, err := json.Marshal(verification)
	return sql.NullString{String: string(secretJSON), Valid: envelope != nil},
		sql.NullString{String: string(verifyJSON), Valid: verification != nil}, err
}

// AuditSpaceModel 通过统一审计记录策略或凭证动作，只保存用途、版本及稳定结果码。
func (t txStore) AuditSpaceModel(ctx context.Context, actor, space, requestID, action, target, result string, changes map[string]any) error {
	encoded, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	metadata := governance.AuditMetadataFromContext(ctx)
	ref, actorType, actorName := auditActor(metadata, actor)
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_governance_audit
	    (actor_id,actor_ref,actor_type,actor_name,space_id,action,request_id,target_id,resource_type,result,ip,user_agent,changes)
	    VALUES(?,?,?,NULLIF(?,''),?,?,?,?,?,?,NULLIF(?,'')::inet,NULLIF(?,''),?::jsonb)`,
		actor, ref, actorType, actorName, space, action, requestID, target, governance.AuditResourceType(action),
		result, metadata.IP, metadata.UserAgent, string(encoded)).Error
}
