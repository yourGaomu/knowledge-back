-- 1. 保存平台审核的模型端点白名单；凭证密文单独存储，本表不接受 API Key。
CREATE TABLE knowledge_model_endpoints (
    id uuid PRIMARY KEY,
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    adapter text NOT NULL CHECK (length(adapter) BETWEEN 1 AND 64),
    base_url text NOT NULL CHECK (length(base_url) BETWEEN 1 AND 2048),
    host text NOT NULL CHECK (length(host) BETWEEN 1 AND 253),
    category text NOT NULL CHECK (category IN ('external','internal')),
    capabilities jsonb NOT NULL CHECK (CASE WHEN jsonb_typeof(capabilities)='array' THEN jsonb_array_length(capabilities) BETWEEN 1 AND 5 ELSE false END),
    status text NOT NULL CHECK (status IN ('active','disabled')),
    allowed_spaces_mode text NOT NULL CHECK (allowed_spaces_mode IN ('all','selected')),
    allowed_space_ids jsonb NOT NULL CHECK (jsonb_typeof(allowed_space_ids)='array'),
    internal_cidrs jsonb NOT NULL CHECK (jsonb_typeof(internal_cidrs)='array'),
    version integer NOT NULL CHECK (version > 0),
    created_by uuid NOT NULL REFERENCES knowledge_accounts(id),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (CASE WHEN allowed_spaces_mode='all' THEN jsonb_array_length(allowed_space_ids)=0
                WHEN allowed_spaces_mode='selected' THEN jsonb_array_length(allowed_space_ids) BETWEEN 1 AND 500
                ELSE false END),
    CHECK (CASE WHEN category='external' THEN jsonb_array_length(internal_cidrs)=0
                WHEN category='internal' THEN jsonb_array_length(internal_cidrs) BETWEEN 1 AND 32
                ELSE false END)
);

CREATE UNIQUE INDEX knowledge_model_endpoints_name ON knowledge_model_endpoints(lower(name));
CREATE INDEX knowledge_model_endpoints_active ON knowledge_model_endpoints(status,category,id);

-- 2. 按绑定身份索引目录筛选；空间 ID 列表由应用层验证和排序后写入 JSONB。
COMMENT ON TABLE knowledge_model_endpoints IS '平台批准的模型服务地址及能力白名单，不含凭证';
