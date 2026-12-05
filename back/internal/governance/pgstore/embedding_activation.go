package pgstore

import (
	"context"
	"time"

	"myai-knowledge/internal/governance"
)

const embeddingActivationDrained = ` AND NOT EXISTS(SELECT 1 FROM knowledge_kb_embedding_changes c WHERE c.rebuild_id=j.id)
    AND NOT EXISTS(SELECT 1 FROM knowledge_publications p WHERE p.space_id=j.space_id AND p.kb_id=j.kb_id AND p.seq IS NOT NULL AND p.status<>'completed')
    AND NOT EXISTS(SELECT 1 FROM knowledge_withdrawal_cleanup c WHERE c.space_id=j.space_id AND c.kb_id=j.kb_id AND NOT c.done)`

// ActivateEmbeddingRebuild 以已验证的待应用任务和当前时间执行原子切换，返回是否提交切换。
// 调用者持有治理写锁。任一步失败时回滚，保留原发布号及物理目标。
func (t txStore) ActivateEmbeddingRebuild(ctx context.Context, work governance.EmbeddingBackfill, at time.Time) (bool, error) {
	db := t.db.WithContext(ctx)
	scope, job := work.Scope, work.Job
	// 1. 源变更清单和在途发布必须都已收敛。先完成旧目标的撤下清理，确保旧目标上也没有残留可召回向量。
	result := db.Exec(`UPDATE knowledge_kb_embedding_rebuilds j SET status='completed',finished_at=?,failure_code=NULL
	    WHERE j.id=? AND j.space_id=? AND j.kb_id=? AND j.status='ready' AND j.base_done AND j.lease_id IS NULL
	      AND j.shadow_target=? AND j.profile_hash=? AND j.next_at=?
	      AND EXISTS(SELECT 1 FROM knowledge_kb_embedding_settings e
	          JOIN knowledge_bases k ON (k.space_id,k.id)=(e.space_id,e.kb_id) JOIN knowledge_spaces s ON s.id=e.space_id
	          WHERE (e.space_id,e.kb_id,e.pending_rebuild_id)=(j.space_id,j.kb_id,j.id) AND k.status='active' AND k.bm25 AND s.status='active')`+embeddingActivationDrained,
		at, job.ID, scope.Space, scope.KB, work.ShadowTarget, job.ProfileHash, work.Due)
	if result.Error != nil || result.RowsAffected != 1 {
		return false, result.Error
	}
	// 2. 在同一事务改动 PG 权威指针和库路由。空库在首次发布前从活动绑定读取目标。
	result = db.Exec(`UPDATE knowledge_bases SET vector=true,vector_profile_hash=?,
	    vector_publication_target=CASE WHEN published_seq>0 THEN ? END
	    WHERE space_id=? AND id=?`, job.ProfileHash, work.ShadowTarget, scope.Space, scope.KB)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected != 1 {
		return false, governance.ErrDocumentState
	}
	result = db.Exec(`UPDATE knowledge_kb_embedding_settings SET active_rebuild_id=?,pending_rebuild_id=NULL,settings_version=settings_version+1
	    WHERE space_id=? AND kb_id=? AND pending_rebuild_id=?`, job.ID, scope.Space, scope.KB, job.ID)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected != 1 {
		return false, governance.ErrKBSettingsStale
	}
	// 3. 保留 BM25 未完成的投影，使用新的尝试 ID 和更高写入纪元指向新向量目标，旧 Worker 只能完成旧任务。
	if err := db.Exec(`UPDATE knowledge_chunk_projections p SET attempt_id=gen_random_uuid(),vector_target=?,vector_profile_hash=?,
	    epoch=nextval('knowledge_projection_write_epoch'),next_at=?
	    FROM knowledge_document_chunks c JOIN knowledge_document_versions v ON v.id=c.version_id
	    JOIN knowledge_documents d ON d.id=v.document_id WHERE c.id=p.chunk_id AND v.space_id=? AND v.kb_id=?
	      AND v.published_seq IS NOT NULL AND v.superseded_seq IS NULL AND d.withdrawn_at IS NULL AND d.deleted_at IS NULL`,
		work.ShadowTarget, job.ProfileHash, at, scope.Space, scope.KB).Error; err != nil {
		return false, err
	}
	if err := db.Exec(`UPDATE knowledge_document_metadata_projections p SET attempt_id=gen_random_uuid(),vector_target=?,vector_profile_hash=?,
	    epoch=nextval('knowledge_projection_write_epoch'),acknowledged_ordinal=0,lease_id=NULL,lease_until=NULL,next_at=?
	    FROM knowledge_documents d WHERE d.id=p.document_id AND d.space_id=? AND d.kb_id=? AND d.withdrawn_at IS NULL AND d.deleted_at IS NULL`,
		work.ShadowTarget, job.ProfileHash, at, scope.Space, scope.KB).Error; err != nil {
		return false, err
	}
	// 4. 对已撤下的文档，空影子或已重放的屏障已排除其所有历史片段。保留既有 BM25 清理结果供恢复复核。
	if err := db.Exec(`UPDATE knowledge_withdrawal_cleanup c SET vector_target=?,vector_profile_hash=?
	    FROM knowledge_documents d WHERE d.id=c.document_id AND c.space_id=? AND c.kb_id=? AND c.done AND d.withdrawn_at IS NOT NULL`,
		work.ShadowTarget, job.ProfileHash, scope.Space, scope.KB).Error; err != nil {
		return false, err
	}
	return true, nil
}

// ReadyEmbeddingActivations 扫描当前已追平且具备切换条件的任务 UUID，最终条件由写事务复核。
func (s Store) ReadyEmbeddingActivations(ctx context.Context, limit int) ([]string, error) {
	var ids []string
	err := s.DB.WithContext(ctx).Raw(`SELECT j.id FROM knowledge_kb_embedding_rebuilds j
	    JOIN knowledge_kb_embedding_settings e ON (e.space_id,e.kb_id,e.pending_rebuild_id)=(j.space_id,j.kb_id,j.id)
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(j.space_id,j.kb_id) JOIN knowledge_spaces s ON s.id=j.space_id
	    WHERE j.status='ready' AND j.base_done AND j.lease_id IS NULL AND j.next_at<=now()
	      AND k.status='active' AND k.bm25 AND s.status='active'`+embeddingActivationDrained+` ORDER BY j.next_at,j.id LIMIT ?`, limit).Scan(&ids).Error
	return ids, err
}

// DeferEmbeddingActivation 仅对该影子索引的同一等待快照记录原因及重试时间。
func (t txStore) DeferEmbeddingActivation(ctx context.Context, work governance.EmbeddingBackfill, code string, due time.Time) error {
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_kb_embedding_rebuilds SET failure_code=?,next_at=?
	    WHERE id=? AND status='ready' AND next_at=? AND shadow_target=?`, code, due, work.Job.ID, work.Due, work.ShadowTarget).Error
}
