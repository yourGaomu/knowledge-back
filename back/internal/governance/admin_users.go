package governance

import (
	"context"
	"strings"
)

// ListAdminUsers 仅允许平台管理员查看账号摘要，并按 UUID、邮箱/昵称及账号状态分页筛选。
func (s *Service) ListAdminUsers(ctx context.Context, secret, after, query, status string, limit int) ([]AdminUser, error) {
	// 1. 验证平台管理身份和游标筛选参数，防止把管理列表开放给空间成员。
	actor, err := s.Identity(ctx, secret)
	if err != nil {
		return nil, err
	}
	if actor.User.Role != PlatformAdmin {
		return nil, ErrForbidden
	}
	if !validCursor(after) || !validText(query, 120) || (status != "" && status != Active && status != "disabled") || limit < 1 || limit > 100 {
		return nil, ErrValidation
	}
	// 2. 由 PostgreSQL 提供稳定 UUID 游标分页及每个账号的空间成员摘要。
	return s.store.ListAdminUsers(ctx, after, strings.TrimSpace(query), status, limit+1)
}

// UpdateAdminUser 仅允许平台管理员启停账号或调整平台角色，并在同一事务内执行保护、撤权和审计。
func (s *Service) UpdateAdminUser(ctx context.Context, secret, requestID, userID string, in AdminUserMutation) (AdminUser, error) {
	var result AdminUser
	// 1. 验证目标 UUID、请求字段及必需变更，避免接受不可识别的生命周期状态。
	if userID == "" || !validCursor(userID) {
		return result, ErrNotFound
	}
	if in.Status == nil && in.PlatformRole == nil {
		return result, ErrValidation
	}
	if in.Status != nil && *in.Status != Active && *in.Status != "disabled" {
		return result, ErrValidation
	}
	if in.PlatformRole != nil && *in.PlatformRole != PlatformAdmin && *in.PlatformRole != "none" {
		return result, ErrValidation
	}
	digest, ok := digestSecret(secret)
	if !ok {
		return result, ErrUnauthenticated
	}

	// 2. 在治理事务锁内复核操作者、最后一位平台管理员和 Owner 交接约束。
	err := s.store.InWrite(ctx, func(tx Tx) error {
		identity, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		if identity.User.Role != PlatformAdmin {
			return ErrForbidden
		}
		target, err := tx.AccountByID(ctx, userID)
		if err != nil {
			return err
		}
		nextStatus, nextRole := target.Status, target.Role
		if in.Status != nil {
			nextStatus = *in.Status
		}
		if in.PlatformRole != nil {
			nextRole = *in.PlatformRole
		}
		if identity.User.ID == target.ID && nextStatus == "disabled" {
			return ErrForbidden
		}
		if target.Status == nextStatus && target.Role == nextRole {
			return nil
		}
		if target.Status == Active && target.Role == PlatformAdmin && (nextStatus != Active || nextRole != PlatformAdmin) {
			count, err := tx.ActivePlatformAdminCount(ctx)
			if err != nil {
				return err
			}
			if count <= 1 {
				return ErrLastPlatformAdmin
			}
		}
		if target.Status == Active && nextStatus == "disabled" {
			spaces, err := tx.ActiveOwnedSpaces(ctx, target.ID)
			if err != nil {
				return err
			}
			if len(spaces) > 0 {
				return OwnerTransferRequiredError{Spaces: spaces}
			}
		}

		// 3. 持久化状态后，停用账号会同事务撤销所有会话和待接受邀请。
		if err := tx.UpdateAccountState(ctx, target.ID, nextStatus, nextRole); err != nil {
			return err
		}
		if target.Status == Active && nextStatus == "disabled" {
			if err := tx.RevokeUserSessions(ctx, target.ID); err != nil {
				return err
			}
			if err := tx.RevokeUserAPITokens(ctx, target.ID, now()); err != nil {
				return err
			}
			if err := tx.RevokeUserMCPTokens(ctx, target.ID); err != nil {
				return err
			}
			if err := tx.RevokeUserInvites(ctx, target.ID); err != nil {
				return err
			}
		} else if target.Role == PlatformAdmin && nextRole != PlatformAdmin {
			if err := tx.RevokeOwnerInvites(ctx, target.ID); err != nil {
				return err
			}
		}
		changes := map[string]any{}
		if target.Status != nextStatus {
			changes["status_before"], changes["status_after"] = target.Status, nextStatus
		}
		if target.Role != nextRole {
			changes["platform_role_before"], changes["platform_role_after"] = target.Role, nextRole
		}
		return tx.AuditAccount(ctx, identity.User.ID, target.ID, requestID, changes)
	})
	if err != nil {
		return result, err
	}

	// 4. 返回更新后的账号及空间关系，不包含认证材料或会话令牌。
	items, err := s.store.ListAdminUsers(ctx, "", userID, "", 2)
	if err != nil {
		return result, err
	}
	for _, item := range items {
		if item.ID == userID {
			return item, nil
		}
	}
	return result, ErrNotFound
}

// InviteAdminUserToSpace 允许平台管理员向活动空间邀请 Admin、Editor 或 Viewer；不得通过此入口授予 Owner。
func (s *Service) InviteAdminUserToSpace(ctx context.Context, secret, requestID, spaceID, email, role string) (Invite, error) {
	var issued Invite
	// 1. 规范化目标邮箱并限制角色，确保平台邀请不能绕过严格单 Owner 制。
	if spaceID == "" || !validCursor(spaceID) {
		return issued, ErrNotFound
	}
	if !regularRole(role) {
		return issued, ErrValidation
	}
	canonical, err := canonicalEmail(email)
	if err != nil {
		return issued, err
	}
	digest, ok := digestSecret(secret)
	if !ok {
		return issued, ErrUnauthenticated
	}

	// 2. 在治理写事务内复核平台管理员、活动空间及目标邮箱现有成员/邀请状态。
	err = s.store.InWrite(ctx, func(tx Tx) error {
		identity, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		if identity.User.Role != PlatformAdmin {
			return ErrForbidden
		}
		space, err := tx.Space(ctx, spaceID)
		if err != nil {
			return err
		}
		if space.Status == PendingOwner {
			return ErrSpacePending
		}
		if space.Status != Active {
			return ErrConflict
		}
		if err := tx.PrepareMemberInvite(ctx, space.ID, canonical, now()); err != nil {
			return err
		}
		issued, err = newMemberInvite(ctx, tx, space, identity.User, canonical, role, requestID, "member.invite.platform_admin")
		return err
	})
	if err != nil {
		return Invite{}, err
	}
	return issued, nil
}
