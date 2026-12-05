package governance

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

const apiTokenSecretPrefix = "mkat_" // 仅用于区分管理 API Token 与浏览器会话密钥。

// IsAPITokenSecret 判断凭证字符串是否使用管理 API Token 的公开前缀。
func IsAPITokenSecret(secret string) bool { return strings.HasPrefix(secret, apiTokenSecretPrefix) }

// ListAPITokens 列出当前网页登录用户自己的管理 API Token。
// 入参为请求上下文与浏览器会话 Cookie；API Token 本身不得管理其他 Token。
// 出参为不含摘要的 Token 元数据数组；无记录时返回空数组。
func (s *Service) ListAPITokens(ctx context.Context, secret string) ([]APIToken, error) {
	// 1. 解析当前有效身份，并限制为可交互管理的浏览器会话。
	identity, err := s.Identity(ctx, secret)
	if err != nil {
		return nil, err
	}
	if identity.AuthMethod != AuthMethodSession {
		return nil, ErrForbidden
	}
	// 2. 仅按当前账号 UUID 读取 Token 元数据，绝不返回凭证摘要。
	return s.store.APITokens(ctx, identity.User.ID, now())
}

// CreateAPIToken 为当前网页登录用户签发一个管理 REST API Bearer Token。
// 入参为浏览器会话、请求关联 ID、名称及可选有效天数；仅接受 30、90、365 或永不过期。
// 出参包含脱敏元数据和仅本次返回的完整密钥；失败时不创建记录。
func (s *Service) CreateAPIToken(ctx context.Context, secret, requestID string, in APITokenMutation) (APITokenSecret, error) {
	var result APITokenSecret
	// 1. 校验 Token 名称与有效期，并要求使用浏览器会话执行凭证管理。
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || !utf8.ValidString(in.Name) || !validText(in.Name, 80) || in.ExpiresInDays != nil &&
		*in.ExpiresInDays != 30 && *in.ExpiresInDays != 90 && *in.ExpiresInDays != 365 {
		return result, ErrValidation
	}
	identity, err := s.Identity(ctx, secret)
	if err != nil {
		return result, err
	}
	if identity.AuthMethod != AuthMethodSession {
		return result, ErrForbidden
	}
	sessionDigest, valid := digestSecret(secret)
	if !valid {
		return result, ErrUnauthenticated
	}
	// 2. 生成高熵一次性密钥；数据库只保存其 SHA-256 摘要。
	raw, err := newSecret()
	if err != nil {
		return result, err
	}
	fullSecret := apiTokenSecretPrefix + raw
	digest, valid := digestSecret(fullSecret)
	if !valid {
		return result, ErrValidation
	}
	at := now()
	token := APIToken{ID: uuid.NewString(), Name: in.Name, Prefix: apiTokenSecretPrefix + raw[:8], CreatedAt: at, Status: APITokenActive}
	if in.ExpiresInDays != nil {
		expires := at.AddDate(0, 0, *in.ExpiresInDays)
		token.ExpiresAt = &expires
	}
	// 3. 在同一事务重验浏览器会话、保存摘要并写入无密钥内容的审计事件。
	err = s.store.InWrite(ctx, func(tx Tx) error {
		actor, err := tx.Session(ctx, sessionDigest, now())
		if err != nil {
			return err
		}
		if actor.AuthMethod != AuthMethodSession || actor.User.ID != identity.User.ID {
			return ErrUnauthenticated
		}
		if err := tx.CreateAPIToken(ctx, token, actor.User.ID, digest); err != nil {
			return err
		}
		return tx.AuditAPIToken(ctx, actor.User.ID, token.ID, requestID, "api_token.create", map[string]any{
			"name_hash": batchFingerprint(token.Name), "expires_at": token.ExpiresAt,
		})
	})
	if err != nil {
		return APITokenSecret{}, err
	}
	return APITokenSecret{Token: token, Secret: fullSecret}, nil
}

// RevokeAPIToken 撤销当前网页登录用户拥有的管理 API Token。
// 入参为浏览器会话、请求关联 ID 与 Token UUID；不接受 Bearer Token 自助撤销。
// 出参无；目标不存在或不属于当前用户时返回 ErrNotFound，重复撤销保持幂等。
func (s *Service) RevokeAPIToken(ctx context.Context, secret, requestID, id string) error {
	// 1. 校验路径 UUID、有效浏览器会话和 Token 管理边界。
	if !kbUUID(id) {
		return ErrNotFound
	}
	identity, err := s.Identity(ctx, secret)
	if err != nil {
		return err
	}
	if identity.AuthMethod != AuthMethodSession {
		return ErrForbidden
	}
	digest, valid := digestSecret(secret)
	if !valid {
		return ErrUnauthenticated
	}
	// 2. 在治理事务内重新认证会话、限定持有人并记录撤销动作。
	return s.store.InWrite(ctx, func(tx Tx) error {
		actor, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		if actor.AuthMethod != AuthMethodSession || actor.User.ID != identity.User.ID {
			return ErrUnauthenticated
		}
		if err := tx.RevokeAPIToken(ctx, actor.User.ID, id, now()); err != nil {
			return err
		}
		return tx.AuditAPIToken(ctx, actor.User.ID, id, requestID, "api_token.revoke", map[string]any{})
	})
}
