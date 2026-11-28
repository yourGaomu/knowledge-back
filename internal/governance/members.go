package governance

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ListMembers authorizes an active member and returns up to limit+1 rows for cursor pagination.
func (s *Service) ListMembers(ctx context.Context, secret, space, cursor, query, role string, limit int) ([]Member, error) {
	if _, _, err := s.memberReader(ctx, secret, space); err != nil {
		return nil, err
	}
	if !validCursor(cursor) || !validText(query, 120) || (role != "" && role != Owner && !regularRole(role)) || limit < 1 || limit > 100 {
		return nil, ErrValidation
	}
	return s.store.ListMembers(ctx, space, cursor, strings.TrimSpace(query), role, limit+1)
}

// ChangeMemberRole applies a non-Owner role and returns the affected member after auditing the change.
func (s *Service) ChangeMemberRole(ctx context.Context, secret, space, user, role, requestID string) (Member, error) {
	if role != Owner && !regularRole(role) {
		return Member{}, ErrValidation
	}
	var result Member
	err := s.mutateMember(ctx, secret, space, user, role, requestID, &result)
	return result, err
}

// RemoveMember removes the target's space membership and revokes invitations they can no longer issue.
func (s *Service) RemoveMember(ctx context.Context, secret, space, user, requestID string) error {
	return s.mutateMember(ctx, secret, space, user, "", requestID, nil)
}

func (s *Service) mutateMember(ctx context.Context, secret, space, user, next, requestID string, result *Member) error {
	if user == "" || !validCursor(user) {
		return ErrNotFound
	}
	return s.memberWrite(ctx, secret, space, func(tx Tx, actor User, membership Membership) error {
		// 1. Check both target role and requested role under the write lock.
		target, err := tx.Member(ctx, space, user)
		if err != nil {
			return err
		}
		if target.Role == Owner || next == Owner {
			return ErrOwnerTransfer
		}
		if !canManageRole(membership.Role, target.Role) || (next != "" && !canManageRole(membership.Role, next)) {
			return ErrForbidden
		}
		if target.Role == next {
			*result = target
			return nil
		}
		// 2. Change membership, revoke now-invalid links, and record the actor and target atomically.
		action := "member.role_change"
		if next == "" {
			action = "member.remove"
			err = tx.DeleteMember(ctx, space, user)
		} else {
			err = tx.SetMemberRole(ctx, space, user, next)
		}
		if err != nil {
			return err
		}
		if err := revokeLostRoles(ctx, tx, space, user, next); err != nil {
			return err
		}
		if err := tx.Audit(ctx, action, actor.ID, space, requestID, AuditTarget{ID: user, PreviousRole: target.Role, NewRole: next}); err != nil {
			return err
		}
		if result != nil {
			target.Role = next
			*result = target
		}
		return nil
	})
}

// TransferOwnership atomically promotes an active member, demotes the current Owner, and returns both rows.
func (s *Service) TransferOwnership(ctx context.Context, secret, space, targetID, requestID string) (owner, previous Member, err error) {
	if targetID == "" || !validCursor(targetID) {
		return owner, previous, ErrValidation
	}
	err = s.memberWrite(ctx, secret, space, func(tx Tx, actor User, membership Membership) error {
		// 1. Only the current Owner may transfer to another active member of the same space.
		if membership.Role != Owner {
			return ErrForbidden
		}
		if actor.ID == targetID {
			return ErrValidation
		}
		target, err := tx.Member(ctx, space, targetID)
		if err != nil {
			return err
		}
		if target.User.Status != Active || !regularRole(target.Role) {
			return ErrNotFound
		}
		previous, err = tx.Member(ctx, space, actor.ID)
		if err != nil {
			return err
		}
		// 2. Demote first to satisfy the single-Owner index; both writes commit together.
		if err := tx.SetMemberRole(ctx, space, actor.ID, Admin); err != nil {
			return err
		}
		if err := tx.SetMemberRole(ctx, space, targetID, Owner); err != nil {
			return err
		}
		if err := revokeLostRoles(ctx, tx, space, actor.ID, Admin); err != nil {
			return err
		}
		if err := tx.Audit(ctx, "space.ownership_transfer", actor.ID, space, requestID, AuditTarget{ID: targetID, PreviousRole: target.Role, NewRole: Owner}); err != nil {
			return err
		}
		target.Role, previous.Role = Owner, Admin
		owner = target
		return nil
	})
	return owner, previous, err
}

// ListMemberInvites returns nonsecret management records for roles the actor may invite.
func (s *Service) ListMemberInvites(ctx context.Context, secret, space, status string) ([]Invite, error) {
	_, membership, err := s.memberReader(ctx, secret, space)
	if err != nil {
		return nil, err
	}
	roles := managedRoles(membership.Role)
	if len(roles) == 0 {
		return nil, ErrForbidden
	}
	if status != "" && status != "pending" && status != "accepted" && status != "revoked" && status != "expired" {
		return nil, ErrValidation
	}
	items, err := s.store.ListMemberInvites(ctx, space, roles)
	if err != nil {
		return nil, err
	}
	at := now()
	result := make([]Invite, 0, len(items))
	for _, i := range items {
		i.State = invitationState(i, at)
		if status == "" || i.State == status {
			result = append(result, i)
		}
	}
	return result, nil
}

