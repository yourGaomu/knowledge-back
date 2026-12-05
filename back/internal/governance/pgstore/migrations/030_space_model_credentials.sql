-- 1. 默认无外发授权；授权清单记录平台端点的当前版本，防止变更目的后沿用旧授权。
CREATE TABLE knowledge_space_model_policies (
    space_id uuid PRIMARY KEY REFERENCES knowledge_spaces(id) ON DELETE CASCADE,
    external_enabled boolean NOT NULL DEFAULT false,
    grants jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(grants) = 'array'),
    version bigint NOT NULL CHECK (version > 0),
    updated_by uuid NOT NULL REFERENCES knowledge_accounts(id),
    updated_at timestamptz NOT NULL
);

-- 2. 密文与空间、端点、凭证绑定。撤销保留审计所需元数据并删除可解包的密文。
CREATE TABLE knowledge_model_credentials (
    id uuid PRIMARY KEY,
    space_id uuid NOT NULL REFERENCES knowledge_spaces(id) ON DELETE CASCADE,
    endpoint_id uuid NOT NULL REFERENCES knowledge_model_endpoints(id),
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
    UNIQUE (space_id,id),
    CHECK ((status='revoked' AND envelope IS NULL) OR
           (status<>'revoked' AND envelope IS NOT NULL AND jsonb_typeof(envelope)='object'))
);
CREATE INDEX knowledge_model_credentials_scope ON knowledge_model_credentials(space_id,created_at DESC,id);
