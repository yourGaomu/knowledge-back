ALTER TABLE knowledge_bases ADD COLUMN published_seq bigint NOT NULL DEFAULT 0 CHECK (published_seq >= 0),
    ADD COLUMN publication_target text,
    ADD CHECK ((published_seq = 0) = (publication_target IS NULL));
ALTER TABLE knowledge_document_versions ADD COLUMN published_seq bigint CHECK (published_seq > 0);

-- 用原解析尝试作持久化任务标识；版本的已提交切片是本期不可变写入集合。
CREATE TABLE knowledge_publications (
    attempt_id uuid PRIMARY KEY REFERENCES knowledge_document_attempts(id),
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    seq bigint CHECK (seq > 0),
    target text,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','blocked','completed')),
    acknowledged_ordinal integer NOT NULL DEFAULT 0 CHECK (acknowledged_ordinal >= 0),
    next_at timestamptz NOT NULL,
    lease_id uuid,
    lease_until timestamptz,
    failure_code text NOT NULL DEFAULT '',
    published_at timestamptz,
    FOREIGN KEY (space_id,kb_id) REFERENCES knowledge_bases(space_id,id),
    UNIQUE (space_id,kb_id,seq),
    CHECK ((seq IS NULL) = (target IS NULL)),
    CHECK (seq IS NOT NULL OR acknowledged_ordinal = 0),
    CHECK ((lease_id IS NULL) = (lease_until IS NULL)),
    CHECK (lease_id IS NULL OR (status = 'pending' AND seq IS NOT NULL)),
    CHECK ((status = 'completed') = (published_at IS NOT NULL)),
    CHECK (status <> 'completed' OR seq IS NOT NULL)
);

-- 部分写入后即使任务被阻断，也不允许后续任务越过未清理的序号。
CREATE UNIQUE INDEX knowledge_publications_one_reserved ON knowledge_publications(space_id,kb_id)
    WHERE seq IS NOT NULL AND status <> 'completed';
CREATE INDEX knowledge_publications_due ON knowledge_publications(next_at,attempt_id) WHERE status='pending';
