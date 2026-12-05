package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"myai-knowledge/internal/governance"
)

// KBEmbeddingSettings 按空间和知识库 UUID 读取绑定及待执行任务。无配置时返回版本 1。
func (t txStore) KBEmbeddingSettings(ctx context.Context, scope governance.DocumentScope) (out governance.KBEmbeddingSettings, err error) {
	// 1. 读取同一事务内的权威指针，再按同一作用域读取两份绑定。
	var active, pending sql.NullString
	err = t.db.WithContext(ctx).Raw(`SELECT settings_version,active_rebuild_id::text,pending_rebuild_id::text
	    FROM knowledge_kb_embedding_settings WHERE space_id=? AND kb_id=?`, scope.Space, scope.KB).
		Row().Scan(&out.Version, &active, &pending)
	if errors.Is(err, sql.ErrNoRows) {
		return governance.KBEmbeddingSettings{Version: 1}, nil
	}
	if err != nil {
		return out, err
	}
	if active.Valid {
		out.Active, err = t.kbEmbeddingRebuild(ctx, scope, active.String)
		if err != nil {
			return out, err
		}
	}
	if pending.Valid {
		out.Pending, err = t.kbEmbeddingRebuild(ctx, scope, pending.String)
	}
	return out, err
}

func (t txStore) kbEmbeddingRebuild(ctx context.Context, scope governance.DocumentScope, id string) (*governance.KBEmbeddingRebuild, error) {
	var out governance.KBEmbeddingRebuild
	err := t.db.WithContext(ctx).Raw(`SELECT id,endpoint_id,endpoint_version,credential_id,model_id,
	    provider,model_version,dimensions,distance,normalization,preprocessing,profile_hash,status,requested_by,request_id,created_at,finished_at,
	    base_written,COALESCE(failure_code,''),COALESCE(shadow_target,'')
	    FROM knowledge_kb_embedding_rebuilds WHERE space_id=? AND kb_id=? AND id=?`, scope.Space, scope.KB, id).
		Row().Scan(&out.ID, &out.Binding.EndpointID, &out.Binding.EndpointVersion, &out.Binding.CredentialID, &out.Binding.ModelID,
		&out.Profile.Provider, &out.Profile.ModelVersion, &out.Profile.Dimensions, &out.Profile.Distance, &out.Profile.Normalization,
		&out.Profile.Preprocessing, &out.ProfileHash, &out.Status, &out.RequestedBy, &out.RequestID, &out.CreatedAt, &out.FinishedAt,
		&out.BaseWritten, &out.FailureCode, &out.ShadowTarget)
	if err != nil {
		return nil, notFound(err)
	}
	out.Profile.Model = out.Binding.ModelID
	out.Profile.Endpoint = out.Binding.EndpointID + ":" + strconv.Itoa(out.Binding.EndpointVersion)
	return &out, nil
}

// ReplaceKBEmbeddingPending 保存新请求或取消旧请求。入参为已授权作用域、同一事务读取的配置、可选新任务和权威时间。
// 返回错误时调用方必须回滚整个事务。活动绑定从不由此操作改动。
func (t txStore) ReplaceKBEmbeddingPending(ctx context.Context, scope governance.DocumentScope, current governance.KBEmbeddingSettings, next *governance.KBEmbeddingRebuild, at time.Time) error {
	db := t.db.WithContext(ctx)
	// 1. 保存不可变的目标模型身份。任务只存凭证引用，无外发内容和密钥。
	var nextID any
	if next != nil {
		b, p := next.Binding, next.Profile
		err := db.Exec(`INSERT INTO knowledge_kb_embedding_rebuilds(id,space_id,kb_id,endpoint_id,endpoint_version,credential_id,model_id,
		    provider,model_version,dimensions,distance,normalization,preprocessing,profile_hash,status,requested_by,request_id,created_at)
		    VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,'pending',?,?,?)`, next.ID, scope.Space, scope.KB, b.EndpointID, b.EndpointVersion, b.CredentialID,
			b.ModelID, p.Provider, p.ModelVersion, p.Dimensions, p.Distance, p.Normalization, p.Preprocessing, next.ProfileHash,
			next.RequestedBy, next.RequestID, next.CreatedAt).Error
		if err != nil {
			return err
		}
		nextID = next.ID
	}
	// 2. 校验配置版本，保持活动指针。任何冲突回滚这次写入及新任务。
	const insert = `INSERT INTO knowledge_kb_embedding_settings(space_id,kb_id,settings_version,pending_rebuild_id)
	    VALUES(?,?,2,?) ON CONFLICT(space_id,kb_id) DO NOTHING`
	const update = `UPDATE knowledge_kb_embedding_settings SET settings_version=settings_version+1,pending_rebuild_id=?
	    WHERE space_id=? AND kb_id=? AND settings_version=?`
	query, args := update, []any{nextID, scope.Space, scope.KB, current.Version}
	if current.Version == 1 {
		query, args = insert, []any{scope.Space, scope.KB, nextID}
	}
	result := db.Exec(query, args...)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrKBSettingsStale
	}
	// 3. 终结被替换的任务并清理它的待重放记录。失败任务保留原始终态。
	if current.Pending == nil {
		return nil
	}
	if current.Pending.Status != "failed" {
		result = db.Exec(`UPDATE knowledge_kb_embedding_rebuilds SET status='cancelled',finished_at=?,lease_id=NULL,lease_until=NULL
		    WHERE space_id=? AND kb_id=? AND id=? AND status IN ('pending','running','ready')`, at, scope.Space, scope.KB, current.Pending.ID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return governance.ErrKBSettingsStale
		}
	}
	return db.Exec(`DELETE FROM knowledge_kb_embedding_changes WHERE rebuild_id=?`, current.Pending.ID).Error
}
