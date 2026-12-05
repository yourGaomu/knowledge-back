-- 1. 保存文档逻辑删除后的对象清理任务；原文不复制到任务表或 Redis。
CREATE TABLE knowledge_document_deletion_tasks (
    task_id uuid PRIMARY KEY,
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    document_id uuid NOT NULL UNIQUE REFERENCES knowledge_documents(id) ON DELETE CASCADE,
    next_at timestamptz NOT NULL,
    lease_id uuid,
    lease_until timestamptz,
    done boolean NOT NULL DEFAULT false,
    CHECK ((lease_id IS NULL)=(lease_until IS NULL)),
    FOREIGN KEY (space_id,kb_id) REFERENCES knowledge_bases(space_id,id) ON DELETE CASCADE
);
CREATE INDEX knowledge_document_deletion_tasks_due
    ON knowledge_document_deletion_tasks(done,next_at,task_id);

COMMENT ON TABLE knowledge_document_deletion_tasks IS '逻辑删除文档的原件对象异步清理状态，不保存正文';
