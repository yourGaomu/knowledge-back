package pgstore

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
)

// LoadDocumentDeletion 在事务中领取逻辑删除文档的原件清理任务，并锁定当前租约。
func (t txStore) LoadDocumentDeletion(ctx context.Context, id string, at time.Time) (task governance.DocumentDeletion, err error) {
	var taskID, documentID, spaceID, kbID string
	var leaseUntil *time.Time
	var due time.Time
	var done bool
	err = t.db.WithContext(ctx).Raw(`SELECT p.task_id,p.space_id,p.kb_id,p.document_id,p.next_at,p.lease_until,p.done
	    FROM knowledge_document_deletion_tasks p
	    JOIN knowledge_documents d ON (d.space_id,d.kb_id,d.id)=(p.space_id,p.kb_id,p.document_id)
	    WHERE p.task_id=? AND p.purge_after<=? AND d.deleted_at IS NOT NULL FOR UPDATE OF p`, id, at).Row().
		Scan(&taskID, &spaceID, &kbID, &documentID, &due, &leaseUntil, &done)
	if err != nil {
		if err == sql.ErrNoRows {
			return task, governance.ErrNotFound
		}
		return task, err
	}
	if done || at.Before(due) || (leaseUntil != nil && at.Before(*leaseUntil)) {
		return governance.DocumentDeletion{ID: taskID, Done: done}, governance.ErrNotFound
	}
	// 1. 读取拥有原件的版本引用，重解析版本沿用其原件且无需重复删除。
	rows, err := t.db.WithContext(ctx).Raw(`SELECT id,document_id,space_id,kb_id,COALESCE(original_version_id::text,'')
	    FROM knowledge_document_versions WHERE (space_id,kb_id,document_id)=(?,?,?)
	      AND original_version_id IS NULL ORDER BY number`, spaceID, kbID, documentID).Rows()
	if err != nil {
		return task, err
	}
	defer rows.Close()
	task.ID, task.Scope, task.Document = taskID, governance.DocumentScope{Space: spaceID, KB: kbID}, documentID
	task.Due, task.Until, task.Done = due, leaseUntil, done
	for rows.Next() {
		var object governance.DocumentObjectRef
		if err := rows.Scan(&object.VersionID, &object.DocumentID, &object.Scope.Space, &object.Scope.KB, &object.OriginalID); err != nil {
			return task, err
		}
		task.Objects = append(task.Objects, object)
	}
	if err := rows.Err(); err != nil {
		return task, err
	}
	// 2. 生成短租约；对象删除完成后由 FinishDocumentDeletion 原子确认。
	lease := uuid.NewString()
	until := at.Add(60 * time.Second)
	task.Lease, task.Until = lease, &until
	if err := t.db.WithContext(ctx).Exec(`UPDATE knowledge_document_deletion_tasks SET lease_id=?,lease_until=? WHERE task_id=? AND done=false`, lease, until, id).Error; err != nil {
		return task, err
	}
	return task, nil
}

// FinishDocumentDeletion 只允许当前租约释放并完成或安排重试。
func (t txStore) FinishDocumentDeletion(ctx context.Context, task governance.DocumentDeletion, retryAt *time.Time, done bool) error {
	if retryAt != nil {
		return t.db.WithContext(ctx).Exec(`UPDATE knowledge_document_deletion_tasks SET next_at=?,lease_id=NULL,lease_until=NULL
		    WHERE task_id=? AND lease_id=?`, *retryAt, task.ID, task.Lease).Error
	}
	result := t.db.WithContext(ctx).Exec(`UPDATE knowledge_document_deletion_tasks SET done=?,next_at=now(),lease_id=NULL,lease_until=NULL
	    WHERE task_id=? AND lease_id=?`, done, task.ID, task.Lease)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return nil
	}
	return nil
}

// PendingDocumentDeletions 返回到期清理任务 UUID，不读取原件内容。
func (s Store) PendingDocumentDeletions(ctx context.Context, limit int) ([]string, error) {
	var ids []string
	err := s.DB.WithContext(ctx).Raw(`SELECT task_id FROM knowledge_document_deletion_tasks
	    WHERE NOT done AND purge_after<=now() AND next_at<=now() AND (lease_until IS NULL OR lease_until<=now())
	    ORDER BY next_at,task_id LIMIT ?`, limit).Scan(&ids).Error
	return ids, err
}
