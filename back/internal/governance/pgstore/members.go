package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"myai-knowledge/internal/governance"
)

const memberSelect = `SELECT u.id,u.email,u.display_name,u.status,m.role,m.joined_at
    FROM knowledge_memberships m JOIN knowledge_accounts u ON u.id=m.user_id`

// ListMembers 读取指定空间中游标 after 之后匹配 query 和 role 的成员，最多返回 limit 条。
func (s Store) ListMembers(ctx context.Context, space, after, query, role string, limit int) ([]governance.Member, error) {
	rows, err := s.DB.WithContext(ctx).Raw(memberSelect+` WHERE m.space_id=?
	    AND (NULLIF(?,'') IS NULL OR u.id>NULLIF(?,'')::uuid)
	    AND (?='' OR strpos(lower(u.email),lower(?))>0 OR strpos(lower(u.display_name),lower(?))>0)
	    AND (?='' OR m.role=?) ORDER BY u.id LIMIT ?`, space, after, after, query, query, query, role, role, limit).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]governance.Member, 0)
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

func scanMember(row scanner) (governance.Member, error) {
	var m governance.Member
	err := row.Scan(&m.User.ID, &m.User.Email, &m.User.DisplayName, &m.User.Status, &m.Role, &m.JoinedAt)
	return m, notFound(err)
}

func (t txStore) Member(ctx context.Context, space, user string) (governance.Member, error) {
	return scanMember(t.db.WithContext(ctx).Raw(memberSelect+` WHERE m.space_id=? AND m.user_id=?`, space, user).Row())
}

func (t txStore) SetMemberRole(ctx context.Context, space, user, role string) error {
	result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_memberships SET role=? WHERE space_id=? AND user_id=?`, role, space, user)
	if result.Error == nil && result.RowsAffected != 1 {
		return governance.ErrNotFound
	}
	return result.Error
}

func (t txStore) DeleteMember(ctx context.Context, space, user string) error {
	result := t.db.WithContext(ctx).Exec(`DELETE FROM knowledge_memberships WHERE space_id=? AND user_id=?`, space, user)
	if result.Error == nil && result.RowsAffected != 1 {
		return governance.ErrNotFound
	}
	if result.Error != nil {
		return result.Error
	}
	// 1. 成员移除与其个人 MCP Token、独立会话在同一治理事务内撤销。
	if err := t.db.WithContext(ctx).Exec(`UPDATE knowledge_mcp_tokens SET status='revoked',updated_at=now() WHERE space_id=? AND owner_id=? AND status='active'`, space, user).Error; err != nil {
		return err
	}
	return t.db.WithContext(ctx).Exec(`DELETE FROM knowledge_sessions WHERE digest IN (SELECT session_digest FROM knowledge_mcp_tokens WHERE space_id=? AND owner_id=?)`, space, user).Error
}

func (t txStore) RevokeIssuerInvites(ctx context.Context, space, issuer string, roles []string) error {
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_invitations SET status='revoked',revocation_reason='issuer'
	    WHERE space_id=? AND inviter_id=? AND status='pending' AND expires_at>clock_timestamp() AND role IN ?`, space, issuer, roles).Error
}

// ListMemberInvites 按空间和可管理角色读取普通邀请，不返回令牌。
func (s Store) ListMemberInvites(ctx context.Context, space string, roles []string) ([]governance.Invite, error) {
	rows, err := s.DB.WithContext(ctx).Raw(inviteSelect+` WHERE i.space_id=? AND i.role<>'owner' AND i.role IN ?
	    ORDER BY i.created_at DESC,i.id`, space, roles).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]governance.Invite, 0)
	for rows.Next() {
		i, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, i)
	}
	return result, rows.Err()
}

func (t txStore) MemberInvite(ctx context.Context, space, id string) (governance.Invite, error) {
	return scanInvite(t.db.WithContext(ctx).Raw(inviteSelect+` WHERE i.space_id=? AND i.id=? AND i.role<>'owner'`, space, id).Row())
}

func (t txStore) RetireMemberInvite(ctx context.Context, space, id, state, reason string) error {
	result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_invitations SET status=?,revocation_reason=?
	    WHERE space_id=? AND id=? AND role<>'owner' AND status='pending'`, state, reason, space, id)
	if result.Error == nil && result.RowsAffected != 1 {
		return governance.ErrConflict
	}
	return result.Error
}

func (t txStore) PrepareMemberInvite(ctx context.Context, space, email string, at time.Time) error {
	// 1. 已有成员不能通过普通邀请更改角色。
	var member bool
	if err := t.db.WithContext(ctx).Raw(`SELECT EXISTS(SELECT 1 FROM knowledge_memberships m JOIN knowledge_accounts u ON u.id=m.user_id
	    WHERE m.space_id=? AND u.email=?)`, space, email).Row().Scan(&member); err != nil {
		return err
	}
	if member {
		return governance.ErrAlreadyMember
	}
	// 2. 保留有效待接受邀请，已过期时先结束旧记录再签发新邀请。
	var id string
	var expires time.Time
	err := t.db.WithContext(ctx).Raw(`SELECT id,expires_at FROM knowledge_invitations
	    WHERE space_id=? AND email=? AND status='pending' AND role<>'owner'`, space, email).Row().Scan(&id, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if at.Before(expires) {
		return governance.ErrInvitePending
	}
	return t.RetireMemberInvite(ctx, space, id, "superseded", "")
}
