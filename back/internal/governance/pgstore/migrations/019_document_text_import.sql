-- 文本导入使用正式文档版本和尝试流程，来源类型及幂等摘要保存在权威文档记录。
ALTER TABLE knowledge_documents
    ADD COLUMN source_type text NOT NULL DEFAULT 'upload'
        CHECK (source_type IN ('upload','text','url')),
    ADD COLUMN text_import_key uuid,
    ADD COLUMN text_import_fingerprint text;

-- 既有公开 URL 文档按原始来源地址回填；其余历史文档仍为文件上传。
UPDATE knowledge_documents SET source_type='url' WHERE source_url IS NOT NULL;

ALTER TABLE knowledge_documents
    ADD CONSTRAINT knowledge_documents_source_url_consistent CHECK (
        (source_type='url' AND source_url IS NOT NULL) OR
        (source_type<>'url' AND source_url IS NULL)
    ),
    ADD CONSTRAINT knowledge_documents_text_import_operation CHECK (
        (text_import_key IS NULL AND text_import_fingerprint IS NULL) OR
        (source_type='text' AND text_import_key IS NOT NULL AND text_import_fingerprint IS NOT NULL
            AND length(text_import_fingerprint)=64)
    );

CREATE UNIQUE INDEX knowledge_documents_text_import_key
    ON knowledge_documents(space_id,kb_id,created_by,text_import_key)
    WHERE text_import_key IS NOT NULL;
