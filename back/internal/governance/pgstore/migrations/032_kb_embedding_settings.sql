-- 1. 保存目标 Profile、空间凭证与重建请求。凭证密文仍只存于空间凭证表。
CREATE TABLE knowledge_kb_embedding_rebuilds (
    id uuid PRIMARY KEY,
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    endpoint_id uuid NOT NULL REFERENCES knowledge_model_endpoints(id),
    endpoint_version integer NOT NULL CHECK (endpoint_version > 0),
    credential_id uuid NOT NULL,
    model_id text NOT NULL CHECK (octet_length(model_id) BETWEEN 1 AND 200),
    provider text NOT NULL CHECK (octet_length(provider) BETWEEN 1 AND 256),
    model_version text NOT NULL CHECK (octet_length(model_version) BETWEEN 1 AND 256),
    dimensions integer NOT NULL CHECK (dimensions BETWEEN 1 AND 4096),
    distance text NOT NULL CHECK (distance IN ('cosinesimil','l2')),
    normalization text NOT NULL CHECK (normalization IN ('none','unit_l2')),
    preprocessing text NOT NULL CHECK (octet_length(preprocessing) BETWEEN 1 AND 256),
    profile_hash text NOT NULL CHECK (profile_hash ~ '^[a-f0-9]{64}$'),
    status text NOT NULL CHECK (status IN ('pending','running','ready','failed','cancelled','completed')),
    requested_by uuid NOT NULL REFERENCES knowledge_accounts(id),
    request_id uuid NOT NULL,
    created_at timestamptz NOT NULL,
    finished_at timestamptz,
    UNIQUE (space_id,kb_id,id),
    FOREIGN KEY (space_id,kb_id) REFERENCES knowledge_bases(space_id,id) ON DELETE CASCADE,
    FOREIGN KEY (space_id,credential_id) REFERENCES knowledge_model_credentials(space_id,id),
    CHECK ((status IN ('pending','running','ready') AND finished_at IS NULL) OR
           (status IN ('failed','cancelled','completed') AND finished_at IS NOT NULL))
);
CREATE INDEX knowledge_kb_embedding_rebuilds_credential
    ON knowledge_kb_embedding_rebuilds(space_id,credential_id,kb_id);

-- 2. 用独立的版本和指针保留当前有效绑定。修改目标配置时仅更新待执行指针。
CREATE TABLE knowledge_kb_embedding_settings (
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    settings_version bigint NOT NULL CHECK (settings_version > 1),
    active_rebuild_id uuid,
    pending_rebuild_id uuid,
    PRIMARY KEY (space_id,kb_id),
    FOREIGN KEY (space_id,kb_id) REFERENCES knowledge_bases(space_id,id) ON DELETE CASCADE,
    FOREIGN KEY (space_id,kb_id,active_rebuild_id) REFERENCES knowledge_kb_embedding_rebuilds(space_id,kb_id,id),
    FOREIGN KEY (space_id,kb_id,pending_rebuild_id) REFERENCES knowledge_kb_embedding_rebuilds(space_id,kb_id,id),
    CHECK (active_rebuild_id IS NULL OR pending_rebuild_id IS NULL OR active_rebuild_id <> pending_rebuild_id)
);

-- 3. 同一凭证同时用于同一库的多项能力时只计一个库。已取消和历史重建不阻止吊销。
CREATE VIEW knowledge_model_credential_kb_bindings AS
    SELECT r.space_id,r.kb_id,r.credential_id FROM knowledge_kb_rerank_settings r WHERE r.credential_id IS NOT NULL
    UNION
    SELECT j.space_id,j.kb_id,j.credential_id FROM knowledge_kb_embedding_settings s
    JOIN knowledge_kb_embedding_rebuilds j ON j.space_id=s.space_id AND j.kb_id=s.kb_id
        AND j.id IN (s.active_rebuild_id,s.pending_rebuild_id);
