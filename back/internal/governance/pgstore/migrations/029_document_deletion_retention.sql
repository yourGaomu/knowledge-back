-- 1. 逻辑删除与永久清理分开，空值表示保留原件，既有清理候选也默认保留。
ALTER TABLE knowledge_document_deletion_tasks ADD COLUMN purge_after timestamptz;

COMMENT ON COLUMN knowledge_document_deletion_tasks.purge_after IS '经独立数据保留策略批准的最早永久清理时间，空值表示保留';
