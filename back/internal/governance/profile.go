package governance

import (
	"context"
	"errors"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// UpdateProfile 修改当前登录账号的显示名称，并在同一事务内记录脱敏审计。
func (s *Service) UpdateProfile(ctx context.Context, secret, requestID string, in ProfileMutation) (Identity, error) {
	// 1. 校验名称并解析当前会话摘要；邮箱、平台角色和账号状态不接受个人接口修改。
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	if in.DisplayName == "" || !validText(in.DisplayName, 120) {
		return Identity{}, ErrValidation
	}
	digest, valid := digestSecret(secret)
	if !valid {
		return Identity{}, ErrUnauthenticated
	}

	// 2. 在治理事务内复核会话，再原子更新名称并记录不含名称正文的审计。
	err := s.store.InWrite(ctx, func(tx Tx) error {
		actor, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		if actor.AuthMethod != AuthMethodSession {
			return ErrForbidden
		}
		if actor.User.DisplayName == in.DisplayName {
			return nil
		}
		if err := tx.UpdateProfile(ctx, actor.User.ID, in.DisplayName); err != nil {
			return err
		}
		return tx.AuditAccount(ctx, actor.User.ID, actor.User.ID, requestID, map[string]any{"profile_changed": true})
	})
	if err != nil {
		return Identity{}, err
	}

	// 3. 以原会话重新读取权威账号和空间摘要，返回最新身份信息。
	return s.Identity(ctx, secret)
}

// ChangePassword 验证当前密码后修改凭证，保留当前会话并撤销其他设备的旧会话。
func (s *Service) ChangePassword(ctx context.Context, secret, requestID, currentPassword, newPassword string) error {
	// 1. 验证有效会话并在事务外读取密码摘要，避免 bcrypt 运算占用治理写锁。
	digest, valid := digestSecret(secret)
	if !valid {
		return ErrUnauthenticated
	}
	identity, err := s.Identity(ctx, secret)
	if err != nil {
		return err
	}
	if identity.AuthMethod != AuthMethodSession {
		return ErrForbidden
	}
	account, err := s.store.FindAccount(ctx, identity.User.Email)
	if err != nil {
		return err
	}
	if account.User.ID != identity.User.ID || account.User.Status != Active || len(currentPassword) > 72 ||
		bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte(currentPassword)) != nil {
		return ErrCurrentPassword
	}
	newHash, err := hashPassword(newPassword)
	if err != nil {
		return err
	}

	// 2. 在事务中重验会话和旧摘要，原子修改密码、撤销其他会话并记录脱敏审计。
	err = s.store.InWrite(ctx, func(tx Tx) error {
		actor, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		if actor.AuthMethod != AuthMethodSession || actor.User.ID != account.User.ID {
			return ErrUnauthenticated
		}
		current, err := tx.FindAccount(ctx, identity.User.Email)
		if errors.Is(err, ErrNotFound) || (err == nil && (current.User.ID != account.User.ID || current.User.Status != Active || current.PasswordHash != account.PasswordHash)) {
			return ErrCurrentPassword
		}
		if err != nil {
			return err
		}
		if err := tx.UpdatePassword(ctx, account.User.ID, account.PasswordHash, newHash); err != nil {
			return err
		}
		if err := tx.RevokeOtherSessions(ctx, account.User.ID, digest); err != nil {
			return err
		}
		return tx.AuditAccount(ctx, actor.User.ID, actor.User.ID, requestID, map[string]any{"password_changed": true})
	})
	return err
}
