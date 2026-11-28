-- 独立的索引写版本，不因释放并复用知识库可见序号而回退。
CREATE SEQUENCE knowledge_projection_write_epoch AS bigint START WITH 281474976710656;
ALTER TABLE knowledge_publications ADD COLUMN write_epoch bigint CHECK (write_epoch >= 281474976710656);
ALTER TABLE knowledge_document_attempts DROP CONSTRAINT knowledge_document_attempts_trigger_check;
ALTER TABLE knowledge_document_attempts ADD CHECK (trigger IN ('upload','retry','restore'));

ALTER TABLE knowledge_documents ADD COLUMN restore_attempt_id uuid REFERENCES knowledge_publications(attempt_id),
    ADD CHECK (restore_attempt_id IS NULL OR withdrawn_at IS NOT NULL);

-- 一次撤下只保留当前清理任务；重建任务会更换 UUID 和写版本，旧租约不能提交。
CREATE TABLE knowledge_withdrawal_cleanup (
    attempt_id uuid PRIMARY KEY,
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    document_id uuid NOT NULL UNIQUE,
    target text NOT NULL,
    write_epoch bigint NOT NULL DEFAULT nextval('knowledge_projection_write_epoch'),
    cursor_id uuid,
    next_at timestamptz NOT NULL,
    lease_id uuid,
    lease_until timestamptz,
    done boolean NOT NULL DEFAULT false,
    CHECK ((lease_id IS NULL) = (lease_until IS NULL)),
    CHECK (NOT done OR lease_id IS NULL),
    FOREIGN KEY (space_id,kb_id,document_id) REFERENCES knowledge_documents(space_id,kb_id,id)
);
CREATE INDEX knowledge_withdrawal_cleanup_due ON knowledge_withdrawal_cleanup(target,next_at,attempt_id) WHERE NOT done;

-- 兼容已撤下的 007 数据，仅登记重试任务；升级不修改现有 OpenSearch 索引。
INSERT INTO knowledge_withdrawal_cleanup(attempt_id,space_id,kb_id,document_id,target,next_at)
SELECT gen_random_uuid(),d.space_id,d.kb_id,d.id,k.publication_target,now()
FROM knowledge_documents d JOIN knowledge_bases k ON (k.space_id,k.id)=(d.space_id,d.kb_id)
WHERE d.withdrawn_at IS NOT NULL AND k.publication_target IS NOT NULL;

-- 007 曾只在 Worker 下一阶段取消解析；迁移时主动撤销旧尝试，避免恢复后旧任务继续。
UPDATE knowledge_document_attempts a SET status='cancelled',finished_at=now(),lease_id=NULL,lease_until=NULL
FROM knowledge_document_versions v JOIN knowledge_documents d ON d.id=v.document_id
WHERE a.version_id=v.id AND d.withdrawn_at IS NOT NULL AND a.status IN ('queued','processing');
UPDATE knowledge_document_versions v SET status='cancelled',error_code='document_withdrawn'
FROM knowledge_documents d WHERE d.id=v.document_id AND d.withdrawn_at IS NOT NULL AND v.status IN ('queued','processing');
