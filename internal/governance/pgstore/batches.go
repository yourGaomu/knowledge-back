package pgstore

import (
	"context"
	"encoding/json"
	"time"

	"myai-knowledge/internal/governance"
)

const batchSummary = `SELECT b.id,b.space_id,b.kb_id,b.type,COALESCE(b.parent_id::text,'') AS parent_id,b.created_by,u.display_name,b.created_at,b.closed_at,b.total,
    COALESCE(b.operation_key::text,'') AS operation_key,b.fingerprint,b.upload_meta,c.registered,
    c.pending+CASE WHEN b.closed_at IS NULL THEN b.total-c.registered ELSE 0 END AS pending,c.running,c.succeeded,c.failed,c.skipped,c.retryable,
    CASE WHEN b.closed_at IS NULL THEN 'open' WHEN c.pending+c.running>0 THEN 'running'
        WHEN c.failed>0 OR c.registered<b.total THEN 'completed_with_errors' ELSE 'completed' END AS status,
    CASE WHEN b.closed_at IS NOT NULL AND c.pending+c.running=0 THEN greatest(b.closed_at,c.last_update) END AS finished_at
    FROM knowledge_document_batches b JOIN knowledge_accounts u ON u.id=b.created_by
    CROSS JOIN LATERAL (SELECT count(*) registered, count(*) FILTER (WHERE status='queued') pending,
        count(*) FILTER (WHERE status='processing') running, count(*) FILTER (WHERE status='succeeded') succeeded,
        count(*) FILTER (WHERE status IN ('failed','cancelled')) failed, count(*) FILTER (WHERE status='skipped_duplicate') skipped,
        count(*) FILTER (WHERE retryable) retryable,max(updated_at) last_update FROM knowledge_batch_item_state i WHERE i.batch_id=b.id) c`

func scanBatch(row scanner) (b governance.Batch, err error) {
	var meta []byte
	err = row.Scan(&b.ID, &b.Scope.Space, &b.Scope.KB, &b.Type, &b.Parent, &b.Creator.ID, &b.Creator.DisplayName, &b.CreatedAt, &b.ClosedAt, &b.Total,
		&b.Key, &b.Fingerprint, &meta, &b.Registered, &b.Pending, &b.Running, &b.Succeeded, &b.Failed, &b.Skipped, &b.Retryable, &b.Status, &b.FinishedAt)
	if err != nil {
		return b, notFound(err)
	}
	return b, json.Unmarshal(meta, &b.Meta)
}

// Batch 按空间、知识库和 UUID 返回批次状态及统计。
func (t txStore) Batch(ctx context.Context, s governance.DocumentScope, id string) (governance.Batch, error) {
	return scanBatch(t.db.WithContext(ctx).Raw(batchSummary+` WHERE b.space_id=? AND b.kb_id=? AND b.id=?`, s.Space, s.KB, id).Row())
}

// BatchByKey 在当前库内按创建者和幂等键定位原批次。
func (t txStore) BatchByKey(ctx context.Context, s governance.DocumentScope, actor, key string) (governance.Batch, error) {
	return scanBatch(t.db.WithContext(ctx).Raw(batchSummary+` WHERE b.space_id=? AND b.kb_id=? AND b.created_by=? AND b.operation_key=?`, s.Space, s.KB, actor, key).Row())
}

// BatchChild 返回同库父批次对应的唯一直接子批次。
func (t txStore) BatchChild(ctx context.Context, s governance.DocumentScope, id string) (governance.Batch, error) {
	return scanBatch(t.db.WithContext(ctx).Raw(batchSummary+` WHERE b.space_id=? AND b.kb_id=? AND b.parent_id=?`, s.Space, s.KB, id).Row())
}

// Batches 使用已授权库内的时间和 UUID 游标，过滤批次类型和状态。
func (t txStore) Batches(ctx context.Context, s governance.DocumentScope, f governance.BatchFilter) ([]governance.Batch, error) {
	// 1. 游标仅在本库解析；类型与状态均按参数比较。
	rows, err := t.db.WithContext(ctx).Raw(`SELECT q.* FROM (`+batchSummary+` WHERE b.space_id=? AND b.kb_id=?
	    AND (?='' OR b.type=?) AND (NULLIF(?,'') IS NULL OR (b.created_at,b.id)<(SELECT created_at,id FROM knowledge_document_batches WHERE space_id=? AND kb_id=? AND id=NULLIF(?,'')::uuid))) q
	    WHERE (?='' OR q.status=?) ORDER BY q.created_at DESC,q.id DESC LIMIT ?`, s.Space, s.KB, f.Type, f.Type, f.After, s.Space, s.KB, f.After, f.Status, f.Status, f.Limit).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []governance.Batch
	for rows.Next() {
		b, err := scanBatch(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, b)
	}
	return items, rows.Err()
}

