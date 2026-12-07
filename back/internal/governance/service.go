package governance

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/modelruntime"
)

const (
	InviteTTL         = 72 * time.Hour
	SessionTTL        = 12 * time.Hour
	MinPasswordLength = 10
	PasswordClasses   = 3
)

type Service struct {
	store             Store
	dummy             []byte
	vectorProfileHash string                 // 当前部署唯一批准的 Embedding Profile 摘要；空值表示向量能力关闭。
	credentialVault   *credentialcrypt.Vault // Go 进程持有的可选版本化密钥环。
	probeRuntime      *modelruntime.Runtime  // 在整个实例内共享的合成模型探测预算。
	kbModelRuntime    *modelruntime.Runtime  // 知识库正文调用共享的出站预算和动态授权。
	graphModelTimeout time.Duration          // 模型调用时限，同时用于计算图谱任务和租约时限。
}

// NewService wires the governance store and prepares a dummy verifier for unknown-account logins.
func NewService(store Store) (*Service, error) {
	return NewServiceWithVectorProfile(store, "")
}

// NewServiceWithVectorProfile 使用部署期唯一向量 Profile 初始化治理服务；空值保持向量能力关闭。
func NewServiceWithVectorProfile(store Store, profileHash string, vaults ...*credentialcrypt.Vault) (*Service, error) {
	var vault *credentialcrypt.Vault
	if len(vaults) > 0 {
		vault = vaults[0]
	}
	return NewServiceWithGraphTimeout(store, profileHash, vault, modelprovider.DefaultGraphTimeout)
}

