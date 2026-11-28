-- 重解析共享同文档的不可变原件；版本、派生物和执行尝试仍独立。
ALTER TABLE knowledge_document_versions ADD UNIQUE(document_id,id), ADD UNIQUE(space_id,kb_id,id);
ALTER TABLE knowledge_document_versions ADD COLUMN original_version_id uuid, ADD COLUMN reparse_key uuid,
    ADD FOREIGN KEY (document_id,original_version_id) REFERENCES knowledge_document_versions(document_id,id),
    ADD CHECK (original_version_id IS NULL OR original_version_id<>id),
    ADD CHECK ((original_version_id IS NULL)=(reparse_key IS NULL)), ADD UNIQUE(document_id,reparse_key);
ALTER TABLE knowledge_document_attempts DROP CONSTRAINT knowledge_document_attempts_trigger_check;
ALTER TABLE knowledge_document_attempts ADD CHECK (trigger IN ('upload','retry','restore','reparse')),
    ADD COLUMN error_code text NOT NULL DEFAULT '', ADD UNIQUE(version_id,id);

CREATE TABLE knowledge_document_batches (
    id uuid PRIMARY KEY,
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    type text NOT NULL CHECK (type IN ('upload','reparse','retry_failed')),
    parent_id uuid,
    created_by uuid NOT NULL REFERENCES knowledge_accounts(id),
    created_at timestamptz NOT NULL,
    closed_at timestamptz,
    total integer NOT NULL CHECK (total BETWEEN 1 AND 20),
    operation_key uuid,
    fingerprint text NOT NULL DEFAULT '',
    upload_meta jsonb NOT NULL DEFAULT '{}',
    UNIQUE(space_id,kb_id,id), UNIQUE(parent_id), UNIQUE(space_id,kb_id,created_by,operation_key),
    FOREIGN KEY(space_id,kb_id) REFERENCES knowledge_bases(space_id,id),
    FOREIGN KEY(space_id,kb_id,parent_id) REFERENCES knowledge_document_batches(space_id,kb_id,id),
    CHECK (closed_at IS NOT NULL OR type='upload')
);
CREATE INDEX knowledge_document_batches_page ON knowledge_document_batches(space_id,kb_id,created_at DESC,id DESC);

CREATE TABLE knowledge_document_batch_items (
    id uuid PRIMARY KEY,
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    batch_id uuid NOT NULL,
    filename text NOT NULL,
    document_id uuid NOT NULL,
    version_id uuid,
    attempt_id uuid,
    upload_key uuid,
    fingerprint text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    UNIQUE(batch_id,upload_key),
    FOREIGN KEY(space_id,kb_id,batch_id) REFERENCES knowledge_document_batches(space_id,kb_id,id),
    FOREIGN KEY(space_id,kb_id,document_id) REFERENCES knowledge_documents(space_id,kb_id,id),
    FOREIGN KEY(document_id,version_id) REFERENCES knowledge_document_versions(document_id,id),
    FOREIGN KEY(version_id,attempt_id) REFERENCES knowledge_document_attempts(version_id,id),
    CHECK ((version_id IS NULL)=(attempt_id IS NULL))
);
CREATE INDEX knowledge_document_batch_items_page ON knowledge_document_batch_items(batch_id,id);

-- 批次跟随登记的尝试，而不是版本后来被重试后的状态。
CREATE VIEW knowledge_batch_item_state AS
SELECT i.*, CASE COALESCE(a.status,'duplicate') WHEN 'completed' THEN 'succeeded' WHEN 'duplicate' THEN 'skipped_duplicate' ELSE a.status END AS status,
    COALESCE(NULLIF(a.error_code,''),CASE WHEN a.status='failed' THEN 'processing_failed' ELSE '' END) AS error_code,
    COALESCE(a.finished_at,a.started_at,i.created_at) AS updated_at,
    COALESCE(a.status='failed' AND v.status='failed' AND a.number=v.attempt AND v.superseded_seq IS NULL AND d.withdrawn_at IS NULL
      AND NOT EXISTS (SELECT 1 FROM knowledge_document_versions latest WHERE latest.document_id=v.document_id AND latest.number>v.number)
      AND NOT EXISTS (SELECT 1 FROM knowledge_document_versions live WHERE (live.space_id,live.kb_id,live.sha256)=(v.space_id,v.kb_id,v.sha256)
        AND NOT live.dedup_released AND live.superseded_seq IS NULL AND live.status IN ('queued','processing','completed')
        AND (live.document_id<>v.document_id OR v.original_version_id IS NULL)),false) AS retryable
FROM knowledge_document_batch_items i LEFT JOIN knowledge_document_attempts a ON a.id=i.attempt_id
LEFT JOIN knowledge_document_versions v ON v.id=i.version_id JOIN knowledge_documents d ON d.id=i.document_id;
