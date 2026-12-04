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

const ChunkProjectionTask = "knowledge:chunk_projection" // 写入当前切片修订的任务类型。

type ChunkProjection struct {
	ID                string           // 持久化尝试 UUID。
	Target            string           // 绑定物理索引。
	VectorTarget      string           // 绑定向量物理索引；未启用向量时为空。
	VectorProfileHash string           // 绑定的完整向量 Profile 摘要。
	Request           string           // 发起变更的请求 UUID。
	Version           DocumentVersion  // 当前生效版本及写代次。
	Chunk             PublicationChunk // 当前索引正文或停用标记。
}

type ChunkProjectionStore interface {
	// LoadChunkProjection 返回仍可投影的指定尝试，否则返回 ErrNotFound。
	LoadChunkProjection(context.Context, string, string, time.Time) (ChunkProjection, error)
	// FinishChunkProjection 按尝试 UUID 确认成功或设置重试，不覆盖新任务。
	FinishChunkProjection(context.Context, string, *time.Time) error
}

type ChunkProjectionSource interface {
	// PendingChunkProjections 分页获取 BM25/向量目标和 Profile 匹配的到期任务 UUID。
	PendingChunkProjections(context.Context, string, string, string, int) ([]string, error)
}

type ChunkProjectionIndex interface {
	Destination() string
	// WriteChunkProjection 刷新权威切片修订或无正文停用标记。
	WriteChunkProjection(context.Context, ChunkProjection) error
}

type ChunkProjectionWorker struct {
	Auth   *Service               // 治理事务入口。
	Index  ChunkProjectionIndex   // 已校验的物理索引适配器。
	Vector VectorPublicationIndex // 可选的向量索引修订投影。
	Logger *slog.Logger           // 统一日志工厂记录器。
}

// Handle 仅使用任务 UUID 回查当前代次；重复写入同代次不会改变结果。
func (w ChunkProjectionWorker) Handle(ctx context.Context, task *asynq.Task) error {
	var job documentJob
	if json.Unmarshal(task.Payload(), &job) != nil || !kbUUID(job.ID) {
		return asynq.SkipRetry
	}
	var p ChunkProjection
	// 1. 在治理事务中检查当前状态；撤下、换版或新操作已取代的任务不执行。
	err := w.Auth.store.InWrite(ctx, func(tx Tx) (err error) {
		p, err = tx.LoadChunkProjection(ctx, job.ID, w.Index.Destination(), now())
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return w.failure("读取切片同步任务失败", job.ID, p.Request, err)
	}
	// 2. 外部版本号阻止迟到写；同代次重投使用同一数据库快照正文和可见区间。
	bounded, cancel := context.WithTimeout(ctx, 55*time.Second)
	writeErr := w.Index.WriteChunkProjection(bounded, p)
	if writeErr == nil && p.VectorTarget != "" {
		if w.Vector == nil || p.VectorTarget != w.Vector.Destination() || p.VectorProfileHash != w.Vector.ProfileHash() {
			writeErr = errors.New("切片向量投影目标或 Profile 已改变")
		} else {
			writeErr = w.Vector.WriteChunkProjection(bounded, p)
		}
	}
	cancel()
	var next *time.Time
	if writeErr != nil {
		at := now().Add(30 * time.Second)
		next = &at
		_ = w.failure("切片索引同步未确认", job.ID, p.Request, writeErr)
	}
	if err := w.Auth.store.InWrite(ctx, func(tx Tx) error { return tx.FinishChunkProjection(ctx, job.ID, next) }); err != nil {
		return w.failure("保存切片同步结果失败", job.ID, p.Request, err)
	}
	return nil
}

// Dispatch 从 PostgreSQL 扫描到期尝试，只把尝试 UUID 提交到发布队列。
func (w ChunkProjectionWorker) Dispatch(ctx context.Context, source ChunkProjectionSource, q *asynq.Client) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		vectorTarget, profileHash := "", ""
		if w.Vector != nil {
			vectorTarget, profileHash = w.Vector.Destination(), w.Vector.ProfileHash()
		}
		ids, err := source.PendingChunkProjections(bounded, w.Index.Destination(), vectorTarget, profileHash, 32)
		if err != nil && ctx.Err() == nil {
			_ = w.failure("扫描切片同步任务失败", "", "", err)
		}
		for _, id := range ids {
			if err := enqueuePublication(bounded, q, ChunkProjectionTask, id); err != nil && ctx.Err() == nil {
				_ = w.failure("投递切片同步任务失败", id, "", err)
			}
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (w ChunkProjectionWorker) failure(message, id, request string, err error) error {
	w.Logger.Warn(message, "event", "chunk_projection.step_failed", "attempt_id", id, "request_id", request, "cause_type", fmt.Sprintf("%T", err))
	return errors.New(message)
}
