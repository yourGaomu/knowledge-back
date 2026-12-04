package ingest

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
)

const TaskName = "knowledge:prepare-document-version"

type Worker struct {
	Repo    Postgres
	Objects ObjectStore
	Parser  Parser
	Chunker Chunker      // 启动时注入的切片策略。
	Logger  *slog.Logger // 日志工厂提供的任务日志器。
}

// taskFailure 只保留可写入队列归档的阶段说明和错误类型，不持有依赖错误原文。
type taskFailure struct {
	stage string // 安全的任务阶段说明。
	cause string // 原错误类型，不含错误值。
}

func (e taskFailure) Error() string { return e.stage + "失败（" + e.cause + "）" }

// Handle 处理 task 指定的版本尝试，仅在持有有效租约时保存状态与切片；失败由队列边界处理。
func (w Worker) Handle(ctx context.Context, task *asynq.Task) (result error) {
	// 1. 阻止依赖异常原文及堆栈被队列写入 Redis 归档。
	defer func() {
		if cause := recover(); cause != nil {
			result = taskFailure{"处理入库任务", fmt.Sprintf("%T", cause)}
		}
	}()
	// 2. 校验载荷并领取租约；已经由其他任务处理的版本不重复执行。
	var work Work
	if err := json.Unmarshal(task.Payload(), &work); err != nil || !validID(work.VersionID) || work.Attempt < 1 {
		return fmt.Errorf("文档任务载荷无效: %w", asynq.SkipRetry)
	}
	leaseID := uuid.NewString()
	version, err := w.Repo.Claim(ctx, work, leaseID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return taskFailure{"领取入库任务", fmt.Sprintf("%T", err)}
	}

	// 3. 在事务外解析原件，只用当前租约完成写入。
	parseCtx, cancel := context.WithTimeout(ctx, ParserTimeout)
	defer cancel()
	chunks, failure := w.prepare(parseCtx, version)
	cancel()
	err = w.Repo.Finish(ctx, work, leaseID, chunks, failure)
	if errors.Is(err, ErrConflict) {
		return nil
	}
	if err != nil {
		return taskFailure{"提交入库任务结果", fmt.Sprintf("%T", err)}
	}
	return nil
}

// LogError 在队列边界记录回调错误，只采集通过验证的任务标识和错误类型。
func (w Worker) LogError(_ context.Context, task *asynq.Task, err error) {
	var work Work
	if decodeErr := json.Unmarshal(task.Payload(), &work); decodeErr != nil || !validID(work.VersionID) || work.Attempt < 1 {
		work = Work{}
	}
	message, cause := "入库任务执行失败", fmt.Sprintf("%T", err)
	if safe, ok := err.(taskFailure); ok {
		message, cause = safe.stage+"失败", safe.cause
	}
	w.Logger.Error(message, "event", "ingest.task_failed", "version_id", work.VersionID, "attempt", work.Attempt, "cause_type", cause)
}

// prepare 读取并校验原件，经解析器生成切片；失败时返回可公开的状态说明。
func (w Worker) prepare(ctx context.Context, v Version) ([]Chunk, string) {
	// 1. 读取并校验对象内容，日志不记录对象路径和依赖错误原文。
	data, err := w.Objects.Get(ctx, v.ObjectKey())
	if err != nil {
		w.Logger.Warn("无法读取文档原件", "event", "ingest.original_read_failed", "version_id", v.ID, "attempt", v.Attempt, "cause_type", fmt.Sprintf("%T", err))
		return nil, "读取原始文件失败，可重试此版本"
	}
	hash := sha256.Sum256(data)
	if hex.EncodeToString(hash[:]) != v.SHA256 {
		return nil, "原始文件完整性校验失败"
	}
	// 2. 调用解析器并切片，保留既有解析输入校验提示。
	blocks, err := w.Parser.Parse(ctx, v.Filename, data)
	if status.Code(err) == codes.InvalidArgument {
		return nil, status.Convert(err).Message()
	}
	if err != nil {
		w.Logger.Warn("解析服务调用失败", "event", "ingest.parser_failed", "version_id", v.ID, "attempt", v.Attempt, "code", status.Code(err))
		return nil, "解析服务调用失败，可重试此版本"
	}
	chunks, err := w.Chunker.Split(blocks)
	if err != nil {
		w.Logger.Warn("切片超出处理上限", "event", "ingest.chunk_limit", "version_id", v.ID, "attempt", v.Attempt)
		return nil, "表格行或表头过长，无法完整生成切片"
	}
	if len(chunks) == 0 {
		return nil, "未提取到可切分的文本"
	}
	return chunks, ""
}

// Dispatch 周期扫描待处理尝试并投递至 queue；ctx 取消时退出。
func (r Postgres) Dispatch(ctx context.Context, queue *asynq.Client, logger *slog.Logger) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		r.dispatchPending(ctx, queue, logger)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r Postgres) dispatchPending(ctx context.Context, queue *asynq.Client, logger *slog.Logger) {
	// 1. 有界扫描待处理版本，依赖失败时等待下次扫描。
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	tasks, err := r.Pending(ctx, 32)
	if err != nil && ctx.Err() == nil {
		logger.Warn("无法加载待处理的文档版本", "event", "ingest.pending_failed", "cause_type", fmt.Sprintf("%T", err))
	}
	// 2. 投递仅包含版本与尝试的任务，重复投递不作为错误处理。
	for _, task := range tasks {
		payload, err := json.Marshal(task)
		if err != nil {
			logger.Error("无法编码入库任务", "event", "ingest.task_encode_failed", "version_id", task.VersionID, "attempt", task.Attempt)
			continue
		}
		_, err = queue.EnqueueContext(ctx, asynq.NewTask(TaskName, payload),
			asynq.Queue("knowledge-ingest"), asynq.Unique(20*time.Second), asynq.Timeout(90*time.Second), asynq.MaxRetry(0))
		if err != nil && !errors.Is(err, asynq.ErrDuplicateTask) && ctx.Err() == nil {
			logger.Warn("无法投递入库任务", "event", "ingest.enqueue_failed", "version_id", task.VersionID, "attempt", task.Attempt, "cause_type", fmt.Sprintf("%T", err))
		}
	}
}
