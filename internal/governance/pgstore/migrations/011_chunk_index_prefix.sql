-- 1. 将标题路径、工作表名和续片表头从完整检索文本中独立保存。
ALTER TABLE knowledge_document_chunks ADD COLUMN index_prefix text NOT NULL DEFAULT '';

-- 2. 对已有数据只在完整检索文本确实以原正文结尾时回填，无法可靠推断的记录保持空前缀。
UPDATE knowledge_document_chunks
SET index_prefix = CASE
    WHEN body = '' THEN index_text
    WHEN right(index_text, length(body)) = body THEN left(index_text, greatest(length(index_text) - length(body), 0))
    ELSE ''
END
WHERE index_prefix = '';
