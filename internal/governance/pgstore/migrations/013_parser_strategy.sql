-- 解析策略配置由 PostgreSQL 保存，环境变量只负责决定 OpenSandbox 是否能被注册。
CREATE TABLE knowledge_parser_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    active_strategy_id text NOT NULL DEFAULT 'grpc_v1',
    version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
    updated_by uuid REFERENCES knowledge_accounts(id),
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO knowledge_parser_settings(singleton,active_strategy_id,version)
VALUES (true,'grpc_v1',1)
ON CONFLICT (singleton) DO NOTHING;

-- 每次解析尝试保存策略及配置版本，管理员切换不影响已入队任务。
ALTER TABLE knowledge_document_attempts
    ADD COLUMN parser_strategy_id text NOT NULL DEFAULT 'grpc_v1',
    ADD COLUMN parser_config_version bigint NOT NULL DEFAULT 1 CHECK (parser_config_version > 0);
CREATE INDEX knowledge_document_attempt_parser ON knowledge_document_attempts(parser_strategy_id,parser_config_version);
