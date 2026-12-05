package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"myai-knowledge/internal/governance"
)

// LoadEmbeddingBackfill 按任务 UUID 读取活动空间与知识库下的待重建绑定和租约。
func (t txStore) LoadEmbeddingBackfill(ctx context.Context, id string) (out governance.EmbeddingBackfill, err error) {
	// 1. 通过当前待应用指针限定 Worker 范围，队列没有提供空间、文件或端点等业务参数。
	err = t.db.WithContext(ctx).Raw(`SELECT j.space_id,j.kb_id,COALESCE(j.shadow_target,''),
	    COALESCE(j.base_version_id::text,''),j.base_ordinal,j.base_done,COALESCE(j.lease_id::text,''),j.lease_until,j.next_at
	    FROM knowledge_kb_embedding_rebuilds j
	    JOIN knowledge_kb_embedding_settings e ON (e.space_id,e.kb_id,e.pending_rebuild_id)=(j.space_id,j.kb_id,j.id)
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(j.space_id,j.kb_id)
	    JOIN knowledge_spaces s ON s.id=j.space_id
	    WHERE j.id=? AND k.status='active' AND k.bm25 AND s.status='active'`, id).
		Row().Scan(&out.Scope.Space, &out.Scope.KB, &out.ShadowTarget, &out.VersionID, &out.Ordinal,
		&out.BaseDone, &out.Lease, &out.LeaseUntil, &out.Due)
	if err != nil {
		return out, notFound(err)
	}
	job, err := t.kbEmbeddingRebuild(ctx, out.Scope, id)
	if err != nil {
		return out, err
	}
	out.Job = *job
	return out, nil
}

// ReadEmbeddingBackfillBatch 按当前库与最后确认游标选择不超过 32 个同版本切片。
// 基线完成后读取增量来源，待处理来源耗尽时返回空批次。
func (t txStore) ReadEmbeddingBackfillBatch(ctx context.Context, work governance.EmbeddingBackfill) (out governance.EmbeddingBackfillBatch, err error) {
	if work.BaseDone {
		return t.readEmbeddingReplayBatch(ctx, work)
	}
	// 1. 只选择权威序号下仍可见且未撤下的版本。UUID 加切片序号共同作为有界扫描游标。
	v := governance.DocumentVersion{Scope: work.Scope}
	err = t.db.WithContext(ctx).Raw(`SELECT v.id,v.document_id,v.published_seq,v.chunk_count
	    FROM knowledge_document_versions v
	    JOIN knowledge_documents d ON (d.space_id,d.kb_id,d.id)=(v.space_id,v.kb_id,v.document_id)
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(v.space_id,v.kb_id)
	    WHERE v.space_id=? AND v.kb_id=? AND v.status='completed' AND v.superseded_seq IS NULL
	        AND v.published_seq IS NOT NULL AND v.published_seq<=k.published_seq AND d.withdrawn_at IS NULL AND d.deleted_at IS NULL
	        AND v.id>=COALESCE(NULLIF(?,'')::uuid,'00000000-0000-0000-0000-000000000000'::uuid)
	        AND v.chunk_count>CASE WHEN v.id=NULLIF(?,'')::uuid THEN ? ELSE 0 END
	    ORDER BY v.id LIMIT 1`, work.Scope.Space, work.Scope.KB, work.VersionID, work.VersionID, work.Ordinal).
		Row().Scan(&v.ID, &v.DocumentID, &v.PublishedSeq, &v.ChunkCount)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	// 2. 沿用正常发布的正文、修订、标签和类型化元数据映射。
	after := 0
	if v.ID == work.VersionID {
		after = work.Ordinal
	}
	out.Version = v
	out.Chunks, err = t.embeddingVersionChunks(ctx, v, after, true)
	return out, err
}

// LeaseEmbeddingBackfill 按重建任务 UUID 领取已到期的基线或重放任务，返回新写入纪元。
func (t txStore) LeaseEmbeddingBackfill(ctx context.Context, jobID, lease string, at, until time.Time) (writeEpoch int64, err error) {
	// 1. 通过条件写领取当前任务。每次领取分配独立写入纪元，物理代次使用原任务 UUID。
	err = t.db.WithContext(ctx).Raw(`UPDATE knowledge_kb_embedding_rebuilds j SET status='running',
	    lease_id=?,lease_until=?
	    WHERE j.id=? AND j.status IN ('pending','running') AND j.next_at<=?
	        AND (j.lease_until IS NULL OR j.lease_until<=?)
	        AND EXISTS(SELECT 1 FROM knowledge_kb_embedding_settings e WHERE e.pending_rebuild_id=j.id)
	    RETURNING nextval('knowledge_projection_write_epoch')`, lease, until, jobID, at, at).
		Row().Scan(&writeEpoch)
	if errors.Is(err, sql.ErrNoRows) {
		err = governance.ErrDocumentState
	}
	return
}

