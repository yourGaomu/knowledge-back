-- 1. 平台共享密钥独立归属端点；空间 BYOK 表仍只存租户自有凭证。
CREATE TABLE knowledge_platform_model_credentials (
    id uuid PRIMARY KEY,
    endpoint_id uuid NOT NULL UNIQUE REFERENCES knowledge_model_endpoints(id) ON DELETE CASCADE,
    endpoint_version integer NOT NULL CHECK (endpoint_version > 0),
    revision bigint NOT NULL CHECK (revision > 0),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 60),
    masked_key text NOT NULL,
    envelope jsonb,
    status text NOT NULL CHECK (status IN ('active','invalid','revoked')),
    last_verify jsonb,
    created_by uuid NOT NULL REFERENCES knowledge_accounts(id),
    created_at timestamptz NOT NULL,
    rotated_at timestamptz,
    CHECK ((status='revoked' AND envelope IS NULL) OR
           (status<>'revoked' AND envelope IS NOT NULL AND jsonb_typeof(envelope)='object'))
);

-- 2. 凭证引用由 Go 在同一授权事务核验：必须属于当前空间或该空间可用的共享端点。
--    复合外键不能表达两种凭证所有者，因此移除单租户外键并由所有写入口执行权威检查。
ALTER TABLE knowledge_kb_rerank_settings
    DROP CONSTRAINT IF EXISTS knowledge_kb_rerank_settings_space_id_credential_id_fkey;
ALTER TABLE knowledge_kb_embedding_rebuilds
    DROP CONSTRAINT IF EXISTS knowledge_kb_embedding_rebuilds_space_id_credential_id_fkey;
ALTER TABLE knowledge_kb_graph_settings
    DROP CONSTRAINT IF EXISTS knowledge_kb_graph_settings_space_id_credential_id_fkey;

CREATE INDEX knowledge_platform_model_credentials_endpoint
    ON knowledge_platform_model_credentials(endpoint_id,status,revision);
