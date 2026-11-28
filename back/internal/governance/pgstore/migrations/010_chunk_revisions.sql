-- 原始解析正文保持不变，人工修改和启停状态只作用于当前版本的切片。
ALTER TABLE knowledge_document_chunks ADD COLUMN revision integer NOT NULL DEFAULT 1 CHECK (revision > 0),
    ADD COLUMN edited_body text,
    ADD COLUMN disabled_code text CHECK (disabled_code IN ('header_footer','disclaimer','ocr_noise','duplicate','other')),
    ADD COLUMN disabled_reason text NOT NULL DEFAULT '',
    ADD COLUMN disabled_by uuid REFERENCES knowledge_accounts(id),
    ADD COLUMN disabled_at timestamptz,
    ADD COLUMN updated_by uuid REFERENCES knowledge_accounts(id),
    ADD COLUMN updated_at timestamptz,
    ADD CHECK ((disabled_at IS NULL)=(disabled_code IS NULL) AND (disabled_by IS NULL)=(disabled_code IS NULL));
CREATE INDEX knowledge_chunks_manual_version ON knowledge_document_chunks(version_id,ordinal)
    WHERE edited_body IS NOT NULL OR disabled_code IS NOT NULL;

CREATE TABLE knowledge_chunk_revisions (
    chunk_id uuid NOT NULL REFERENCES knowledge_document_chunks(id),
    revision integer NOT NULL CHECK (revision > 1),
    kind text NOT NULL CHECK (kind IN ('edit','disable','enable')),
    body text,
    reason text NOT NULL,
    actor_id uuid NOT NULL REFERENCES knowledge_accounts(id),
    created_at timestamptz NOT NULL,
    PRIMARY KEY (chunk_id,revision),
    CHECK ((kind='edit')=(body IS NOT NULL))
);

-- 每个切片保留一个当前同步任务；更高代次可覆盖尚未执行的旧任务。
CREATE TABLE knowledge_chunk_projections (
    chunk_id uuid PRIMARY KEY REFERENCES knowledge_document_chunks(id),
    attempt_id uuid NOT NULL UNIQUE,
    target text NOT NULL,
    epoch bigint NOT NULL CHECK (epoch > 0),
    revision integer NOT NULL CHECK (revision > 1),
    request_id uuid NOT NULL,
    next_at timestamptz NOT NULL
);
CREATE INDEX knowledge_chunk_projection_due ON knowledge_chunk_projections(target,next_at,attempt_id);
