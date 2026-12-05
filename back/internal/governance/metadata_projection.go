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

const DocumentMetadataProjectionTask = "knowledge:document_metadata_projection"

// DocumentMetadataProjection 是一批按权威版本重试的文档过滤字段投影任务。
type DocumentMetadataProjection struct {
	ID                    string             // 持久化投影尝试 UUID，唯一队列载荷。
	Target                string             // 已绑定 BM25 物理索引身份。
	VectorTarget          string             // 已绑定向量物理索引身份；未启用向量时为空。
	VectorProfileHash     string             // 绑定的完整向量 Profile 摘要；未启用向量时为空。
	RequestID             string             // 发起元数据变更的请求 UUID。
	Epoch                 int64              // 阻止旧投影覆盖新发布或修订的单调写代次。
	MetadataVersion       int                // PostgreSQL 当前文档元数据版本。
	MetadataSchemaVersion int                // 当前知识库元数据 Schema 版本。
	Scope                 DocumentScope      // 从文档及知识库权威记录读取的归属。
	DocumentID            string             // 目标文档 UUID。
	Version               DocumentVersion    // 当前生效版本和发布快照。
	Lease                 string             // 本次投影领取租约。
	Ack                   int                // 已确认刷新的最后一个切片序号。
	Total                 int                // 当前生效版本切片总量。
	Chunks                []PublicationChunk // 本次固定大小的投影批次，不进入日志或队列。
}

// DocumentMetadataProjectionStore 在 PostgreSQL 事务中领取、续投或完成元数据投影。
type DocumentMetadataProjectionStore interface {
	// LoadDocumentMetadataProjection 按尝试 UUID 领取一个已授权目标的有界批次；无可执行任务返回 ErrNotFound。
	LoadDocumentMetadataProjection(ctx context.Context, id, target, vectorTarget, profileHash string, perKB bool, at time.Time) (DocumentMetadataProjection, error)
	// FinishDocumentMetadataProjection 确认当前租约的批次并推进游标、结束状态或下次重试时间。
	FinishDocumentMetadataProjection(context.Context, DocumentMetadataProjection, *time.Time, time.Time) error
}

// DocumentMetadataProjectionSource 扫描已到期任务，不返回元数据值或文档正文。
type DocumentMetadataProjectionSource interface {
	// PendingDocumentMetadataProjections 返回匹配 BM25/向量目标及 Profile 的投影尝试 UUID。
	PendingDocumentMetadataProjections(ctx context.Context, target, vectorTarget, profileHash string, perKB bool, limit int) ([]string, error)
}

// DocumentMetadataProjectionIndex 以权威代次更新已存在切片的标签和类型化过滤字段。
type DocumentMetadataProjectionIndex interface {
	// Destination 返回启动时验证的物理 BM25 索引身份。
	Destination() string
	// WriteDocumentMetadataProjection 按 ID 更新过滤字段，不替换切片正文及发布可见区间。
	WriteDocumentMetadataProjection(context.Context, DocumentMetadataProjection) error
}

// VectorMetadataProjectionIndex 在不重新生成向量的情况下更新向量索引的过滤字段。
type VectorMetadataProjectionIndex interface {
	// Destination 返回已验证的向量物理索引身份。
	Destination() string
	// ProfileHash 返回启动时绑定的完整向量 Profile 摘要。
	ProfileHash() string
	// WriteDocumentMetadataProjection 只更新标签与类型化过滤字段，保留已有向量和发布快照。
	WriteDocumentMetadataProjection(context.Context, DocumentMetadataProjection) error
}

// DocumentMetadataProjectionWorker 协调权威状态回查、两个索引刷新及数据库检查点。
type DocumentMetadataProjectionWorker struct {
	Auth          *Service                        // 授权治理事务和权威状态入口。
	Index         DocumentMetadataProjectionIndex // 已验证的 BM25 索引。
	Vector        VectorMetadataProjectionIndex   // 可选的已验证向量索引。
	VectorFactory VectorMaintenanceFactory        // 可选的每库活动向量索引工厂，字段更新不调用模型。
	Logger        *slog.Logger                    // 统一日志工厂记录器。
}

