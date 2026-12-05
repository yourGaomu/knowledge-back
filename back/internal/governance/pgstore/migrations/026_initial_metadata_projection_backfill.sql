-- 1. 为升级前已发布文档登记一次可恢复投影，使新增严格映射字段及版本 1 元数据可检索。
--    Worker 只会在配置并验证对应物理索引后处理任务；队列不携带正文或元数据值。
INSERT INTO knowledge_document_metadata_projections(
    document_id,attempt_id,target,vector_target,vector_profile_hash,version_id,epoch,
    metadata_version,schema_version,request_id,acknowledged_ordinal,next_at
)
SELECT d.id,gen_random_uuid(),k.publication_target,
    CASE WHEN k.vector THEN k.vector_publication_target END,
    CASE WHEN k.vector THEN k.vector_profile_hash END,
    cv.id,nextval('knowledge_projection_write_epoch'),d.metadata_version,
    COALESCE(ms.version,1),gen_random_uuid(),0,now()
FROM knowledge_documents d
JOIN knowledge_bases k ON (k.space_id,k.id)=(d.space_id,d.kb_id)
JOIN knowledge_document_versions cv ON cv.document_id=d.id
    AND cv.published_seq IS NOT NULL AND cv.superseded_seq IS NULL
LEFT JOIN knowledge_kb_metadata_schemas ms ON (ms.space_id,ms.kb_id)=(d.space_id,d.kb_id)
WHERE d.withdrawn_at IS NULL AND k.status='active' AND k.bm25
    AND k.publication_target IS NOT NULL
    AND (NOT k.vector OR (k.vector_publication_target IS NOT NULL AND k.vector_profile_hash IS NOT NULL))
ON CONFLICT(document_id) DO UPDATE SET
    attempt_id=excluded.attempt_id,target=excluded.target,vector_target=excluded.vector_target,
    vector_profile_hash=excluded.vector_profile_hash,version_id=excluded.version_id,epoch=excluded.epoch,
    metadata_version=excluded.metadata_version,schema_version=excluded.schema_version,
    request_id=excluded.request_id,acknowledged_ordinal=0,next_at=excluded.next_at,
    lease_id=NULL,lease_until=NULL;

-- 2. 与上述任务在同一迁移事务标记待收敛文档；未发布或未绑定索引的文档不受影响。
UPDATE knowledge_documents d SET metadata_sync='pending'
FROM knowledge_document_metadata_projections p
WHERE p.document_id=d.id AND p.metadata_version=d.metadata_version AND d.withdrawn_at IS NULL;
