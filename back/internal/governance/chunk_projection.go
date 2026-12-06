package governance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"time"

	"github.com/hibiken/asynq"
	"myai-knowledge/internal/modelruntime"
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
	// FinishChunkProjection 按尝试 UUID 确认成功或设置重试，不覆盖新任务。
	FinishChunkProjection(context.Context, string, *time.Time) error
}

type ChunkProjectionSource interface {
	// PendingChunkProjections 分页获取 BM25/向量目标和 Profile 匹配的到期任务 UUID。
	PendingChunkProjections(ctx context.Context, target, vectorTarget, profileHash string, perKB bool, limit int) ([]string, error)
}

type ChunkProjectionIndex interface {
	Destination() string
	// WriteChunkProjection 刷新权威切片修订或无正文停用标记。
	WriteChunkProjection(context.Context, ChunkProjection) error
}

type ChunkProjectionWorker struct {
	Auth          *Service                 // 治理事务入口。
	Index         ChunkProjectionIndex     // 已校验的物理索引适配器。
	Vector        VectorPublicationIndex   // 可选的向量索引修订投影。
	VectorFactory VectorMaintenanceFactory // 每库活动向量索引写入端口，可选。
	Logger        *slog.Logger             // 统一日志工厂记录器。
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
		writeErr = w.writeVectorChunkProjection(bounded, p)
	}
	cancel()
	var next *time.Time
	if writeErr != nil {
		at := now().Add(30 * time.Second)
		next = &at
		_ = w.failure("切片索引同步未确认", job.ID, p.Request, writeErr)
	}
	if err := w.Auth.store.InWrite(ctx, func(tx Tx) error {
		// 3. 只有仍属于当前库目标和修订的尝试才可确认成功。
		if next == nil && p.VectorTarget != "" {
			current, err := tx.LoadChunkProjection(ctx, p.ID, p.Target, now())
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(current, p) {
				return nil
			}
		}
		return tx.FinishChunkProjection(ctx, job.ID, next)
	}); err != nil {
		return w.failure("保存切片同步结果失败", job.ID, p.Request, err)
	}
	return nil
}

func (w ChunkProjectionWorker) writeVectorChunkProjection(ctx context.Context, p ChunkProjection) error {
	// 1. 停用仅写物理屏障。它不需要远程模型或当前外发授权。
	if p.Chunk.Disabled {
		index, err := openActiveVectorMaintenance(ctx, w.Auth, w.VectorFactory, p.Version.Scope, p.VectorTarget, p.VectorProfileHash)
		if err != nil {
			return err
		}
		if index != nil {
			return index.WriteChunkProjection(ctx, p)
		}
	}
	if !p.Chunk.Disabled {
		active, err := activeVectorForTask(ctx, w.Auth, w.VectorFactory, p.Version.Scope, p.VectorTarget, p.VectorProfileHash)
		if err != nil {
			return err
		}
		if active != nil {
			// 2. 修订由系统维护任务收敛，真正发出切片前仍须核对活动 Profile 和当前内容。
			call := vectorWriteCall{auth: w.Auth, scope: p.Version.Scope, active: *active, requestID: p.Request, flow: "chunk_projection", check: func(ctx context.Context, r KBReader) error {
				current, err := r.LoadChunkProjection(ctx, p.ID, p.Target, now())
				if err != nil {
					return err
				}
				if !reflect.DeepEqual(current, p) {
					return ErrEgressNotAuthorized
				}
				return nil
			}}
			callCtx, index, err := call.open(ctx, w.VectorFactory)
			if err != nil {
				return err
			}
			writeErr := index.WriteChunkProjection(callCtx, p)
			return errors.Join(writeErr, recordEmbeddingUsageAudit(callCtx, writeErr))
		}
	}
	if w.Vector == nil || p.VectorTarget != w.Vector.Destination() || p.VectorProfileHash != w.Vector.ProfileHash() {
		return ErrVectorUnavailable
	}
	ctx = WithAuditRequestID(ctx, p.Request)
	ctx, _ = withEmbeddingUsageAudit(ctx, w.Auth, nil, p.Version.Scope.Space, []string{p.Version.Scope.KB}, modelruntime.Binding{}, p.VectorProfileHash, "chunk_projection")
	writeErr := w.Vector.WriteChunkProjection(ctx, p)
	return errors.Join(writeErr, recordEmbeddingUsageAudit(ctx, writeErr))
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
		ids, err := source.PendingChunkProjections(bounded, w.Index.Destination(), vectorTarget, profileHash, w.VectorFactory != nil, 32)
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
