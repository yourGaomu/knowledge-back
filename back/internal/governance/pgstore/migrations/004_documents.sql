CREATE TABLE knowledge_documents (
    id uuid PRIMARY KEY,
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    title text NOT NULL,
    tags jsonb NOT NULL,
    created_by uuid NOT NULL REFERENCES knowledge_accounts(id),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    UNIQUE (space_id,kb_id,id),
    FOREIGN KEY (space_id,kb_id) REFERENCES knowledge_bases(space_id,id)
);
CREATE INDEX knowledge_documents_scope_time ON knowledge_documents(space_id,kb_id,updated_at DESC,id DESC);

CREATE TABLE knowledge_document_versions (
    id uuid PRIMARY KEY,
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    document_id uuid NOT NULL,
    number integer NOT NULL CHECK (number > 0),
    filename text NOT NULL,
    sha256 text NOT NULL CHECK (length(sha256)=64),
    size_bytes bigint NOT NULL CHECK (size_bytes BETWEEN 1 AND 16777216),
    created_at timestamptz NOT NULL,
    created_by uuid NOT NULL REFERENCES knowledge_accounts(id),
    status text NOT NULL CHECK (status IN ('queued','processing','completed','failed','cancelled')),
    attempt integer NOT NULL CHECK (attempt > 0),
    chunk_count integer NOT NULL DEFAULT 0 CHECK (chunk_count >= 0),
    error_code text NOT NULL DEFAULT '',
    FOREIGN KEY (space_id,kb_id,document_id) REFERENCES knowledge_documents(space_id,kb_id,id),
    UNIQUE (document_id,number)
);
CREATE UNIQUE INDEX knowledge_document_live_hash ON knowledge_document_versions(space_id,kb_id,sha256)
    WHERE status IN ('queued','processing','completed');

CREATE TABLE knowledge_document_attempts (
    id uuid PRIMARY KEY,
    version_id uuid NOT NULL REFERENCES knowledge_document_versions(id),
    number integer NOT NULL CHECK (number > 0),
    actor_id uuid NOT NULL REFERENCES knowledge_accounts(id),
    request_id uuid NOT NULL,
    trigger text NOT NULL CHECK (trigger IN ('upload','retry')),
    status text NOT NULL CHECK (status IN ('queued','processing','completed','failed','cancelled')),
    created_at timestamptz NOT NULL,
    started_at timestamptz,
    finished_at timestamptz,
    lease_id uuid,
    lease_until timestamptz,
    UNIQUE(version_id,number)
);
CREATE INDEX knowledge_document_pending_attempts ON knowledge_document_attempts(created_at,id)
    WHERE status IN ('queued','processing');

CREATE TABLE knowledge_document_blocks (
    version_id uuid NOT NULL REFERENCES knowledge_document_versions(id),
    ordinal integer NOT NULL CHECK (ordinal > 0),
    body text NOT NULL,
    source jsonb NOT NULL,
    PRIMARY KEY (version_id,ordinal)
);
CREATE TABLE knowledge_document_chunks (
    id uuid PRIMARY KEY,
    version_id uuid NOT NULL REFERENCES knowledge_document_versions(id),
    ordinal integer NOT NULL CHECK (ordinal > 0),
    body text NOT NULL,
    source jsonb NOT NULL,
    UNIQUE(version_id,ordinal)
);
