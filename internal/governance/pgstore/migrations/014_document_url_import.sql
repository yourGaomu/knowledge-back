-- 上传历史保持无 URL。幂等键按空间、库及创建者隔离，在文档登记事务内写入。
ALTER TABLE knowledge_documents
    ADD COLUMN source_url text CHECK (length(source_url) BETWEEN 1 AND 2048),
    ADD COLUMN url_import_key uuid,
    ADD COLUMN url_import_fingerprint text,
    ADD CONSTRAINT knowledge_documents_url_import_operation CHECK (
        (url_import_key IS NULL AND url_import_fingerprint IS NULL) OR
        (source_url IS NOT NULL AND url_import_key IS NOT NULL AND url_import_fingerprint IS NOT NULL
            AND length(url_import_fingerprint)=64)
    );

CREATE UNIQUE INDEX knowledge_documents_url_import_key
    ON knowledge_documents(space_id,kb_id,created_by,url_import_key) WHERE url_import_key IS NOT NULL;
