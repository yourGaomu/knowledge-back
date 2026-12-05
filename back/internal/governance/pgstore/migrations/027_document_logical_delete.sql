-- 1. 增加文档逻辑删除时间；原件和审计历史不在 API 请求事务中做物理删除。
ALTER TABLE knowledge_documents ADD COLUMN deleted_at timestamptz;

CREATE INDEX knowledge_documents_deleted_scope
    ON knowledge_documents(space_id,kb_id,deleted_at,id) WHERE deleted_at IS NOT NULL;

COMMENT ON COLUMN knowledge_documents.deleted_at IS '逻辑删除时间；删除后立即退出内容读取并异步清理搜索投影';
