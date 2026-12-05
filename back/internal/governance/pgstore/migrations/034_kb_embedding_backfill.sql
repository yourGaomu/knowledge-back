-- 1. 影子索引使用重建 UUID 作为独立代次。目标一经绑定即保存名与 UUID。
ALTER TABLE knowledge_kb_embedding_rebuilds
    ADD COLUMN shadow_target text CHECK (octet_length(shadow_target) BETWEEN 1 AND 180),
    ADD COLUMN base_version_id uuid,
    ADD COLUMN base_ordinal integer NOT NULL DEFAULT 0 CHECK (base_ordinal >= 0),
    ADD COLUMN base_written bigint NOT NULL DEFAULT 0 CHECK (base_written >= 0),
    ADD COLUMN base_done boolean NOT NULL DEFAULT false,
    ADD COLUMN lease_id uuid,
    ADD COLUMN lease_until timestamptz,
    ADD COLUMN next_at timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN failure_code text,
    ADD CHECK ((lease_id IS NULL) = (lease_until IS NULL)),
    ADD CHECK (status='running' OR lease_id IS NULL),
    ADD CHECK ((base_version_id IS NULL) = (base_ordinal=0)),
    ADD CHECK ((base_version_id IS NULL OR shadow_target IS NOT NULL) AND (NOT base_done OR shadow_target IS NOT NULL));

-- 2. 未完成基线扫描的任务支持独立领取和重试，数据只按已确认切片推进。
CREATE INDEX knowledge_kb_embedding_backfill_due ON knowledge_kb_embedding_rebuilds(next_at,id)
    WHERE status IN ('pending','running') AND NOT base_done;
CREATE INDEX knowledge_kb_embedding_current_version ON knowledge_document_versions(space_id,kb_id,id)
    WHERE status='completed' AND published_seq IS NOT NULL AND superseded_seq IS NULL;
