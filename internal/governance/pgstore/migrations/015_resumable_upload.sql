-- 正式版本可保存大文件。运行时采用部署配置，数据库约束保护已登记原件的绝对边界。
ALTER TABLE knowledge_document_versions DROP CONSTRAINT knowledge_document_versions_size_bytes_check;
ALTER TABLE knowledge_document_versions ADD CHECK (size_bytes BETWEEN 1 AND 134217728);

CREATE TABLE knowledge_upload_sessions (
    id uuid PRIMARY KEY,
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    actor_id uuid NOT NULL REFERENCES knowledge_accounts(id),
    fingerprint text NOT NULL,
    manifest jsonb NOT NULL,
    document_id uuid NOT NULL,
    version_id uuid NOT NULL,
    multipart_id text NOT NULL,
    expires_at timestamptz NOT NULL,
    outcome text NOT NULL DEFAULT 'open' CHECK (outcome IN ('open','completed','duplicate')),
    result_id uuid,
    FOREIGN KEY (space_id,kb_id) REFERENCES knowledge_bases(space_id,id),
    CHECK ((outcome='open')=(result_id IS NULL))
);
CREATE INDEX knowledge_upload_session_lookup ON knowledge_upload_sessions(space_id,kb_id,actor_id,fingerprint,expires_at DESC);
CREATE INDEX knowledge_upload_session_expiry ON knowledge_upload_sessions(expires_at);
