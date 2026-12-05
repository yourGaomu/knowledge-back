-- 1. 固定每次发布开始时的元数据版本；发布期间值变化时在提交后触发收敛投影。
ALTER TABLE knowledge_publications
    ADD COLUMN metadata_version integer NOT NULL DEFAULT 1 CHECK (metadata_version > 0);

COMMENT ON COLUMN knowledge_publications.metadata_version IS '本次发布开始时读取的文档元数据版本';
