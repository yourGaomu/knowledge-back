package pgstore

import (
	"context"
	"errors"
	"time"

	"myai-knowledge/internal/governance"
)

// LoadPublication 用解析尝试 UUID 查询发布记录，不从队列接受业务范围。
func (t txStore) LoadPublication(ctx context.Context, id string) (p governance.Publication, err error) {
	err = t.db.WithContext(ctx).Raw(`SELECT p.attempt_id,a.request_id,p.space_id,p.kb_id,COALESCE(p.seq,0),COALESCE(p.target,''),COALESCE(p.vector_target,''),COALESCE(p.vector_profile_hash,''),p.status,
	    p.acknowledged_ordinal,p.closed_ordinal,p.next_at,COALESCE(p.lease_id::text,''),p.lease_until,COALESCE(p.write_epoch,0),a.trigger='restore' FROM knowledge_publications p
	    JOIN knowledge_document_attempts a ON a.id=p.attempt_id WHERE p.attempt_id=?`, id).Row().
		Scan(&p.AttemptID, &p.RequestID, &p.Scope.Space, &p.Scope.KB, &p.Seq, &p.Target, &p.VectorTarget, &p.VectorProfileHash, &p.Status, &p.Ack, &p.Closed, &p.Due, &p.Lease, &p.Until, &p.WriteEpoch, &p.Restore)
	return p, notFound(err)
}

// OtherReservation 判断是否已有另一个未收敛的序号占用本知识库。
func (t txStore) OtherReservation(ctx context.Context, scope governance.DocumentScope, id string) (reserved bool, err error) {
	err = t.db.WithContext(ctx).Raw(`SELECT EXISTS(SELECT 1 FROM knowledge_publications WHERE space_id=? AND kb_id=? AND attempt_id<>? AND seq IS NOT NULL AND status<>'completed')`,
		scope.Space, scope.KB, id).Row().Scan(&reserved)
	return
}

// SavePublication 写入已在治理锁下验证的预留、租约及进度，不允许改写终态。
func (t txStore) SavePublication(ctx context.Context, p governance.Publication, code string) error {
	res := t.db.WithContext(ctx).Exec(`UPDATE knowledge_publications SET seq=NULLIF(?::bigint,0),target=NULLIF(?,''),vector_target=NULLIF(?,''),vector_profile_hash=NULLIF(?,''),status=?,acknowledged_ordinal=?,closed_ordinal=?,next_at=?,
	    lease_id=NULLIF(?,'')::uuid,lease_until=?,failure_code=?,write_epoch=NULLIF(?::bigint,0) WHERE attempt_id=? AND status='pending'`,
		p.Seq, p.Target, p.VectorTarget, p.VectorProfileHash, p.Status, p.Ack, p.Closed, p.Due, p.Lease, p.Until, code, p.WriteEpoch, p.AttemptID)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return errors.New("发布任务已改变")
	}
	return nil
}

// NextProjectionEpoch 分配不依赖知识库可见序号的索引写版本；回滚允许留空号。
func (t txStore) NextProjectionEpoch(ctx context.Context) (int64, error) {
	var epoch int64
	err := t.db.WithContext(ctx).Raw(`SELECT nextval('knowledge_projection_write_epoch')`).Row().Scan(&epoch)
	return epoch, err
}

// PublicationChunks 返回当前完整作用域内指定版本的确定性切片批次。
func (t txStore) PublicationChunks(ctx context.Context, v governance.DocumentVersion, after, limit int) ([]governance.PublicationChunk, error) {
	var chunks []governance.PublicationChunk
	err := t.db.WithContext(ctx).Raw(`SELECT c.id,c.ordinal,c.index_prefix || COALESCE(c.edited_body,c.body) AS text,c.disabled_code IS NOT NULL AS disabled,c.revision FROM knowledge_document_chunks c
	    JOIN knowledge_document_versions v ON v.id=c.version_id WHERE v.id=? AND v.space_id=? AND v.kb_id=? AND c.ordinal>?
	    ORDER BY c.ordinal LIMIT ?`, v.ID, v.Scope.Space, v.Scope.KB, after, limit).Scan(&chunks).Error
	return chunks, err
}

