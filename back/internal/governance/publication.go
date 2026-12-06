package governance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"myai-knowledge/internal/modelruntime"
)

const PublicationTask = "knowledge:publish-formal-document"
const PublicationQueue = "knowledge-publications"
const PublicationBatch = 200

type Publication struct {
	AttemptID             string        // 解析尝试 UUID，作为发布任务唯一标识。
	RequestID             string        // 从解析尝试读取的原始请求 UUID，仅用于关联日志。
	Scope                 DocumentScope // 从已登记的任务读取的权威归属。
	Seq                   int64         // 预留发布序号，0 表示未分配。
	Target                string        // 固定的物理索引身份。
	VectorTarget          string        // 本任务绑定的向量物理索引身份；未启用向量时为空。
	VectorProfileHash     string        // 发布时 KB 的完整向量 Profile 摘要。
	Status                string        // pending、blocked 或 completed。
	Ack                   int           // 已确认可查的最后一个连续切片序号。
	Closed                int           // 旧版已确认关闭可见区间的连续切片序号。
	Due                   time.Time     // 下次可以领取的时间。
	Lease                 string        // 当前执行者的随机租约令牌。
	Until                 *time.Time    // 租约过期时间。
	WriteEpoch            int64         // 此发布全部写入共享的外部版本。
	Restore               bool          // 是否重发最后生效版本而不是解析新版。
	MetadataVersion       int           // 本次发布开始时记录的文档元数据版本。
	MetadataSchemaVersion int           // 本次发布开始时记录的知识库元数据 Schema 版本。
}

type PublicationChunk struct {
	ID                    string                   // PostgreSQL 切片 UUID，对应索引 ID。
	Ordinal               int                      // 版本内从 1 开始的切片序号。
	Text                  string                   // 检索投影内容，不记入日志。
	Disabled              bool                     // 停用时仅写无正文屏障。
	Revision              int                      // 当前正文及启停状态修订号。
	Tags                  []string                 // 文档标签，用于精确过滤，不用于授权。
	MetadataAttributes    []MetadataIndexAttribute // 固定 nested mapping 的内置及可过滤自定义值。
	MetadataVersion       int                      // 与检索过滤值相同的文档权威版本。
	MetadataSchemaVersion int                      // 生成类型化筛选投影时绑定的知识库 Schema 版本。
}

// PublicationReader 提供在治理或外发授权快照中读取发布任务及实际切片的能力。
type PublicationReader interface {
	// LoadPublication 返回已登记任务或 ErrNotFound。
	LoadPublication(context.Context, string) (Publication, error)
	// PublicationChunks 返回不可变版本的有序投影，限制本批数量。
	PublicationChunks(context.Context, DocumentVersion, int, int) ([]PublicationChunk, error)
}

type PublicationWriter interface {
	// OtherReservation 判断同一 KB 是否被另一个尚未完成的序号占用。
	OtherReservation(context.Context, DocumentScope, string) (bool, error)
	// SavePublication 保存预留、租约或检查点；调用方必须在治理写事务中复核任务。
	SavePublication(context.Context, Publication, string) error
	// CompletePublication 原子更新知识库序号、版本和发布任务；冲突必须回滚。
	CompletePublication(context.Context, Publication, DocumentVersion, *DocumentVersion, time.Time) error
	// NextProjectionEpoch 分配独立于可见序号的单调写版本。
	NextProjectionEpoch(context.Context) (int64, error)
	// RestoreCleanupDone 检查启用的 BM25 与向量目标上的撤下清理均已确认。
	RestoreCleanupDone(context.Context, DocumentVersion, string, string) (bool, error)
	// CompleteRestore 原子清除撤下标记，并推进版本和库的可见序号。
	CompleteRestore(context.Context, Publication, DocumentVersion, time.Time) error
}

type PublicationSource interface {
	// PendingPublications 返回匹配 BM25/向量索引身份及 Profile 且可领取的尝试 UUID。
	PendingPublications(ctx context.Context, target, vectorTarget, profileHash string, perKB bool, limit int) ([]string, error)
}

