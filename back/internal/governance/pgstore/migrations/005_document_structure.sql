-- 保留已解析版本的现有正文；仅新处理结果写入结构、来源区间和检索文本。
ALTER TABLE knowledge_document_blocks ADD COLUMN structure jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE knowledge_document_chunks ADD COLUMN source_spans jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE knowledge_document_chunks ADD COLUMN index_text text NOT NULL DEFAULT '';
