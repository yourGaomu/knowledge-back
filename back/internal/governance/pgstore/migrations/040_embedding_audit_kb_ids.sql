-- 聚合向量调用可能覆盖多个知识库；此局部索引支持审计详情中的知识库范围筛选。
CREATE INDEX knowledge_governance_audit_embedding_kb_ids
    ON knowledge_governance_audit USING gin (changes jsonb_path_ops)
    WHERE action='kb.embedding.call';
