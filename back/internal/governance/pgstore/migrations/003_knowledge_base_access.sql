CREATE TABLE knowledge_bases (
    space_id uuid NOT NULL REFERENCES knowledge_spaces(id),
    id uuid NOT NULL,
    name text NOT NULL,
    description text NOT NULL,
    tags jsonb NOT NULL,
    created_by uuid NOT NULL REFERENCES knowledge_accounts(id),
    status text NOT NULL CHECK (status IN ('active', 'archived', 'deleting')),
    visibility text NOT NULL CHECK (visibility IN ('space_members', 'restricted')),
    bm25 boolean NOT NULL,
    vector boolean NOT NULL,
    graph boolean NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (space_id, id)
);
CREATE UNIQUE INDEX knowledge_bases_space_name ON knowledge_bases(space_id, lower(name));

CREATE TABLE knowledge_base_grants (
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    user_id uuid NOT NULL,
    content_access boolean NOT NULL,
    download_original boolean NOT NULL,
    granted_by uuid NOT NULL REFERENCES knowledge_accounts(id),
    granted_at timestamptz NOT NULL,
    PRIMARY KEY (space_id, kb_id, user_id),
    FOREIGN KEY (space_id, kb_id) REFERENCES knowledge_bases(space_id, id) ON DELETE CASCADE,
    FOREIGN KEY (space_id, user_id) REFERENCES knowledge_memberships(space_id, user_id) ON DELETE CASCADE,
    CHECK (content_access OR download_original)
);
CREATE INDEX knowledge_base_grants_by_member ON knowledge_base_grants(space_id, user_id);

ALTER TABLE knowledge_governance_audit ADD COLUMN kb_id uuid, ADD COLUMN changes jsonb;