type PublicationIndex interface {
	// Destination 返回已验证的具体物理索引身份，不写入访问凭证。
	Destination() string
	// WritePublication 用给定序号开放新版（PublishedSeq=0）或关闭旧版，确认全部刷新才成功。
	WritePublication(context.Context, DocumentVersion, int64, []PublicationChunk) error
}

// VectorPublicationIndex 写入并刷新与 BM25 共用发布序号的向量投影。
type VectorPublicationIndex interface {
	// Destination 返回已验证的向量物理索引名及 UUID。
	Destination() string
	// ProfileHash 返回启动时绑定的完整 Embedding Profile 摘要。
	ProfileHash() string
	// Check 验证索引物理身份和 Profile mapping 未变化。
	Check(context.Context) error
	// WritePublication 对一批新 Chunk 嵌入并写入向量索引，或关闭旧版本可见区间。
	WritePublication(context.Context, DocumentVersion, int64, []PublicationChunk) error
	// WriteChunkProjection 更新当前生效切片的向量正文或停用屏障。
	WriteChunkProjection(context.Context, ChunkProjection) error
	// CleanWithdrawal 清除一批撤下切片的向量和可见区间。
	CleanWithdrawal(context.Context, WithdrawalCleanup, []CleanupChunk) error
}

type PublicationWorker struct {
	Auth          *Service                 // 复用文档授权和治理写事务。
	Index         PublicationIndex         // 已配置的 BM25 发布适配器。
	Vector        VectorPublicationIndex   // 可选的独立向量写入与刷新适配器。
	VectorFactory VectorMaintenanceFactory // 可选的每库向量写入工厂，仅打开已绑定物理目标。
	Logger        *slog.Logger             // 日志工厂的组件记录器。
}

type publicationStep struct {
	plan      Publication         // 领取后的任务与租约。
	version   DocumentVersion     // 本批次写入版本；旧版包含原发布序号。
	chunks    []PublicationChunk  // 按检查点切出的固定批次。
	requestID string              // 已读取的请求 UUID，领取失败时也能定位原请求。
	active    *KBEmbeddingRebuild // 本次领取时的每库活动绑定，部署级向量发布时为空。
}

// Handle 仅接收尝试 UUID；每次处理一批，写索引不持有数据库事务。
func (w PublicationWorker) Handle(ctx context.Context, task *asynq.Task) error {
	var job documentJob
	if json.Unmarshal(task.Payload(), &job) != nil || !kbUUID(job.ID) {
		return fmt.Errorf("发布尝试载荷无效: %w", asynq.SkipRetry)
	}
	step, err := w.claim(ctx, job.ID)
	if err != nil {
		w.logFailure("领取发布任务失败", job.ID, step.requestID, "claim_failed", err)
		return errors.New("领取发布任务失败")
	}
	if step.plan.Lease == "" {
		return nil
	}
	// 1. 失败的整批可重复写入；版本内容、切片 ID、序号和物理索引均不变。
	indexCtx, cancel := context.WithTimeout(ctx, 55*time.Second)
	vectorCtx, vector, writeErr := w.publicationVector(indexCtx, step)
	if writeErr == nil {
		writeErr = w.Index.WritePublication(indexCtx, step.version, step.plan.Seq, step.chunks)
	}
	if writeErr == nil && vector != nil {
		writeErr = vector.WritePublication(vectorCtx, step.version, step.plan.Seq, step.chunks)
	}
	if auditErr := recordEmbeddingUsageAudit(vectorCtx, writeErr); auditErr != nil {
		writeErr = errors.Join(writeErr, auditErr)
	}
	cancel()
	if writeErr != nil {
		w.logFailure("索引批次未确认", job.ID, step.requestID, "index_unconfirmed", writeErr)
	}
	// 2. 新事务校验当前租约及授权，再保存可查检查点或原子发布。
	if err := w.settle(ctx, step, writeErr == nil); err != nil {
		w.logFailure("保存发布结果失败", job.ID, step.requestID, "settle_failed", err)
		return errors.New("保存发布结果失败")
	}
	return nil
}

