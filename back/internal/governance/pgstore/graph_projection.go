package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
)

// KBGraphSettings 返回库的抽取配置。入参需包含空间和库，缺省为关闭的版本 1。
func (t txStore) KBGraphSettings(ctx context.Context, scope governance.DocumentScope) (out governance.KBGraphSettings, err error) {
	var endpoint, credential, model string
	var version int
	err = t.db.WithContext(ctx).Raw(`SELECT settings_version,enabled,COALESCE(endpoint_id::text,''),COALESCE(endpoint_version,0),COALESCE(credential_id::text,''),COALESCE(model_id,'')
	    FROM knowledge_kb_graph_settings WHERE space_id=? AND kb_id=?`, scope.Space, scope.KB).
		Row().Scan(&out.Version, &out.Enabled, &endpoint, &version, &credential, &model)
	if errors.Is(err, sql.ErrNoRows) {
		return governance.KBGraphSettings{Version: 1}, nil
	}
	if err == nil && endpoint != "" {
		out.Binding = &governance.KBModelBinding{EndpointID: endpoint, EndpointVersion: version, CredentialID: credential, ModelID: model}
	}
	return out, err
}

// SaveKBGraphSettings 更新库设置和同一事务内的图谱待同步版本。版本不匹配时返回稳定错误。
func (t txStore) SaveKBGraphSettings(ctx context.Context, scope governance.DocumentScope, settings governance.KBGraphSettings, expected int64) error {
	// 1. 保存图谱抽取设置；显式禁用时同时解除凭证绑定。
	var endpoint, version, credential, model any
	if b := settings.Binding; b != nil {
		endpoint, version, credential, model = b.EndpointID, b.EndpointVersion, b.CredentialID, b.ModelID
	}
	db := t.db.WithContext(ctx)
	result := db.Exec(`INSERT INTO knowledge_kb_graph_settings(space_id,kb_id,settings_version,enabled,endpoint_id,endpoint_version,credential_id,model_id)
	    VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(space_id,kb_id) DO UPDATE SET settings_version=excluded.settings_version,
	    enabled=excluded.enabled,endpoint_id=excluded.endpoint_id,endpoint_version=excluded.endpoint_version,
	    credential_id=excluded.credential_id,model_id=excluded.model_id
	    WHERE knowledge_kb_graph_settings.settings_version=?`, scope.Space, scope.KB, settings.Version, settings.Enabled,
		endpoint, version, credential, model, expected)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrKBSettingsStale
	}
	// 2. 同步知识库公开通道状态，供前端入口和搜索能力检查使用。
	result = db.Exec(`UPDATE knowledge_bases SET graph=? WHERE space_id=? AND id=?`, settings.Enabled, scope.Space, scope.KB)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrNotFound
	}
	// 3. 启用或换绑时追补当前可见版本；禁用时也覆盖已撤下但仍待清理的现行版本。
	return db.Exec(`SELECT knowledge_mark_graph_projection(v.id,0) FROM knowledge_document_versions v
	    JOIN knowledge_documents d ON d.id=v.document_id
	    WHERE v.space_id=? AND v.kb_id=? AND v.published_seq IS NOT NULL AND v.superseded_seq IS NULL
	      AND (NOT ? OR (d.withdrawn_at IS NULL AND d.deleted_at IS NULL))`, scope.Space, scope.KB, settings.Enabled).Error
}

const graphProjectionSource = ` FROM knowledge_graph_projections p
    JOIN knowledge_document_versions v ON v.id=p.version_id
    JOIN knowledge_documents d ON (d.space_id,d.kb_id,d.id)=(v.space_id,v.kb_id,v.document_id)
    JOIN knowledge_kb_graph_settings g ON (g.space_id,g.kb_id)=(v.space_id,v.kb_id)
    JOIN knowledge_bases k ON (k.space_id,k.id)=(v.space_id,v.kb_id)
    JOIN knowledge_spaces s ON s.id=v.space_id`

const graphVersionActive = `(g.enabled AND v.status='completed' AND v.published_seq IS NOT NULL
    AND v.published_seq<=k.published_seq AND v.superseded_seq IS NULL AND d.withdrawn_at IS NULL AND d.deleted_at IS NULL)`

const graphScopeActive = `(k.status='active' AND s.status='active')`

// PendingGraphProjections 接收扫描上限并返回可领取的尝试 UUID；暂停库的抽取在恢复后可继续领取。
func (s Store) PendingGraphProjections(ctx context.Context, limit int) (ids []string, err error) {
	err = s.DB.WithContext(ctx).Raw(`SELECT p.attempt_id`+graphProjectionSource+`
	    WHERE NOT p.paused AND p.next_at<=now() AND (p.lease_until IS NULL OR p.lease_until<=now())
	      AND (NOT `+graphVersionActive+` OR `+graphScopeActive+` OR EXISTS (
	        SELECT 1 FROM knowledge_document_chunks c WHERE c.version_id=v.id AND c.ordinal=p.ordinal AND c.disabled_code IS NOT NULL))
	    ORDER BY p.next_at,p.attempt_id LIMIT ?`, limit).Scan(&ids).Error
	return
}

