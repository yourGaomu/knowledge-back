package governance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"myai-knowledge/internal/ingest"
)

const DocumentTask = "knowledge:parse-formal-document"
const DocumentQueue = "knowledge-documents"

type DocumentWorker struct {
	Service  *DocumentService      // 使用治理存储读取当前权限与尝试。
	Parser   ingest.Parser         // 迁移前或未设置快照时使用的默认解析适配器。
	Resolver ingest.ParserResolver // 按 Attempt 快照选择解析策略，不做隐式回退。
	Chunker  ingest.Chunker        // 当前部署的结构感知切片策略。
	Logger   *slog.Logger          // 日志工厂的任务记录器。
}

type AttemptSource interface {
	// PendingDocumentAttempts 返回最多 limit 条排队或租约过期的代办尝试 ID。
	PendingDocumentAttempts(ctx context.Context, limit int) ([]string, error)
}

type documentJob struct {
	ID string `json:"attempt_id"` /* 不可变持久化尝试 UUID。 */
}

// Handle 以尝试 UUID 领取任务，解析后仅在租约仍有效且当前授权允许时提交结果。
func (w DocumentWorker) Handle(ctx context.Context, task *asynq.Task) (result error) {
	defer func() {
		if cause := recover(); cause != nil {
			result = fmt.Errorf("文档任务异常（%T）", cause)
		}
	}()
	var job documentJob
	if json.Unmarshal(task.Payload(), &job) != nil || !kbUUID(job.ID) {
		return fmt.Errorf("文档尝试载荷无效: %w", asynq.SkipRetry)
	}
	var a DocumentAttempt
	var v DocumentVersion
	var claimed bool
	// 1. 在治理写锁下验证有效权限和当前代次，领取独立租约。
	err := w.Service.Auth.store.InWrite(ctx, func(tx Tx) (err error) {
		a, v, err = tx.LoadAttempt(ctx, job.ID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		at := now()
		if a.Number != v.Attempt || (a.Status != "queued" && !(a.Status == "processing" && a.LeaseUntil != nil && !at.Before(*a.LeaseUntil))) {
			return nil
		}
		allowed, err := canProcessDocument(ctx, tx, a.Actor, v.Scope)
		if err != nil {
			return err
		}
		if v.Withdrawn {
			return tx.FinishAttempt(ctx, a, "cancelled", "document_withdrawn", nil, nil, at)
		}
		if !allowed {
			return tx.FinishAttempt(ctx, a, "cancelled", "authorization_changed", nil, nil, at)
		}
		until := at.Add(100 * time.Second)
		a.Lease, a.LeaseUntil = uuid.NewString(), &until
		claimed = true
		return tx.LeaseAttempt(ctx, a, at)
	})
	if err != nil {
		return w.failure("领取文档尝试", a, err)
	}
	if !claimed {
		return nil
	}
	w.Logger.Info("开始解析文档", "event", "documents.parse_started", "attempt_id", a.ID, "request_id", a.RequestID)
	// 2. 原件读取和 gRPC 解析均在数据库事务外执行。
	parseCtx, cancel := context.WithTimeout(ctx, ingest.ParserTimeout)
	blocks, chunks, code := w.parse(parseCtx, a, v)
	cancel()
	// 3. 事务内二次核验权限、尝试及租约，原子提交派生产物。
	err = w.Service.Auth.store.InWrite(ctx, func(tx Tx) error {
		current, latest, err := tx.LoadAttempt(ctx, a.ID)
		if err != nil {
			return err
		}
		at := now()
		if a.Number != latest.Attempt || current.Status != "processing" || current.Lease != a.Lease || current.LeaseUntil == nil || !at.Before(*current.LeaseUntil) {
			return nil
		}
		allowed, err := canProcessDocument(ctx, tx, current.Actor, latest.Scope)
		if err != nil {
			return err
		}
		if latest.Withdrawn {
			return tx.FinishAttempt(ctx, current, "cancelled", "document_withdrawn", nil, nil, at)
		}
		if !allowed {
			return tx.FinishAttempt(ctx, current, "cancelled", "authorization_changed", nil, nil, at)
		}
		if code != "" {
			return tx.FinishAttempt(ctx, current, "failed", code, nil, nil, at)
		}
		return tx.FinishAttempt(ctx, current, "completed", "", blocks, chunks, at)
	})
	if err != nil {
		return w.failure("写入文档解析结果", a, err)
	}
	if code != "" {
		w.Logger.Warn("文档未能解析", "event", "documents.parse_failed", "attempt_id", a.ID, "request_id", a.RequestID, "code", code)
	}
	return nil
}

func canProcessDocument(ctx context.Context, tx KBReader, actor User, scope DocumentScope) (bool, error) {
	if actor.Status != Active {
		return false, nil
	}
	m, err := tx.Member(ctx, scope.Space, actor.ID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if m.Role == Viewer || m.User.Status != Active {
		return false, nil
	}
	space, err := tx.Space(ctx, scope.Space)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if space.Status != Active {
		return false, nil
	}
	kb, err := scopedKB(ctx, tx, scope.Space, scope.KB, actor.ID, m.Role, false)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return kb.Status == Active, nil
}

// parse 校验并解析版本原件，返回 IR、切片和可公开的失败码。
func (w DocumentWorker) parse(ctx context.Context, a DocumentAttempt, v DocumentVersion) ([]ingest.Block, []ingest.Chunk, string) {
	// 1. 读取原件并验证登记的长度及摘要。
	data, err := w.Service.Objects.Get(ctx, v.ObjectKey())
	if err != nil {
		return nil, nil, "original_unavailable"
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != v.Size || hex.EncodeToString(sum[:]) != v.SHA256 {
		return nil, nil, "original_integrity"
	}
	// 2. 按创建 Attempt 时保存的策略快照解析；策略故障不得静默改用另一实现。
	parser := w.Parser
	if w.Resolver != nil {
		parser, err = w.Resolver.Resolve(ctx, a.ParserStrategyID)
		if err != nil {
			return nil, nil, "parser_strategy_unavailable"
		}
	}
	if parser == nil {
		return nil, nil, "parser_strategy_unavailable"
	}
	blocks, err := parser.Parse(ctx, v.Filename, data)
	if status.Code(err) == codes.InvalidArgument {
		return nil, nil, "invalid_document"
	}
	if err != nil {
		return nil, nil, "parser_unavailable"
	}
	if len(blocks) > 20000 {
		return nil, nil, "parse_limit"
	}
	chunks, err := w.Chunker.Split(blocks)
	if err != nil {
		return nil, nil, "chunk_limit"
	}
	if len(chunks) == 0 {
		return nil, nil, "no_text"
	}
	if len(chunks) > 40000 {
		return nil, nil, "parse_limit"
	}
	return blocks, chunks, ""
}

func (w DocumentWorker) failure(stage string, a DocumentAttempt, err error) error {
	w.Logger.Error(stage+"失败", "event", "documents.worker_failed", "attempt_id", a.ID, "request_id", a.RequestID, "cause_type", fmt.Sprintf("%T", err))
	return errors.New(stage + "失败")
}

// LogError 在队列边界只记录已验证的尝试标识与安全错误类型。
func (w DocumentWorker) LogError(_ context.Context, task *asynq.Task, err error) {
	var job documentJob
	if json.Unmarshal(task.Payload(), &job) != nil || !kbUUID(job.ID) {
		job.ID = ""
	}
	w.Logger.Warn("正式文档任务未完成", "event", "documents.task_failed", "attempt_id", job.ID, "cause_type", fmt.Sprintf("%T", err))
}

// Dispatch 从 PostgreSQL 投递正式文档尝试；队列只携带 attempt_id，取消 ctx 时退出。
func (w DocumentWorker) Dispatch(ctx context.Context, source AttemptSource, queue *asynq.Client) {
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

func (w DocumentWorker) dispatch(ctx context.Context, source AttemptSource, queue *asynq.Client) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ids, err := source.PendingDocumentAttempts(ctx, 32)
	if err != nil {
		if ctx.Err() == nil {
			w.Logger.Warn("查询待处理文档尝试失败", "event", "documents.pending_failed", "cause_type", fmt.Sprintf("%T", err))
		}
		return
	}
	for _, id := range ids {
		payload, _ := json.Marshal(documentJob{ID: id})
		_, err := queue.EnqueueContext(ctx, asynq.NewTask(DocumentTask, payload), asynq.Queue(DocumentQueue), asynq.Unique(30*time.Second), asynq.Timeout(90*time.Second), asynq.MaxRetry(0))
		if err != nil && !errors.Is(err, asynq.ErrDuplicateTask) && ctx.Err() == nil {
			w.Logger.Warn("投递文档尝试失败", "event", "documents.enqueue_failed", "attempt_id", id, "cause_type", fmt.Sprintf("%T", err))
		}
	}
}
