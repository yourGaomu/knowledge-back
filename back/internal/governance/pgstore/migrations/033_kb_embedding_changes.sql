-- 1. 记录重建期间需要重放的权威变更，同一来源仅保留最新写入纪元。
CREATE TABLE knowledge_kb_embedding_changes (
    rebuild_id uuid NOT NULL REFERENCES knowledge_kb_embedding_rebuilds(id) ON DELETE CASCADE,
    source_kind text NOT NULL CHECK (source_kind IN ('document','schema')),
    source_id uuid NOT NULL,
    change_epoch bigint NOT NULL CHECK (change_epoch > 0),
    PRIMARY KEY (rebuild_id,source_kind,source_id)
);
CREATE INDEX knowledge_kb_embedding_changes_order ON knowledge_kb_embedding_changes(rebuild_id,change_epoch);

-- 2. 只为正在等待处理的目标记录变更。写入与源事务一起提交和回滚。
CREATE FUNCTION knowledge_mark_embedding_change(space uuid, kb uuid, kind text, source uuid) RETURNS void LANGUAGE sql AS $$
    INSERT INTO knowledge_kb_embedding_changes(rebuild_id,source_kind,source_id,change_epoch)
    SELECT s.pending_rebuild_id,kind,source,nextval('knowledge_projection_write_epoch')
    FROM knowledge_kb_embedding_settings s
    JOIN knowledge_kb_embedding_rebuilds j ON j.id=s.pending_rebuild_id
    WHERE s.space_id=space AND s.kb_id=kb AND j.status IN ('pending','running','ready')
    ON CONFLICT (rebuild_id,source_kind,source_id) DO UPDATE SET change_epoch=excluded.change_epoch
    WHERE knowledge_kb_embedding_changes.change_epoch < excluded.change_epoch;
$$;

-- 3. 发布、换版与恢复可能调整多个版本，将同一文档合并成一次投影重放。
CREATE FUNCTION knowledge_mark_embedding_version_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM knowledge_mark_embedding_change(NEW.space_id,NEW.kb_id,'document',NEW.document_id);
    RETURN NULL;
END;
$$;
CREATE TRIGGER knowledge_embedding_version_changed
    AFTER UPDATE OF published_seq,superseded_seq ON knowledge_document_versions FOR EACH ROW
    WHEN ((OLD.published_seq IS NOT NULL OR NEW.published_seq IS NOT NULL) AND
          (OLD.published_seq IS DISTINCT FROM NEW.published_seq OR OLD.superseded_seq IS DISTINCT FROM NEW.superseded_seq))
    EXECUTE FUNCTION knowledge_mark_embedding_version_change();

-- 4. 元数据编辑、紧急撤下、恢复与逻辑删除都需要重放来源文档。
CREATE FUNCTION knowledge_mark_embedding_document_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM knowledge_mark_embedding_change(NEW.space_id,NEW.kb_id,'document',NEW.id);
    RETURN NULL;
END;
$$;
CREATE TRIGGER knowledge_embedding_document_changed
    AFTER UPDATE OF metadata_version,withdrawn_at,deleted_at ON knowledge_documents FOR EACH ROW
    WHEN (OLD.metadata_version IS DISTINCT FROM NEW.metadata_version OR
          OLD.withdrawn_at IS DISTINCT FROM NEW.withdrawn_at OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at)
    EXECUTE FUNCTION knowledge_mark_embedding_document_change();

-- 5. 已发布切片的修订和启停进入变更清单。未发布版本由后续发布事件覆盖。
CREATE FUNCTION knowledge_mark_embedding_chunk_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM knowledge_mark_embedding_change(v.space_id,v.kb_id,'document',v.document_id)
    FROM knowledge_document_versions v WHERE v.id=NEW.version_id AND v.published_seq IS NOT NULL AND v.superseded_seq IS NULL;
    RETURN NULL;
END;
$$;
CREATE TRIGGER knowledge_embedding_chunk_changed
    AFTER UPDATE OF revision ON knowledge_document_chunks FOR EACH ROW
    WHEN (OLD.revision IS DISTINCT FROM NEW.revision)
    EXECUTE FUNCTION knowledge_mark_embedding_chunk_change();

-- 6. Schema 变更以库级记录标记需重放过滤字段，避免一次写事务为全库插入变更行。
CREATE FUNCTION knowledge_mark_embedding_schema_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM knowledge_mark_embedding_change(NEW.space_id,NEW.kb_id,'schema',NEW.kb_id);
    RETURN NULL;
END;
$$;
CREATE TRIGGER knowledge_embedding_schema_changed
    AFTER INSERT OR UPDATE OF version ON knowledge_kb_metadata_schemas FOR EACH ROW
    EXECUTE FUNCTION knowledge_mark_embedding_schema_change();