// ClaimGraphProjection 按尝试 UUID 在治理写事务中领取下一个来源切片，无任务时返回 ErrNotFound。
func (t txStore) ClaimGraphProjection(ctx context.Context, id string, leaseTTL time.Duration) (job governance.GraphWork, err error) {
	// 1. 只由已持久化的尝试解析目标；旧投递和有效租约不重复领取。
	lease := uuid.NewString()
	db := t.db.WithContext(ctx)
	update := db.Exec(`UPDATE knowledge_graph_projections SET lease_id=?,lease_until=now()+?*interval '1 second' WHERE attempt_id=?
	    AND NOT paused AND next_at<=now() AND (lease_until IS NULL OR lease_until<=now())`, lease, leaseTTL.Seconds(), id)
	if update.Error != nil {
		return job, update.Error
	}
	if update.RowsAffected != 1 {
		return job, governance.ErrNotFound
	}
	// 2. 事务内检查可见性，旧来源只取标识和修订号用于清理。
	job, err = t.GraphProjection(ctx, id, lease)
	if errors.Is(err, governance.ErrNotFound) {
		return job, db.Exec(`DELETE FROM knowledge_graph_projections WHERE attempt_id=? AND lease_id=?`, id, lease).Error
	}
	return job, err
}

// GraphProjection 在一个数据库快照中重读当前租约及固定的下一个切片，出站前和响应后均可使用。
func (t txStore) GraphProjection(ctx context.Context, id, lease string) (job governance.GraphWork, err error) {
	job.ID, job.Lease = id, lease
	// 1. 本批次一次只承载一个切片；禁用图谱、撤下、换版和切片停用时不从数据库返回正文。
	current := `(` + graphVersionActive + ` AND c.disabled_code IS NULL)`
	err = t.db.WithContext(ctx).Raw(`SELECT v.space_id,v.kb_id,v.id,p.epoch,g.settings_version,c.id,c.ordinal,c.revision,
	    CASE WHEN `+current+` THEN v.published_seq ELSE 0 END,
	    CASE WHEN `+current+` AND `+graphScopeActive+` THEN COALESCE(c.edited_body,c.body) ELSE '' END,
	    p.ordinal>0 OR c.ordinal>=v.chunk_count,`+graphScopeActive+`,p.failure_count
	    `+graphProjectionSource+` JOIN LATERAL (
	      SELECT x.id,x.ordinal,x.revision,x.disabled_code,x.edited_body,x.body FROM knowledge_document_chunks x
	      WHERE x.version_id=v.id AND x.ordinal>=CASE WHEN p.ordinal>0 THEN p.ordinal ELSE p.acknowledged_ordinal+1 END
	        AND (p.ordinal=0 OR x.ordinal=p.ordinal) ORDER BY x.ordinal LIMIT 1
	    ) c ON TRUE WHERE p.attempt_id=? AND p.lease_id=? AND p.lease_until>now()`, id, lease).Row().Scan(
		&job.Scope.Space, &job.Scope.KB, &job.Version, &job.Epoch, &job.SettingsVersion, &job.Chunk, &job.Ordinal, &job.Revision,
		&job.VisibleFrom, &job.Text, &job.Last, &job.Active, &job.Failures)
	if err != nil {
		return governance.GraphWork{}, notFound(err)
	}
	return job, nil
}

// FinishGraphProjection 仅允许匹配来源纪元和租约的任务确认，失败时保存重试时间和脱敏原因。
func (t txStore) FinishGraphProjection(ctx context.Context, job governance.GraphWork, retry governance.GraphRetry) error {
	db := t.db.WithContext(ctx)
	// 1. 先处理退避，保留原游标。源事务可用新 UUID 替换此任务。
	if retry.Code != "" {
		return db.Exec(`UPDATE knowledge_graph_projections SET lease_id=NULL,lease_until=NULL,next_at=?,failure_code=?,failure_count=?,paused=?
	        WHERE attempt_id=? AND epoch=? AND lease_id=? AND lease_until>now()`, retry.NextAt, retry.Code, retry.Failures, retry.Paused, job.ID, job.Epoch, job.Lease).Error
	}
	if job.Last {
		return db.Exec(`DELETE FROM knowledge_graph_projections WHERE attempt_id=? AND epoch=? AND lease_id=? AND lease_until>now()`,
			job.ID, job.Epoch, job.Lease).Error
	}
	// 2. 已确认的扫描推进一个切片，后续执行从游标续跑。
	return db.Exec(`UPDATE knowledge_graph_projections SET acknowledged_ordinal=?,next_at=now(),lease_id=NULL,lease_until=NULL,failure_code='',failure_count=0
	    WHERE attempt_id=? AND epoch=? AND lease_id=? AND lease_until>now()`, job.Ordinal, job.ID, job.Epoch, job.Lease).Error
}

