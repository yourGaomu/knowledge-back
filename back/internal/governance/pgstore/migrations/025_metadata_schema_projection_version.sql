-- 1. 在每个 Chunk 投影和待执行任务中绑定元数据 Schema 版本，阻断过期定义任务。
ALTER TABLE knowledge_document_metadata_projections
    ADD COLUMN schema_version integer NOT NULL DEFAULT 1 CHECK (schema_version > 0);

ALTER TABLE knowledge_publications
    ADD COLUMN metadata_schema_version integer NOT NULL DEFAULT 1 CHECK (metadata_schema_version > 0);

-- 2. OpenSearch 的 BM25 与向量索引使用同一固定整数字段，不为租户字段扩展 mapping。
COMMENT ON COLUMN knowledge_document_metadata_projections.schema_version IS '本投影使用的知识库元数据 Schema 版本';
