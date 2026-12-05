-- 1. 抽取设置缺省关闭。凭证与端点版本固定在当前空间内，正文外发由 Go 另行实时授权。
CREATE TABLE knowledge_kb_graph_settings (
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    settings_version bigint NOT NULL CHECK (settings_version > 1),
    enabled boolean NOT NULL,
    endpoint_id uuid REFERENCES knowledge_model_endpoints(id),
    endpoint_version integer CHECK (endpoint_version > 0),
    credential_id uuid,
    model_id text,
    PRIMARY KEY (space_id,kb_id),
    FOREIGN KEY (space_id,kb_id) REFERENCES knowledge_bases(space_id,id) ON DELETE CASCADE,
    FOREIGN KEY (space_id,credential_id) REFERENCES knowledge_model_credentials(space_id,id),
    CHECK ((endpoint_id IS NULL AND endpoint_version IS NULL AND credential_id IS NULL AND model_id IS NULL AND NOT enabled)
        OR (endpoint_id IS NOT NULL AND endpoint_version IS NOT NULL AND credential_id IS NOT NULL AND
            model_id IS NOT NULL AND octet_length(model_id) BETWEEN 1 AND 200))
);
CREATE OR REPLACE VIEW knowledge_model_credential_kb_bindings AS
    SELECT r.space_id,r.kb_id,r.credential_id FROM knowledge_kb_rerank_settings r WHERE r.credential_id IS NOT NULL
    UNION
    SELECT j.space_id,j.kb_id,j.credential_id FROM knowledge_kb_embedding_settings s
    JOIN knowledge_kb_embedding_rebuilds j ON j.space_id=s.space_id AND j.kb_id=s.kb_id
        AND j.id IN (s.active_rebuild_id,s.pending_rebuild_id)
    UNION
    SELECT g.space_id,g.kb_id,g.credential_id FROM knowledge_kb_graph_settings g WHERE g.credential_id IS NOT NULL;

-- 2. 一个版本变更只登记一条扫描任务，单切片修改则登记定点任务。
CREATE TABLE knowledge_graph_projections (
    version_id uuid NOT NULL REFERENCES knowledge_document_versions(id),
    ordinal integer NOT NULL CHECK (ordinal >= 0),
    attempt_id uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    epoch bigint NOT NULL DEFAULT nextval('knowledge_projection_write_epoch') CHECK (epoch > 0),
    acknowledged_ordinal integer NOT NULL DEFAULT 0 CHECK (acknowledged_ordinal >= 0),
    next_at timestamptz NOT NULL DEFAULT now(),
    lease_id uuid,
    lease_until timestamptz,
    failure_code text NOT NULL DEFAULT '',
    PRIMARY KEY (version_id,ordinal),
    CHECK ((lease_id IS NULL) = (lease_until IS NULL)),
    CHECK (ordinal=0 OR acknowledged_ordinal=0)
);
CREATE INDEX knowledge_graph_projection_due ON knowledge_graph_projections(next_at,attempt_id);

-- 2.1 用数据库时间锁定每日预算。按实际开始的尝试计数，崩溃或网络超时不会退还预算。
CREATE TABLE knowledge_graph_daily_usage (
    space_id uuid NOT NULL REFERENCES knowledge_spaces(id),
    scope_id uuid NOT NULL,
    usage_day date NOT NULL,
    calls integer NOT NULL CHECK (calls > 0),
    input_bytes bigint NOT NULL CHECK (input_bytes > 0),
    PRIMARY KEY (space_id,scope_id,usage_day)
);

-- 2.2 系统执行的模型任务可以没有用户身份。其他操作者仍须关联真实账号。
ALTER TABLE knowledge_governance_audit ALTER COLUMN actor_id DROP NOT NULL,
    ADD CHECK (actor_type='system' OR actor_id IS NOT NULL);

CREATE FUNCTION knowledge_mark_graph_projection(target_version uuid,target_ordinal integer) RETURNS void LANGUAGE sql AS $$
    INSERT INTO knowledge_graph_projections(version_id,ordinal) VALUES(target_version,target_ordinal)
    ON CONFLICT(version_id,ordinal) DO UPDATE SET attempt_id=excluded.attempt_id,epoch=excluded.epoch,
        acknowledged_ordinal=0,next_at=excluded.next_at,lease_id=NULL,lease_until=NULL,failure_code=''
    WHERE knowledge_graph_projections.epoch < excluded.epoch;
$$;

-- 3. 首次发布和历史版本失效均由发布事务登记。切片修订无需重新扫描整个版本。
CREATE FUNCTION knowledge_graph_version_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM knowledge_kb_graph_settings g WHERE g.space_id=NEW.space_id AND g.kb_id=NEW.kb_id AND g.enabled) THEN
        PERFORM knowledge_mark_graph_projection(NEW.id,0);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER knowledge_graph_version_changed
    AFTER UPDATE OF published_seq,superseded_seq ON knowledge_document_versions FOR EACH ROW
    WHEN (NEW.published_seq IS NOT NULL AND
        (OLD.published_seq IS DISTINCT FROM NEW.published_seq OR OLD.superseded_seq IS DISTINCT FROM NEW.superseded_seq))
    EXECUTE FUNCTION knowledge_graph_version_changed();

CREATE FUNCTION knowledge_graph_chunk_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM knowledge_mark_graph_projection(v.id,NEW.ordinal)
    FROM knowledge_document_versions v JOIN knowledge_documents d ON d.id=v.document_id
    JOIN knowledge_kb_graph_settings g ON (g.space_id,g.kb_id)=(v.space_id,v.kb_id)
    WHERE v.id=NEW.version_id AND v.published_seq IS NOT NULL AND v.superseded_seq IS NULL
        AND d.withdrawn_at IS NULL AND d.deleted_at IS NULL AND g.enabled;
    RETURN NULL;
END;
$$;
CREATE TRIGGER knowledge_graph_chunk_changed
    AFTER UPDATE OF revision ON knowledge_document_chunks FOR EACH ROW
    WHEN (OLD.revision IS DISTINCT FROM NEW.revision)
    EXECUTE FUNCTION knowledge_graph_chunk_changed();

-- 4. 撤下、恢复和逻辑删除同事务登记；未发布版本不会有证据。
CREATE FUNCTION knowledge_graph_document_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM knowledge_mark_graph_projection(v.id,0)
    FROM knowledge_document_versions v JOIN knowledge_kb_graph_settings g ON (g.space_id,g.kb_id)=(v.space_id,v.kb_id)
    WHERE v.document_id=NEW.id AND v.published_seq IS NOT NULL AND v.superseded_seq IS NULL AND g.enabled;
    RETURN NULL;
END;
$$;
CREATE TRIGGER knowledge_graph_document_changed
    AFTER UPDATE OF withdrawn_at,deleted_at ON knowledge_documents FOR EACH ROW
    WHEN (OLD.withdrawn_at IS DISTINCT FROM NEW.withdrawn_at OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at)
    EXECUTE FUNCTION knowledge_graph_document_changed();