// ResumeGraphProjection 重新排队指定库内生效版本的失败任务，保留来源纪元和已确认游标。
// 入参为空间、库和版本 UUID；出参是实际重排的行数或持久化错误。当日预算仍由 Worker 检查。
func (t txStore) ResumeGraphProjection(ctx context.Context, scope governance.DocumentScope, id string) (int64, error) {
	// 1. 仅恢复失败且没有有效租约的任务。换掉队列标识，避免旧投递占用去重窗口。
	result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_graph_projections p SET attempt_id=gen_random_uuid(),
	    next_at=now(),lease_id=NULL,lease_until=NULL,failure_code='',failure_count=0,paused=false
	    FROM knowledge_document_versions v JOIN knowledge_documents d ON d.id=v.document_id
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(v.space_id,v.kb_id)
	    JOIN knowledge_kb_graph_settings g ON (g.space_id,g.kb_id)=(v.space_id,v.kb_id)
	    WHERE p.version_id=v.id AND v.space_id=? AND v.kb_id=? AND v.id=? AND `+graphVersionActive+`
	      AND p.failure_code NOT IN ('','source_changed','budget_exhausted') AND (p.lease_until IS NULL OR p.lease_until<=now())`,
		scope.Space, scope.KB, id)
	return result.RowsAffected, result.Error
}

// ReserveGraphBudget 在同一事务计入空间与知识库两级 UTC 日用量，失败回滚整次预留。
func (t txStore) ReserveGraphBudget(ctx context.Context, scope governance.DocumentScope, size int, limits governance.GraphBudget) error {
	// 1. 采用数据库时间和固定的作用域顺序，在并发工作节点之间共享上限。
	for _, item := range []struct {
		id    string
		calls int
		bytes int64
	}{{uuid.Nil.String(), limits.SpaceCalls, limits.SpaceInputBytes}, {scope.KB, limits.KBCalls, limits.KBInputBytes}} {
		if item.calls < 1 || int64(size) > item.bytes {
			return governance.ErrGraphBudget
		}
		result := t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_graph_daily_usage(space_id,scope_id,usage_day,calls,input_bytes)
	        VALUES(?,?,(now() AT TIME ZONE 'UTC')::date,1,?)
	        ON CONFLICT(space_id,scope_id,usage_day) DO UPDATE SET calls=knowledge_graph_daily_usage.calls+1,
	        input_bytes=knowledge_graph_daily_usage.input_bytes+excluded.input_bytes
	        WHERE knowledge_graph_daily_usage.calls<? AND knowledge_graph_daily_usage.input_bytes+excluded.input_bytes<=?`,
			scope.Space, item.id, size, item.calls, item.bytes)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return governance.ErrGraphBudget
		}
	}
	return nil
}

// AuditGraphReservation 记录系统已授权的外发尝试；与两级预算使用同一事务。
func (t txStore) AuditGraphReservation(ctx context.Context, work governance.GraphWork, endpointID string, endpointVersion int) error {
	db := t.db.WithContext(ctx)
	if err := db.Exec(`INSERT INTO knowledge_graph_model_calls(lease_id,space_id,kb_id) VALUES(?,?,?)`, work.Lease, work.Scope.Space, work.Scope.KB).Error; err != nil {
		return err
	}
	return db.Exec(`INSERT INTO knowledge_governance_audit
	    (actor_id,actor_type,actor_ref,space_id,kb_id,request_id,action,target_id,resource_type,changes)
	    VALUES(NULL,'system','graph_worker',?,?,?,'kb.graph.reserve',?,'chunk',
	      jsonb_build_object('endpoint_id',?::uuid,'endpoint_version',?::int,'input_bytes',?::int,'settings_version',?::bigint,'ordinal',?::int,'call_id',?::uuid))`,
		work.Scope.Space, work.Scope.KB, work.ID, work.Chunk, endpointID, endpointVersion, len(work.Text), work.SettingsVersion, work.Ordinal, work.Lease).Error
}