// claim 在与授权变更相同的锁下读取任务、校验范围并领取下一批。
func (w PublicationWorker) claim(ctx context.Context, id string) (step publicationStep, err error) {
	err = w.Auth.store.InWrite(ctx, func(tx Tx) error {
		p, err := tx.LoadPublication(ctx, id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		step.requestID = p.RequestID
		at := now()
		if p.Status != "pending" || at.Before(p.Due) || (p.Until != nil && at.Before(*p.Until)) {
			return nil
		}
		v, k, code, err := w.validate(ctx, tx, p)
		if err != nil {
			return err
		}
		if code != "" {
			return w.deferOrBlock(ctx, tx, p, v, code, at)
		}
		active, vectorTarget, err := w.publicationTarget(ctx, tx, k, p)
		if errors.Is(err, ErrVectorUnavailable) {
			return w.deferOrBlock(ctx, tx, p, v, "channels_not_ready", at)
		}
		if err != nil {
			return err
		}
		if vectorTarget != "" {
			p.VectorTarget, p.VectorProfileHash = vectorTarget, k.VectorProfileHash
		}
		if p.Restore {
			done, err := tx.RestoreCleanupDone(ctx, v, w.Index.Destination(), p.VectorTarget)
			if !done || err != nil {
				return err
			}
		}
		// 1. 同库只允许一个未收敛的预留序号，避免暴露失败的半套数据。
		if p.Seq == 0 {
			other, err := tx.OtherReservation(ctx, p.Scope, id)
			if err != nil || other {
				return err
			}
			// 1.1 固定这次发布开始时的元数据版本；发布期间如有变更，完成后由独立投影任务收敛。
			document, err := tx.Document(ctx, p.Scope, v.DocumentID)
			if err != nil {
				return err
			}
			p.MetadataVersion = max(1, document.MetadataVersion)
			schema, err := tx.MetadataSchema(ctx, p.Scope.Space, p.Scope.KB)
			if err != nil {
				return err
			}
			p.MetadataSchemaVersion = max(1, schema.Version)
		}
		// 2. 先写完新版，再逐批设置旧版的结束序号；数据库序号不变时旧版始终可见。
		version, after, err := publicationBatchSource(ctx, tx, p, v)
		if errors.Is(err, ErrDocumentState) {
			return w.deferOrBlock(ctx, tx, p, v, "invalid_version", at)
		}
		if err != nil {
			return err
		}
		batchSize := PublicationBatch
		if k.Channels.Vector {
			// 1.1 一批向量最多触发一次 Embedding 请求，限制模型和双索引刷新总时延。
			batchSize = 32
		}
		chunks, err := tx.PublicationChunks(ctx, version, after, batchSize)
		if err != nil {
			return err
		}
		if len(chunks) != min(batchSize, version.ChunkCount-after) || len(chunks) == 0 {
			return w.deferOrBlock(ctx, tx, p, v, "invalid_chunk_set", at)
		}
		for i, c := range chunks {
			if c.Ordinal != after+i+1 || (!c.Disabled && c.Text == "") {
				return w.deferOrBlock(ctx, tx, p, v, "invalid_chunk_set", at)
			}
		}
		if p.Seq == 0 {
			p.Seq, p.Target = k.PublishedSeq+1, w.Index.Destination()
		}
		if p.WriteEpoch == 0 {
			p.WriteEpoch, err = tx.NextProjectionEpoch(ctx)
			if err != nil {
				return err
			}
		}
		version.WriteEpoch = p.WriteEpoch
		until := at.Add(70 * time.Second)
		p.Lease, p.Until = uuid.NewString(), &until
		step.plan, step.version, step.chunks, step.active = p, version, chunks, active
		return tx.SavePublication(ctx, p, "")
	})
	return
}

// settle 忽略迟到执行者；只有当前租约且整批刷新成功才推进检查点或发布序号。
func (w PublicationWorker) settle(ctx context.Context, step publicationStep, success bool) error {
	return w.Auth.store.InWrite(ctx, func(tx Tx) error {
		p, err := tx.LoadPublication(ctx, step.plan.AttemptID)
		if err != nil {
			return err
		}
		at := now()
		if p.Status != "pending" || p.Lease != step.plan.Lease || p.Until == nil || !at.Before(*p.Until) {
			return nil
		}
		v, k, code, err := w.validate(ctx, tx, p)
		if err != nil {
			return err
		}
		if code != "" {
			return w.deferOrBlock(ctx, tx, p, v, code, at)
		}
		active, target, err := w.publicationTarget(ctx, tx, k, p)
		if errors.Is(err, ErrVectorUnavailable) || (err == nil && (target != step.plan.VectorTarget || !samePublicationBinding(active, step.active))) {
			return w.deferOrBlock(ctx, tx, p, v, "target_or_sequence_changed", at)
		}
		if err != nil {
			return err
		}
		if !success {
			return w.deferOrBlock(ctx, tx, p, v, "index_unconfirmed", at)
		}
		if active != nil {
			if _, _, err := resolveKBModel(ctx, tx, k.SpaceID, active.Binding, string(modelruntime.Embed), true, false); err != nil {
				if errors.Is(err, ErrEgressNotAuthorized) || errors.Is(err, ErrCredentialInvalid) || errors.Is(err, ErrEndpointNotApproved) || errors.Is(err, ErrModelCredentialStale) {
					return w.deferOrBlock(ctx, tx, p, v, "channels_not_ready", at)
				}
				return err
			}
		}
		if step.version.ID == v.ID {
			p.Ack += len(step.chunks)
		} else {
			p.Closed += len(step.chunks)
		}
		if p.Restore && p.Ack == v.ChunkCount {
			return tx.CompleteRestore(ctx, p, v, at)
		}
		d, err := tx.Document(ctx, p.Scope, v.DocumentID)
		if err != nil {
			return err
		}
		if p.Ack == v.ChunkCount && (d.Current == nil || p.Closed == d.Current.ChunkCount) {
			return tx.CompletePublication(ctx, p, v, d.Current, at)
		}
		p.Lease, p.Until, p.Due = "", nil, at
		return tx.SavePublication(ctx, p, "")
	})
}

// validate 检查同库待发布版本、当前代次、发起者授权及全部启用检索通道。
func (w PublicationWorker) validate(ctx context.Context, tx KBReader, p Publication) (DocumentVersion, KnowledgeBase, string, error) {
	a, v, err := tx.LoadAttempt(ctx, p.AttemptID)
	if err != nil {
		return v, KnowledgeBase{}, "", err
	}
	if v.Scope != p.Scope || a.Status != "completed" || v.Status != "completed" || v.ChunkCount <= 0 ||
		(!p.Restore && (a.Number != v.Attempt || v.PublishedSeq != 0 || v.SupersededSeq != 0)) {
		return v, KnowledgeBase{}, "invalid_version", nil
	}
	if v.Withdrawn && !p.Restore {
		return v, KnowledgeBase{}, "document_withdrawn", nil
	}
	d, err := tx.Document(ctx, p.Scope, v.DocumentID)
	if err != nil {
		return v, KnowledgeBase{}, "", err
	}
	if (!p.Restore && d.Latest.ID != v.ID) || (p.Restore && (!v.Withdrawn || d.RestoreID != p.AttemptID || d.Current == nil || d.Current.ID != v.ID)) {
		return v, KnowledgeBase{}, "invalid_version", nil
	}
	allowed, err := canProcessDocument(ctx, tx, a.Actor, p.Scope)
	if err != nil || !allowed {
		return v, KnowledgeBase{}, "authorization_or_resource_changed", err
	}
	if p.Restore {
		m, err := tx.Member(ctx, p.Scope.Space, a.Actor.ID)
		if err != nil || (m.Role != Owner && m.Role != Admin) {
			return v, KnowledgeBase{}, "authorization_or_resource_changed", err
		}
	}
	k, err := tx.KB(ctx, p.Scope.Space, p.Scope.KB)
	if err != nil {
		return v, k, "", err
	}
	if !k.Channels.BM25 {
		return v, k, "channels_not_ready", nil
	}
	target := w.Index.Destination()
	if target == "" || (k.PublicationTarget != "" && k.PublicationTarget != target) || (p.Seq != 0 && (p.Target != target || p.Seq != k.PublishedSeq+1)) {
		return v, k, "target_or_sequence_changed", nil
	}
	if !k.Channels.Vector && (p.VectorTarget != "" || p.VectorProfileHash != "") {
		return v, k, "target_or_sequence_changed", nil
	}
	return v, k, "", nil
}

func (w PublicationWorker) publicationTarget(ctx context.Context, r KBReader, k KnowledgeBase, p Publication) (*KBEmbeddingRebuild, string, error) {
	if !k.Channels.Vector {
		return nil, "", nil
	}
	// 1. 每库活动绑定以数据库为准。空库用配置账本中已验证的目标完成首次写入。
	active, err := activeVectorBinding(ctx, r, k)
	if err != nil {
		return nil, "", err
	}
	var target string
	if active != nil {
		if w.VectorFactory == nil || w.Auth.kbModelRuntime == nil {
			return nil, "", ErrVectorUnavailable
		}
		target = active.ShadowTarget
	} else if w.Vector != nil && w.Vector.ProfileHash() == k.VectorProfileHash {
		target = w.Vector.Destination()
	}
	// 2. 预留后的任务只接受原目标及 Profile。数据库配置不一致时保留重试，禁止改写到另一代。
	if target == "" || k.VectorProfileHash == "" || (k.VectorTarget != "" && k.VectorTarget != target) ||
		(p.VectorTarget != "" && p.VectorTarget != target) || (p.VectorProfileHash != "" && p.VectorProfileHash != k.VectorProfileHash) {
		return nil, "", ErrVectorUnavailable
	}
	return active, target, nil
}

func samePublicationBinding(a, b *KBEmbeddingRebuild) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.ID == b.ID && a.Binding == b.Binding && a.ProfileHash == b.ProfileHash && a.ShadowTarget == b.ShadowTarget
}

