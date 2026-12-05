package pgstore

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
)

const metadataProjectionBatch = 200

// LoadDocumentMetadataProjection 在治理写事务中领取当前生效版本的下一批过滤字段投影。
func (t txStore) LoadDocumentMetadataProjection(ctx context.Context, id, target, vectorTarget, profileHash string, perKB bool, at time.Time) (projection governance.DocumentMetadataProjection, err error) {
	// 1. 锁定任务及资源权威行；队列仅提供 attempt_id，不携带空间或索引范围。
	var storedVersion string
	var lease string
	var leaseUntil *time.Time
	var due time.Time
	var documentVersion int
	var currentSchemaVersion int
	var withdrawnAt *time.Time
	var kbStatus, kbTarget, kbVectorTarget, kbProfileHash string
	var kbBM25 bool
	err = t.db.WithContext(ctx).Raw(`SELECT p.attempt_id,p.target,COALESCE(p.vector_target,''),COALESCE(p.vector_profile_hash,''),
	    p.request_id,p.epoch,p.metadata_version,p.schema_version,p.acknowledged_ordinal,p.version_id::text,COALESCE(p.lease_id::text,''),p.lease_until,p.next_at,
	    d.space_id,d.kb_id,d.id,d.metadata_version,d.withdrawn_at,k.status,k.bm25,COALESCE(k.publication_target,''),
	    COALESCE(ms.version,1),
	    COALESCE(k.vector_publication_target,''),COALESCE(k.vector_profile_hash,'')
	    FROM knowledge_document_metadata_projections p
	    JOIN knowledge_documents d ON d.id=p.document_id
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(d.space_id,d.kb_id)
	    LEFT JOIN knowledge_kb_metadata_schemas ms ON (ms.space_id,ms.kb_id)=(d.space_id,d.kb_id)
	    WHERE p.attempt_id=? FOR UPDATE OF p,d,k`, id).Row().Scan(
		&projection.ID, &projection.Target, &projection.VectorTarget, &projection.VectorProfileHash, &projection.RequestID,
		&projection.Epoch, &projection.MetadataVersion, &projection.MetadataSchemaVersion, &projection.Ack, &storedVersion, &lease, &leaseUntil, &due,
		&projection.Scope.Space, &projection.Scope.KB, &projection.DocumentID, &documentVersion,
		&withdrawnAt, &kbStatus, &kbBM25, &kbTarget, &currentSchemaVersion, &kbVectorTarget, &kbProfileHash)
	if err != nil {
		return projection, notFound(err)
	}
	if at.Before(due) || (leaseUntil != nil && at.Before(*leaseUntil)) || target != projection.Target ||
		(!perKB && projection.VectorTarget != "" && (vectorTarget != projection.VectorTarget || profileHash != projection.VectorProfileHash)) ||
		withdrawnAt != nil || kbStatus != governance.Active || !kbBM25 || kbTarget != projection.Target ||
		(projection.VectorTarget != "" && (kbVectorTarget != projection.VectorTarget || kbProfileHash != projection.VectorProfileHash)) {
		return projection, governance.ErrNotFound
	}
	// 2. 回查文档与知识库，并确认撤下、归档及索引目标状态仍允许写入。
	document, err := t.Document(ctx, projection.Scope, projection.DocumentID)
	if err != nil {
		return projection, err
	}
	kb, err := t.KB(ctx, projection.Scope.Space, projection.Scope.KB)
	if err != nil {
		return projection, err
	}
	if document.Withdrawal != nil || document.Current == nil || kb.Status != governance.Active || !kb.Channels.BM25 ||
		kb.PublicationTarget != projection.Target || (kb.Channels.Vector && (kb.VectorTarget != projection.VectorTarget || kb.VectorProfileHash != projection.VectorProfileHash)) {
		if err := t.db.WithContext(ctx).Exec(`DELETE FROM knowledge_document_metadata_projections WHERE attempt_id=?`, id).Error; err != nil {
			return projection, err
		}
		return projection, governance.ErrNotFound
	}
	version := *document.Current
	if storedVersion != version.ID || projection.MetadataVersion != documentVersion || projection.MetadataSchemaVersion != currentSchemaVersion {
		projection.Ack = 0
		projection.MetadataVersion = documentVersion
		projection.MetadataSchemaVersion = currentSchemaVersion
		if err := t.db.WithContext(ctx).Exec(`UPDATE knowledge_document_metadata_projections SET version_id=?,metadata_version=?,schema_version=?,acknowledged_ordinal=0,lease_id=NULL,lease_until=NULL WHERE attempt_id=?`,
			version.ID, documentVersion, currentSchemaVersion, id).Error; err != nil {
			return projection, err
		}
	}
	projection.Version = version
	projection.Version.WriteEpoch, err = t.NextProjectionEpoch(ctx)
	if err != nil {
		return projection, err
	}
	projection.Total = version.ChunkCount
	// 3. 在当前文档元数据快照下读取固定 200 条切片，队列与日志均不承载正文。
	projection.Chunks, err = t.PublicationChunks(ctx, version, projection.Ack, min(metadataProjectionBatch, max(1, projection.Total-projection.Ack)))
	if err != nil {
		return projection, err
	}
	if len(projection.Chunks) == 0 {
		return projection, governance.ErrDocumentState
	}
	for i := range projection.Chunks {
		if projection.Chunks[i].MetadataVersion != document.MetadataVersion || projection.Chunks[i].MetadataSchemaVersion != currentSchemaVersion {
			return projection, governance.ErrDocumentState
		}
	}
	// 4. 设置新的租约和写代次；旧租约的迟到操作不能确认此批检查点。
	projection.Lease = uuid.NewString()
	until := at.Add(60 * time.Second)
	if err := t.db.WithContext(ctx).Exec(`UPDATE knowledge_document_metadata_projections
	    SET version_id=?,metadata_version=?,epoch=?,lease_id=?,lease_until=?
	    WHERE attempt_id=?`, version.ID, document.MetadataVersion, projection.Version.WriteEpoch, projection.Lease, until, id).Error; err != nil {
		return projection, err
	}
	return projection, nil
}

