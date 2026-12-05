package pgstore

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"gorm.io/gorm"
	"myai-knowledge/internal/governance"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Store struct{ DB *gorm.DB }

// RequireVectorProfile 校验已有向量库的活动 Profile 能由本次部署提供。perKB 表示具备每库向量运行能力。
func (s Store) RequireVectorProfile(ctx context.Context, profileHash string, perKB bool) error {
	var incompatible int64
	// 1. 无活动绑定时需要明确的部署 Profile；存在活动绑定时要求本实例具备完整配置。
	err := s.DB.WithContext(ctx).Raw(`SELECT count(*) FROM knowledge_bases k
	    LEFT JOIN knowledge_kb_embedding_settings s ON (s.space_id,s.kb_id)=(k.space_id,k.id)
	    LEFT JOIN knowledge_kb_embedding_rebuilds j ON j.id=s.active_rebuild_id
	    WHERE k.vector AND NOT COALESCE(CASE WHEN j.id IS NULL THEN k.vector_profile_hash=NULLIF(?,'')
	        ELSE ? AND j.status='completed' AND j.base_done AND j.shadow_target IS NOT NULL AND j.profile_hash=k.vector_profile_hash
	            AND (k.published_seq=0 OR j.shadow_target=k.vector_publication_target) END,false)`, profileHash, perKB).Row().Scan(&incompatible)
	if err != nil {
		return err
	}
	if incompatible > 0 {
		return governance.ErrVectorUnavailable
	}
	return nil
}

// scanner 读取一行的指定列；同时支持查询结果的当前行和单行查询。
type scanner interface {
	Scan(dest ...any) error
}

type txStore struct{ db *gorm.DB }

// Migrate 在 ctx 期限内按序为当前 Schema 执行未应用的治理 SQL，不修改既有入库表。
func (s Store) Migrate(ctx context.Context) error {
	// 1. 串行化 Schema 迁移并准备版本记录表。
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(739185927)`).Error; err != nil {
			return err
		}
		if err := tx.Exec(`CREATE TABLE IF NOT EXISTS knowledge_governance_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`).Error; err != nil {
			return err
		}
		entries, err := fs.ReadDir(migrations, "migrations")
		if err != nil {
			return err
		}
		// 2. 将 DDL 与对应迁移记录在同一事务提交。
		for _, entry := range entries {
			var applied bool
			if err := tx.Raw(`SELECT EXISTS (SELECT 1 FROM knowledge_governance_migrations WHERE version=?)`, entry.Name()).Row().Scan(&applied); err != nil {
				return err
			}
			if applied {
				continue
			}
			sql, err := migrations.ReadFile("migrations/" + entry.Name())
			if err != nil {
				return err
			}
			if err := tx.Exec(string(sql)).Error; err != nil {
				return fmt.Errorf("迁移 %s 失败: %w", entry.Name(), err)
			}
			if err := tx.Exec(`INSERT INTO knowledge_governance_migrations(version) VALUES(?)`, entry.Name()).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// InWrite 串行化短事务并向 fn 提供事务句柄；回调出错时回滚，不在回调内执行远程调用或密码哈希。
func (s Store) InWrite(ctx context.Context, fn func(governance.Tx) error) error {
	return s.write(ctx, func(tx txStore) error { return fn(tx) })
}

func (s Store) write(ctx context.Context, fn func(txStore) error) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 统一串行化邀请及账号角色变更，确保签发资格在事务内稳定。
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(739185928)`).Error; err != nil {
			return err
		}
		return fn(txStore{tx})
	})
}

func (s Store) FindAccount(ctx context.Context, email string) (governance.Account, error) {
	return txStore{s.DB}.FindAccount(ctx, email)
}

// Session 读取有效浏览器会话或管理 API Token 身份；API Token 最近使用时间在只读快照外原子触碰。
func (s Store) Session(ctx context.Context, digest []byte, now time.Time) (governance.Identity, error) {
	// 1. 在同一身份查询中匹配会话或 Token，确保用户状态和 Token 有效期共同生效。
	identity, err := txStore{s.DB}.Session(ctx, digest, now)
	if err != nil {
		return identity, err
	}
	// 2. Bearer Token 的最近使用时间由权威认证入口更新，不在只读检索事务中写入。
	if identity.AuthMethod == governance.AuthMethodAPIToken {
		if err := s.TouchAPIToken(ctx, identity.APITokenID, now); err != nil {
			return governance.Identity{}, err
		}
	}
	return identity, nil
}

