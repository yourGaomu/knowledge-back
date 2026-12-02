package governance

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	MCPDefaultRateLimit      = 60
	MCPDefaultResponseTokens = 4096
	MCPMaxRateLimit          = 600
	MCPMaxResponseTokens     = 32768
	MCPMaxExpiryDays         = 3650
	MCPManagementScopeMine   = "mine"
	MCPManagementScopeAll    = "all"
	MCPTokenStatusActive     = "active"
	MCPTokenStatusRevoked    = "revoked"
	MCPTokenStatusExpired    = "expired"
)

var (
	ErrMCPTokenNotFound = errors.New("mcp_token_not_found")
	ErrMCPToolForbidden = errors.New("mcp_tool_forbidden")
)

// MCPCreateToken 校验当前成员权限并创建个人 MCP Token；明文密钥只在返回值中出现一次。
func (s *Service) MCPCreateToken(ctx context.Context, secret, space, requestID string, in MCPTokenMutation) (MCPTokenSecret, error) {
	var result MCPTokenSecret
	err := s.mcpWrite(ctx, secret, space, func(tx Tx, actor User, membership Membership) error {
		if err := validateMCPMutation(in, true); err != nil {
			return err
		}
		if err := validateMCPTokenScope(ctx, tx, space, actor, membership.Role, in.Scope); err != nil {
			return err
		}
		raw, err := newSecret()
		if err != nil {
			return err
		}
		digest, _ := digestSecret(raw)
		at := now()
		var expires *time.Time
		if in.ExpiresInDays != nil {
			value := at.Add(time.Duration(*in.ExpiresInDays) * 24 * time.Hour)
			expires = &value
		}
		token := MCPToken{ID: uuid.NewString(), SpaceID: space, Name: strings.TrimSpace(in.Name), Prefix: "mk_mcp_" + raw[:8], Scope: cloneMCPTokenScope(in.Scope), Tools: append([]string(nil), in.Tools...), RateLimitPerMinute: in.RateLimitPerMinute, MaxResponseTokens: in.MaxResponseTokens, Status: MCPTokenStatusActive, ExpiresAt: expires, Owner: actor, CreatedBy: actor, CreatedAt: at}
		if err := tx.CreateMCPToken(ctx, token, digest); err != nil {
			return err
		}
		if err := tx.Audit(ctx, "mcp.token.create", actor.ID, space, requestID, AuditTarget{ID: token.ID, NewRole: "personal_read_only"}); err != nil {
			return err
		}
		result = MCPTokenSecret{Token: token, Secret: raw}
		return nil
	})
	return result, err
}

// MCPListTokens 返回本人或管理员可见的 Token 管理信息，不返回摘要和完整密钥。
func (s *Service) MCPListTokens(ctx context.Context, secret, space, scope string) ([]MCPToken, error) {
	actor, membership, err := s.memberReader(ctx, secret, space)
	if err != nil {
		return nil, err
	}
	if scope == "" {
		scope = MCPManagementScopeMine
	}
	if scope != MCPManagementScopeMine && scope != MCPManagementScopeAll {
		return nil, ErrValidation
	}
	if scope == MCPManagementScopeAll && !kbManager(membership.Role) {
		return nil, ErrForbidden
	}
	return s.store.MCPTokens(ctx, space, actor.ID, scope == MCPManagementScopeMine)
}

// MCPUpdateToken 仅允许 Token 所有人修改声明范围、工具白名单和限流配置。
func (s *Service) MCPUpdateToken(ctx context.Context, secret, space, id, requestID string, in MCPTokenMutation) (MCPToken, error) {
	var result MCPToken
	err := s.mcpWrite(ctx, secret, space, func(tx Tx, actor User, membership Membership) error {
		if err := validateMCPMutation(in, false); err != nil {
			return err
		}
		current, err := tx.MCPTokenByID(ctx, space, id)
		if err != nil {
			return ErrNotFound
		}
		if subtle.ConstantTimeCompare([]byte(current.Owner.ID), []byte(actor.ID)) != 1 {
			return ErrForbidden
		}
		if err := validateMCPTokenScope(ctx, tx, space, actor, membership.Role, in.Scope); err != nil {
			return err
		}
		current.Name, current.Scope, current.Tools = strings.TrimSpace(in.Name), cloneMCPTokenScope(in.Scope), append([]string(nil), in.Tools...)
		current.RateLimitPerMinute, current.MaxResponseTokens = in.RateLimitPerMinute, in.MaxResponseTokens
		current.UpdatedAt = now()
		if err := tx.UpdateMCPToken(ctx, current); err != nil {
			return err
		}
		if err := tx.Audit(ctx, "mcp.token.update", actor.ID, space, requestID, AuditTarget{ID: id}); err != nil {
			return err
		}
		result = current
		return nil
	})
	return result, err
}

// MCPRotateToken 由本人执行，旧密钥在同一事务中立即失效。
func (s *Service) MCPRotateToken(ctx context.Context, secret, space, id, requestID string) (MCPTokenSecret, error) {
	var result MCPTokenSecret
	err := s.mcpWrite(ctx, secret, space, func(tx Tx, actor User, _ Membership) error {
		current, err := tx.MCPTokenByID(ctx, space, id)
		if err != nil || current.Owner.ID != actor.ID || current.Status != MCPTokenStatusActive {
			return ErrForbidden
		}
		raw, err := newSecret()
		if err != nil {
			return err
		}
		digest, _ := digestSecret(raw)
		current.Prefix = "mk_mcp_" + raw[:8]
		current.UpdatedAt = now()
		if err := tx.RotateMCPToken(ctx, space, id, digest, current); err != nil {
			return err
		}
		if err := tx.Audit(ctx, "mcp.token.rotate", actor.ID, space, requestID, AuditTarget{ID: id}); err != nil {
			return err
		}
		result = MCPTokenSecret{Token: current, Secret: raw}
		return nil
	})
	return result, err
}