// FinishDocumentMetadataProjection 仅允许当前尝试和租约推进投影游标或同步状态。
func (t txStore) FinishDocumentMetadataProjection(ctx context.Context, projection governance.DocumentMetadataProjection, retryAt *time.Time, at time.Time) error {
	// 1. 失败时释放当前租约并安排幂等重试，不推进已确认切片序号。
	if retryAt != nil {
		result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_document_metadata_projections SET lease_id=NULL,lease_until=NULL,next_at=? WHERE attempt_id=? AND lease_id=?`,
			*retryAt, projection.ID, projection.Lease)
		if result.Error != nil {
			return result.Error
		}
		return nil
	}
	// 2. 重查当前文档；换版或新元数据已替代本批时重新从首片开始，不确认旧快照。
	kb, err := t.KB(ctx, projection.Scope.Space, projection.Scope.KB)
	if errors.Is(err, governance.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if kb.PublicationTarget != projection.Target || kb.VectorTarget != projection.VectorTarget || kb.VectorProfileHash != projection.VectorProfileHash {
		return nil
	}
	document, err := t.Document(ctx, projection.Scope, projection.DocumentID)
	if err != nil {
		return err
	}
	if document.Withdrawal != nil {
		return t.db.WithContext(ctx).Exec(`DELETE FROM knowledge_document_metadata_projections WHERE attempt_id=? AND lease_id=?`, projection.ID, projection.Lease).Error
	}
	if document.Current == nil {
		return t.db.WithContext(ctx).Exec(`DELETE FROM knowledge_document_metadata_projections WHERE attempt_id=? AND lease_id=?`, projection.ID, projection.Lease).Error
	}
	schema, err := t.MetadataSchema(ctx, projection.Scope.Space, projection.Scope.KB)
	if err != nil {
		return err
	}
	if document.Current.ID != projection.Version.ID || document.MetadataVersion != projection.MetadataVersion || schema.Version != projection.MetadataSchemaVersion {
		result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_document_metadata_projections SET version_id=?,metadata_version=?,schema_version=?,acknowledged_ordinal=0,lease_id=NULL,lease_until=NULL,next_at=? WHERE attempt_id=? AND lease_id=?`,
			document.Current.ID, max(1, document.MetadataVersion), max(1, schema.Version), at, projection.ID, projection.Lease)
		return result.Error
	}
	// 3. 当前批次仍是权威快照时，累加连续确认的切片序号。
	ack := projection.Ack + len(projection.Chunks)
	if ack < projection.Total {
		result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_document_metadata_projections SET acknowledged_ordinal=?,lease_id=NULL,lease_until=NULL,next_at=? WHERE attempt_id=? AND lease_id=?`,
			ack, at, projection.ID, projection.Lease)
		if result.Error != nil {
			return result.Error
		}
		return nil
	}
	if ack != projection.Total {
		return errors.New("文档元数据投影检查点超出切片总量")
	}
	// 4. 仅当前租约可删除任务；已过期 Worker 不得把新租约持有的文档误标为同步完成。
	deleted := t.db.WithContext(ctx).Exec(`DELETE FROM knowledge_document_metadata_projections WHERE attempt_id=? AND lease_id=?`, projection.ID, projection.Lease)
	if deleted.Error != nil {
		return deleted.Error
	}
	if deleted.RowsAffected != 1 {
		return nil
	}
	result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_documents SET metadata_sync='synced' WHERE space_id=? AND kb_id=? AND id=? AND metadata_version=? AND withdrawn_at IS NULL
	    AND COALESCE((SELECT s.version FROM knowledge_kb_metadata_schemas s WHERE (s.space_id,s.kb_id)=(knowledge_documents.space_id,knowledge_documents.kb_id)),1)=?`,
		projection.Scope.Space, projection.Scope.KB, projection.DocumentID, projection.MetadataVersion, projection.MetadataSchemaVersion)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrDocumentState
	}
	return nil
}