func (s Store) EndSession(ctx context.Context, digest []byte) error {
	return s.write(ctx, func(tx txStore) error {
		return tx.db.WithContext(ctx).Exec(`DELETE FROM knowledge_sessions WHERE digest=?`, digest).Error
	})
}

func (s Store) Invite(ctx context.Context, digest []byte) (governance.Invite, error) {
	return txStore{s.DB}.Invite(ctx, digest)
}

func (s Store) ListSpaces(ctx context.Context, after, query string, limit int) ([]governance.AdminSpace, error) {
	rows, err := s.DB.WithContext(ctx).Raw(`SELECT s.id, s.name, s.description, s.status, s.created_at, s.updated_at,
	    (SELECT count(*) FROM knowledge_memberships m WHERE m.space_id=s.id),
	    (SELECT count(*) FROM knowledge_bases k WHERE k.space_id=s.id AND k.status<>'deleting'),
	    COALESCE(u.id::text,''), COALESCE(u.display_name,''), COALESCE(u.email,''),
	    COALESCE(i.id::text,''), COALESCE(i.email,''), COALESCE(i.expires_at, s.created_at)
	    FROM knowledge_spaces s
	    LEFT JOIN knowledge_memberships om ON om.space_id=s.id AND om.role='owner'
	    LEFT JOIN knowledge_accounts u ON u.id=om.user_id
	    LEFT JOIN knowledge_invitations i ON i.space_id=s.id AND i.status='pending' AND i.role='owner'
	    WHERE (NULLIF(?,'') IS NULL OR s.id > NULLIF(?,'')::uuid)
	      AND (strpos(lower(s.name), lower(?)) > 0 OR strpos(s.id::text, lower(?)) > 0)
	    ORDER BY s.id LIMIT ?`, after, after, query, query, limit).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]governance.AdminSpace, 0)
	for rows.Next() {
		var item governance.AdminSpace
		var owner governance.User
		var invite governance.Invite
		if err := rows.Scan(&item.ID, &item.Name, &item.Description, &item.Status, &item.CreatedAt, &item.UpdatedAt, &item.Members, &item.KBs,
			&owner.ID, &owner.DisplayName, &owner.Email, &invite.ID, &invite.Email, &invite.ExpiresAt); err != nil {
			return nil, err
		}
		if owner.ID != "" {
			item.Owner = &owner
		}
		if invite.ID != "" {
			item.Pending = &invite
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (t txStore) Bootstrap(ctx context.Context, a governance.Account) error {
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_accounts(id,email,display_name,password_hash,status,platform_role,created_at)
	    SELECT ?,?,?,?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM knowledge_accounts)`, a.ID, a.Email, a.DisplayName, a.PasswordHash, a.Status, a.Role, a.CreatedAt).Error
}

func (t txStore) FindAccount(ctx context.Context, email string) (governance.Account, error) {
	var a governance.Account
	err := t.db.WithContext(ctx).Raw(`SELECT id,email,display_name,status,platform_role,created_at,password_hash FROM knowledge_accounts WHERE email=?`, email).Row().
		Scan(&a.ID, &a.Email, &a.DisplayName, &a.Status, &a.Role, &a.CreatedAt, &a.PasswordHash)
	return a, notFound(err)
}

// Session 在当前读写视图中核验凭证摘要，并加载账号的活动空间成员关系。
func (t txStore) Session(ctx context.Context, digest []byte, now time.Time) (governance.Identity, error) {
	// 1. 只接受有效会话/Token 和 active 账号；通过独立列返回认证方式以限制敏感个人接口。
	var i governance.Identity
	var lastLogin sql.NullTime
	err := t.db.WithContext(ctx).Raw(`SELECT u.id,u.email,u.display_name,u.status,u.platform_role,u.created_at,u.last_login_at,
	    CASE WHEN s.digest IS NOT NULL THEN 'session' ELSE 'api_token' END,
	    COALESCE(a.id::text,''),COALESCE(a.name,'')
	    FROM knowledge_accounts u
	    LEFT JOIN knowledge_sessions s ON s.user_id=u.id AND s.digest=? AND s.expires_at>?
	        AND NOT EXISTS (SELECT 1 FROM knowledge_mcp_tokens mt WHERE mt.session_digest=s.digest)
	    LEFT JOIN knowledge_api_tokens a ON a.owner_id=u.id AND a.secret_digest=? AND a.status='active'
	        AND (a.expires_at IS NULL OR a.expires_at>?)
	    WHERE u.status='active' AND (s.digest IS NOT NULL OR a.id IS NOT NULL)`, digest, now, digest, now).Row().
		Scan(&i.User.ID, &i.User.Email, &i.User.DisplayName, &i.User.Status, &i.User.Role, &i.User.CreatedAt, &lastLogin,
			&i.AuthMethod, &i.APITokenID, &i.APITokenName)
	if errors.Is(err, sql.ErrNoRows) {
		return i, governance.ErrUnauthenticated
	}
	if err != nil {
		return i, err
	}
	if lastLogin.Valid {
		value := lastLogin.Time
		i.User.LastLoginAt = &value
	}
	// 2. 载入当前活动空间；后续每个业务用例仍按库权限和操作权限分别复核。
	rows, err := t.db.WithContext(ctx).Raw(`SELECT s.id,s.name,s.description,s.status,s.created_at,s.updated_at,m.role
	    FROM knowledge_memberships m JOIN knowledge_spaces s ON s.id=m.space_id
	    WHERE m.user_id=? AND s.status='active' ORDER BY m.joined_at DESC, s.id`, i.User.ID).Rows()
	if err != nil {
		return i, err
	}
	defer rows.Close()
	for rows.Next() {
		var m governance.Membership
		if err := rows.Scan(&m.Space.ID, &m.Space.Name, &m.Space.Description, &m.Space.Status, &m.Space.CreatedAt, &m.Space.UpdatedAt, &m.Role); err != nil {
			return i, err
		}
		i.Memberships = append(i.Memberships, m)
	}
	return i, rows.Err()
}

func (t txStore) CreateSession(ctx context.Context, user string, digest []byte, expiry time.Time) error {
	// 1. 写入新会话摘要前，限量清理已过期会话。
	if err := t.db.WithContext(ctx).Exec(`DELETE FROM knowledge_sessions WHERE digest IN
	    (SELECT digest FROM knowledge_sessions WHERE expires_at<=now() ORDER BY expires_at LIMIT 100)`).Error; err != nil {
		return err
	}
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_sessions(user_id,digest,expires_at) VALUES(?,?,?)`, user, digest, expiry).Error
}

