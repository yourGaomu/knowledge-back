package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"myai-knowledge/internal/governance"
)

const mcpTokenColumns = `t.id,t.space_id,t.name,t.prefix,t.kb_scope_mode,t.kb_ids,t.tools,t.rate_limit_per_minute,t.max_response_tokens,t.status,t.expires_at,t.last_used_at,t.created_at,t.updated_at,
    o.id,o.email,o.display_name,o.status,o.platform_role,o.created_at,c.id,c.email,c.display_name,c.status,c.platform_role,c.created_at`

const mcpTokenJoin = ` FROM knowledge_mcp_tokens t
    JOIN knowledge_accounts o ON o.id=t.owner_id
    JOIN knowledge_accounts c ON c.id=t.created_by`

func scanMCPToken(row scanner) (governance.MCPToken, error) {
	var token governance.MCPToken
	var mode string
	var kbIDs, tools []byte
	var expires, last sql.NullTime
	err := row.Scan(&token.ID, &token.SpaceID, &token.Name, &token.Prefix, &mode, &kbIDs, &tools, &token.RateLimitPerMinute, &token.MaxResponseTokens, &token.Status, &expires, &last, &token.CreatedAt, &token.UpdatedAt,
		&token.Owner.ID, &token.Owner.Email, &token.Owner.DisplayName, &token.Owner.Status, &token.Owner.Role, &token.Owner.CreatedAt,
		&token.CreatedBy.ID, &token.CreatedBy.Email, &token.CreatedBy.DisplayName, &token.CreatedBy.Status, &token.CreatedBy.Role, &token.CreatedBy.CreatedAt)
	if err != nil {
		return token, notFound(err)
	}
	token.Scope.Mode = mode
	if err := json.Unmarshal(kbIDs, &token.Scope.KBIDs); err != nil {
		return governance.MCPToken{}, err
	}
	if err := json.Unmarshal(tools, &token.Tools); err != nil {
		return governance.MCPToken{}, err
	}
	if expires.Valid {
		value := expires.Time.UTC()
		token.ExpiresAt = &value
	}
	if last.Valid {
		value := last.Time.UTC()
		token.LastUsedAt = &value
	}
	return token, nil
}

// MCPTokenByDigest 按摘要和校验时间返回当前有效的 MCP Token，用于 Streamable HTTP 认证。
func (s Store) MCPTokenByDigest(ctx context.Context, digest []byte, at time.Time) (governance.MCPToken, error) {
	return txStore{s.DB}.MCPTokenByDigest(ctx, digest, at)
}

// MCPTokenByDigest 在当前快照中校验凭证、账号和所属空间成员资格，失效时返回 ErrNotFound。
func (t txStore) MCPTokenByDigest(ctx context.Context, digest []byte, at time.Time) (governance.MCPToken, error) {
	// 1. 用同一查询确认凭证仍有效且签发人属于该活动空间。
	return scanMCPToken(t.db.WithContext(ctx).Raw(`SELECT `+mcpTokenColumns+mcpTokenJoin+`
	    JOIN knowledge_sessions se ON se.digest=t.session_digest AND se.user_id=t.owner_id
	    JOIN knowledge_memberships m ON m.space_id=t.space_id AND m.user_id=t.owner_id
	    JOIN knowledge_spaces sp ON sp.id=t.space_id
	    WHERE t.session_digest=? AND t.status='active' AND se.expires_at>? AND (t.expires_at IS NULL OR t.expires_at>?)
	      AND o.status='active' AND sp.status='active'`, digest, at, at).Row())
}

// MCPTokenByID 读取管理视图所需的 Token 元数据，不返回会话摘要。
func (s Store) MCPTokenByID(ctx context.Context, space, id string) (governance.MCPToken, error) {
	return scanMCPToken(s.DB.WithContext(ctx).Raw(`SELECT `+mcpTokenColumns+mcpTokenJoin+` WHERE t.space_id=? AND t.id=?`, space, id).Row())
}

// MCPTokenByID 在写事务内读取指定空间的 Token 管理信息。
func (t txStore) MCPTokenByID(ctx context.Context, space, id string) (governance.MCPToken, error) {
	return scanMCPToken(t.db.WithContext(ctx).Raw(`SELECT `+mcpTokenColumns+mcpTokenJoin+` WHERE t.space_id=? AND t.id=?`, space, id).Row())
}