// InviteMembers issues up to 50 links for one role. Invalid recipients receive item errors; storage failures roll back the batch.
func (s *Service) InviteMembers(ctx context.Context, secret, space, role, requestID string, emails []string) ([]InviteResult, error) {
	if len(emails) == 0 || len(emails) > 50 || (!regularRole(role) && role != Owner) {
		return nil, ErrValidation
	}
	results := make([]InviteResult, 0, len(emails))
	err := s.memberWrite(ctx, secret, space, func(tx Tx, actor User, membership Membership) error {
		// 1. Authorize the requested role before checking recipient data.
		if role == Owner {
			return ErrOwnerTransfer
		}
		if !canManageRole(membership.Role, role) {
			return ErrForbidden
		}
		for _, raw := range emails {
			email, err := canonicalEmail(raw)
			if err != nil {
				results = append(results, InviteResult{Email: raw, Err: err})
				continue
			}
			// 2. Reserve the mailbox in this space and issue one digest-backed link.
			err = tx.PrepareMemberInvite(ctx, space, email, now())
			if err == ErrInvitePending || err == ErrAlreadyMember {
				results = append(results, InviteResult{Email: email, Err: err})
				continue
			}
			if err != nil {
				return err
			}
			inv, err := newMemberInvite(ctx, tx, membership.Space, actor, email, role, requestID, "member.invite")
			if err != nil {
				return err
			}
			results = append(results, InviteResult{Email: email, Invite: inv})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// ReissueMemberInvite replaces a pending or expired link without changing the bound mailbox or role.
func (s *Service) ReissueMemberInvite(ctx context.Context, secret, space, id, requestID string) (Invite, error) {
	var issued Invite
	err := s.editInvite(ctx, secret, space, id, func(tx Tx, actor User, inv Invite) error {
		// 1. Retire the old link before issuing a new one; both changes roll back on failure.
		if err := tx.RetireMemberInvite(ctx, space, id, "superseded", ""); err != nil {
			return err
		}
		if err := tx.PrepareMemberInvite(ctx, space, inv.Email, now()); err != nil {
			return err
		}
		var err error
		issued, err = newMemberInvite(ctx, tx, inv.Space, actor, inv.Email, inv.Role, requestID, "member.invite.reissue")
		return err
	})
	if err != nil {
		return Invite{}, err
	}
	return issued, nil
}

// RevokeMemberInvite disables the pending link and records the operation. A repeat manual revocation is a no-op.
func (s *Service) RevokeMemberInvite(ctx context.Context, secret, space, id, requestID string) error {
	return s.editInvite(ctx, secret, space, id, func(tx Tx, actor User, inv Invite) error {
		if inv.State == "revoked" && inv.RevocationReason == "manual" {
			return nil
		}
		if err := tx.RetireMemberInvite(ctx, space, id, "revoked", "manual"); err != nil {
			return err
		}
		return tx.Audit(ctx, "member.invite.revoke", actor.ID, space, requestID, AuditTarget{ID: id, PreviousRole: inv.Role})
	})
}

func (s *Service) editInvite(ctx context.Context, secret, space, id string, fn func(Tx, User, Invite) error) error {
	if id == "" || !validCursor(id) {
		return ErrNotFound
	}
	return s.memberWrite(ctx, secret, space, func(tx Tx, actor User, membership Membership) error {
		inv, err := tx.MemberInvite(ctx, space, id)
		if err != nil {
			return err
		}
		if !canManageRole(membership.Role, inv.Role) {
			return ErrForbidden
		}
		return fn(tx, actor, inv)
	})
}

func newMemberInvite(ctx context.Context, tx Tx, space Space, actor User, email, role, requestID, action string) (Invite, error) {
	secret, err := newSecret()
	if err != nil {
		return Invite{}, err
	}
	digest, _ := digestSecret(secret)
	at := now()
	inv := Invite{ID: uuid.NewString(), Space: space, Inviter: actor, Role: role, Email: email, State: "pending", CreatedAt: at, ExpiresAt: at.Add(InviteTTL), Secret: secret}
	if err := tx.CreateInvite(ctx, inv, digest); err != nil {
		return Invite{}, err
	}
	if err := tx.Audit(ctx, action, actor.ID, space.ID, requestID, AuditTarget{ID: inv.ID, NewRole: role}); err != nil {
		return Invite{}, err
	}
	return inv, nil
}

func (s *Service) memberWrite(ctx context.Context, secret, space string, fn func(Tx, User, Membership) error) error {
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
		if len(managedRoles(membership.Role)) == 0 {
			return ErrForbidden
		}
		return fn(tx, identity.User, membership)
	})
}

func (s *Service) memberReader(ctx context.Context, secret, space string) (User, Membership, error) {
	identity, err := s.Identity(ctx, secret)
	if err != nil {
		return User{}, Membership{}, err
	}
	m, err := membershipFor(identity, space)
	return identity.User, m, err
}

func membershipFor(identity Identity, space string) (Membership, error) {
	for _, m := range identity.Memberships {
		if m.Space.ID == space {
			return m, nil
		}
	}
	return Membership{}, ErrNotFound
}

func managedRoles(role string) []string {
	switch role {
	case Owner:
		return []string{Admin, Editor, Viewer}
	case Admin:
		return []string{Editor, Viewer}
	default:
		return nil
	}
}

func regularRole(role string) bool { return role == Admin || role == Editor || role == Viewer }

func canManageRole(actor, target string) bool {
	return (actor == Owner && regularRole(target)) || (actor == Admin && (target == Editor || target == Viewer))
}

func revokeLostRoles(ctx context.Context, tx Tx, space, user, next string) error {
	if next == Owner {
		return nil
	}
	roles := []string{Admin, Editor, Viewer}
	if next == Admin {
		roles = []string{Admin}
	}
	return tx.RevokeIssuerInvites(ctx, space, user, roles)
}

func invitationState(i Invite, at time.Time) string {
	if i.State == "superseded" {
		return "revoked"
	}
	if i.State == "pending" && !at.Before(i.ExpiresAt) {
		return "expired"
	}
	return i.State
}
