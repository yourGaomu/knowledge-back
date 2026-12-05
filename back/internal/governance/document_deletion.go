package governance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/hibiken/asynq"
)

const DocumentDeletionTask = "knowledge:delete-document-objects"

// DocumentObjectRef 是文档物理原件对象的最小引用；不把原文或对象内容放入任务载荷。
type DocumentObjectRef struct {
	Scope      DocumentScope // 原件所属空间和知识库 UUID。
	DocumentID string        // 逻辑文档 UUID。
	VersionID  string        // 拥有或引用原件的版本 UUID。
	OriginalID string        // 重解析版本引用的原始版本 UUID；为空表示 VersionID 自有原件。
}

// ObjectKey 返回与 DocumentVersion 相同的对象键规则，确保重解析共享原件只删除一次也可重试。
func (r DocumentObjectRef) ObjectKey() string {
	return DocumentVersion{ID: r.VersionID, DocumentID: r.DocumentID, OriginalID: r.OriginalID, Scope: r.Scope}.ObjectKey()
}

// DocumentDeletion 是 PostgreSQL 保存的原件清理任务状态；队列只传 ID。
type DocumentDeletion struct {
	ID       string              // 持久化清理任务 UUID。
	Scope    DocumentScope       // 文档所属空间和知识库。
	Document string              // 已逻辑删除的文档 UUID。
	Due      time.Time           // 下次允许领取时间。
	Lease    string              // 当前 Worker 租约 UUID。
	Until    *time.Time          // 租约截止时间。
	Done     bool                // 是否已确认全部原件删除。
	Objects  []DocumentObjectRef // 当前文档的全部原件对象引用，不进入 Redis 载荷。
}

// DocumentDeletionStore 定义逻辑删除后的原件清理状态边界。
type DocumentDeletionStore interface {
	// LoadDocumentDeletion 领取指定清理任务并读取对象引用；任务不存在或已完成返回 ErrNotFound/空结果。
	LoadDocumentDeletion(context.Context, string, time.Time) (DocumentDeletion, error)
	// FinishDocumentDeletion 仅允许当前租约推进完成或安排幂等重试。
	FinishDocumentDeletion(context.Context, DocumentDeletion, *time.Time, bool) error
}

// DocumentDeletionSource 扫描待执行清理任务，仅返回持久化任务 UUID。
type DocumentDeletionSource interface {
	// PendingDocumentDeletions 返回到期且未完成的清理任务 UUID。
	PendingDocumentDeletions(context.Context, int) ([]string, error)
}

// DocumentDeletionWorker 删除已逻辑删除文档的原件对象，不触碰 PostgreSQL 审计和历史版本。
type DocumentDeletionWorker struct {
	Auth    *Service        // 权威治理事务入口。
	Objects DocumentObjects // 原件对象存储适配器。
	Logger  *slog.Logger    // 日志工厂提供的任务日志器。
}

// Handle 只接收清理任务 UUID；对象删除失败会保留租约检查点并安排重试。
func (w DocumentDeletionWorker) Handle(ctx context.Context, task *asynq.Task) error {
	var job documentJob
	if json.Unmarshal(task.Payload(), &job) != nil || !kbUUID(job.ID) {
		return fmt.Errorf("文档对象清理载荷无效: %w", asynq.SkipRetry)
	}
	var deletion DocumentDeletion
	err := w.Auth.store.InWrite(ctx, func(tx Tx) error {
		var err error
		deletion, err = tx.LoadDocumentDeletion(ctx, job.ID, now())
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return w.failure("领取文档对象清理任务", job.ID, err)
	}
	if deletion.Done {
		return nil
	}
	if len(deletion.Objects) == 0 {
		return w.Auth.store.InWrite(ctx, func(tx Tx) error {
			return tx.FinishDocumentDeletion(ctx, deletion, nil, true)
		})
	}
	// 1. 物理删除在数据库事务外执行；同一原件被多个重解析版本引用时 Remove 必须可重复。
	var deleteErr error
	for _, object := range deletion.Objects {
		if err := w.Objects.Remove(ctx, object.ObjectKey()); err != nil {
			deleteErr = err
			break
		}
	}
	var retryAt *time.Time
	if deleteErr != nil {
		at := now().Add(30 * time.Second)
		retryAt = &at
		_ = w.failure("删除文档原件对象失败", deletion.ID, deleteErr)
	}
	// 2. 仅当前租约可以提交完成；过期 Worker 不得覆盖新租约状态。
	if err := w.Auth.store.InWrite(ctx, func(tx Tx) error {
		return tx.FinishDocumentDeletion(ctx, deletion, retryAt, retryAt == nil)
	}); err != nil {
		return w.failure("保存文档对象清理状态", deletion.ID, err)
	}
	return nil
}

// Dispatch 周期扫描 PostgreSQL 并向队列投递清理任务 UUID。
func (w DocumentDeletionWorker) Dispatch(ctx context.Context, source DocumentDeletionSource, queue *asynq.Client) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		ids, err := source.PendingDocumentDeletions(bounded, 32)
		if err != nil && ctx.Err() == nil {
			_ = w.failure("扫描文档对象清理任务失败", "", err)
		}
		for _, id := range ids {
			if err := enqueuePublication(bounded, queue, DocumentDeletionTask, id); err != nil && ctx.Err() == nil {
				_ = w.failure("投递文档对象清理任务失败", id, err)
			}
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w DocumentDeletionWorker) failure(message, id string, err error) error {
	w.Logger.Warn(message, "event", "documents.deletion.step_failed", "attempt_id", id, "cause_type", fmt.Sprintf("%T", err))
	return errors.New(message)
}
