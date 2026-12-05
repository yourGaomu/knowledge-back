package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"myai-knowledge/internal/governance"
)

// ListAdminUsers 按 UUID 游标读取账号和空间成员摘要，不返回密码摘要或会话信息。
func (s Store) ListAdminUsers(ctx context.Context, after, query, status string, limit int) ([]governance.AdminUser, error) {
	// 1. 在一个查询快照中收集分页账号、最近登录时间和全部空间角色。
	rows, err := s.DB.WithContext(ctx).Raw(`SELECT u.id,u.email,u.display_name,u.status,u.platform_role,u.created_at,u.last_login_at,
	    COALESCE(json_agg(json_build_object('space_id',s.id,'space_name',s.name,'role',m.role) ORDER BY s.id)
	        FILTER (WHERE m.space_id IS NOT NULL),'[]'::json)::text
	    FROM knowledge_accounts u
	    LEFT JOIN knowledge_memberships m ON m.user_id=u.id
	    LEFT JOIN knowledge_spaces s ON s.id=m.space_id
	    WHERE (NULLIF(?,'') IS NULL OR u.id>NULLIF(?,'')::uuid)
	      AND (?='' OR strpos(lower(u.email),lower(?))>0 OR strpos(lower(u.display_name),lower(?))>0 OR strpos(u.id::text,lower(?))>0)
	      AND (?='' OR u.status=?)
	    GROUP BY u.id
	    ORDER BY u.id LIMIT ?`, after, after, query, query, query, query, status, status, limit).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]governance.AdminUser, 0)
	for rows.Next() {
		var item governance.AdminUser
		var lastLogin sql.NullTime
		var memberships string
		if err := rows.Scan(&item.ID, &item.Email, &item.DisplayName, &item.Status, &item.Role, &item.CreatedAt, &lastLogin, &memberships); err != nil {
			return nil, err
		}
		if lastLogin.Valid {
			value := lastLogin.Time
			item.LastLoginAt = &value
		}
		if err := json.Unmarshal([]byte(memberships), &item.Spaces); err != nil {
			return nil, err
		}
		if item.Spaces == nil {
			item.Spaces = []governance.AdminUserSpace{}
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// AccountByID 在治理写事务中读取账号公开字段；账号不存在时返回 not_found。
func (t txStore) AccountByID(ctx context.Context, id string) (governance.User, error) {
	// 1. 通过 UUID 精确匹配目标账号，扫描可空的最近登录时间。
	var user governance.User
	var lastLogin sql.NullTime
	err := t.db.WithContext(ctx).Raw(`SELECT id,email,display_name,status,platform_role,created_at,last_login_at
	    FROM knowledge_accounts WHERE id=?`, id).Row().Scan(&user.ID, &user.Email, &user.DisplayName, &user.Status, &user.Role, &user.CreatedAt, &lastLogin)
	if lastLogin.Valid {
		value := lastLogin.Time
		user.LastLoginAt = &value
	}
	return user, notFound(err)
}

// ActivePlatformAdminCount 统计启用状态的实例级平台管理员账号。
func (t txStore) ActivePlatformAdminCount(ctx context.Context) (int, error) {
	// 1. 在治理写锁内读取权威账号状态，供最后一位管理员保护使用。
	var count int
	err := t.db.WithContext(ctx).Raw(`SELECT count(*) FROM knowledge_accounts WHERE status='active' AND platform_role='platform_admin'`).Row().Scan(&count)
	return count, err
}

// ActiveOwnedSpaces 返回目标账号持有 Owner 且空间处于活动状态的空间引用。
func (t txStore) ActiveOwnedSpaces(ctx context.Context, user string) ([]governance.SpaceRef, error) {
	// 1. 仅列出停用后会形成无有效 Owner 的活动空间。
	rows, err := t.db.WithContext(ctx).Raw(`SELECT s.id,s.name FROM knowledge_spaces s
	    JOIN knowledge_memberships m ON m.space_id=s.id
	    JOIN knowledge_accounts u ON u.id=m.user_id
	    WHERE m.user_id=? AND m.role='owner' AND s.status='active' AND u.status='active'
	    ORDER BY s.id`, user).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	spaces := make([]governance.SpaceRef, 0)
	for rows.Next() {
		var space governance.SpaceRef
		if err := rows.Scan(&space.ID, &space.Name); err != nil {
			return nil, err
		}
		spaces = append(spaces, space)
	}
	return spaces, rows.Err()
}

// UpdateAccountState 更新账号状态及平台角色，由应用层保证管理员数量和空间交接约束。
func (t txStore) UpdateAccountState(ctx context.Context, user, status, role string) error {
	// 1. 精确更新目标账号；未命中时保持 not_found，不报告成功。
	result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_accounts SET status=?,platform_role=? WHERE id=?`, status, role, user)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrNotFound
	}
	return nil
}

// RevokeUserSessions 删除账号全部网页会话，使已登录客户端立即失效。
func (t txStore) RevokeUserSessions(ctx context.Context, user string) error {
	// 1. 通过账号 UUID 删除关联的不可逆会话摘要。
	return t.db.WithContext(ctx).Exec(`DELETE FROM knowledge_sessions WHERE user_id=?`, user).Error
}

// RevokeUserMCPTokens 吊销账号签发的所有活动 MCP Token，并删除对应的独立会话摘要。
func (t txStore) RevokeUserMCPTokens(ctx context.Context, user string) error {
	// 1. 在一个事务中标记凭证失效并移除可直接认证的 Token 摘要。
	if err := t.db.WithContext(ctx).Exec(`UPDATE knowledge_mcp_tokens SET status='revoked',updated_at=now()
	    WHERE owner_id=? AND status='active'`, user).Error; err != nil {
		return err
	}
	return t.db.WithContext(ctx).Exec(`DELETE FROM knowledge_sessions WHERE digest IN
	    (SELECT session_digest FROM knowledge_mcp_tokens WHERE owner_id=?)`, user).Error
}

// RevokeUserInvites 撤销账号签发的所有待接受邀请，保留历史记录供审计。
func (t txStore) RevokeUserInvites(ctx context.Context, user string) error {
	// 1. 将账号停用后无法负责的所有邀请标记为签发人失权。
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_invitations SET status='revoked',revocation_reason='issuer'
	    WHERE inviter_id=? AND status='pending'`, user).Error
}

// RevokeOwnerInvites 撤销账号签发的待接受首位 Owner 邀请。
func (t txStore) RevokeOwnerInvites(ctx context.Context, user string) error {
	// 1. 仅撤销依赖平台管理员资格的初始 Owner 邀请，不影响其仍可管理的空间邀请。
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_invitations SET status='revoked',revocation_reason='issuer'
	    WHERE inviter_id=? AND role='owner' AND status='pending'`, user).Error
}

// UpdateLastLogin 记录成功认证时间，调用方需与会话创建一同提交。
func (t txStore) UpdateLastLogin(ctx context.Context, user string, at time.Time) error {
	// 1. 更新时间仅在认证事务成功时持久化。
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_accounts SET last_login_at=? WHERE id=?`, at, user).Error
}

