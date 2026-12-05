-- 1. 游标只对它确认过的变更纪元有效。同一来源产生新记录后，从头读取当前状态。
ALTER TABLE knowledge_kb_embedding_changes
    ADD COLUMN replay_epoch bigint CHECK (replay_epoch > 0 AND replay_epoch <= change_epoch),
    ADD COLUMN replay_version_id uuid,
    ADD COLUMN replay_ordinal integer NOT NULL DEFAULT 0 CHECK (replay_ordinal >= 0),
    ADD CHECK ((replay_epoch IS NULL AND replay_version_id IS NULL AND replay_ordinal=0) OR
               (replay_epoch IS NOT NULL AND replay_version_id IS NOT NULL AND replay_ordinal>0));

-- 2. 已追平的任务收到新变更时，在源事务内重新进入运行状态。截止切换前一直保留待应用指针。
CREATE OR REPLACE FUNCTION knowledge_mark_embedding_change(space uuid, kb uuid, kind text, source uuid) RETURNS void LANGUAGE sql AS $$
    WITH changed AS (
        INSERT INTO knowledge_kb_embedding_changes(rebuild_id,source_kind,source_id,change_epoch)
        SELECT s.pending_rebuild_id,kind,source,nextval('knowledge_projection_write_epoch')
        FROM knowledge_kb_embedding_settings s
        JOIN knowledge_kb_embedding_rebuilds j ON j.id=s.pending_rebuild_id
        WHERE s.space_id=space AND s.kb_id=kb AND j.status IN ('pending','running','ready')
        ON CONFLICT (rebuild_id,source_kind,source_id) DO UPDATE SET change_epoch=excluded.change_epoch
        WHERE knowledge_kb_embedding_changes.change_epoch < excluded.change_epoch
        RETURNING rebuild_id
    )
    UPDATE knowledge_kb_embedding_rebuilds j SET status='running',next_at=now()
    FROM changed WHERE j.id=changed.rebuild_id AND j.status='ready';
$$;

-- 3. 调度包含已完成基线、正在重放变更的任务。文档重放只扫描曾发布的版本。
DROP INDEX knowledge_kb_embedding_backfill_due;
CREATE INDEX knowledge_kb_embedding_rebuild_due ON knowledge_kb_embedding_rebuilds(next_at,id)
    WHERE status IN ('pending','running');
CREATE INDEX knowledge_kb_embedding_document_version ON knowledge_document_versions(document_id,id)
    WHERE status='completed' AND published_seq IS NOT NULL;
