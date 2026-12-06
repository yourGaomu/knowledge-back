package governance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/modelruntime"
)

const EmbeddingBackfillTask = "knowledge:embedding-backfill"
const EmbeddingBackfillBatchSize = 32

// EmbeddingBackfill 描述在同一 PostgreSQL 快照取得的待重建任务和基线进度。
type EmbeddingBackfill struct {
	Scope        DocumentScope      // 从任务账本读取的空间及知识库 UUID。
	Job          KBEmbeddingRebuild // 当前待重建绑定及其审计标识。
	ShadowTarget string             // 已验证的物理索引名与 UUID，未绑定时为空。
	VersionID    string             // 最后确认批次的文档版本 UUID，未确认时为空。
	Ordinal      int                // 该版本最后确认的切片序号，从 1 开始。
	BaseDone     bool               // 是否完成基线扫描。仍需重放变更后才能切换。
	Lease        string             // 当前短租约 UUID，未领取时为空。
	LeaseUntil   *time.Time         // 租约截止时间，未领取时为空。
	Due          time.Time          // 允许再次领取的最早时间。
}

// EmbeddingReplayChange 标识本次领取的增量来源及纪元。
type EmbeddingReplayChange struct {
	Kind     string // document 表示单文档，schema 表示整库过滤字段更新。
	SourceID string // 文档或知识库 UUID，取自权威变更清单。
	Epoch    int64  // 变更纪元，确认时只允许提交这一纪元的进度。
}

// EmbeddingBackfillBatch 是同一文档版本的有界切片序列。
type EmbeddingBackfillBatch struct {
	Version DocumentVersion        // 曾发布版本的原可见序号，写入时使用领取得到的新纪元。
	Chunks  []PublicationChunk     // 连续切片。撤下或历史版本只有 ID、序号及停用屏障标记。
	Change  *EmbeddingReplayChange // 增量来源，基线或没有待重放来源时为空。
}

// EmbeddingBackfillReader 提供由 Worker 或实际模型出站 Gate 使用的事务快照。
type EmbeddingBackfillReader interface {
	// LoadEmbeddingBackfill 按可信重建任务 UUID 返回当前待配置及其进度，失效时返回 ErrNotFound。
	LoadEmbeddingBackfill(ctx context.Context, id string) (EmbeddingBackfill, error)
	// ReadEmbeddingBackfillBatch 按当前库、阶段及权威游标返回下一批，增量阶段返回对应的来源纪元。
	ReadEmbeddingBackfillBatch(ctx context.Context, work EmbeddingBackfill) (EmbeddingBackfillBatch, error)
}

// EmbeddingBackfillWriter 定义在短事务中领取、绑定及确认基线批次的存储契约。
type EmbeddingBackfillWriter interface {
	// LeaseEmbeddingBackfill 按重建 UUID 和当前时间领取短租约，返回本次写入纪元。
	LeaseEmbeddingBackfill(ctx context.Context, jobID, lease string, at, until time.Time) (writeEpoch int64, err error)
	// BindEmbeddingBackfill 以当前租约绑定已验证的物理目标。失效时返回 ErrDocumentState。
	BindEmbeddingBackfill(ctx context.Context, work EmbeddingBackfill, target string, at time.Time) error
	// FinishEmbeddingBackfill 只确认当前租约。failure 非空时保留检查点。增量只确认领取的纪元。
	FinishEmbeddingBackfill(ctx context.Context, work EmbeddingBackfill, batch EmbeddingBackfillBatch, failure string, at time.Time) error
	// ActivateEmbeddingRebuild 在同一写事务检查来源和任务水位，并切换知识库向量目标。仍有在途写入时返回 false。
	ActivateEmbeddingRebuild(ctx context.Context, work EmbeddingBackfill, at time.Time) (bool, error)
	// DeferEmbeddingActivation 对仍为同一等待代次的任务记录脱敏错误并安排重试。
	DeferEmbeddingActivation(ctx context.Context, work EmbeddingBackfill, code string, due time.Time) error
}

// EmbeddingBackfillSource 枚举需要进行基线扫描的持久化重建任务。
type EmbeddingBackfillSource interface {
	// PendingEmbeddingBackfills 返回可领取的重建 UUID，按到期时间和 UUID 排序。
	PendingEmbeddingBackfills(ctx context.Context, limit int) ([]string, error)
	// ReadyEmbeddingActivations 返回已追平且无旧索引任务挡住切换的重建 UUID。
	ReadyEmbeddingActivations(ctx context.Context, limit int) ([]string, error)
}

