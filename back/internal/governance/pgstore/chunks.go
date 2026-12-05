package pgstore

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
)

const chunkSelect = `SELECT c.id,c.ordinal,COALESCE(c.edited_body,c.body),c.source,c.source_spans,c.revision,c.edited_body IS NOT NULL,
    COALESCE(c.disabled_code,''),c.disabled_reason,COALESCE(du.id::text,''),COALESCE(du.display_name,''),c.disabled_at,
    COALESCE(c.updated_at,v.created_at),COALESCE(uu.id::text,''),COALESCE(uu.display_name,''),v.id,v.document_id,v.filename,
    COALESCE(v.published_seq,0),COALESCE(v.superseded_seq,0),d.withdrawn_at IS NOT NULL,
    k.status='active' AND d.withdrawn_at IS NULL AND v.status='completed' AND v.superseded_seq IS NULL
      AND (CASE WHEN v.published_seq IS NULL THEN lv.id=v.id AND NOT EXISTS (
        SELECT 1 FROM knowledge_publications p JOIN knowledge_document_attempts a ON a.id=p.attempt_id WHERE a.version_id=v.id AND p.seq IS NOT NULL)
      ELSE lv.id=v.id OR lv.superseded_seq IS NOT NULL OR lv.status IN ('failed','cancelled') END),
	CASE WHEN d.withdrawn_at IS NOT NULL OR v.superseded_seq IS NOT NULL OR NOT k.bm25 THEN 'n/a'
        WHEN cp.chunk_id IS NOT NULL THEN 'pending' WHEN v.published_seq IS NOT NULL THEN 'synced' ELSE 'n/a' END
    FROM knowledge_document_chunks c JOIN knowledge_document_versions v ON v.id=c.version_id
    JOIN knowledge_documents d ON d.id=v.document_id AND d.deleted_at IS NULL JOIN knowledge_bases k ON (k.space_id,k.id)=(v.space_id,v.kb_id)
    JOIN LATERAL (SELECT id,status,superseded_seq FROM knowledge_document_versions WHERE document_id=v.document_id ORDER BY number DESC LIMIT 1) lv ON true
    LEFT JOIN knowledge_accounts du ON du.id=c.disabled_by LEFT JOIN knowledge_accounts uu ON uu.id=c.updated_by
    LEFT JOIN knowledge_chunk_projections cp ON cp.chunk_id=c.id`

func scanChunk(row scanner, s governance.DocumentScope) (c governance.Chunk, err error) {
	var source, spans []byte
	var disable governance.ChunkDisabled
	var disabledAt *time.Time
	c.Version.Scope = s
	err = row.Scan(&c.ID, &c.Ordinal, &c.Text, &source, &spans, &c.Revision, &c.Edited, &disable.Code, &disable.Reason, &disable.By.ID, &disable.By.DisplayName, &disabledAt,
		&c.UpdatedAt, &c.UpdatedBy.ID, &c.UpdatedBy.DisplayName, &c.Version.ID, &c.Version.DocumentID, &c.Version.Filename, &c.Version.PublishedSeq, &c.Version.SupersededSeq, &c.Version.Withdrawn, &c.Editable, &c.BM25)
	if err != nil {
		return c, notFound(err)
	}
	if disabledAt != nil {
		disable.At = *disabledAt
		c.Disabled = &disable
	}
	if err = json.Unmarshal(source, &c.Source); err != nil {
		return c, err
	}
	return c, json.Unmarshal(spans, &c.Spans)
}

// Chunk 按空间和库查找具有已解析正文的切片。
func (t txStore) Chunk(ctx context.Context, s governance.DocumentScope, id string) (governance.Chunk, error) {
	return scanChunk(t.db.WithContext(ctx).Raw(chunkSelect+` WHERE v.space_id=? AND v.kb_id=? AND c.id=?`, s.Space, s.KB, id).Row(), s)
}

