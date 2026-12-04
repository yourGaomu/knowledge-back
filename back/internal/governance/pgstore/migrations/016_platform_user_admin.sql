ALTER TABLE knowledge_accounts
    ADD COLUMN last_login_at timestamptz;

ALTER TABLE knowledge_governance_audit
    ALTER COLUMN space_id DROP NOT NULL;

CREATE INDEX knowledge_governance_audit_created_at
    ON knowledge_governance_audit(created_at DESC, id DESC);
