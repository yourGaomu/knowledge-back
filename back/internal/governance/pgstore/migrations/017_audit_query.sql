-- 1. 扩展治理审计的查询维度；既有事件按已提交成功的用户操作回填。
ALTER TABLE knowledge_governance_audit
    ADD COLUMN actor_type text NOT NULL DEFAULT 'user' CHECK (actor_type IN ('user','mcp_token','api_token','system')),
    ADD COLUMN actor_ref text,
    ADD COLUMN actor_name text,
    ADD COLUMN resource_type text NOT NULL DEFAULT 'space',
    ADD COLUMN result text NOT NULL DEFAULT 'success' CHECK (result IN ('success','denied','failed')),
    ADD COLUMN ip inet,
    ADD COLUMN user_agent text;

UPDATE knowledge_governance_audit
SET actor_ref = actor_id::text,
    resource_type = CASE
        WHEN action LIKE '%invitation%' OR action LIKE 'member.invite%' THEN 'invitation'
        WHEN action LIKE 'space.%' THEN 'space'
        WHEN action LIKE 'member.%' THEN 'membership'
        WHEN action LIKE 'kb.%' THEN 'knowledge_base'
        WHEN action LIKE 'doc.%' THEN 'document'
        WHEN action LIKE 'chunk.%' THEN 'chunk'
        WHEN action LIKE 'batch.%' THEN 'batch'
        WHEN action LIKE 'mcp.token.%' THEN 'mcp_token'
        WHEN action LIKE 'account.%' THEN 'account'
        ELSE 'space'
    END;

CREATE INDEX knowledge_governance_audit_space_cursor
    ON knowledge_governance_audit(space_id,created_at DESC,id DESC);
CREATE INDEX knowledge_governance_audit_kb_cursor
    ON knowledge_governance_audit(space_id,kb_id,created_at DESC,id DESC);
CREATE INDEX knowledge_governance_audit_actor_cursor
    ON knowledge_governance_audit(actor_type,actor_ref,created_at DESC,id DESC);
CREATE INDEX knowledge_governance_audit_action_cursor
    ON knowledge_governance_audit(action,created_at DESC,id DESC);
CREATE INDEX knowledge_governance_audit_mcp_usage
    ON knowledge_governance_audit(space_id,target_id,created_at DESC,id DESC)
    WHERE action='mcp.tool_call';
