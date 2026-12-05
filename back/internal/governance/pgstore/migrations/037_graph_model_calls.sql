-- 每个领取租约对应一次外发预算预留。后续结算与重试通过不同的租约隔离。
CREATE TABLE knowledge_graph_model_calls (
    lease_id uuid PRIMARY KEY,
    space_id uuid NOT NULL,
    kb_id uuid NOT NULL,
    reserved_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    input_tokens bigint,
    output_tokens bigint,
    FOREIGN KEY (space_id,kb_id) REFERENCES knowledge_bases(space_id,id) ON DELETE CASCADE,
    CHECK ((input_tokens IS NULL)=(output_tokens IS NULL)),
    CHECK (input_tokens IS NULL OR (input_tokens>=0 AND output_tokens>=0 AND finished_at IS NOT NULL))
);
CREATE INDEX knowledge_graph_model_calls_daily ON knowledge_graph_model_calls(space_id,kb_id,reserved_at);