// MCPTokens 按空间列出 Token；mine 为 true 时只返回当前签发人自己的记录。
func (s Store) MCPTokens(ctx context.Context, space, user string, mine bool) ([]governance.MCPToken, error) {
	q := `SELECT ` + mcpTokenColumns + mcpTokenJoin + ` WHERE t.space_id=?`
	args := []any{space}
	if mine {
		q += ` AND t.owner_id=?`
		args = append(args, user)
	}
	q += ` ORDER BY t.created_at DESC,t.id`
	rows, err := s.DB.WithContext(ctx).Raw(q, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]governance.MCPToken, 0)
	for rows.Next() {
		item, err := scanMCPToken(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func marshalMCPToken(token governance.MCPToken) (string, string, error) {
	kbIDs, err := json.Marshal(token.Scope.KBIDs)
	if err != nil {
		return "", "", err
	}
	tools, err := json.Marshal(token.Tools)
	if err != nil {
		return "", "", err
	}
	return string(kbIDs), string(tools), nil
}

func mcpSessionExpiry(token governance.MCPToken) time.Time {
	if token.ExpiresAt != nil {
		return token.ExpiresAt.UTC()
	}
	return time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC)
}

// CreateMCPToken 同一事务写入 Token 元数据及独立会话摘要。
func (t txStore) CreateMCPToken(ctx context.Context, token governance.MCPToken, digest []byte) error {
	kbIDs, tools, err := marshalMCPToken(token)
	if err != nil {
		return err
	}
	if err := t.CreateSession(ctx, token.Owner.ID, digest, mcpSessionExpiry(token)); err != nil {
		return err
	}
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_mcp_tokens(id,space_id,owner_id,created_by,session_digest,name,prefix,kb_scope_mode,kb_ids,tools,rate_limit_per_minute,max_response_tokens,status,expires_at,created_at,updated_at)
	    VALUES(?,?,?,?,?,?,?,?,?::jsonb,?::jsonb,?,?,?,?,?,?)`, token.ID, token.SpaceID, token.Owner.ID, token.CreatedBy.ID, digest, token.Name, token.Prefix, token.Scope.Mode, kbIDs, tools, token.RateLimitPerMinute, token.MaxResponseTokens, token.Status, token.ExpiresAt, token.CreatedAt, token.CreatedAt).Error
}

// UpdateMCPToken 修改不涉及密钥的声明与展示配置。
func (t txStore) UpdateMCPToken(ctx context.Context, token governance.MCPToken) error {
	kbIDs, tools, err := marshalMCPToken(token)
	if err != nil {
		return err
	}
	res := t.db.WithContext(ctx).Exec(`UPDATE knowledge_mcp_tokens SET name=?,kb_scope_mode=?,kb_ids=?::jsonb,tools=?::jsonb,rate_limit_per_minute=?,max_response_tokens=?,updated_at=? WHERE id=? AND space_id=? AND status='active'`, token.Name, token.Scope.Mode, kbIDs, tools, token.RateLimitPerMinute, token.MaxResponseTokens, token.UpdatedAt, token.ID, token.SpaceID)
	if res.Error == nil && res.RowsAffected != 1 {
		return governance.ErrNotFound
	}
	return res.Error
}

// RotateMCPToken 原子删除旧会话、创建新会话并更新 Token 摘要。
func (t txStore) RotateMCPToken(ctx context.Context, space, id string, digest []byte, token governance.MCPToken) error {
	var old []byte
	err := t.db.WithContext(ctx).Raw(`SELECT session_digest FROM knowledge_mcp_tokens WHERE space_id=? AND id=? AND status='active' FOR UPDATE`, space, id).Row().Scan(&old)
	if err != nil {
		return notFound(err)
	}
	if err := t.db.WithContext(ctx).Exec(`DELETE FROM knowledge_sessions WHERE digest=?`, old).Error; err != nil {
		return err
	}
	if err := t.CreateSession(ctx, token.Owner.ID, digest, mcpSessionExpiry(token)); err != nil {
		return err
	}
	res := t.db.WithContext(ctx).Exec(`UPDATE knowledge_mcp_tokens SET session_digest=?,prefix=?,expires_at=?,updated_at=? WHERE space_id=? AND id=? AND status='active'`, digest, token.Prefix, token.ExpiresAt, token.UpdatedAt, space, id)
	if res.Error == nil && res.RowsAffected != 1 {
		return governance.ErrNotFound
	}
	return res.Error
}

// RevokeMCPToken 吊销 Token 并删除其独立会话，重复吊销保持幂等。
func (t txStore) RevokeMCPToken(ctx context.Context, space, id string, at time.Time) error {
	var digest []byte
	err := t.db.WithContext(ctx).Raw(`SELECT session_digest FROM knowledge_mcp_tokens WHERE space_id=? AND id=? FOR UPDATE`, space, id).Row().Scan(&digest)
	if errors.Is(err, sql.ErrNoRows) {
		return governance.ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := t.db.WithContext(ctx).Exec(`DELETE FROM knowledge_sessions WHERE digest=?`, digest).Error; err != nil {
		return err
	}
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_mcp_tokens SET status='revoked',updated_at=? WHERE space_id=? AND id=? AND status<>'revoked'`, at, space, id).Error
}

// TouchMCPToken 只更新使用时间，失败由调用方记录并不影响本次读取结果。
func (t txStore) TouchMCPToken(ctx context.Context, id string, at time.Time) error {
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_mcp_tokens SET last_used_at=? WHERE id=? AND status='active'`, at, id).Error
}

// AuditMCPCall 将已核验的只读工具结果写入权威审计表，不记录请求或响应正文。
func (t txStore) AuditMCPCall(ctx context.Context, token governance.MCPToken, requestID, tool, kb, result, ip, userAgent string, details map[string]any) error {
	encoded, err := json.Marshal(details)
	if err != nil {
		return err
	}
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_governance_audit
	    (actor_id,actor_ref,actor_type,actor_name,space_id,kb_id,request_id,action,target_id,resource_type,result,ip,user_agent,changes)
	    VALUES(?,?,'mcp_token',?,?,NULLIF(?,'')::uuid,?,'mcp.tool_call',?,'mcp_token',?,NULLIF(?,'')::inet,NULLIF(?,'') ,?::jsonb)`,
		token.Owner.ID, token.ID, token.Name, token.SpaceID, kb, requestID, token.ID, result, ip, userAgent, string(encoded)).Error
}