const batchItemCols = `id,batch_id,filename,document_id,COALESCE(version_id::text,''),COALESCE(attempt_id::text,''),COALESCE(upload_key::text,''),fingerprint,status,error_code,updated_at`

func scanBatchItem(row scanner, s governance.DocumentScope) (i governance.BatchItem, err error) {
	i.Scope = s
	err = row.Scan(&i.ID, &i.BatchID, &i.Filename, &i.DocumentID, &i.VersionID, &i.AttemptID, &i.UploadKey, &i.Fingerprint, &i.Status, &i.ErrorCode, &i.UpdatedAt)
	return i, notFound(err)
}

// BatchUpload 查找已经成功登记的同键文件或重复跳过项。
func (t txStore) BatchUpload(ctx context.Context, s governance.DocumentScope, id, key string) (governance.BatchItem, error) {
	return scanBatchItem(t.db.WithContext(ctx).Raw(`SELECT `+batchItemCols+` FROM knowledge_batch_item_state WHERE space_id=? AND kb_id=? AND batch_id=? AND upload_key=?`, s.Space, s.KB, id, key).Row(), s)
}

// BatchItems 返回同库批次的具体尝试；retryable 模式取仍可执行的失败项。
func (t txStore) BatchItems(ctx context.Context, s governance.DocumentScope, id string, f governance.BatchFilter, retryable bool) ([]governance.BatchItem, error) {
	rows, err := t.db.WithContext(ctx).Raw(`SELECT `+batchItemCols+` FROM knowledge_batch_item_state WHERE space_id=? AND kb_id=? AND batch_id=?
	    AND (?='' OR status=?) AND (NULLIF(?,'') IS NULL OR id>(SELECT id FROM knowledge_document_batch_items WHERE batch_id=? AND id=NULLIF(?,'')::uuid))
	    AND (NOT ? OR retryable) ORDER BY id LIMIT ?`, s.Space, s.KB, id, f.Status, f.Status, f.After, id, f.After, retryable, f.Limit).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []governance.BatchItem
	for rows.Next() {
		i, err := scanBatchItem(rows, s)
		if err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}

// InsertBatch 登记已校验的范围、类型与操作键。
func (t txStore) InsertBatch(ctx context.Context, b governance.Batch) error {
	meta, err := json.Marshal(b.Meta)
	if err != nil {
		return err
	}
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_document_batches(id,space_id,kb_id,type,parent_id,created_by,created_at,closed_at,total,operation_key,fingerprint,upload_meta)
	    VALUES(?,?,?,?,NULLIF(?,'')::uuid,?,?,?,?,NULLIF(?,'')::uuid,?,?::jsonb)`, b.ID, b.Scope.Space, b.Scope.KB, b.Type, b.Parent, b.Creator.ID, b.CreatedAt, b.ClosedAt, b.Total, b.Key, b.Fingerprint, string(meta)).Error
}

// InsertBatchItem 关联实际尝试；重复跳过项不关联版本或尝试。
func (t txStore) InsertBatchItem(ctx context.Context, i governance.BatchItem, at time.Time) error {
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_document_batch_items(id,space_id,kb_id,batch_id,filename,document_id,version_id,attempt_id,upload_key,fingerprint,created_at)
	    VALUES(?,?,?,?,?,?,NULLIF(?,'')::uuid,NULLIF(?,'')::uuid,NULLIF(?,'')::uuid,?,?)`, i.ID, i.Scope.Space, i.Scope.KB, i.BatchID, i.Filename, i.DocumentID, i.VersionID, i.AttemptID, i.UploadKey, i.Fingerprint, at).Error
}

// CloseBatch 停止指定同库上传批次接收文件；调用方已验证所有权。
func (t txStore) CloseBatch(ctx context.Context, s governance.DocumentScope, id string, at time.Time) error {
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_document_batches SET closed_at=? WHERE space_id=? AND kb_id=? AND id=? AND closed_at IS NULL AND type='upload'`, at, s.Space, s.KB, id).Error
}