func publicationBatchSource(ctx context.Context, r DocumentReader, p Publication, version DocumentVersion) (DocumentVersion, int, error) {
	if p.Restore {
		// 恢复重新打开原版本的投影，清零传给写入器的旧发布序号。
		version.PublishedSeq = 0
		return version, p.Ack, nil
	}
	if p.Ack != version.ChunkCount {
		return version, p.Ack, nil
	}
	d, err := r.Document(ctx, p.Scope, version.DocumentID)
	if err != nil {
		return version, 0, err
	}
	if d.Current == nil {
		return version, 0, ErrDocumentState
	}
	return *d.Current, p.Closed, nil
}

func (w PublicationWorker) publicationVector(ctx context.Context, step publicationStep) (context.Context, VectorPublicationIndex, error) {
	p := step.plan
	if p.VectorTarget == "" {
		return ctx, nil, nil
	}
	if step.active == nil {
		if w.Vector == nil || p.VectorTarget != w.Vector.Destination() || p.VectorProfileHash != w.Vector.ProfileHash() {
			return ctx, nil, ErrVectorUnavailable
		}
		ctx = WithAuditRequestID(ctx, p.RequestID)
		ctx, _ = withEmbeddingUsageAudit(ctx, w.Auth, nil, p.Scope.Space, []string{p.Scope.KB}, modelruntime.Binding{}, p.VectorProfileHash, "publication")
		return ctx, w.Vector, nil
	}
	// 1. 在真正外发前核对任务租约、签发人权限及即将发送的切片快照。
	call := vectorWriteCall{auth: w.Auth, scope: p.Scope, active: *step.active, requestID: p.RequestID, flow: "publication", check: func(ctx context.Context, r KBReader) error {
		current, err := r.LoadPublication(ctx, p.AttemptID)
		if err != nil {
			return err
		}
		if current.Lease != p.Lease || current.Status != "pending" || current.Until == nil || !now().Before(*current.Until) ||
			current.Scope != p.Scope || current.Seq != p.Seq || current.WriteEpoch != p.WriteEpoch || current.Ack != p.Ack || current.Closed != p.Closed ||
			current.Target != p.Target || current.VectorTarget != p.VectorTarget || current.VectorProfileHash != p.VectorProfileHash {
			return ErrEgressNotAuthorized
		}
		v, _, code, err := w.validate(ctx, r, current)
		if err != nil {
			return err
		}
		if code != "" {
			return ErrEgressNotAuthorized
		}
		source, after, err := publicationBatchSource(ctx, r, current, v)
		if err != nil {
			return err
		}
		chunks, err := r.PublicationChunks(ctx, source, after, len(step.chunks))
		if err != nil {
			return err
		}
		if source.ID != step.version.ID || source.PublishedSeq != step.version.PublishedSeq || !reflect.DeepEqual(chunks, step.chunks) {
			return ErrEgressNotAuthorized
		}
		return nil
	}}
	return call.open(ctx, w.VectorFactory)
}

