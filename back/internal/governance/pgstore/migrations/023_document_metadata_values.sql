-- 1. 将文档内置字段及自定义属性存入 PostgreSQL 权威状态，并提供乐观并发版本。
ALTER TABLE knowledge_documents
    ADD COLUMN builtin_metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN metadata_values jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN metadata_version integer NOT NULL DEFAULT 1 CHECK (metadata_version > 0),
    ADD COLUMN metadata_sync text NOT NULL DEFAULT 'synced' CHECK (metadata_sync IN ('synced','pending','failed')),
    ADD CHECK (jsonb_typeof(builtin_metadata)='object'),
    ADD CHECK (jsonb_typeof(metadata_values)='object');

-- 2. 元数据投影任务只保存资源标识、目标身份及版本，不复制任何用户元数据值。
CREATE TABLE knowledge_document_metadata_projections (
    document_id uuid PRIMARY KEY REFERENCES knowledge_documents(id) ON DELETE CASCADE,
    attempt_id uuid NOT NULL UNIQUE,
    target text NOT NULL,
    vector_target text,
    vector_profile_hash text,
    version_id uuid NOT NULL REFERENCES knowledge_document_versions(id),
    epoch bigint NOT NULL CHECK (epoch > 0),
    metadata_version integer NOT NULL CHECK (metadata_version > 0),
    request_id uuid NOT NULL,
    acknowledged_ordinal integer NOT NULL DEFAULT 0 CHECK (acknowledged_ordinal >= 0),
    next_at timestamptz NOT NULL,
    lease_id uuid,
    lease_until timestamptz,
    CHECK ((lease_id IS NULL)=(lease_until IS NULL)),
    CHECK ((vector_target IS NULL)=(vector_profile_hash IS NULL))
);
CREATE INDEX knowledge_document_metadata_projection_due
    ON knowledge_document_metadata_projections(target,next_at,attempt_id);

COMMENT ON TABLE knowledge_document_metadata_projections IS '只含资源标识的可重试文档元数据索引投影任务';
