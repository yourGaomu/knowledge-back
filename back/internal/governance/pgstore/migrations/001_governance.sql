CREATE TABLE knowledge_accounts (
    id uuid PRIMARY KEY,
    email text NOT NULL UNIQUE CHECK (email = lower(email)),
    display_name text NOT NULL,
    password_hash text NOT NULL,
    status text NOT NULL CHECK (status IN ('active', 'disabled')),
    platform_role text NOT NULL CHECK (platform_role IN ('platform_admin', 'none')),
    created_at timestamptz NOT NULL
);

CREATE TABLE knowledge_sessions (
    digest bytea PRIMARY KEY CHECK (octet_length(digest) = 32),
    user_id uuid NOT NULL REFERENCES knowledge_accounts(id),
    expires_at timestamptz NOT NULL
);
CREATE INDEX knowledge_sessions_expiry ON knowledge_sessions(expires_at);

CREATE TABLE knowledge_spaces (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    description text NOT NULL,
    status text NOT NULL CHECK (status IN ('pending_owner', 'active', 'archived')),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL
);

CREATE TABLE knowledge_memberships (
    space_id uuid NOT NULL REFERENCES knowledge_spaces(id),
    user_id uuid NOT NULL REFERENCES knowledge_accounts(id),
    role text NOT NULL CHECK (role IN ('owner', 'admin', 'editor', 'viewer')),
    joined_at timestamptz NOT NULL,
    PRIMARY KEY (space_id, user_id)
);
CREATE UNIQUE INDEX knowledge_one_owner ON knowledge_memberships(space_id) WHERE role = 'owner';
CREATE INDEX knowledge_memberships_by_user ON knowledge_memberships(user_id, space_id);

CREATE TABLE knowledge_initial_owner_invites (
    id uuid PRIMARY KEY,
    digest bytea NOT NULL UNIQUE CHECK (octet_length(digest) = 32),
    space_id uuid NOT NULL REFERENCES knowledge_spaces(id),
    inviter_id uuid NOT NULL REFERENCES knowledge_accounts(id),
    email text NOT NULL CHECK (email = lower(email)),
    status text NOT NULL CHECK (status IN ('pending', 'accepted', 'revoked', 'superseded')),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at > created_at),
    accepted_at timestamptz,
    CHECK ((status = 'accepted') = (accepted_at IS NOT NULL))
);
CREATE UNIQUE INDEX knowledge_one_pending_owner_invite ON knowledge_initial_owner_invites(space_id) WHERE status = 'pending';

CREATE TABLE knowledge_governance_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_id uuid NOT NULL REFERENCES knowledge_accounts(id),
    space_id uuid NOT NULL REFERENCES knowledge_spaces(id),
    action text NOT NULL,
    request_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
