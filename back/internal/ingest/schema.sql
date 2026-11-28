CREATE TABLE IF NOT EXISTS documents (
    id text PRIMARY KEY,
    space_id text NOT NULL,
    knowledge_base_id text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS document_versions (
    id text PRIMARY KEY,
    document_id text NOT NULL REFERENCES documents(id),
    version_number integer NOT NULL CHECK (version_number > 0),
    filename text NOT NULL,
    sha256 text NOT NULL,
    status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','processing','prepared','failed')),
    attempt integer NOT NULL DEFAULT 1 CHECK (attempt > 0),
    lease_id text,
    lease_until timestamptz,
    error_message text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (document_id, version_number)
);

CREATE TABLE IF NOT EXISTS chunks (
    version_id text NOT NULL REFERENCES document_versions(id),
    ordinal integer NOT NULL CHECK (ordinal > 0),
    body text NOT NULL,
    source jsonb NOT NULL,
    PRIMARY KEY (version_id, ordinal)
);

CREATE INDEX IF NOT EXISTS documents_by_knowledge_base ON documents(space_id, knowledge_base_id, created_at DESC);
CREATE INDEX IF NOT EXISTS versions_pending ON document_versions(created_at) WHERE status IN ('queued','processing');