// ShadowVectorFactory 打开重建的指定物理代次，鉴权所需的 Embedder 由本次 Worker 提供。
type ShadowVectorFactory interface {
	// OpenShadow 返回已校验 Profile 和 UUID 的写入适配器。expected 为空时可创建物理索引。
	OpenShadow(ctx context.Context, name, expected string, profile embeddingprofile.Profile, embedder modelprovider.EmbeddingProvider) (ShadowVectorIndex, error)
}

// ShadowVectorIndex 是基线写入需要的物理索引端口。
type ShadowVectorIndex interface {
	PublicationIndex
	// Check 验证当前物理索引身份，目标消失或被替换时返回错误。
	Check(ctx context.Context) error
	// ProfileHash 返回完整向量空间摘要，无入参。
	ProfileHash() string
}

// EmbeddingBackfillWorker 构建向量影子投影并重放期间的来源变更，直到达到可切换状态。
type EmbeddingBackfillWorker struct {
	auth    *Service              // 事务、空间凭证和模型授权。
	indexes ShadowVectorFactory   // 生产物理索引适配器。
	runtime *modelruntime.Runtime // 共享模型限额与逐次授权 Gate。
	logger  *slog.Logger          // 既有日志工厂提供的组件记录器。
}

// NewEmbeddingBackfillWorker 使用治理服务、影子索引工厂及日志组件创建 Worker，不启动队列也不访问网络。
func NewEmbeddingBackfillWorker(auth *Service, indexes ShadowVectorFactory, logger *slog.Logger) (*EmbeddingBackfillWorker, error) {
	if auth == nil || !auth.SpaceModelsEnabled() || indexes == nil || logger == nil {
		return nil, ErrVectorUnavailable
	}
	runtime, err := modelruntime.New(embeddingBackfillGate{})
	if err != nil {
		return nil, err
	}
	return &EmbeddingBackfillWorker{auth: auth, indexes: indexes, runtime: runtime, logger: logger}, nil
}

// Handle 接收唯一重建 UUID。每次最多处理一个有界批次，失败由 PostgreSQL 租约和到期时间重试。
func (w *EmbeddingBackfillWorker) Handle(ctx context.Context, task *asynq.Task) error {
	var payload documentJob
	if json.Unmarshal(task.Payload(), &payload) != nil || !kbUUID(payload.ID) {
		return fmt.Errorf("向量重建任务标识无效: %w", asynq.SkipRetry)
	}
	// 1. 在短事务中读取当前来源并分配租约和单调写入纪元。
	work, batch, epoch, err := w.claim(ctx, payload.ID)
	if err != nil {
		w.log("领取向量重建批次失败", payload.ID, work.Job.RequestID, "claim_failed", err)
		return errors.New("领取向量重建批次失败")
	}
	if work.Lease == "" {
		return nil
	}
	// 2. 单独绑定影子目标并执行远程批次。即使未找到切片也校验目标身份。
	bounded, cancel := context.WithTimeout(ctx, 50*time.Second)
	code, buildErr := w.write(bounded, &work, batch, epoch)
	cancel()
	if buildErr != nil {
		w.log("向量重建批次未确认", payload.ID, work.Job.RequestID, code, buildErr)
	}
	// 3. 刷新成功后由当前租约确认检查点，租约失效的迟到回执无法推进状态。
	err = w.auth.store.InWrite(ctx, func(tx Tx) error {
		return tx.FinishEmbeddingBackfill(ctx, work, batch, code, now())
	})
	if err != nil {
		w.log("保存向量重建检查点失败", payload.ID, work.Job.RequestID, "settle_failed", err)
		return errors.New("保存向量重建检查点失败")
	}
	return nil
}

