-- 生效与最新版本独立；历史版本保留原件及首次发布记录。
ALTER TABLE knowledge_document_versions ADD COLUMN superseded_seq bigint
    CHECK (superseded_seq IS NULL OR (superseded_seq > 0 AND (published_seq IS NULL OR superseded_seq > published_seq))),
    ADD COLUMN dedup_released boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX knowledge_document_current_version ON knowledge_document_versions(document_id)
    WHERE published_seq IS NOT NULL AND superseded_seq IS NULL;
DROP INDEX knowledge_document_live_hash;
CREATE UNIQUE INDEX knowledge_document_live_hash ON knowledge_document_versions(space_id,kb_id,sha256)
    WHERE NOT dedup_released AND superseded_seq IS NULL AND status IN ('queued','processing','completed');

ALTER TABLE knowledge_documents ADD COLUMN withdrawn_at timestamptz,
    ADD COLUMN withdrawn_by uuid REFERENCES knowledge_accounts(id), ADD COLUMN withdrawal_reason text NOT NULL DEFAULT '',
    ADD CHECK ((withdrawn_at IS NULL AND withdrawn_by IS NULL AND withdrawal_reason='') OR
        (withdrawn_at IS NOT NULL AND withdrawn_by IS NOT NULL AND length(withdrawal_reason) BETWEEN 1 AND 500));
CREATE INDEX knowledge_documents_withdrawn ON knowledge_documents(space_id,kb_id,id) WHERE withdrawn_at IS NOT NULL;

ALTER TABLE knowledge_publications ADD COLUMN closed_ordinal integer NOT NULL DEFAULT 0 CHECK (closed_ordinal >= 0);