// MCPRevokeToken 允许本人或空间 Owner/Admin 吊销 Token。
func (s *Service) MCPRevokeToken(ctx context.Context, secret, space, id, requestID string) (MCPToken, error) {
	var result MCPToken
	err := s.mcpWrite(ctx, secret, space, func(tx Tx, actor User, membership Membership) error {
		current, err := tx.MCPTokenByID(ctx, space, id)
		if err != nil {
			return ErrNotFound
		}
		if current.Owner.ID != actor.ID && !kbManager(membership.Role) {
			return ErrForbidden
		}
		if err := tx.RevokeMCPToken(ctx, space, id, now()); err != nil {
			return err
		}
		if err := tx.Audit(ctx, "mcp.token.revoke", actor.ID, space, requestID, AuditTarget{ID: id}); err != nil {
			return err
		}
		current.Status = MCPTokenStatusRevoked
		result = current
		return nil
	})
	return result, err
}

// ResolveMCPToken 验证 Bearer Token 与当前账号、空间成员关系，供 MCP 每次请求重复调用。
func (s *Service) ResolveMCPToken(ctx context.Context, secret string) (MCPToken, error) {
	digest, valid := digestSecret(secret)
	if !valid {
		return MCPToken{}, ErrUnauthenticated
	}
	token, err := s.store.MCPTokenByDigest(ctx, digest, now())
	if err != nil {
		return MCPToken{}, ErrUnauthenticated
	}
	identity, err := s.Identity(ctx, secret)
	if err != nil {
		return MCPToken{}, err
	}
	if _, err := membershipFor(identity, token.SpaceID); err != nil {
		return MCPToken{}, ErrForbidden
	}
	return token, nil
}

// TouchMCPToken 异步记录最近使用时间，失败不会改变本次已完成的授权结果。
func (s *Service) TouchMCPToken(ctx context.Context, id string) {
	_ = s.store.InWrite(ctx, func(tx Tx) error { return tx.TouchMCPToken(ctx, id, now()) })
}

func (s *Service) mcpWrite(ctx context.Context, secret, space string, fn func(Tx, User, Membership) error) error {
	digest, valid := digestSecret(secret)
	if !valid {
		return ErrUnauthenticated
	}
	return s.store.InWrite(ctx, func(tx Tx) error {
		identity, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		membership, err := membershipFor(identity, space)
		if err != nil {
			return err
		}
		return fn(tx, identity.User, membership)
	})
}

func validateMCPMutation(in MCPTokenMutation, creating bool) error {
	if !validText(strings.TrimSpace(in.Name), 100) || strings.TrimSpace(in.Name) == "" {
		return ErrValidation
	}
	if in.Scope.Mode != "all" && in.Scope.Mode != "selected" {
		return ErrValidation
	}
	if in.Scope.Mode == "selected" && len(in.Scope.KBIDs) == 0 {
		return ErrValidation
	}
	if len(in.Tools) == 0 || len(in.Tools) > len(MCPReadOnlyTools) {
		return ErrValidation
	}
	seen := make(map[string]bool, len(in.Tools))
	for _, tool := range in.Tools {
		if !isMCPReadOnlyTool(tool) || seen[tool] {
			return ErrValidation
		}
		seen[tool] = true
	}
	if in.RateLimitPerMinute == 0 {
		in.RateLimitPerMinute = MCPDefaultRateLimit
	}
	if in.MaxResponseTokens == 0 {
		in.MaxResponseTokens = MCPDefaultResponseTokens
	}
	if in.RateLimitPerMinute < 1 || in.RateLimitPerMinute > MCPMaxRateLimit || in.MaxResponseTokens < 256 || in.MaxResponseTokens > MCPMaxResponseTokens {
		return ErrValidation
	}
	if creating && in.ExpiresInDays != nil && (*in.ExpiresInDays < 1 || *in.ExpiresInDays > MCPMaxExpiryDays) {
		return ErrValidation
	}
	if !creating && in.ExpiresInDays != nil {
		return ErrValidation
	}
	return nil
}

func validateMCPTokenScope(ctx context.Context, r KBReader, space string, actor User, role string, scope MCPTokenScope) error {
	if scope.Mode == "all" {
		count, err := r.CountReadableKBs(ctx, space, actor.ID)
		if err != nil {
			return err
		}
		if count == 0 {
			return ErrForbidden
		}
		return nil
	}
	seen := make(map[string]bool, len(scope.KBIDs))
	for _, id := range scope.KBIDs {
		if !kbUUID(id) || seen[id] {
			return ErrValidation
		}
		seen[id] = true
		if _, err := scopedKB(ctx, r, space, id, actor.ID, role, false); err != nil {
			return ErrForbidden
		}
	}
	return nil
}

func isMCPReadOnlyTool(tool string) bool {
	for _, allowed := range MCPReadOnlyTools {
		if tool == allowed {
			return true
		}
	}
	return false
}

func cloneMCPTokenScope(scope MCPTokenScope) MCPTokenScope {
	return MCPTokenScope{Mode: scope.Mode, KBIDs: append([]string(nil), scope.KBIDs...)}
}