// deferOrBlock 保持预留并释放租约；权限/状态失效不会让后续任务越过该序号。
func (w PublicationWorker) deferOrBlock(ctx context.Context, tx Tx, p Publication, v DocumentVersion, code string, at time.Time) error {
	p.Lease, p.Until, p.Due = "", nil, at.Add(30*time.Second)
	if code != "index_unconfirmed" && code != "channels_not_ready" && code != "target_or_sequence_changed" {
		p.Status = "blocked"
		w.Logger.Warn("发布已阻断", "event", "publication.blocked", "attempt_id", p.AttemptID, "request_id", p.RequestID, "code", code)
		if p.Restore {
			return tx.AbortRestore(ctx, p, v, code, at)
		}
	}
	return tx.SavePublication(ctx, p, code)
}

// Dispatch 定期从 PostgreSQL 扫描到期尝试；Redis 只传标识，不承载重试状态。
func (w PublicationWorker) Dispatch(ctx context.Context, source PublicationSource, queue *asynq.Client) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		w.dispatch(ctx, source, queue)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w PublicationWorker) dispatch(ctx context.Context, source PublicationSource, queue *asynq.Client) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	vectorTarget, profileHash := "", ""
	if w.Vector != nil {
		vectorTarget, profileHash = w.Vector.Destination(), w.Vector.ProfileHash()
	}
	ids, err := source.PendingPublications(ctx, w.Index.Destination(), vectorTarget, profileHash, w.VectorFactory != nil, 32)
	if err != nil {
		if ctx.Err() == nil {
			w.logFailure("扫描发布任务失败", "", "", "scan_failed", err)
		}
		return
	}
	for _, id := range ids {
		if err := enqueuePublication(ctx, queue, PublicationTask, id); err != nil && ctx.Err() == nil {
			w.logFailure("投递发布任务失败", id, "", "enqueue_failed", err)
		}
	}
}

// enqueuePublication 向共用的索引维护队列投递持久化尝试 UUID，忽略尚在去重窗口的旧投递。
func enqueuePublication(ctx context.Context, queue *asynq.Client, kind, id string) error {
	payload, _ := json.Marshal(documentJob{ID: id})
	_, err := queue.EnqueueContext(ctx, asynq.NewTask(kind, payload), asynq.Queue(PublicationQueue), asynq.Unique(75*time.Second), asynq.Timeout(75*time.Second), asynq.MaxRetry(0))
	if errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}

func (w PublicationWorker) logFailure(message, id, requestID, code string, err error) {
	w.Logger.Warn(message, "event", "publication.step_failed", "attempt_id", id, "request_id", requestID, "code", code, "cause_type", fmt.Sprintf("%T", err))
}