// NewServiceWithGraphTimeout 接收存储、向量 Profile、可选密钥环和图谱时限，返回装配好的治理服务。
func NewServiceWithGraphTimeout(store Store, profileHash string, vault *credentialcrypt.Vault, graphTimeout time.Duration) (*Service, error) {
	// 1. 校验完整 SHA-256 身份，拒绝把维度或任意请求文本当作 Profile 标识。
	if profileHash != "" {
		decoded, err := hex.DecodeString(profileHash)
		if err != nil || len(decoded) != sha256.Size || strings.ToLower(profileHash) != profileHash {
			return nil, ErrValidation
		}
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("no applicable account"), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	service := &Service{store: store, dummy: dummy, vectorProfileHash: profileHash, credentialVault: vault, graphModelTimeout: graphTimeout}
	if service.credentialVault != nil {
		service.probeRuntime, err = modelruntime.NewWithGraphTimeout(credentialProbeGate{}, graphTimeout)
		if err != nil {
			return nil, err
		}
		service.kbModelRuntime, err = modelruntime.NewWithGraphTimeout(kbModelGate{}, graphTimeout)
		if err != nil {
			return nil, err
		}
	}
	return service, nil
}

// Bootstrap provisions only the first account; later calls cannot replace it or change its password.
func (s *Service) Bootstrap(ctx context.Context, email, password string) error {
	// 1. Validate the provisioned mailbox and hash the password outside the transaction.
	email, err := canonicalEmail(email)
	if err != nil {
		return err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	// 2. Recheck emptiness in the serialized write transaction.
	return s.store.InWrite(ctx, func(tx Tx) error {
		return tx.Bootstrap(ctx, Account{User: User{ID: uuid.NewString(), Email: email, DisplayName: "Platform Admin", Status: Active, Role: PlatformAdmin, CreatedAt: now()}, PasswordHash: hash})
	})
}

// Login validates email and password and returns a new session identity. Invalid credentials have one error code.
func (s *Service) Login(ctx context.Context, email, password string) (Identity, error) {
	// 1. Use the same verifier cost for nonexistent and known mailboxes.
	email, validationErr := canonicalEmail(email)
	var account Account
	err := ErrNotFound
	if validationErr == nil {
		account, err = s.store.FindAccount(ctx, email)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return Identity{}, err
		}
	}
	hash := s.dummy
	if err == nil {
		hash = []byte(account.PasswordHash)
	}
	if len(password) > 72 || bcrypt.CompareHashAndPassword(hash, []byte(password)) != nil || err != nil || account.Status != Active {
		return Identity{}, ErrCredentials
	}
	// 2. Insert a session only if the credential and account are still current.
	secret, err := newSecret()
	if err != nil {
		return Identity{}, err
	}
	digest, _ := digestSecret(secret)
	err = s.store.InWrite(ctx, func(tx Tx) error {
		current, err := tx.FindAccount(ctx, email)
		if errors.Is(err, ErrNotFound) || (err == nil && (current.ID != account.ID || current.Status != Active || current.PasswordHash != account.PasswordHash)) {
			return ErrCredentials
		}
		if err != nil {
			return err
		}
		at := now()
		if err := tx.CreateSession(ctx, account.ID, digest, at.Add(SessionTTL)); err != nil {
			return err
		}
		return tx.UpdateLastLogin(ctx, account.ID, at)
	})
	if err != nil {
		return Identity{}, err
	}
	return s.Identity(ctx, secret)
}

// Identity 依据浏览器会话或个人管理 API Token 的秘密读取当前有效账号及活动空间授权。
func (s *Service) Identity(ctx context.Context, secret string) (Identity, error) {
	digest, valid := digestSecret(secret)
	if !valid {
		return Identity{}, ErrUnauthenticated
	}
	identity, err := s.store.Session(ctx, digest, now())
	if err == nil {
		identity.Secret = secret
	}
	return identity, err
}

// Logout invalidates the supplied session secret; repeated calls do not restore it.
func (s *Service) Logout(ctx context.Context, secret string) error {
	if digest, valid := digestSecret(secret); valid {
		return s.store.EndSession(ctx, digest)
	}
	return nil
}

// ListSpaces returns the administration view using UUID keyset pagination, after authorizing the actor.
func (s *Service) ListSpaces(ctx context.Context, secret, after, query string, limit int) ([]AdminSpace, error) {
	actor, err := s.Identity(ctx, secret)
	if err != nil {
		return nil, err
	}
	if actor.User.Role != PlatformAdmin {
		return nil, ErrForbidden
	}
	if !validCursor(after) || limit < 1 || limit > 100 || !validText(query, 120) {
		return nil, ErrValidation
	}
	return s.store.ListSpaces(ctx, after, strings.TrimSpace(query), limit+1)
}

// UpdateAdminSpace 仅允许平台管理员修改空间资料及归档状态；恢复空间时要求保有有效 Owner。
func (s *Service) UpdateAdminSpace(ctx context.Context, secret, requestID, spaceID string, in SpaceMutation) (AdminSpace, error) {
	var result AdminSpace
	// 1. 在进入事务前校验路径、PATCH 字段格式及至少一个变更字段。
	if spaceID == "" || !validCursor(spaceID) {
		return result, ErrNotFound
	}
	if in.Name == nil && in.Description == nil && in.Status == nil {
		return result, ErrValidation
	}
	if in.Name != nil {
		*in.Name = strings.TrimSpace(*in.Name)
		if *in.Name == "" || !validText(*in.Name, 120) {
			return result, ErrValidation
		}
	}
	if in.Description != nil {
		*in.Description = strings.TrimSpace(*in.Description)
		if !validText(*in.Description, 1000) {
			return result, ErrValidation
		}
	}
	if in.Status != nil && *in.Status != Active && *in.Status != "archived" {
		return result, ErrValidation
	}
	digest, ok := digestSecret(secret)
	if !ok {
		return result, ErrUnauthenticated
	}

	// 2. 在治理写事务内复核平台权限，锁定空间并检查有效 Owner 后更新。
	err := s.store.InWrite(ctx, func(tx Tx) error {
		actor, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		if actor.User.Role != PlatformAdmin {
			return ErrForbidden
		}
		space, err := tx.Space(ctx, spaceID)
		if err != nil {
			return err
		}
		before := space
		if in.Name != nil {
			space.Name = *in.Name
		}
		if in.Description != nil {
			space.Description = *in.Description
		}
		if in.Status != nil {
			if space.Status == PendingOwner {
				return ErrSpacePending
			}
			if *in.Status == Active && space.Status == "archived" {
				owned, err := tx.HasActiveOwner(ctx, space.ID)
				if err != nil {
					return err
				}
				if !owned {
					return ErrOwnerTransfer
				}
			}
			space.Status = *in.Status
		}
		if space.Name == before.Name && space.Description == before.Description && space.Status == before.Status {
			return nil
		}
		space.UpdatedAt = now()
		if err := tx.UpdateSpace(ctx, space); err != nil {
			return err
		}
		changes := map[string]any{"name_changed": space.Name != before.Name, "description_changed": space.Description != before.Description}
		if space.Status != before.Status {
			changes["status_before"], changes["status_after"] = before.Status, space.Status
		}
		if err := tx.AuditSpace(ctx, actor.User.ID, space.ID, requestID, changes); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	// 3. 返回更新后的平台管理摘要，不泄露邀请令牌或空间内容。
	spaces, err := s.store.ListSpaces(ctx, "", spaceID, 2)
	if err != nil {
		return result, err
	}
	for _, item := range spaces {
		if item.ID == spaceID {
			return item, nil
		}
	}
	return result, ErrNotFound
}

// CreateSpace returns a pending space and a one-time invite for the target mailbox.
func (s *Service) CreateSpace(ctx context.Context, secret, requestID, name, description, email string) (Invite, error) {
	name, description = strings.TrimSpace(name), strings.TrimSpace(description)
	if name == "" || !validText(name, 120) || !validText(description, 1000) {
		return Invite{}, ErrValidation
	}
	return s.issue(ctx, secret, requestID, Space{ID: uuid.NewString(), Name: name, Description: description, Status: PendingOwner}, email, false)
}

// Reissue replaces an unaccepted initial invite while the space is still pending.
func (s *Service) Reissue(ctx context.Context, secret, requestID, spaceID, email string) (Invite, error) {
	if spaceID == "" || !validCursor(spaceID) {
		return Invite{}, ErrNotFound
	}
	return s.issue(ctx, secret, requestID, Space{ID: spaceID}, email, true)
}

func (s *Service) issue(ctx context.Context, secret, requestID string, space Space, email string, replace bool) (Invite, error) {
	// 1. Validate the session shape and target address; generate a separate invitation secret.
	actorDigest, valid := digestSecret(secret)
	if !valid {
		return Invite{}, ErrUnauthenticated
	}
	email, err := canonicalEmail(email)
	if err != nil {
		return Invite{}, err
	}
	inviteSecret, err := newSecret()
	if err != nil {
		return Invite{}, err
	}
	digest, _ := digestSecret(inviteSecret)
	var invite Invite
	// 2. Authorize and persist the space, invitation, and audit as one write.
	err = s.store.InWrite(ctx, func(tx Tx) error {
		at := now()
		actor, err := tx.Session(ctx, actorDigest, at)
		if err != nil {
			return err
		}
		if actor.User.Role != PlatformAdmin {
			return ErrForbidden
		}
		action := "space.create"
		if replace {
			// 2.1. Retire the previous link before issuing its replacement.
			space, err = tx.Space(ctx, space.ID)
			if err != nil {
				return err
			}
			if space.Status != PendingOwner {
				return ErrConflict
			}
			if err := tx.Supersede(ctx, space.ID); err != nil {
				return err
			}
			action = "space.owner_invitation.reissue"
		} else {
			space.CreatedAt, space.UpdatedAt = at, at
			if err := tx.CreateSpace(ctx, space); err != nil {
				return err
			}
		}
		invite = Invite{ID: uuid.NewString(), Space: space, Inviter: actor.User, Role: Owner, Email: email, State: "pending", CreatedAt: at, ExpiresAt: at.Add(InviteTTL), Secret: inviteSecret}
		if err := tx.CreateInvite(ctx, invite, digest); err != nil {
			return err
		}
		return tx.Audit(ctx, action, actor.User.ID, space.ID, requestID, AuditTarget{ID: invite.ID, NewRole: Owner})
	})
	if err != nil {
		return Invite{}, err
	}
	return invite, nil
}

// Invitation checks the link and returns display metadata without echoing the secret.
func (s *Service) Invitation(ctx context.Context, secret string) (Invite, error) {
	digest, valid := digestSecret(secret)
	if !valid {
		return Invite{}, ErrInviteInvalid
	}
	return checkInvite(s.store.Invite(ctx, digest))
}

// Accept consumes the link and joins the account to the invited space, activating it only for an initial Owner invite.
// Existing accounts must already be signed into the matching mailbox. New accounts use the mailbox-delivered link.
func (s *Service) Accept(ctx context.Context, secret, session, requestID, displayName, password string) (Identity, error) {
	// 1. Preflight the invitation and compute the new account verifier outside the write lock.
	preview, err := s.Invitation(ctx, secret)
	if err != nil {
		return Identity{}, err
	}
	inviteDigest, _ := digestSecret(secret)
	var newAccount Account
	resultSecret := session
	if !preview.Existing {
		displayName = strings.TrimSpace(displayName)
		if displayName == "" || !validText(displayName, 120) {
			return Identity{}, ErrValidation
		}
		hash, err := hashPassword(password)
		if err != nil {
			return Identity{}, err
		}
		newAccount = Account{User: User{ID: uuid.NewString(), Email: preview.Email, DisplayName: displayName, Status: Active, Role: "none", CreatedAt: now()}, PasswordHash: hash}
		resultSecret, err = newSecret()
		if err != nil {
			return Identity{}, err
		}
	}
	// 2. Recheck the invitation and claimant before committing all lifecycle changes.
	err = s.store.InWrite(ctx, func(tx Tx) error {
		inv, err := checkInvite(tx.Invite(ctx, inviteDigest))
		if err != nil {
			return err
		}
		var member User
		if inv.Existing {
			// 2.1. Never let an invitation replace an existing account's password.
			digest, valid := digestSecret(session)
			if !valid || resultSecret != session {
				return ErrEmailMismatch
			}
			identity, err := tx.Session(ctx, digest, now())
			if errors.Is(err, ErrUnauthenticated) || (err == nil && identity.User.Email != inv.Email) {
				return ErrEmailMismatch
			}
			if err != nil {
				return err
			}
			if identity.AuthMethod != AuthMethodSession {
				return ErrEmailMismatch
			}
			member = identity.User
		} else {
			if newAccount.Email != inv.Email {
				return ErrConflict
			}
			if err := tx.CreateAccount(ctx, newAccount); err != nil {
				return err
			}
			member = newAccount.User
			// 2.2. 新账号通过已验证邀请立即建立登录会话，将这次自动登录记入最近登录时间。
			at := now()
			digest, _ := digestSecret(resultSecret)
			if err := tx.CreateSession(ctx, member.ID, digest, at.Add(SessionTTL)); err != nil {
				return err
			}
			if err := tx.UpdateLastLogin(ctx, member.ID, at); err != nil {
				return err
			}
		}
		// 2.3. 将加入空间、核销邀请和审计放在同一事务；重放时会观察到已核销状态。
		if err := tx.Consume(ctx, inv, member); err != nil {
			return err
		}
		action := "space.member_invitation.accept"
		if inv.Role == Owner {
			action = "space.owner_invitation.accept"
		}
		return tx.Audit(ctx, action, member.ID, inv.Space.ID, requestID, AuditTarget{ID: inv.ID, NewRole: inv.Role})
	})
	if err != nil {
		return Identity{}, err
	}
	return s.Identity(ctx, resultSecret)
}

// SpaceForMember returns only active spaces already scoped by the current session.
func (s *Service) SpaceForMember(ctx context.Context, secret, id string) (Space, error) {
	identity, err := s.Identity(ctx, secret)
	if err != nil {
		return Space{}, err
	}
	for _, member := range identity.Memberships {
		if member.Space.ID == id {
			return member.Space, nil
		}
	}
	return Space{}, ErrNotFound
}

func checkInvite(inv Invite, err error) (Invite, error) {
	if errors.Is(err, ErrNotFound) {
		return Invite{}, ErrInviteInvalid
	}
	if err != nil {
		return Invite{}, err
	}
	if !now().Before(inv.ExpiresAt) {
		return Invite{}, ErrInviteInvalid
	}
	if inv.State == "revoked" && (inv.RevocationReason == "issuer" || (inv.Role == Owner && inv.RevocationReason == "")) {
		return Invite{}, ErrInviteReissue
	}
	if inv.State != "pending" {
		return Invite{}, ErrInviteInvalid
	}
	if inv.Role == Owner {
		if inv.Space.Status != PendingOwner {
			return Invite{}, ErrInviteInvalid
		}
		if inv.Inviter.Status != Active || inv.Inviter.Role != PlatformAdmin {
			return Invite{}, ErrInviteReissue
		}
	} else {
		if inv.Space.Status != Active {
			return Invite{}, ErrInviteInvalid
		}
		platformAdminInvite := inv.Inviter.Role == PlatformAdmin && regularRole(inv.Role)
		if inv.Inviter.Status != Active || (!platformAdminInvite && !canManageRole(inv.IssuerRole, inv.Role)) {
			return Invite{}, ErrInviteReissue
		}
	}
	return inv, nil
}

func canonicalEmail(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	addr, err := mail.ParseAddress(value)
	if len(value) > 254 || err != nil || addr.Address != value || strings.ContainsAny(value, "<>\r\n") {
		return "", ErrValidation
	}
	return value, nil
}

func hashPassword(password string) (string, error) {
	if len(password) > 72 || utf8.RuneCountInString(password) < MinPasswordLength {
		return "", ErrPassword
	}
	var lower, upper, digit, other int
	for _, char := range password {
		switch {
		case unicode.IsLower(char):
			lower = 1
		case unicode.IsUpper(char):
			upper = 1
		case unicode.IsDigit(char):
			digit = 1
		default:
			other = 1
		}
	}
	if lower+upper+digit+other < PasswordClasses {
		return "", ErrPassword
	}
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(b), err
}

func validText(s string, maxLen int) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= maxLen
}

func validCursor(s string) bool { return s == "" || uuid.Validate(s) == nil }

func newSecret() (string, error) {
	var b [32]byte
	_, err := rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:]), err
}

func digestSecret(secret string) ([]byte, bool) {
	encoded := secret
	if len(secret) == len(apiTokenSecretPrefix)+base64.RawURLEncoding.EncodedLen(32) && strings.HasPrefix(secret, apiTokenSecretPrefix) {
		encoded = strings.TrimPrefix(secret, apiTokenSecretPrefix)
	}
	if len(encoded) != base64.RawURLEncoding.EncodedLen(32) {
		return nil, false
	}
	if b, err := base64.RawURLEncoding.Strict().DecodeString(encoded); err != nil || len(b) != 32 {
		return nil, false
	}
	digest := sha256.Sum256([]byte(secret))
	return digest[:], true
}

// CSRFToken derives the write token from the session secret without exposing that secret to scripts.
func CSRFToken(secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("myai-knowledge/csrf/v1"))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
