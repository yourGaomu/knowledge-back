-- 1. 记录同一切片的失败次数及暂停状态，部署后旧任务从新的重试次数开始。
ALTER TABLE knowledge_graph_projections
    ADD COLUMN failure_count integer NOT NULL DEFAULT 0 CHECK (failure_count >= 0),
    ADD COLUMN paused boolean NOT NULL DEFAULT false;

-- 2. 扫描队列只查询可执行任务，暂停记录仍供文档状态和人工处理读取。
DROP INDEX knowledge_graph_projection_due;
CREATE INDEX knowledge_graph_projection_due ON knowledge_graph_projections(next_at,attempt_id) WHERE NOT paused;

-- 3. 新配置、发布、撤下和切片修订沿用已有登记入口，并重置对应任务的暂停状态。
CREATE OR REPLACE FUNCTION knowledge_mark_graph_projection(target_version uuid,target_ordinal integer) RETURNS void LANGUAGE sql AS $$
    INSERT INTO knowledge_graph_projections(version_id,ordinal) VALUES(target_version,target_ordinal)
    ON CONFLICT(version_id,ordinal) DO UPDATE SET attempt_id=excluded.attempt_id,epoch=excluded.epoch,
        acknowledged_ordinal=0,next_at=excluded.next_at,lease_id=NULL,lease_until=NULL,failure_code='',failure_count=0,paused=false
    WHERE knowledge_graph_projections.epoch < excluded.epoch;
    UPDATE knowledge_graph_projections SET attempt_id=gen_random_uuid(),next_at=now(),
        lease_id=NULL,lease_until=NULL,failure_code='',failure_count=0,paused=false
    WHERE version_id=target_version AND paused AND (
        (target_ordinal=0 AND ordinal>0) OR
        (target_ordinal>0 AND ordinal=0 AND acknowledged_ordinal+1=target_ordinal)
    );
$$;
