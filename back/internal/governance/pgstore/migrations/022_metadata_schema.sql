-- 1. 每个知识库存储一份类型化字段 Schema；字段正文仅放受限 JSONB 数组。
CREATE TABLE knowledge_kb_metadata_schemas (
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    version integer NOT NULL CHECK (version > 0),
    fields jsonb NOT NULL CHECK (CASE WHEN jsonb_typeof(fields)='array' THEN jsonb_array_length(fields)<=20 ELSE false END),
    updated_by uuid NOT NULL REFERENCES knowledge_accounts(id),
    updated_at timestamptz NOT NULL,
    PRIMARY KEY(space_id,kb_id),
    FOREIGN KEY(space_id,kb_id) REFERENCES knowledge_bases(space_id,id) ON DELETE CASCADE
);

-- 2. 无记录知识库由应用层读取为版本 1 的空 Schema；只有显式修改后才创建本表行。
COMMENT ON TABLE knowledge_kb_metadata_schemas IS '知识库自定义元数据字段权威定义及乐观版本';