func (w *EmbeddingBackfillWorker) claim(ctx context.Context, id string) (work EmbeddingBackfill, batch EmbeddingBackfillBatch, epoch int64, err error) {
	err = w.auth.store.InWrite(ctx, func(tx Tx) error {
		// 1. 空闲、到期且仍是当前待应用配置的任务才能领取。
		current, err := tx.LoadEmbeddingBackfill(ctx, id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		work.Job = current.Job
		at := now()
		if (current.Job.Status != "pending" && current.Job.Status != "running") || at.Before(current.Due) ||
			(current.LeaseUntil != nil && at.Before(*current.LeaseUntil)) {
			return nil
		}
		// 2. 读有界切片后分配新的写入纪元，过期任务无法覆写新尝试的写入。
		batch, err = tx.ReadEmbeddingBackfillBatch(ctx, current)
		if err != nil {
			return err
		}
		lease, until := uuid.NewString(), at.Add(70*time.Second)
		writeEpoch, err := tx.LeaseEmbeddingBackfill(ctx, id, lease, at, until)
		if err != nil {
			return err
		}
		work, epoch = current, writeEpoch
		work.Lease, work.LeaseUntil = lease, &until
		work.Job.Status = "running"
		return nil
	})
	return
}

func (w *EmbeddingBackfillWorker) write(ctx context.Context, work *EmbeddingBackfill, batch EmbeddingBackfillBatch, epoch int64) (string, error) {
	// 1. 先复核当前授权。仅构造经过统一出站 Gate 的模型实例。
	call := embeddingBackfillCall{auth: w.auth, work: *work, batch: batch}
	binding, _, err := call.authorize(ctx, nil)
	if err != nil {
		return "authorization_or_source_changed", err
	}
	provider, err := w.runtime.Embedding(ctx, binding)
	if err != nil {
		return "model_binding_invalid", err
	}
	// 2. 绑定 PostgreSQL 分配的代次。原索引的物理名与 UUID 保持不变。
	name := embeddingprofile.ShadowIndexName(work.Job.ProfileHash, work.Job.ID)
	index, err := w.indexes.OpenShadow(ctx, name, work.ShadowTarget, work.Job.Profile, provider)
	if err != nil {
		return "shadow_unavailable", err
	}
	targetName, targetUUID, ok := strings.Cut(index.Destination(), ":")
	if !ok || targetName != name || targetUUID == "" || strings.Contains(targetUUID, ":") || index.ProfileHash() != work.Job.ProfileHash ||
		(work.ShadowTarget != "" && index.Destination() != work.ShadowTarget) {
		return "shadow_identity_mismatch", ErrVectorUnavailable
	}
	if err := w.auth.store.InWrite(ctx, func(tx Tx) error {
		return tx.BindEmbeddingBackfill(ctx, *work, index.Destination(), now())
	}); err != nil {
		return "shadow_bind_failed", err
	}
	work.ShadowTarget = index.Destination()
	call.work = *work
	// 3. 保留原版本可见起点。出站前重新读取租约、权限和本批切片，排除中途撤下或变更的内容。
	if len(batch.Chunks) == 0 {
		if err := index.Check(ctx); err != nil {
			return "shadow_unavailable", err
		}
		return "", nil
	}
	version := batch.Version
	seq := version.PublishedSeq
	version.PublishedSeq, version.WriteEpoch = 0, epoch
	ctx = WithAuditRequestID(ctx, work.Job.RequestID)
	ctx, _ = withEmbeddingUsageAudit(ctx, w.auth, nil, work.Scope.Space, []string{work.Scope.KB}, binding, work.Job.ProfileHash, "embedding_rebuild")
	ctx = context.WithValue(ctx, embeddingBackfillContextKey{}, call)
	writeErr := index.WritePublication(ctx, version, seq, batch.Chunks)
	if auditErr := recordEmbeddingUsageAudit(ctx, writeErr); auditErr != nil {
		return "model_audit_unconfirmed", errors.Join(writeErr, auditErr)
	}
	if writeErr != nil {
		return "shadow_write_unconfirmed", writeErr
	}
	return "", nil
}

// Dispatch 扫描当前可领任务并委托现有发布队列。Redis 载荷只有重建 UUID，持久状态仍由 PostgreSQL 管理。
func (w *EmbeddingBackfillWorker) Dispatch(ctx context.Context, source EmbeddingBackfillSource, queue *asynq.Client) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		w.dispatchStage(bounded, queue, EmbeddingBackfillTask, source.PendingEmbeddingBackfills)
		w.dispatchStage(bounded, queue, EmbeddingActivationTask, source.ReadyEmbeddingActivations)
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *EmbeddingBackfillWorker) dispatchStage(ctx context.Context, queue *asynq.Client, kind string, scan func(context.Context, int) ([]string, error)) {
	ids, err := scan(ctx, 32)
	if err != nil && ctx.Err() == nil {
		w.log("扫描向量重建任务失败", "", "", "scan_failed", err)
	}
	for _, id := range ids {
		if err := enqueuePublication(ctx, queue, kind, id); err != nil && ctx.Err() == nil {
			w.log("投递向量重建任务失败", id, "", "enqueue_failed", err)
		}
	}
}