// UpdateProfile 更新当前账号的显示名称，不接收邮箱、平台角色或账号状态字段。
func (t txStore) UpdateProfile(ctx context.Context, user, displayName string) error {
	// 1. 按账号 UUID 更新单一资料字段；未命中时返回 not_found，不伪报成功。
	result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_accounts SET display_name=? WHERE id=?`, displayName, user)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrNotFound
	}
	return nil
}

// UpdatePassword 使用旧密码摘要作为并发条件，避免并行改密覆盖较新的凭证。
func (t txStore) UpdatePassword(ctx context.Context, user, expectedHash, newHash string) error {
	// 1. 比较后原子更新密码摘要；零行更新表示密码已被并发更改。
	result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_accounts SET password_hash=? WHERE id=? AND password_hash=?`, newHash, user, expectedHash)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrCurrentPassword
	}
	return nil
}

// RevokeOtherSessions 保留当前会话并删除该账号的其他会话摘要。
func (t txStore) RevokeOtherSessions(ctx context.Context, user string, keepDigest []byte) error {
	// 1. 密码变更后立即使其他网页登录失效；MCP Token 是独立机器凭证，不随网页登录退出。
	return t.db.WithContext(ctx).Exec(`DELETE FROM knowledge_sessions s WHERE s.user_id=? AND s.digest<>?
	    AND NOT EXISTS (SELECT 1 FROM knowledge_mcp_tokens t WHERE t.session_digest=s.digest AND t.status='active'
	      AND (t.expires_at IS NULL OR t.expires_at>now()))`, user, keepDigest).Error
}

// AuditAccount 在平台审计中记录账号权限变更摘要，不关联知识内容空间。
func (t txStore) AuditAccount(ctx context.Context, actor, target, requestID string, changes map[string]any) error {
	// 1. 编码字段级状态差异，并在账号更新事务内写入审计记录。
	encoded, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	metadata := governance.AuditMetadataFromContext(ctx)
	ref, actorType, actorName := auditActor(metadata, actor)
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_governance_audit
	    (actor_id,actor_ref,actor_type,actor_name,space_id,action,request_id,target_id,resource_type,ip,user_agent,changes)
	    VALUES(?,?,?,NULLIF(?,''),NULL,'account.update',?,?, 'account',NULLIF(?,'')::inet,NULLIF(?,''),?::jsonb)`, actor, ref, actorType, actorName, requestID, target, metadata.IP, metadata.UserAgent, string(encoded)).Error
}
