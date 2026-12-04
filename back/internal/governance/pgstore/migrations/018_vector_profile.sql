-- 1. 把向量空间身份和物理索引目标绑定到知识库，不将模型密钥写入业务表。
ALTER TABLE knowledge_bases
    ADD COLUMN vector_profile_hash text,
    ADD COLUMN vector_publication_target text,
    ADD CHECK (vector_profile_hash IS NULL OR (vector AND vector_profile_hash ~ '^[a-f0-9]{64}$')),
    ADD CHECK (vector_publication_target IS NULL OR (vector AND published_seq > 0));

-- 1.1 迁移前的 vector 开关没有 Profile 或向量投影，清除未实现的旧声明，不保留兼容假状态。
UPDATE knowledge_bases SET vector=false WHERE vector AND vector_profile_hash IS NULL;

-- 2. 发布、撤下清理和切片修订同步都保存独立向量目标，部分失败可幂等重试。
ALTER TABLE knowledge_publications
    ADD COLUMN vector_target text,
    ADD COLUMN vector_profile_hash text;
ALTER TABLE knowledge_withdrawal_cleanup
    ADD COLUMN vector_target text,
    ADD COLUMN vector_profile_hash text;
ALTER TABLE knowledge_chunk_projections
    ADD COLUMN vector_target text,
    ADD COLUMN vector_profile_hash text;

CREATE INDEX knowledge_publications_vector_due
    ON knowledge_publications(vector_target,next_at,attempt_id)
    WHERE vector_target IS NOT NULL AND status='pending';