func (w *EmbeddingBackfillWorker) log(message, id, requestID, code string, err error) {
	w.logger.Warn(message, "event", "embedding.backfill_failed", "attempt_id", id, "request_id", requestID, "code", code, "cause_type", fmt.Sprintf("%T", err))
}

type embeddingBackfillContextKey struct{}
type embeddingBackfillGate struct{}

type embeddingBackfillCall struct {
	auth  *Service               // 只读取 PostgreSQL 与当前密钥。
	work  EmbeddingBackfill      // 本次领取的范围、租约及影子目标。
	batch EmbeddingBackfillBatch // 本次批准发送前必须重新校验的有界切片。
}

// Authorize 仅为当前有效重建、当前来源和准确的 Embedding 端点返回密钥。权限失效时禁止访问模型端点。
func (embeddingBackfillGate) Authorize(ctx context.Context, binding modelruntime.Binding, capability modelruntime.Capability) (string, error) {
	call, ok := ctx.Value(embeddingBackfillContextKey{}).(embeddingBackfillCall)
	if !ok || capability != modelruntime.Embed || call.work.ShadowTarget == "" || len(call.batch.Chunks) == 0 {
		return "", ErrEgressNotAuthorized
	}
	_, key, err := call.authorize(ctx, &binding)
	return key, err
}

func (c embeddingBackfillCall) authorize(ctx context.Context, expectedBinding *modelruntime.Binding) (binding modelruntime.Binding, key string, err error) {
	err = c.auth.store.ReadKB(ctx, func(r KBReader) error {
		// 1. 核对任务、范围、影子目标和当前租约。调用者降权不影响限域系统任务。
		current, err := r.LoadEmbeddingBackfill(ctx, c.work.Job.ID)
		if err != nil {
			return err
		}
		if current.Scope != c.work.Scope || current.Lease != c.work.Lease || current.LeaseUntil == nil || !now().Before(*current.LeaseUntil) ||
			current.BaseDone != c.work.BaseDone || current.Job.Status != "running" || current.ShadowTarget != c.work.ShadowTarget {
			return ErrEgressNotAuthorized
		}
		profileHash, err := current.Job.Profile.Hash()
		if err != nil || profileHash != current.Job.ProfileHash || profileHash != c.work.Job.ProfileHash || current.Job.Binding != c.work.Job.Binding {
			return ErrEgressNotAuthorized
		}
		// 2. 读取实际将发送的切片。换版、撤下、编辑或更新元数据后的旧批次必须重新领取。
		source, err := r.ReadEmbeddingBackfillBatch(ctx, current)
		if err != nil {
			return err
		}
		if source.Version.ID != c.batch.Version.ID || source.Version.PublishedSeq != c.batch.Version.PublishedSeq ||
			!reflect.DeepEqual(source.Change, c.batch.Change) || !reflect.DeepEqual(source.Chunks, c.batch.Chunks) {
			return ErrEgressNotAuthorized
		}
		// 3. 按当前策略解析相同端点和空间凭证。只有实际出站时才解包密钥。
		b := current.Job.Binding
		endpoint, item, err := resolveKBModel(ctx, r, current.Scope.Space, b, string(modelruntime.Embed), true, expectedBinding != nil)
		if err != nil {
			return err
		}
		if endpoint.Adapter != current.Job.Profile.Provider {
			return ErrEgressNotAuthorized
		}
		nets, err := validateEndpointNetworks(endpoint.Category, endpoint.InternalCIDRs)
		if err != nil {
			return err
		}
		binding = modelruntime.Binding{SpaceID: current.Scope.Space, KBID: current.Scope.KB, EndpointID: endpoint.ID, Version: endpoint.Version,
			CredentialID: b.CredentialID, Adapter: endpoint.Adapter, BaseURL: endpoint.BaseURL, InternalNets: nets, Model: b.ModelID, Dimensions: current.Job.Profile.Dimensions}
		if expectedBinding == nil {
			return nil
		}
		if !reflect.DeepEqual(binding, *expectedBinding) {
			return ErrEgressNotAuthorized
		}
		if item.Envelope == nil {
			return ErrCredentialInvalid
		}
		raw, err := c.auth.credentialVault.Open(modelKeyBinding(item), *item.Envelope)
		if err != nil {
			return err
		}
		key = string(raw)
		credentialcrypt.Erase(raw)
		return nil
	})
	if err != nil {
		return modelruntime.Binding{}, "", err
	}
	return binding, key, nil
}
