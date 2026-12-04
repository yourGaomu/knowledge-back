-- 1. 保存单空间、个人归属的 MCP Token 元数据；明文密钥只在创建或轮换响应中出现。
CREATE TABLE knowledge_mcp_tokens (
    id uuid PRIMARY KEY,
    space_id uuid NOT NULL REFERENCES knowledge_spaces(id),
    owner_id uuid NOT NULL REFERENCES knowledge_accounts(id),
    created_by uuid NOT NULL REFERENCES knowledge_accounts(id),
    session_digest bytea NOT NULL UNIQUE CHECK (octet_length(session_digest)=32),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    prefix text NOT NULL CHECK (char_length(prefix) BETWEEN 4 AND 32),
    kb_scope_mode text NOT NULL CHECK (kb_scope_mode IN ('all','selected')),
    kb_ids jsonb NOT NULL DEFAULT '[]'::jsonb,
    tools jsonb NOT NULL,
    rate_limit_per_minute integer NOT NULL CHECK (rate_limit_per_minute BETWEEN 1 AND 600),
    max_response_tokens integer NOT NULL CHECK (max_response_tokens BETWEEN 256 AND 32768),
    status text NOT NULL CHECK (status IN ('active','revoked','expired')),
    expires_at timestamptz,
    last_used_at timestamptz,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL
);
CREATE INDEX knowledge_mcp_tokens_space ON knowledge_mcp_tokens(space_id,status,created_at DESC);
CREATE INDEX knowledge_mcp_tokens_owner ON knowledge_mcp_tokens(space_id,owner_id,status,created_at DESC);