// PendingDocumentMetadataProjections 扫描到期任务，返回 UUID，不读取或返回字段值。
func (s Store) PendingDocumentMetadataProjections(ctx context.Context, target, vectorTarget, profileHash string, perKB bool, limit int) ([]string, error) {
	var ids []string
	err := s.DB.WithContext(ctx).Raw(`SELECT p.attempt_id FROM knowledge_document_metadata_projections p
	    JOIN knowledge_documents d ON d.id=p.document_id JOIN knowledge_bases k ON (k.space_id,k.id)=(d.space_id,d.kb_id)
	    LEFT JOIN knowledge_kb_embedding_settings s ON (s.space_id,s.kb_id)=(k.space_id,k.id)
	    LEFT JOIN knowledge_kb_embedding_rebuilds j ON j.id=s.active_rebuild_id
	    WHERE p.target=? AND ((p.vector_target IS NULL AND p.vector_profile_hash IS NULL) OR
	        (j.id IS NULL AND p.vector_target=? AND p.vector_profile_hash=?) OR
	        (? AND j.status='completed' AND p.vector_target=j.shadow_target AND p.vector_profile_hash=j.profile_hash))
	      AND p.next_at<=now() AND (p.lease_until IS NULL OR p.lease_until<=now())
	      AND d.withdrawn_at IS NULL AND k.status='active' AND k.bm25 AND k.publication_target=p.target
	      AND (p.vector_target IS NULL OR (p.vector_target=k.vector_publication_target AND p.vector_profile_hash=k.vector_profile_hash))
	    ORDER BY p.next_at,p.attempt_id LIMIT ?`, target, vectorTarget, profileHash, perKB, limit).Scan(&ids).Error
	return ids, err
}
