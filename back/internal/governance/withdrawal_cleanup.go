package governance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
)

const WithdrawalCleanupTask = "knowledge:cleanup-withdrawn-document"

type WithdrawalCleanup struct {
	ID                string        // PostgreSQL 尝试 UUID，队列的唯一业务参数。
	Scope             DocumentScope // 已验证的空间及知识库。
	Document          string        // 正在撤下的文档 UUID。
	Target            string        // 撤下时的物理索引身份。
	VectorTarget      string        // 撤下时的向量物理索引身份；未启用向量时为空。
	VectorProfileHash string        // 撤下时绑定的完整向量 Profile 摘要。
	Epoch             int64         // 高于所有此前索引操作的写版本。
	Cursor            string        // 已确认刷新批次中的最大切片 UUID。
	Due               time.Time     // 下次领取时间。
	Lease             string        // 本次领取的随机租约。
	Until             *time.Time    // 当前租约到期时间。
	Done              bool          // 全部切片已确认清理。
}

type CleanupChunk struct {
	ID      string // 需要清理的投影 UUID。
	Version string // 持久化版本 UUID，仅用于限定投影标识。
}

type WithdrawalCleanupStore interface {
	// LoadWithdrawalCleanup 读取当前撤下任务，已撤销的旧任务返回 ErrNotFound。
	LoadWithdrawalCleanup(context.Context, string) (WithdrawalCleanup, error)
	// CleanupChunks 从权威库读取下一批无正文的切片引用。
	CleanupChunks(context.Context, WithdrawalCleanup, int) ([]CleanupChunk, error)
	// SaveWithdrawalCleanup 保存当前租约和进度；调用方须持有治理写锁。
	SaveWithdrawalCleanup(context.Context, WithdrawalCleanup) error
}

type WithdrawalCleanupSource interface {
	// PendingWithdrawalCleanups 返回当前 BM25/向量物理目标可领取的任务 UUID。
	PendingWithdrawalCleanups(ctx context.Context, target, vectorTarget, profileHash string, perKB bool, limit int) ([]string, error)
}

type WithdrawalCleanupIndex interface {
	Destination() string
	// CleanWithdrawal 按受信写版本清除本批投影，刷新后才返回成功。
	CleanWithdrawal(context.Context, WithdrawalCleanup, []CleanupChunk) error
}

type WithdrawalCleanupWorker struct {
	Auth          *Service                 // 已验证的治理存储与事务。
	Index         WithdrawalCleanupIndex   // 限定到启动时绑定的 BM25 投影。
	Vector        VectorPublicationIndex   // 可选的向量投影清理端口。
	VectorFactory VectorMaintenanceFactory // 每库活动目标的物理写入工厂，可选。
	Logger        *slog.Logger             // 日志工厂提供的记录器。
}

// Handle 仅接收尝试 UUID，每次清理一个有界批次，任务失败可持久化重试。
func (w WithdrawalCleanupWorker) Handle(ctx context.Context, task *asynq.Task) error {
	var job documentJob
	if json.Unmarshal(task.Payload(), &job) != nil || !kbUUID(job.ID) {
		return fmt.Errorf("撤下清理载荷无效: %w", asynq.SkipRetry)
	}
	var p WithdrawalCleanup
	var chunks []CleanupChunk
	// 1. 使用系统身份执行已提交的维护任务；只读取仍撤下且匹配目标的文档。
	err := w.Auth.store.InWrite(ctx, func(tx Tx) error {
		var err error
		p, err = tx.LoadWithdrawalCleanup(ctx, job.ID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		at := now()
		if p.Done || p.Target != w.Index.Destination() || at.Before(p.Due) || (p.Until != nil && at.Before(*p.Until)) {
			return nil
		}
		chunks, err = tx.CleanupChunks(ctx, p, PublicationBatch)
		if err != nil {
			return err
		}
		if len(chunks) == 0 {
			p.Done, p.Lease, p.Until = true, "", nil
		} else {
			until := at.Add(55 * time.Second)
			p.Lease, p.Until = uuid.NewString(), &until
		}
		return tx.SaveWithdrawalCleanup(ctx, p)
	})
	if err != nil {
		return w.logError("领取撤下清理失败", job.ID, err)
	}
	if len(chunks) == 0 {
		return nil
	}
	// 2. 在事务外写入无正文的屏障记录，让迟到的旧写入不能复活投影。
	indexCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	writeErr := w.Index.CleanWithdrawal(indexCtx, p, chunks)
	if writeErr == nil && p.VectorTarget != "" {
		vector, err := openActiveVectorMaintenance(indexCtx, w.Auth, w.VectorFactory, p.Scope, p.VectorTarget, p.VectorProfileHash)
		if err != nil {
			writeErr = err
		} else if vector != nil {
			writeErr = vector.CleanWithdrawal(indexCtx, p, chunks)
		} else if w.Vector != nil && p.VectorTarget == w.Vector.Destination() && p.VectorProfileHash == w.Vector.ProfileHash() {
			writeErr = w.Vector.CleanWithdrawal(indexCtx, p, chunks)
		} else {
			writeErr = ErrVectorUnavailable
		}
	}
	cancel()
	if writeErr != nil {
		_ = w.logError("撤下清理批次未确认", job.ID, writeErr)
	}
	// 3. 当前租约及代次未改变才提交进度；未确认的批次从原检查点重做。
	err = w.Auth.store.InWrite(ctx, func(tx Tx) error {
		current, err := tx.LoadWithdrawalCleanup(ctx, job.ID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		at := now()
		if current.Lease != p.Lease || current.Until == nil || !at.Before(*current.Until) {
			return nil
		}
		current.Lease, current.Until, current.Due = "", nil, at
		if writeErr != nil {
			current.Due = at.Add(30 * time.Second)
		} else {
			current.Cursor, current.Done = chunks[len(chunks)-1].ID, len(chunks) < PublicationBatch
		}
		return tx.SaveWithdrawalCleanup(ctx, current)
	})
	if err != nil {
		return w.logError("保存撤下清理结果失败", job.ID, err)
	}
	return nil
}

// Dispatch 在调用方取消前扫描 PostgreSQL，仅向队列提交尝试 UUID。
func (w WithdrawalCleanupWorker) Dispatch(ctx context.Context, source WithdrawalCleanupSource, queue *asynq.Client) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		vectorTarget, profileHash := "", ""
		if w.Vector != nil {
			vectorTarget, profileHash = w.Vector.Destination(), w.Vector.ProfileHash()
		}
		ids, err := source.PendingWithdrawalCleanups(bounded, w.Index.Destination(), vectorTarget, profileHash, w.VectorFactory != nil, 32)
		if err != nil && ctx.Err() == nil {
			_ = w.logError("扫描撤下清理任务失败", "", err)
		}
		for _, id := range ids {
			if err := enqueuePublication(bounded, queue, WithdrawalCleanupTask, id); err != nil && ctx.Err() == nil {
				_ = w.logError("投递撤下清理任务失败", id, err)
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

func (w WithdrawalCleanupWorker) logError(message, id string, err error) error {
	w.Logger.Warn(message, "event", "withdrawal_cleanup.step_failed", "attempt_id", id, "cause_type", fmt.Sprintf("%T", err))
	return errors.New(message)
}