// CompletePublication 在同一个治理写事务提交知识库序号、可见版本和成功账本。
func (t txStore) CompletePublication(ctx context.Context, p governance.Publication, v governance.DocumentVersion, prior *governance.DocumentVersion, at time.Time) error {
	// 1. 先在本事务关闭旧版标记，再提交新版、序号和账本。
	db := t.db.WithContext(ctx)
	if prior != nil {
		res := db.Exec(`UPDATE knowledge_document_versions SET superseded_seq=? WHERE id=? AND document_id=? AND published_seq=? AND superseded_seq IS NULL AND chunk_count=?`, p.Seq, prior.ID, v.DocumentID, prior.PublishedSeq, p.Closed)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return governance.ErrDocumentState
		}
		if err := db.Exec(`DELETE FROM knowledge_chunk_projections p USING knowledge_document_chunks c WHERE p.chunk_id=c.id AND c.version_id=?`, prior.ID).Error; err != nil {
			return err
		}
	}
	// 2. 从未发布的旧解析产物没有索引区间；随新版提交将其归入历史，释放去重资格。
	if v.Number > 1 {
		if err := db.Exec(`UPDATE knowledge_document_versions SET superseded_seq=? WHERE space_id=? AND kb_id=? AND document_id=? AND number<?
		    AND status='completed' AND published_seq IS NULL AND superseded_seq IS NULL`, p.Seq, p.Scope.Space, p.Scope.KB, v.DocumentID, v.Number).Error; err != nil {
			return err
		}
	}
	// 3. 只在全部投影确认后推进权威序号和最新生效版本。
	for _, update := range []struct {
		sql  string // 预设的参数化状态更新。
		args []any  // 该更新所需的权威数据。
	}{
		{`UPDATE knowledge_bases SET published_seq=?,publication_target=?,vector_publication_target=NULLIF(?,'') WHERE space_id=? AND id=? AND published_seq=?
		    AND status='active' AND bm25 AND (publication_target IS NULL OR publication_target=?)
		    AND (NOT vector OR (vector_profile_hash=? AND (vector_publication_target IS NULL OR vector_publication_target=?)))`,
			[]any{p.Seq, p.Target, p.VectorTarget, p.Scope.Space, p.Scope.KB, p.Seq - 1, p.Target, p.VectorProfileHash, p.VectorTarget}},
		{`UPDATE knowledge_document_versions SET published_seq=?,dedup_released=false WHERE id=? AND space_id=? AND kb_id=? AND status='completed'
		    AND attempt=? AND published_seq IS NULL AND chunk_count=?`,
			[]any{p.Seq, v.ID, p.Scope.Space, p.Scope.KB, v.Attempt, p.Ack}},
		{`UPDATE knowledge_publications SET status='completed',acknowledged_ordinal=?,closed_ordinal=?,lease_id=NULL,lease_until=NULL,failure_code='',published_at=?
		    WHERE attempt_id=? AND seq=? AND target=? AND status='pending' AND lease_id=?
		      AND vector_target IS NOT DISTINCT FROM NULLIF(?,'') AND vector_profile_hash IS NOT DISTINCT FROM NULLIF(?,'')`,
			[]any{p.Ack, p.Closed, at, p.AttemptID, p.Seq, p.Target, p.Lease, p.VectorTarget, p.VectorProfileHash}},
		{`UPDATE knowledge_documents SET updated_at=? WHERE id=? AND space_id=? AND kb_id=? AND withdrawn_at IS NULL`, []any{at, v.DocumentID, p.Scope.Space, p.Scope.KB}},
	} {
		res := db.Exec(update.sql, update.args...)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("发布提交条件已改变")
		}
	}
	return nil
}

// PendingPublications 扫描到期任务，跳过通道未就绪或已有其他未收敛序号的库。
func (s Store) PendingPublications(ctx context.Context, target, vectorTarget, profileHash string, limit int) ([]string, error) {
	var ids []string
	err := s.DB.WithContext(ctx).Raw(`SELECT p.attempt_id FROM knowledge_publications p
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(p.space_id,p.kb_id)
	    JOIN knowledge_document_attempts a ON a.id=p.attempt_id
	    JOIN knowledge_document_versions v ON v.id=a.version_id
	    WHERE p.status='pending' AND p.next_at<=now() AND (p.lease_until IS NULL OR p.lease_until<=now())
	      AND k.status='active' AND k.bm25
	      AND (k.publication_target IS NULL OR k.publication_target=?) AND (p.target IS NULL OR p.target=?)
	      AND ((NOT k.vector AND ?='' AND ?='') OR (k.vector AND k.vector_profile_hash=? AND (p.vector_target IS NULL OR p.vector_target=?) AND (p.vector_profile_hash IS NULL OR p.vector_profile_hash=?)))
	      AND (NOT k.vector OR k.vector_profile_hash IS NOT NULL)
	      AND (a.trigger<>'restore' OR EXISTS (SELECT 1 FROM knowledge_withdrawal_cleanup c WHERE c.document_id=v.document_id AND c.target=k.publication_target
	        AND COALESCE(c.vector_target,'')=COALESCE(k.vector_publication_target,'') AND c.done))
	      AND (p.seq IS NOT NULL OR NOT EXISTS (SELECT 1 FROM knowledge_publications reserved
	        WHERE reserved.space_id=p.space_id AND reserved.kb_id=p.kb_id AND reserved.seq IS NOT NULL AND reserved.status<>'completed'))
	ORDER BY p.next_at,p.attempt_id LIMIT ?`, target, target, vectorTarget, profileHash, profileHash, vectorTarget, profileHash, limit).Scan(&ids).Error
	return ids, err
}
