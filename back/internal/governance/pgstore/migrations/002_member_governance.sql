ALTER TABLE knowledge_initial_owner_invites RENAME TO knowledge_invitations;
ALTER TABLE knowledge_invitations
    ADD COLUMN role text NOT NULL DEFAULT 'owner' CHECK (role IN ('owner', 'admin', 'editor', 'viewer')),
    ADD COLUMN revocation_reason text NOT NULL DEFAULT '' CHECK (revocation_reason IN ('', 'manual', 'issuer'));
ALTER TABLE knowledge_invitations ALTER COLUMN role DROP DEFAULT;
DROP INDEX knowledge_one_pending_owner_invite;
CREATE UNIQUE INDEX knowledge_one_pending_owner_invite ON knowledge_invitations(space_id)
    WHERE status = 'pending' AND role = 'owner';
CREATE UNIQUE INDEX knowledge_one_pending_member_invite ON knowledge_invitations(space_id, email)
    WHERE status = 'pending' AND role <> 'owner';
CREATE INDEX knowledge_invitations_by_issuer ON knowledge_invitations(space_id, inviter_id)
    WHERE status = 'pending';
CREATE INDEX knowledge_invitations_by_space ON knowledge_invitations(space_id, created_at DESC);

ALTER TABLE knowledge_governance_audit
    ADD COLUMN target_id uuid,
    ADD COLUMN previous_role text,
    ADD COLUMN new_role text;
