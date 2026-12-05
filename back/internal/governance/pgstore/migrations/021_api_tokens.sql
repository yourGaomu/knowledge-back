-- 1. 管理 REST API 凭证只保存 SHA-256 摘要；完整密钥仅在签发响应中返回一次。
CREATE TABLE knowledge_api_tokens (
    id uuid PRIMARY KEY,
    owner_id uuid NOT NULL REFERENCES knowledge_accounts(id) ON DELETE CASCADE,
    secret_digest bytea NOT NULL UNIQUE CHECK (octet_length(secret_digest)=32),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
    prefix text NOT NULL CHECK (char_length(prefix) BETWEEN 8 AND 32),
    status text NOT NULL CHECK (status IN ('active','revoked')),
    created_at timestamptz NOT NULL,
    expires_at timestamptz,
    last_used_at timestamptz,
    revoked_at timestamptz,
    CHECK ((status='active' AND revoked_at IS NULL) OR (status='revoked' AND revoked_at IS NOT NULL))
);

-- 2. 按持有人和创建时间读取管理清单；认证按唯一摘要索引定位。
CREATE INDEX knowledge_api_tokens_owner ON knowledge_api_tokens(owner_id,created_at DESC,id);

COMMENT ON TABLE knowledge_api_tokens IS '个人管理 REST API Token；仅存密钥摘要，不含明文凭证';
