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
	    SELECT ?,d.space_id,d.kb_id,d.id,k.publication_target,CASE WHEN k.vector THEN k.vector_publication_target END,CASE WHEN k.vector THEN k.vector_profile_hash END,? FROM knowledge_documents d
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(d.space_id,d.kb_id)
	    WHERE d.space_id=? AND d.kb_id=? AND d.id=? AND d.withdrawn_at IS NOT NULL AND k.publication_target IS NOT NULL
	    ON CONFLICT(document_id) DO UPDATE SET attempt_id=excluded.attempt_id,target=excluded.target,vector_target=excluded.vector_target,vector_profile_hash=excluded.vector_profile_hash,write_epoch=excluded.write_epoch,
	      next_at=excluded.next_at,cursor_id=NULL,lease_id=NULL,lease_until=NULL,done=false`, uuid.NewString(), at, s.Space, s.KB, id).Error
}

// LoadWithdrawalCleanup 返回仍撤下且物理索引身份未改变的任务和执行状态。
func (t txStore) LoadWithdrawalCleanup(ctx context.Context, id string) (p governance.WithdrawalCleanup, err error) {
	err = t.db.WithContext(ctx).Raw(`SELECT c.attempt_id,c.space_id,c.kb_id,c.document_id,c.target,COALESCE(c.vector_target,''),COALESCE(c.vector_profile_hash,''),c.write_epoch,
	    COALESCE(c.cursor_id::text,''),c.next_at,COALESCE(c.lease_id::text,''),c.lease_until,c.done
	    FROM knowledge_withdrawal_cleanup c JOIN knowledge_documents d ON (d.space_id,d.kb_id,d.id)=(c.space_id,c.kb_id,c.document_id)
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(c.space_id,c.kb_id)
	    WHERE c.attempt_id=? AND d.withdrawn_at IS NOT NULL AND c.target=k.publication_target
	      AND COALESCE(c.vector_target,'')=COALESCE(k.vector_publication_target,'') AND COALESCE(c.vector_profile_hash,'')=COALESCE(k.vector_profile_hash,'')`, id).Row().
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
func (s Store) PendingWithdrawalCleanups(ctx context.Context, target, vectorTarget, profileHash string, limit int) ([]string, error) {
	var ids []string
	err := s.DB.WithContext(ctx).Raw(`SELECT attempt_id FROM knowledge_withdrawal_cleanup WHERE target=? AND COALESCE(vector_target,'')=? AND COALESCE(vector_profile_hash,'')=? AND NOT done
	    AND next_at<=now() AND (lease_until IS NULL OR lease_until<=now()) ORDER BY next_at,attempt_id LIMIT ?`, target, vectorTarget, profileHash, limit).Scan(&ids).Error
	return ids, err
}