func (t txStore) Space(ctx context.Context, id string) (governance.Space, error) {
	var a governance.Space
	err := t.db.WithContext(ctx).Raw(`SELECT id,name,description,status,created_at,updated_at FROM knowledge_spaces WHERE id=?`, id).Row().
		Scan(&a.ID, &a.Name, &a.Description, &a.Status, &a.CreatedAt, &a.UpdatedAt)
	return a, notFound(err)
}

func (t txStore) CreateSpace(ctx context.Context, s governance.Space) error {
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_spaces(id,name,description,status,created_at,updated_at) VALUES(?,?,?,?,?,?)`, s.ID, s.Name, s.Description, s.Status, s.CreatedAt, s.UpdatedAt).Error
}

func (t txStore) Supersede(ctx context.Context, id string) error {
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_invitations SET status='superseded' WHERE space_id=? AND status='pending' AND role='owner'`, id).Error
}

func (t txStore) CreateInvite(ctx context.Context, i governance.Invite, digest []byte) error {
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_invitations(id,digest,space_id,inviter_id,email,status,created_at,expires_at,role)
	    VALUES(?,?,?,?,?,?,?,?,?)`, i.ID, digest, i.Space.ID, i.Inviter.ID, i.Email, i.State, i.CreatedAt, i.ExpiresAt, i.Role).Error
}

const inviteSelect = `SELECT i.id,i.email,i.status,i.created_at,i.expires_at,i.role,i.revocation_reason,
	    s.id,s.name,s.description,s.status,s.created_at,s.updated_at,
	    u.id,u.display_name,u.status,u.platform_role,COALESCE(m.role,''),
	    EXISTS (SELECT 1 FROM knowledge_accounts target WHERE target.email=i.email)
	    FROM knowledge_invitations i JOIN knowledge_spaces s ON s.id=i.space_id
	    JOIN knowledge_accounts u ON u.id=i.inviter_id
	    LEFT JOIN knowledge_memberships m ON m.space_id=i.space_id AND m.user_id=i.inviter_id`

func scanInvite(row scanner) (governance.Invite, error) {
	var i governance.Invite
	err := row.Scan(&i.ID, &i.Email, &i.State, &i.CreatedAt, &i.ExpiresAt, &i.Role, &i.RevocationReason,
		&i.Space.ID, &i.Space.Name, &i.Space.Description, &i.Space.Status, &i.Space.CreatedAt, &i.Space.UpdatedAt,
		&i.Inviter.ID, &i.Inviter.DisplayName, &i.Inviter.Status, &i.Inviter.Role, &i.IssuerRole, &i.Existing)
	return i, notFound(err)
}

func (t txStore) Invite(ctx context.Context, digest []byte) (governance.Invite, error) {
	return scanInvite(t.db.WithContext(ctx).Raw(inviteSelect+` WHERE i.digest=?`, digest).Row())
}

func (t txStore) CreateAccount(ctx context.Context, a governance.Account) error {
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_accounts(id,email,display_name,password_hash,status,platform_role,created_at)
	    VALUES(?,?,?,?,?,?,?)`, a.ID, a.Email, a.DisplayName, a.PasswordHash, a.Status, a.Role, a.CreatedAt).Error
}