// Handle 仅接收持久化尝试 UUID；每次最多同步一个有界切片批次。
func (w DocumentMetadataProjectionWorker) Handle(ctx context.Context, task *asynq.Task) error {
	var payload documentJob
	if json.Unmarshal(task.Payload(), &payload) != nil || !kbUUID(payload.ID) {
		return fmt.Errorf("文档元数据投影载荷无效: %w", asynq.SkipRetry)
	}
	// 1. 在事务中领取任务并读取当前生效版本；撤下、换版或目标变化时拒绝过期写。
	var projection DocumentMetadataProjection
	err := w.Auth.store.InWrite(ctx, func(tx Tx) (err error) {
		projection, err = tx.LoadDocumentMetadataProjection(ctx, payload.ID, w.Index.Destination(), vectorDestination(w.Vector), vectorProfile(w.Vector), w.VectorFactory != nil, now())
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return w.failure("读取文档元数据投影任务失败", payload.ID, "", err)
	}
	// 2. BM25 与向量分别局部更新并等待刷新；任一路失败时不推进 PostgreSQL 检查点。
	bounded, cancel := context.WithTimeout(ctx, 55*time.Second)
	writeErr := w.Index.WriteDocumentMetadataProjection(bounded, projection)
	if writeErr == nil && projection.VectorTarget != "" {
		vector, err := openActiveVectorMaintenance(bounded, w.Auth, w.VectorFactory, projection.Scope, projection.VectorTarget, projection.VectorProfileHash)
		if err != nil {
			writeErr = err
		} else if vector != nil {
			writeErr = vector.WriteDocumentMetadataProjection(bounded, projection)
		} else if w.Vector != nil && projection.VectorTarget == w.Vector.Destination() && projection.VectorProfileHash == w.Vector.ProfileHash() {
			writeErr = w.Vector.WriteDocumentMetadataProjection(bounded, projection)
		} else {
			writeErr = ErrVectorUnavailable
		}
	}
	cancel()
	var retryAt *time.Time
	if writeErr != nil {
		at := now().Add(30 * time.Second)
		retryAt = &at
		_ = w.failure("文档元数据索引同步未确认", payload.ID, projection.RequestID, writeErr)
	}
	// 3. 新事务核验 lease、当前元数据版本和生效版本后才提交检查点。
	if err := w.Auth.store.InWrite(ctx, func(tx Tx) error {
		return tx.FinishDocumentMetadataProjection(ctx, projection, retryAt, now())
	}); err != nil {
		return w.failure("保存文档元数据投影检查点失败", payload.ID, projection.RequestID, err)
	}
	return nil
}

// Dispatch 周期扫描 PostgreSQL 中的到期任务，并只向队列发送尝试 UUID。
func (w DocumentMetadataProjectionWorker) Dispatch(ctx context.Context, source DocumentMetadataProjectionSource, queue *asynq.Client) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		vectorTarget, profileHash := vectorDestination(w.Vector), vectorProfile(w.Vector)
		ids, err := source.PendingDocumentMetadataProjections(bounded, w.Index.Destination(), vectorTarget, profileHash, w.VectorFactory != nil, 32)
		if err != nil && ctx.Err() == nil {
			_ = w.failure("扫描文档元数据投影任务失败", "", "", err)
		}
		for _, id := range ids {
			if err := enqueuePublication(bounded, queue, DocumentMetadataProjectionTask, id); err != nil && ctx.Err() == nil {
				_ = w.failure("投递文档元数据投影任务失败", id, "", err)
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

func (w DocumentMetadataProjectionWorker) failure(message, id, requestID string, err error) error {
	w.Logger.Warn(message, "event", "document_metadata_projection.step_failed", "attempt_id", id, "request_id", requestID, "cause_type", fmt.Sprintf("%T", err))
	return errors.New(message)
}

func vectorDestination(index VectorMetadataProjectionIndex) string {
	if index == nil {
		return ""
	}
	return index.Destination()
}

func vectorProfile(index VectorMetadataProjectionIndex) string {
	if index == nil {
		return ""
	}
	return index.ProfileHash()
}