// FinishGraphModelCall 按预留租约持久化供应商用量及系统审计。已经结算的租约以幂等成功返回。
func (t txStore) FinishGraphModelCall(ctx context.Context, work governance.GraphWork, out governance.GraphCallResult) error {
	var input, output *int64
	if out.Usage != nil {
		input, output = &out.Usage.Input, &out.Usage.Output
	}
	db := t.db.WithContext(ctx)
	// 1. 只结算相同作用域的预留，保留调用开始日并拒绝重复累计。
	res := db.Exec(`UPDATE knowledge_graph_model_calls SET finished_at=now(),input_tokens=?,output_tokens=?
		WHERE lease_id=? AND space_id=? AND kb_id=? AND finished_at IS NULL`, input, output, work.Lease, work.Scope.Space, work.Scope.KB)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		var exists bool
		if err := db.Raw(`SELECT EXISTS (SELECT 1 FROM knowledge_graph_model_calls WHERE lease_id=? AND space_id=? AND kb_id=? AND finished_at IS NOT NULL)`,
			work.Lease, work.Scope.Space, work.Scope.KB).Row().Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		return governance.ErrNotFound
	}
	// 2. 审计与用量结算同事务，审计保存可关联的调用编号及脱敏摘要。
	return db.Exec(`INSERT INTO knowledge_governance_audit
		(actor_id,actor_type,actor_ref,space_id,kb_id,request_id,action,target_id,resource_type,result,changes)
		VALUES(NULL,'system','graph_worker',?,?,?,'kb.graph.call',?,'chunk',?,
			jsonb_strip_nulls(jsonb_build_object('call_id',?::uuid,'code',NULLIF(?,''),'input_tokens',?::bigint,'output_tokens',?::bigint)))`,
		work.Scope.Space, work.Scope.KB, work.ID, work.Chunk, out.Outcome, work.Lease, out.Code, input, output).Error
}

// GraphFailure 按空间、库和已授权版本返回可公开的错误与暂停标记，无失败时返回零值。
func (t txStore) GraphFailure(ctx context.Context, scope governance.DocumentScope, id string) (out governance.GraphFailure, err error) {
	// 1. 优先返回已经暂停的任务，从当前版本内读取失败码及重试状态。
	err = t.db.WithContext(ctx).Raw(`SELECT p.failure_code,p.paused FROM knowledge_graph_projections p
	    JOIN knowledge_document_versions v ON v.id=p.version_id
	    WHERE v.space_id=? AND v.kb_id=? AND v.id=? AND p.failure_code NOT IN ('','source_changed')
	    ORDER BY (p.failure_code='budget_exhausted') DESC,p.paused DESC,p.next_at DESC,p.ordinal LIMIT 1`, scope.Space, scope.KB, id).Row().Scan(&out.Code, &out.Paused)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}

// GraphStatusSummary 返回库中生效版本的图谱状态汇总。未发布文档归为 disabled，用量按 UTC 日读取。
func (t txStore) GraphStatusSummary(ctx context.Context, scope governance.DocumentScope) (out governance.GraphStatusSummary, err error) {
	db := t.db.WithContext(ctx)
	// 1. 汇总正式版本及未发布文档，沿用文档状态表达式。
	rows, err := db.Raw(`SELECT `+graphStateExpr+` AS graph_state,count(*) FROM knowledge_documents d
		LEFT JOIN knowledge_document_versions v ON v.document_id=d.id AND v.published_seq IS NOT NULL AND v.superseded_seq IS NULL
		WHERE d.space_id=? AND d.kb_id=? AND d.deleted_at IS NULL GROUP BY graph_state`, scope.Space, scope.KB).Rows()
	if err != nil {
		return out, err
	}
	defer rows.Close()
	out.Documents = map[string]int{"disabled": 0, "pending": 0, "running": 0, "ready": 0, "failed": 0, "budget_exceeded": 0}
	for rows.Next() {
		var status string
		var count int
		if err = rows.Scan(&status, &count); err != nil {
			return out, err
		}
		out.Documents[status] = count
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if err = rows.Close(); err != nil {
		return out, err
	}
	// 2. 只读当前知识库的原文字节与请求预算，跨库空间总量不从此端点暴露。
	err = db.Raw(`SELECT COALESCE(sum(calls),0),COALESCE(sum(input_bytes),0) FROM knowledge_graph_daily_usage
		WHERE space_id=? AND scope_id=? AND usage_day=(now() AT TIME ZONE 'UTC')::date`, scope.Space, scope.KB).Row().Scan(&out.Calls, &out.InputBytes)
	if err != nil {
		return out, err
	}
	// 3. 汇总当日预留调用中供应商已报告的用量，缺失用量保留独立的覆盖计数。
	err = db.Raw(`SELECT count(input_tokens),count(*) FILTER (WHERE finished_at IS NOT NULL),
		sum(input_tokens),sum(output_tokens) FROM knowledge_graph_model_calls WHERE space_id=? AND kb_id=?
		AND reserved_at>=date_trunc('day',now(),'UTC') AND reserved_at<date_trunc('day',now(),'UTC')+interval '24 hours'`,
		scope.Space, scope.KB).Row().Scan(&out.UsageReportedCalls, &out.SettledCalls, &out.InputTokens, &out.OutputTokens)
	return
}
