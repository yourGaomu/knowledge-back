package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"myai-knowledge/internal/governance"
)

func (t txStore) readEmbeddingReplayBatch(ctx context.Context, work governance.EmbeddingBackfill) (out governance.EmbeddingBackfillBatch, err error) {
	// 1. 选取最早尚未完全确认的来源。来源纪元变化后忽略旧游标，避免遗漏已扫描的切片。
	var change governance.EmbeddingReplayChange
	var cursor string
	var ordinal int
	err = t.db.WithContext(ctx).Raw(`SELECT source_kind,source_id,change_epoch,
	    CASE WHEN replay_epoch=change_epoch THEN replay_version_id::text ELSE '' END,
	    CASE WHEN replay_epoch=change_epoch THEN replay_ordinal ELSE 0 END
	    FROM knowledge_kb_embedding_changes WHERE rebuild_id=? ORDER BY change_epoch,source_kind,source_id LIMIT 1`, work.Job.ID).
		Row().Scan(&change.Kind, &change.SourceID, &change.Epoch, &cursor, &ordinal)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Change = &change
	// 2. 文档级变更同时扫描旧版本并写入屏障。Schema 只需要更新当前可见版本。
	const visible = `v.superseded_seq IS NULL AND d.withdrawn_at IS NULL AND d.deleted_at IS NULL`
	const selectVersion = `SELECT v.id,v.document_id,v.published_seq,v.chunk_count,(` + visible + `)
	    FROM knowledge_document_versions v
	    JOIN knowledge_documents d ON (d.space_id,d.kb_id,d.id)=(v.space_id,v.kb_id,v.document_id)
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(v.space_id,v.kb_id)
	    WHERE v.space_id=? AND v.kb_id=? AND v.status='completed' AND v.published_seq IS NOT NULL AND v.published_seq<=k.published_seq
	      AND v.id>=COALESCE(NULLIF(?,'')::uuid,'00000000-0000-0000-0000-000000000000'::uuid)
	      AND v.chunk_count>CASE WHEN v.id=NULLIF(?,'')::uuid THEN ? ELSE 0 END`
	query := selectVersion
	args := []any{work.Scope.Space, work.Scope.KB, cursor, cursor, ordinal}
	switch change.Kind {
	case "document":
		query += ` AND v.document_id=?`
		args = append(args, change.SourceID)
	case "schema":
		if change.SourceID != work.Scope.KB {
			return out, governance.ErrDocumentState
		}
		query += ` AND ` + visible
	default:
		return out, governance.ErrDocumentState
	}
	v := governance.DocumentVersion{Scope: work.Scope}
	var active bool
	err = t.db.WithContext(ctx).Raw(query+` ORDER BY v.id LIMIT 1`, args...).Row().Scan(&v.ID, &v.DocumentID, &v.PublishedSeq, &v.ChunkCount, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	// 3. 已失效版本只读取切片标识，正文和元数据不进入内存或模型请求。
	after := 0
	if v.ID == cursor {
		after = ordinal
	}
	out.Version = v
	out.Chunks, err = t.embeddingVersionChunks(ctx, v, after, active)
	return out, err
}

func (t txStore) embeddingVersionChunks(ctx context.Context, v governance.DocumentVersion, after int, active bool) (chunks []governance.PublicationChunk, err error) {
	if active {
		chunks, err = t.PublicationChunks(ctx, v, after, governance.EmbeddingBackfillBatchSize)
	} else {
		// 1. 用标量扫描标识与序号，避免为屏障批次映射正文和元数据字段。
		rows, readErr := t.db.WithContext(ctx).Raw(`SELECT id,ordinal FROM knowledge_document_chunks
		    WHERE version_id=? AND ordinal>? ORDER BY ordinal LIMIT ?`, v.ID, after, governance.EmbeddingBackfillBatchSize).Rows()
		if readErr != nil {
			return nil, readErr
		}
		defer rows.Close()
		for rows.Next() {
			chunk := governance.PublicationChunk{Disabled: true}
			if err := rows.Scan(&chunk.ID, &chunk.Ordinal); err != nil {
				return nil, err
			}
			chunks = append(chunks, chunk)
		}
		err = rows.Err()
	}
	if err != nil {
		return nil, err
	}
	// 2. 任何缺失切片都中止本批。不能将损坏的版本确认进影子索引。
	if len(chunks) != min(governance.EmbeddingBackfillBatchSize, v.ChunkCount-after) || len(chunks) == 0 {
		return nil, governance.ErrDocumentState
	}
	for i, chunk := range chunks {
		if chunk.Ordinal != after+i+1 || (!chunk.Disabled && chunk.Text == "") {
			return nil, governance.ErrDocumentState
		}
	}
	return chunks, nil
}

func (t txStore) finishEmbeddingReplay(ctx context.Context, work governance.EmbeddingBackfill, batch governance.EmbeddingBackfillBatch, failure string, at time.Time) error {
	// 1. 在治理写锁内校验租约和当前的影子目标。确认前出现新来源时保持运行状态。
	due := at
	if failure != "" {
		due = at.Add(20 * time.Second)
	}
	db := t.db.WithContext(ctx)
	result := db.Exec(`UPDATE knowledge_kb_embedding_rebuilds j SET
	    status=CASE WHEN ? AND NOT EXISTS (SELECT 1 FROM knowledge_kb_embedding_changes c WHERE c.rebuild_id=j.id) THEN 'ready' ELSE 'running' END,
	    lease_id=NULL,lease_until=NULL,failure_code=NULLIF(?,''),next_at=?
	    WHERE j.id=? AND j.space_id=? AND j.kb_id=? AND j.status='running' AND j.base_done
	        AND j.lease_id=? AND j.lease_until>? AND j.shadow_target=?
	        AND EXISTS(SELECT 1 FROM knowledge_kb_embedding_settings e JOIN knowledge_bases k ON (k.space_id,k.id)=(e.space_id,e.kb_id)
	            JOIN knowledge_spaces s ON s.id=e.space_id WHERE e.pending_rebuild_id=j.id AND k.status='active' AND k.bm25 AND s.status='active')`,
		failure == "" && batch.Change == nil, failure, due, work.Job.ID, work.Scope.Space, work.Scope.KB, work.Lease, at, work.ShadowTarget)
	if result.Error != nil || result.RowsAffected != 1 || failure != "" || batch.Change == nil {
		return result.Error
	}
	// 2. 仅确认领取时看到的来源纪元。较新的来源保留，随后从首个版本重新扫描。
	change := batch.Change
	args := []any{work.Job.ID, change.Kind, change.SourceID, change.Epoch}
	const exactChange = ` WHERE rebuild_id=? AND source_kind=? AND source_id=? AND change_epoch=?`
	if len(batch.Chunks) == 0 {
		return db.Exec(`DELETE FROM knowledge_kb_embedding_changes`+exactChange, args...).Error
	}
	return db.Exec(`UPDATE knowledge_kb_embedding_changes SET replay_epoch=change_epoch,replay_version_id=?,replay_ordinal=?`+exactChange,
		append([]any{batch.Version.ID, batch.Chunks[len(batch.Chunks)-1].Ordinal}, args...)...).Error
}
