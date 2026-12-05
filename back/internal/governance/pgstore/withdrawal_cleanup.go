package pgstore

import (
	"context"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
)

// resetWithdrawalCleanup 以新的尝试和外部写版本替换已撤下文档的清理任务。
func (t txStore) resetWithdrawalCleanup(ctx context.Context, s governance.DocumentScope, id string, at time.Time) error {
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_withdrawal_cleanup(attempt_id,space_id,kb_id,document_id,target,vector_target,vector_profile_hash,next_at)
	    SELECT ?,d.space_id,d.kb_id,d.id,COALESCE(k.publication_target,p.target,prior.target),
	      CASE WHEN k.vector THEN COALESCE(k.vector_publication_target,p.vector_target,prior.vector_target) END,
	      CASE WHEN k.vector THEN k.vector_profile_hash END,?
	    FROM knowledge_documents d
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(d.space_id,d.kb_id)
	    LEFT JOIN knowledge_withdrawal_cleanup prior ON prior.document_id=d.id
	    LEFT JOIN LATERAL (
	        SELECT pending.target,pending.vector_target FROM knowledge_publications pending
	        JOIN knowledge_document_attempts a ON a.id=pending.attempt_id
	        JOIN knowledge_document_versions v ON v.id=a.version_id
	        WHERE (pending.space_id,pending.kb_id,v.document_id)=(d.space_id,d.kb_id,d.id)
	          AND pending.seq IS NOT NULL AND pending.target IS NOT NULL AND pending.status<>'completed'
	        LIMIT 1
	    ) p ON k.publication_target IS NULL
	    WHERE d.space_id=? AND d.kb_id=? AND d.id=? AND d.withdrawn_at IS NOT NULL
	      AND COALESCE(k.publication_target,p.target,prior.target) IS NOT NULL
	    ON CONFLICT(document_id) DO UPDATE SET attempt_id=excluded.attempt_id,target=excluded.target,vector_target=excluded.vector_target,vector_profile_hash=excluded.vector_profile_hash,write_epoch=excluded.write_epoch,
	      next_at=excluded.next_at,cursor_id=NULL,lease_id=NULL,lease_until=NULL,done=false`, uuid.NewString(), at, s.Space, s.KB, id).Error
}

// LoadWithdrawalCleanup 返回仍撤下且物理索引身份未改变的任务和执行状态。
func (t txStore) LoadWithdrawalCleanup(ctx context.Context, id string) (p governance.WithdrawalCleanup, err error) {
	err = t.db.WithContext(ctx).Raw(`SELECT c.attempt_id,c.space_id,c.kb_id,c.document_id,c.target,COALESCE(c.vector_target,''),COALESCE(c.vector_profile_hash,''),c.write_epoch,
	    COALESCE(c.cursor_id::text,''),c.next_at,COALESCE(c.lease_id::text,''),c.lease_until,c.done
	    FROM knowledge_withdrawal_cleanup c JOIN knowledge_documents d ON (d.space_id,d.kb_id,d.id)=(c.space_id,c.kb_id,c.document_id)
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(c.space_id,c.kb_id)
	    WHERE c.attempt_id=? AND d.withdrawn_at IS NOT NULL AND
	      (k.publication_target IS NULL OR (c.target=k.publication_target
	        AND COALESCE(c.vector_target,'')=COALESCE(k.vector_publication_target,'')))
	      AND COALESCE(c.vector_profile_hash,'')=COALESCE(CASE WHEN k.vector THEN k.vector_profile_hash END,'')`, id).Row().
		Scan(&p.ID, &p.Scope.Space, &p.Scope.KB, &p.Document, &p.Target, &p.VectorTarget, &p.VectorProfileHash, &p.Epoch, &p.Cursor, &p.Due, &p.Lease, &p.Until, &p.Done)
	return p, notFound(err)
}

// CleanupChunks 只读该文档的投影标识，按稳定 UUID 顺序分页，无须读取正文。
func (t txStore) CleanupChunks(ctx context.Context, p governance.WithdrawalCleanup, limit int) ([]governance.CleanupChunk, error) {
	var rows []governance.CleanupChunk
	err := t.db.WithContext(ctx).Raw(`SELECT c.id,v.id AS version FROM knowledge_document_chunks c
	    JOIN knowledge_document_versions v ON v.id=c.version_id
	    WHERE v.space_id=? AND v.kb_id=? AND v.document_id=? AND (NULLIF(?,'') IS NULL OR c.id>NULLIF(?,'')::uuid)
	    ORDER BY c.id LIMIT ?`, p.Scope.Space, p.Scope.KB, p.Document, p.Cursor, p.Cursor, limit).Scan(&rows).Error
	return rows, err
}

// SaveWithdrawalCleanup 保存已确认检查点或租约；调用方负责治理事务中的重验。
func (t txStore) SaveWithdrawalCleanup(ctx context.Context, p governance.WithdrawalCleanup) error {
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_withdrawal_cleanup SET cursor_id=NULLIF(?,'')::uuid,next_at=?,
	    lease_id=NULLIF(?,'')::uuid,lease_until=?,done=? WHERE attempt_id=?`, p.Cursor, p.Due, p.Lease, p.Until, p.Done, p.ID).Error
}

// PendingWithdrawalCleanups 按到期时间返回匹配当前物理索引的尝试 UUID。
func (s Store) PendingWithdrawalCleanups(ctx context.Context, target, vectorTarget, profileHash string, perKB bool, limit int) ([]string, error) {
	var ids []string
	err := s.DB.WithContext(ctx).Raw(`SELECT c.attempt_id FROM knowledge_withdrawal_cleanup c
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(c.space_id,c.kb_id)
	    LEFT JOIN knowledge_kb_embedding_settings s ON (s.space_id,s.kb_id)=(c.space_id,c.kb_id)
	    LEFT JOIN knowledge_kb_embedding_rebuilds j ON j.id=s.active_rebuild_id
	    WHERE c.target=? AND NOT c.done AND c.next_at<=now() AND (c.lease_until IS NULL OR c.lease_until<=now())
	      AND (k.publication_target IS NULL OR (c.target=k.publication_target AND c.vector_target IS NOT DISTINCT FROM k.vector_publication_target))
	      AND c.vector_profile_hash IS NOT DISTINCT FROM CASE WHEN k.vector THEN k.vector_profile_hash END
	      AND ((c.vector_target IS NULL AND c.vector_profile_hash IS NULL) OR
	           (j.id IS NULL AND c.vector_target=? AND c.vector_profile_hash=?) OR
	           (? AND j.status='completed' AND c.vector_target=j.shadow_target AND c.vector_profile_hash=j.profile_hash))
	    ORDER BY c.next_at,c.attempt_id LIMIT ?`, target, vectorTarget, profileHash, perKB, limit).Scan(&ids).Error
	return ids, err
}
