-- 1. 为平台运行统计提供有界时间区间索引。
CREATE INDEX knowledge_document_attempts_health_finished
    ON knowledge_document_attempts(finished_at,status) WHERE status IN ('completed','failed');

-- 2. 按 UTC 分钟和延迟分桶记录成功检索，只保留最近两个小时使用的槽位。
-- 2.1 槽位循环复用，不保留请求级原文或身份，也不随调用数增长。
CREATE TABLE knowledge_search_latency_minutes (
    slot smallint NOT NULL CHECK (slot BETWEEN 0 AND 119),
    upper_ms integer NOT NULL CHECK (upper_ms BETWEEN 1 AND 120001),
    minute_at timestamptz NOT NULL,
    samples bigint NOT NULL CHECK (samples > 0),
    PRIMARY KEY (slot,upper_ms)
);
