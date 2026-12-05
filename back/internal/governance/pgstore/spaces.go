package pgstore

import (
	"context"
	"encoding/json"

	"myai-knowledge/internal/governance"
)

// UpdateSpace 在事务内更新空间管理字段；空间不存在时返回 not_found。
func (t txStore) UpdateSpace(ctx context.Context, space governance.Space) error {
	// 1. 以空间 UUID 作为范围条件，原子写入状态及更新时间。
	result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_spaces
	    SET name=?,description=?,status=?,updated_at=? WHERE id=?`,
		space.Name, space.Description, space.Status, space.UpdatedAt, space.ID)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrNotFound
	}
	return nil
}

// HasActiveOwner 检查空间 Owner 成员和账号均有效，供归档空间恢复前调用。
func (t txStore) HasActiveOwner(ctx context.Context, space string) (bool, error) {
	// 1. 以 PostgreSQL 权威成员和账号状态判断，不依赖前端缓存或索引投影。
	var exists bool
	err := t.db.WithContext(ctx).Raw(`SELECT EXISTS (
	    SELECT 1 FROM knowledge_memberships m
	    JOIN knowledge_accounts u ON u.id=m.user_id
	    WHERE m.space_id=? AND m.role='owner' AND u.status='active'
	)`, space).Scan(&exists).Error
	return exists, err
}

// AuditSpace 在治理事务中记录空间管理变更摘要，不保存描述正文。
func (t txStore) AuditSpace(ctx context.Context, actor, space, requestID string, changes map[string]any) error {
	// 1. 将字段变化编码为 JSON，并与空间更新在同一事务提交。
	encoded, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	metadata := governance.AuditMetadataFromContext(ctx)
	ref, actorType, actorName := auditActor(metadata, actor)
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_governance_audit
	    (actor_id,actor_ref,actor_type,actor_name,space_id,action,request_id,target_id,resource_type,ip,user_agent,changes)
	    VALUES(?,?,?,NULLIF(?,''),?,'space.update',?,?, 'space',NULLIF(?,'')::inet,NULLIF(?,''),?::jsonb)`, actor, ref, actorType, actorName, space, requestID, space, metadata.IP, metadata.UserAgent, string(encoded)).Error
}
