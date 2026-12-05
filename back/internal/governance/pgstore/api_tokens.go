package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"myai-knowledge/internal/governance"
)

// APITokens 按持有人读取管理视图，并将已到期但未撤销的记录显示为 expired。
func (s Store) APITokens(ctx context.Context, owner string, at time.Time) ([]governance.APIToken, error) {
	// 1. 按 owner_id 限定读取，SQL 只选择脱敏管理字段并即时计算过期状态。
	rows, err := s.DB.WithContext(ctx).Raw(`SELECT id,name,prefix,created_at,expires_at,last_used_at,
	    CASE WHEN status='active' AND expires_at IS NOT NULL AND expires_at<=? THEN 'expired' ELSE status END
	    FROM knowledge_api_tokens WHERE owner_id=? ORDER BY created_at DESC,id`, at.UTC(), owner).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]governance.APIToken, 0)
	// 2. 转换 nullable 时间为明确 JSON null 语义，拒绝扫描异常。
	for rows.Next() {
		var item governance.APIToken
		var expires, lastUsed sql.NullTime
		if err := rows.Scan(&item.ID, &item.Name, &item.Prefix, &item.CreatedAt, &expires, &lastUsed, &item.Status); err != nil {
			return nil, err
		}
		if expires.Valid {
			value := expires.Time.UTC()
			item.ExpiresAt = &value
		}
		if lastUsed.Valid {
			value := lastUsed.Time.UTC()
			item.LastUsedAt = &value
		}
		item.CreatedAt = item.CreatedAt.UTC()
		items = append(items, item)
	}
	return items, rows.Err()
}

// CreateAPIToken 在当前治理事务中持久化 Token 元数据和不可逆密钥摘要。
func (t txStore) CreateAPIToken(ctx context.Context, token governance.APIToken, owner string, digest []byte) error {
	// 1. 在调用方事务内写入摘要和最小元数据，不存储完整密钥。
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_api_tokens(id,owner_id,secret_digest,name,prefix,status,created_at,expires_at)
	    VALUES(?,?,?,?,?,'active',?,?)`, token.ID, owner, digest, token.Name, token.Prefix, token.CreatedAt.UTC(), token.ExpiresAt).Error
}

// RevokeAPIToken 限定持有人撤销活动 Token；重复撤销成功保持幂等。
func (t txStore) RevokeAPIToken(ctx context.Context, owner, id string, at time.Time) error {
	// 1. 先确认 Token 归属，阻止跨用户枚举并保持重复撤销幂等。
	var exists bool
	err := t.db.WithContext(ctx).Raw(`SELECT EXISTS (SELECT 1 FROM knowledge_api_tokens WHERE id=? AND owner_id=?)`, id, owner).Row().Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return governance.ErrNotFound
	}
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_api_tokens SET status='revoked',revoked_at=?
	    WHERE id=? AND owner_id=? AND status='active'`, at.UTC(), id, owner).Error
}

// RevokeUserAPITokens 在账号停用事务内撤销该账号的全部活动 API Token。
func (t txStore) RevokeUserAPITokens(ctx context.Context, owner string, at time.Time) error {
	// 1. 账号停用事务内批量撤销，不删除历史记录以保留审计线索。
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_api_tokens SET status='revoked',revoked_at=?
	    WHERE owner_id=? AND status='active'`, at.UTC(), owner).Error
}

// TouchAPIToken 记录成功认证时间；Token 不存在或已撤销时返回未认证错误。
func (s Store) TouchAPIToken(ctx context.Context, id string, at time.Time) error {
	// 1. 仅更新仍有效的 Token；撤销或过期竞争时认证失败而不是续期。
	result := s.DB.WithContext(ctx).Exec(`UPDATE knowledge_api_tokens SET last_used_at=? WHERE id=? AND status='active'
	    AND (expires_at IS NULL OR expires_at>?)`, at.UTC(), id, at.UTC())
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrUnauthenticated
	}
	return nil
}

// AuditAPIToken 在凭证元数据事务中记录脱敏操作，不写入密钥、摘要或名称正文。
func (t txStore) AuditAPIToken(ctx context.Context, actor, token, requestID, action string, changes map[string]any) error {
	// 1. 编码脱敏摘要并与 Token 元数据在同一事务提交。
	encoded, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	metadata := governance.AuditMetadataFromContext(ctx)
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_governance_audit
	    (actor_id,actor_ref,actor_type,actor_name,space_id,action,request_id,target_id,resource_type,ip,user_agent,changes)
	    VALUES(?,?,?,NULLIF(?,''),NULL,?,?,?,'api_token',NULLIF(?,'')::inet,NULLIF(?,''),?::jsonb)`,
		actor, actor, "user", "", action, requestID, token, metadata.IP, metadata.UserAgent, string(encoded)).Error
}
