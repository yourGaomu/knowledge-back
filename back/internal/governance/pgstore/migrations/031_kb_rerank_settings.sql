-- 1. 现有库缺省关闭重排。配置引用同一空间的真实凭证和明确的端点版本。
CREATE TABLE knowledge_kb_rerank_settings (
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    settings_version bigint NOT NULL CHECK (settings_version > 1),
    enabled boolean NOT NULL,
    endpoint_id uuid REFERENCES knowledge_model_endpoints(id),
    endpoint_version integer CHECK (endpoint_version > 0),
    credential_id uuid,
    model_id text,
    candidate_limit integer NOT NULL CHECK (candidate_limit BETWEEN 1 AND 50),
    max_chars_per_candidate integer NOT NULL CHECK (max_chars_per_candidate BETWEEN 64 AND 1200),
    timeout_ms integer NOT NULL CHECK (timeout_ms BETWEEN 500 AND 10000),
    PRIMARY KEY (space_id,kb_id),
    FOREIGN KEY (space_id,kb_id) REFERENCES knowledge_bases(space_id,id) ON DELETE CASCADE,
    FOREIGN KEY (space_id,credential_id) REFERENCES knowledge_model_credentials(space_id,id),
    CHECK ((endpoint_id IS NULL AND endpoint_version IS NULL AND credential_id IS NULL AND model_id IS NULL AND NOT enabled)
        OR (endpoint_id IS NOT NULL AND endpoint_version IS NOT NULL AND credential_id IS NOT NULL AND
            model_id IS NOT NULL AND octet_length(model_id) BETWEEN 1 AND 200))
);
CREATE INDEX knowledge_kb_rerank_credential ON knowledge_kb_rerank_settings(space_id,credential_id) WHERE credential_id IS NOT NULL;