func (t txStore) Consume(ctx context.Context, invite governance.Invite, member governance.User) error {
	// 1. 只核销当前待接受且未过期的邀请。
	result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_invitations SET status='accepted',accepted_at=clock_timestamp()
	    WHERE id=? AND status='pending' AND expires_at>clock_timestamp()`, invite.ID)
	if err := result.Error; err != nil {
		return err
	}
	if result.RowsAffected != 1 {
		return governance.ErrInviteInvalid
	}
	// 2. 邀请只能新增成员关系，不能更改现有成员角色。
	result = t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_memberships(space_id,user_id,role,joined_at)
	    VALUES(?,?,?,clock_timestamp()) ON CONFLICT (space_id,user_id) DO NOTHING`, invite.Space.ID, member.ID, invite.Role)
	if err := result.Error; err != nil {
		return err
	}
	if result.RowsAffected != 1 {
		return governance.ErrAlreadyMember
	}
	if invite.Role != governance.Owner {
		return nil
	}
	// 3. 仅在首位 Owner 成功加入后激活待激活空间。
	result = t.db.WithContext(ctx).Exec(`UPDATE knowledge_spaces SET status='active',updated_at=clock_timestamp() WHERE id=? AND status='pending_owner'`, invite.Space.ID)
	if err := result.Error; err != nil {
		return err
	}
	if result.RowsAffected != 1 {
		return governance.ErrConflict
	}
	return nil
}

func (t txStore) Audit(ctx context.Context, action, actor, space, requestID string, target governance.AuditTarget) error {
	metadata := governance.AuditMetadataFromContext(ctx)
	ref, actorType, actorName := auditActor(metadata, actor)
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_governance_audit(action,actor_id,actor_ref,actor_type,actor_name,space_id,request_id,target_id,previous_role,new_role,resource_type,ip,user_agent)
	    VALUES(?,?,?,?,NULLIF(?,''),?,?,NULLIF(?,'')::uuid,NULLIF(?,''),NULLIF(?,''),?,NULLIF(?,'')::inet,NULLIF(?,''))`, action, actor, ref, actorType, actorName, space, requestID, target.ID, target.PreviousRole, target.NewRole, governance.AuditResourceType(action), metadata.IP, metadata.UserAgent).Error
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return governance.ErrNotFound
	}
	return err
}
