package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
)

// BeginRestore 在治理事务内重新取得有效原件哈希，登记独立的恢复尝试及发布账本。
func (t txStore) BeginRestore(ctx context.Context, d governance.Document, actor governance.User, request string, at time.Time) (string, error) {
	db, v := t.db.WithContext(ctx), *d.Current
	// 1. 治理锁串行化上传与恢复；数据库部分唯一索引仍是最终约束。
	var duplicate string
	err := db.Raw(findDuplicate, d.Scope.Space, d.Scope.KB, v.SHA256).Row().Scan(&duplicate)
	if err == nil {
		return "", governance.DuplicateDocumentError{DocumentID: duplicate}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if err := db.Exec(`UPDATE knowledge_document_versions SET dedup_released=false WHERE id=? AND document_id=?`, v.ID, d.ID).Error; err != nil {
		return "", err
	}
	// 2. 恢复只重投影，不重新生成解析产物；成功后才更新版本的当前尝试编号。
	var number int
	if err := db.Raw(`SELECT COALESCE(max(number),0)+1 FROM knowledge_document_attempts WHERE version_id=?`, v.ID).Row().Scan(&number); err != nil {
		return "", err
	}
	a := governance.DocumentAttempt{ID: uuid.NewString(), VersionID: v.ID, Number: number, Actor: actor, RequestID: request, Trigger: "restore", Status: "completed", CreatedAt: at}
	if err := insertAttempt(db, a); err != nil {
		return "", err
	}
	if err := db.Exec(`UPDATE knowledge_document_attempts SET finished_at=? WHERE id=?`, at, a.ID).Error; err != nil {
		return "", err
	}
	if err := db.Exec(`INSERT INTO knowledge_publications(attempt_id,space_id,kb_id,next_at) VALUES(?,?,?,?)`, a.ID, d.Scope.Space, d.Scope.KB, at).Error; err != nil {
		return "", err
	}
	return a.ID, db.Exec(`UPDATE knowledge_documents SET restore_attempt_id=?,updated_at=? WHERE id=? AND withdrawn_at IS NOT NULL`, a.ID, at, d.ID).Error
}

// RestoreCleanupDone 在治理事务中确认同一文档在同一物理索引上的清理完成。
func (t txStore) RestoreCleanupDone(ctx context.Context, v governance.DocumentVersion, target, vectorTarget string) (bool, error) {
	var done bool
	err := t.db.WithContext(ctx).Raw(`SELECT EXISTS(SELECT 1 FROM knowledge_withdrawal_cleanup WHERE document_id=? AND space_id=? AND kb_id=? AND target=?
	    AND COALESCE(vector_target,'')=? AND done)`, v.DocumentID, v.Scope.Space, v.Scope.KB, target, vectorTarget).Row().Scan(&done)
	return done, err
}

// AbortRestore 释放失败恢复的预留和哈希，并登记高于失效恢复写入的清理屏障。
func (t txStore) AbortRestore(ctx context.Context, p governance.Publication, v governance.DocumentVersion, code string, at time.Time) error {
	p.Seq, p.Target, p.Ack, p.Closed, p.Lease, p.Until, p.Status = 0, "", 0, 0, "", nil, "blocked"
	if err := t.SavePublication(ctx, p, code); err != nil {
		return err
	}
	db := t.db.WithContext(ctx)
	if err := db.Exec(`UPDATE knowledge_document_versions SET dedup_released=true WHERE id=? AND document_id=?`, v.ID, v.DocumentID).Error; err != nil {
		return err
	}
	return t.resetWithdrawalCleanup(ctx, p.Scope, v.DocumentID, at)
}

// CompleteRestore 仅在全部投影刷新后恢复可见性、推进库序号并结束任务。
func (t txStore) CompleteRestore(ctx context.Context, p governance.Publication, v governance.DocumentVersion, at time.Time) error {
	db := t.db.WithContext(ctx)
	// 1. 放弃撤下时未发布的后续版本，避免它们被误重试或阻止未来上传。
	if err := db.Exec(`UPDATE knowledge_document_versions SET superseded_seq=? WHERE space_id=? AND kb_id=? AND document_id=?
	    AND number>? AND published_seq IS NULL AND superseded_seq IS NULL`, p.Seq, p.Scope.Space, p.Scope.KB, v.DocumentID, v.Number).Error; err != nil {
		return err
	}
	// 2. 在同一事务内提交新的可见序号、最后生效版本与撤下标记。
	for _, update := range []struct {
		query string // 受权威作用域及原状态约束的写入。
		args  []any  // 该写入的参数。
	}{
		{`UPDATE knowledge_bases SET published_seq=? WHERE space_id=? AND id=? AND publication_target=? AND published_seq=? AND status='active' AND bm25
		    AND (NOT vector OR (vector_profile_hash=? AND vector_publication_target=?))`,
			[]any{p.Seq, p.Scope.Space, p.Scope.KB, p.Target, p.Seq - 1, p.VectorProfileHash, p.VectorTarget}},
		{`UPDATE knowledge_document_versions SET published_seq=?,attempt=(SELECT number FROM knowledge_document_attempts WHERE id=? AND version_id=knowledge_document_versions.id)
		    WHERE id=? AND document_id=? AND status='completed' AND published_seq=? AND superseded_seq IS NULL AND chunk_count=? AND NOT dedup_released`,
			[]any{p.Seq, p.AttemptID, v.ID, v.DocumentID, v.PublishedSeq, p.Ack}},
		{`UPDATE knowledge_publications SET status='completed',acknowledged_ordinal=?,lease_id=NULL,lease_until=NULL,failure_code='',published_at=? WHERE attempt_id=? AND seq=? AND target=? AND status='pending' AND lease_id=?`,
			[]any{p.Ack, at, p.AttemptID, p.Seq, p.Target, p.Lease}},
		{`UPDATE knowledge_documents SET withdrawn_at=NULL,withdrawn_by=NULL,withdrawal_reason='',restore_attempt_id=NULL,updated_at=? WHERE id=? AND space_id=? AND kb_id=? AND withdrawn_at IS NOT NULL AND restore_attempt_id=?`,
			[]any{at, v.DocumentID, p.Scope.Space, p.Scope.KB, p.AttemptID}},
	} {
		res := db.Exec(update.query, update.args...)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return governance.ErrDocumentState
		}
	}
	return nil
}