func (t txStore) chunkRows(ctx context.Context, v governance.DocumentVersion, clause string, args ...any) ([]governance.Chunk, error) {
	s := v.Scope
	rows, err := t.db.WithContext(ctx).Raw(chunkSelect+` WHERE v.space_id=? AND v.kb_id=? AND v.id=? `+clause, append([]any{s.Space, s.KB, v.ID}, args...)...).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []governance.Chunk
	for rows.Next() {
		c, err := scanChunk(rows, s)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Chunks 从同库版本读取已过滤的切片页，按原始序号排序。
func (t txStore) Chunks(ctx context.Context, v governance.DocumentVersion, f governance.ChunkFilter) ([]governance.Chunk, error) {
	return t.chunkRows(ctx, v, `AND c.ordinal>? AND strpos(lower(COALESCE(c.edited_body,c.body)),lower(?))>0
	    AND (?='' OR (c.disabled_code IS NULL)=(?='enabled')) AND (NOT ? OR c.edited_body IS NOT NULL) ORDER BY c.ordinal LIMIT ?`, f.After, f.Query, f.Status, f.Status, f.Edited, f.Limit)
}

// ManualChunks 返回当前有人工正文或停用记录的切片。
func (t txStore) ManualChunks(ctx context.Context, v governance.DocumentVersion, limit int) ([]governance.Chunk, error) {
	return t.chunkRows(ctx, v, `AND (c.edited_body IS NOT NULL OR c.disabled_code IS NOT NULL) ORDER BY c.ordinal LIMIT ?`, limit)
}

// ChunkNeighbors 搜索同版本内未停用的邻块，返回正序。
func (t txStore) ChunkNeighbors(ctx context.Context, c governance.Chunk, before, after int) ([]governance.Chunk, []governance.Chunk, error) {
	prev, err := t.chunkRows(ctx, c.Version, `AND c.ordinal<? AND c.disabled_code IS NULL ORDER BY c.ordinal DESC LIMIT ?`, c.Ordinal, before)
	if err != nil {
		return nil, nil, err
	}
	for i, j := 0, len(prev)-1; i < j; i, j = i+1, j-1 {
		prev[i], prev[j] = prev[j], prev[i]
	}
	next, err := t.chunkRows(ctx, c.Version, `AND c.ordinal>? AND c.disabled_code IS NULL ORDER BY c.ordinal LIMIT ?`, c.Ordinal, after)
	return prev, next, err
}

// ChunkHistory 返回已授权切片的最近 200 条人工操作及不可变的原始正文。
func (t txStore) ChunkHistory(ctx context.Context, c governance.Chunk) ([]governance.ChunkRevision, error) {
	rows, err := t.db.WithContext(ctx).Raw(`(SELECT r.revision,r.kind,r.body,r.reason,u.id::text,u.display_name,r.created_at FROM knowledge_chunk_revisions r
	    JOIN knowledge_accounts u ON u.id=r.actor_id WHERE r.chunk_id=? ORDER BY r.revision DESC LIMIT 200)
	    UNION ALL (SELECT 1,'original',c.body,'','','',v.created_at FROM knowledge_document_chunks c JOIN knowledge_document_versions v ON v.id=c.version_id WHERE c.id=? AND v.id=?)
	    ORDER BY revision DESC`, c.ID, c.ID, c.Version.ID).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []governance.ChunkRevision
	for rows.Next() {
		var r governance.ChunkRevision
		if err := rows.Scan(&r.Number, &r.Kind, &r.Text, &r.Reason, &r.Actor.ID, &r.Actor.DisplayName, &r.At); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ApplyChunkChange 将版本绑定的变更和历史记录写入同一个事务，保留原始正文及定位。
func (t txStore) ApplyChunkChange(ctx context.Context, c governance.Chunk, change governance.ChunkChange, actor governance.User, at time.Time) error {
	db := t.db.WithContext(ctx)
	// 1. 用固定的列映射更新已验证的切片，并以修订号兜底并发。
	updates := map[string]any{"revision": c.Revision + 1, "updated_by": actor.ID, "updated_at": at}
	var body *string
	switch change.Kind {
	case "edit":
		updates["edited_body"] = change.Text
		body = &change.Text
	case "disable":
		updates["disabled_code"], updates["disabled_reason"], updates["disabled_by"], updates["disabled_at"] = change.Code, change.Reason, actor.ID, at
	case "enable":
		updates["disabled_code"], updates["disabled_reason"], updates["disabled_by"], updates["disabled_at"] = nil, "", nil, nil
	}
	res := db.Table("knowledge_document_chunks").Where("id=? AND version_id=? AND revision=?", c.ID, c.Version.ID, c.Revision).Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return governance.ErrChunkRevision
	}
	return db.Exec(`INSERT INTO knowledge_chunk_revisions(chunk_id,revision,kind,body,reason,actor_id,created_at) VALUES(?,?,?,?,?,?,?)`, c.ID, c.Revision+1, change.Kind, body, change.Reason, actor.ID, at).Error
}

// ScheduleChunkProjection 登记可重放的投影代次，旧代次不能覆盖新内容。
func (t txStore) ScheduleChunkProjection(ctx context.Context, c governance.Chunk, target, vectorTarget, profileHash, request string, at time.Time) error {
	epoch, err := t.NextProjectionEpoch(ctx)
	if err != nil {
		return err
	}
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_chunk_projections(chunk_id,attempt_id,target,vector_target,vector_profile_hash,epoch,revision,request_id,next_at)
	    VALUES(?,?,?,NULLIF(?,''),NULLIF(?,''),?,?,?,?)
	    ON CONFLICT(chunk_id) DO UPDATE SET attempt_id=excluded.attempt_id,target=excluded.target,vector_target=excluded.vector_target,vector_profile_hash=excluded.vector_profile_hash,epoch=excluded.epoch,revision=excluded.revision,request_id=excluded.request_id,next_at=excluded.next_at`, c.ID, uuid.NewString(), target, vectorTarget, profileHash, epoch, c.Revision, request, at).Error
}

const projectionJoin = ` FROM knowledge_chunk_projections p JOIN knowledge_document_chunks c ON c.id=p.chunk_id
    JOIN knowledge_document_versions v ON v.id=c.version_id JOIN knowledge_documents d ON d.id=v.document_id
    JOIN knowledge_bases k ON (k.space_id,k.id)=(v.space_id,v.kb_id)
	WHERE p.target=? AND p.next_at<=? AND c.revision=p.revision AND k.publication_target=p.target
	      AND (p.vector_target IS NULL OR (p.vector_target=k.vector_publication_target AND p.vector_profile_hash=k.vector_profile_hash))
	      AND k.status='active' AND k.bm25
      AND d.withdrawn_at IS NULL AND v.published_seq IS NOT NULL AND v.superseded_seq IS NULL
      AND NOT EXISTS (SELECT 1 FROM knowledge_publications other JOIN knowledge_document_attempts a ON a.id=other.attempt_id
        JOIN knowledge_document_versions next ON next.id=a.version_id WHERE next.document_id=v.document_id
        AND other.status<>'completed' AND other.seq IS NOT NULL AND other.write_epoch>p.epoch)`

// LoadChunkProjection 仅查找当前仍生效且没有更高发布写入代次的任务。
func (t txStore) LoadChunkProjection(ctx context.Context, id, target string, at time.Time) (p governance.ChunkProjection, err error) {
	var tagsJSON, builtinJSON, metadataJSON []byte
	err = t.db.WithContext(ctx).Raw(`SELECT p.attempt_id,p.target,COALESCE(p.vector_target,''),COALESCE(p.vector_profile_hash,''),p.request_id,p.epoch,v.space_id,v.kb_id,v.id,v.published_seq,c.id,c.ordinal,
	        c.index_prefix || COALESCE(c.edited_body,c.body),c.disabled_code IS NOT NULL,c.revision,d.tags,d.builtin_metadata,d.metadata_values,d.metadata_version`+projectionJoin+` AND p.attempt_id=?`, target, at, id).Row().Scan(
		&p.ID, &p.Target, &p.VectorTarget, &p.VectorProfileHash, &p.Request, &p.Version.WriteEpoch, &p.Version.Scope.Space, &p.Version.Scope.KB, &p.Version.ID, &p.Version.PublishedSeq, &p.Chunk.ID, &p.Chunk.Ordinal, &p.Chunk.Text, &p.Chunk.Disabled, &p.Chunk.Revision, &tagsJSON, &builtinJSON, &metadataJSON, &p.Chunk.MetadataVersion)
	if err != nil {
		return p, notFound(err)
	}
	var builtin, metadata map[string]any
	if err := json.Unmarshal(tagsJSON, &p.Chunk.Tags); err != nil {
		return p, err
	}
	if err := json.Unmarshal(builtinJSON, &builtin); err != nil {
		return p, err
	}
	if err := json.Unmarshal(metadataJSON, &metadata); err != nil {
		return p, err
	}
	schema, err := t.MetadataSchema(ctx, p.Version.Scope.Space, p.Version.Scope.KB)
	if err != nil {
		return p, err
	}
	p.Chunk.MetadataAttributes, err = governance.BuildMetadataIndexAttributes(schema, builtin, metadata)
	p.Chunk.MetadataSchemaVersion = max(1, schema.Version)
	return p, err
}

// FinishChunkProjection 确认或延后本次任务，新代次不受影响。
func (t txStore) FinishChunkProjection(ctx context.Context, id string, next *time.Time) error {
	db := t.db.WithContext(ctx)
	if next == nil {
		return db.Exec(`DELETE FROM knowledge_chunk_projections WHERE attempt_id=?`, id).Error
	}
	return db.Exec(`UPDATE knowledge_chunk_projections SET next_at=? WHERE attempt_id=?`, next, id).Error
}

// PendingChunkProjections 扫描当前索引可执行的任务，不返回正文。
func (s Store) PendingChunkProjections(ctx context.Context, target, vectorTarget, profileHash string, perKB bool, limit int) (ids []string, err error) {
	err = s.DB.WithContext(ctx).Raw(`SELECT p.attempt_id`+projectionJoin+` AND (
	    (p.vector_target IS NULL AND p.vector_profile_hash IS NULL) OR
	    (p.vector_target=? AND p.vector_profile_hash=? AND NOT EXISTS(
	        SELECT 1 FROM knowledge_kb_embedding_settings s WHERE s.space_id=k.space_id AND s.kb_id=k.id AND s.active_rebuild_id IS NOT NULL)) OR
	    (? AND EXISTS(SELECT 1 FROM knowledge_kb_embedding_settings s JOIN knowledge_kb_embedding_rebuilds j ON j.id=s.active_rebuild_id
	        WHERE s.space_id=k.space_id AND s.kb_id=k.id AND j.status='completed' AND j.shadow_target=p.vector_target AND j.profile_hash=p.vector_profile_hash)))
	    ORDER BY p.next_at,p.attempt_id LIMIT ?`, target, time.Now(), vectorTarget, profileHash, perKB, limit).Scan(&ids).Error
	return
}