// BindEmbeddingBackfill 在当前租约下保存物理索引的固定身份。索引重建成不同 UUID 时拒绝更新。
func (t txStore) BindEmbeddingBackfill(ctx context.Context, work governance.EmbeddingBackfill, target string, at time.Time) error {
	result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_kb_embedding_rebuilds j SET shadow_target=?
	    WHERE j.id=? AND j.space_id=? AND j.kb_id=? AND j.status='running' AND j.base_done=?
	        AND j.lease_id=? AND j.lease_until>? AND (j.shadow_target IS NULL OR j.shadow_target=?)
	        AND EXISTS(SELECT 1 FROM knowledge_kb_embedding_settings e JOIN knowledge_bases k ON (k.space_id,k.id)=(e.space_id,e.kb_id)
	            JOIN knowledge_spaces s ON s.id=e.space_id WHERE e.pending_rebuild_id=j.id AND k.status='active' AND k.bm25 AND s.status='active')`,
		target, work.Job.ID, work.Scope.Space, work.Scope.KB, work.BaseDone, work.Lease, at, target)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrDocumentState
	}
	return nil
}

// FinishEmbeddingBackfill 仅按当前租约确认一批刷新结果。失败保存脱敏原因及重试时间，迟到回执无权改变进度。
func (t txStore) FinishEmbeddingBackfill(ctx context.Context, work governance.EmbeddingBackfill, batch governance.EmbeddingBackfillBatch, failure string, at time.Time) error {
	if work.BaseDone {
		return t.finishEmbeddingReplay(ctx, work, batch, failure, at)
	}
	// 1. 只有已确认批次才推进游标，或在扫描结束时标记基线完成。
	version, ordinal, written := work.VersionID, work.Ordinal, 0
	due := at
	if failure == "" && len(batch.Chunks) != 0 {
		version, ordinal, written = batch.Version.ID, batch.Chunks[len(batch.Chunks)-1].Ordinal, len(batch.Chunks)
	}
	if failure != "" {
		due = at.Add(20 * time.Second)
	}
	// 2. 同时检查物理代次、当前绑定、游标和有效租约，拒绝重试或取消前的结果覆盖新进度。
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_kb_embedding_rebuilds j SET base_version_id=NULLIF(?,'')::uuid,
	    base_ordinal=?,base_written=base_written+?,base_done=?,failure_code=NULLIF(?,''),next_at=?,lease_id=NULL,lease_until=NULL
	    WHERE j.id=? AND j.space_id=? AND j.kb_id=? AND j.status='running' AND NOT j.base_done
	        AND j.lease_id=? AND j.lease_until>? AND COALESCE(j.shadow_target,'')=?
	        AND j.base_version_id IS NOT DISTINCT FROM NULLIF(?,'')::uuid AND j.base_ordinal=?
	        AND EXISTS(SELECT 1 FROM knowledge_kb_embedding_settings e JOIN knowledge_bases k ON (k.space_id,k.id)=(e.space_id,e.kb_id)
	            JOIN knowledge_spaces s ON s.id=e.space_id WHERE e.pending_rebuild_id=j.id AND k.status='active' AND k.bm25 AND s.status='active')`,
		version, ordinal, written, failure == "" && len(batch.Chunks) == 0, failure, due, work.Job.ID, work.Scope.Space, work.Scope.KB,
		work.Lease, at, work.ShadowTarget, work.VersionID, work.Ordinal).Error
}

// PendingEmbeddingBackfills 按到期时间返回当前活动库中允许领取的有界 UUID 列表，无结果返回空列表。
func (s Store) PendingEmbeddingBackfills(ctx context.Context, limit int) ([]string, error) {
	var ids []string
	err := s.DB.WithContext(ctx).Raw(`SELECT j.id FROM knowledge_kb_embedding_rebuilds j
	    JOIN knowledge_kb_embedding_settings e ON (e.space_id,e.kb_id,e.pending_rebuild_id)=(j.space_id,j.kb_id,j.id)
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(j.space_id,j.kb_id)
	    JOIN knowledge_spaces s ON s.id=j.space_id
	    WHERE j.status IN ('pending','running') AND j.next_at<=now() AND (j.lease_until IS NULL OR j.lease_until<=now())
	        AND k.status='active' AND k.bm25 AND s.status='active' ORDER BY j.next_at,j.id LIMIT ?`, limit).Scan(&ids).Error
	return ids, err
}
