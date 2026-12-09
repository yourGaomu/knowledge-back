package governance

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hibiken/asynq"
	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/modelruntime"
)

const (
	GraphProjectionTask  = "knowledge:graph_projection"
	GraphProjectionQueue = "knowledge-graph"
	graphMaxAttempts     = 3
	// GraphProjectionWriteTimeout 限定单份来源写入 Neo4j 的总耗时，包含首次执行计划编译与提交。
	GraphProjectionWriteTimeout = 20 * time.Second
)

// ErrGraphBudget 表示空间或库的图谱抽取日预算已用完。
var ErrGraphBudget = errors.New("graph_budget_exhausted")

// GraphBudget 定义所有节点共享的 UTC 日调用数与源正文体积预算。
type GraphBudget struct {
	SpaceCalls      int   // 每空间每天允许的抽取尝试数。
	SpaceInputBytes int64 // 每空间每天允许进入抽取的正文 UTF-8 字节数。
	KBCalls         int   // 每知识库每天允许的抽取尝试数。
	KBInputBytes    int64 // 每知识库每天允许进入抽取的正文 UTF-8 字节数。
}

// GraphWork 是以 PostgreSQL 当前文档、版本和切片生成的任务快照。
type GraphWork struct {
	ID              string        // 持久化尝试 UUID，唯一队列载荷。
	Lease           string        // PostgreSQL 当前批次租约 UUID。
	Scope           DocumentScope // 权威空间和知识库 UUID。
	Version         string        // 来源文档版本 UUID。
	Chunk           string        // 来源切片 UUID。
	Ordinal         int           // 该切片在版本内从 1 开始的顺序。
	Revision        int           // 源切片当前修订号。
	Epoch           int64         // 用于防止过期任务写回的源变更纪元。
	SettingsVersion int64         // 当前库图谱配置的乐观版本。
	VisibleFrom     int64         // 当前生效发布序号；为 0 时执行清理。
	Text            string        // 待抽取的原文；清理时留空，不进入日志或队列。
	Last            bool          // 当前任务是否在确认这一切片后完成。
	Active          bool          // 当前空间与库是否都处于活动状态。
	Failures        int           // 当前游标已经累计的自动重试失败次数。
}

// GraphProjectionReader 用于在模型发送和结果写入前重新检查批次。
type GraphProjectionReader interface {
	// GraphProjection 按尝试和租约 UUID 读取当前来源；失效或没有切片时返回 ErrNotFound。
	GraphProjection(ctx context.Context, id, lease string) (GraphWork, error)
}

// GraphProjectionWriter 用于在短事务领取、结算和预留预算。
type GraphProjectionWriter interface {
	// ClaimGraphProjection 读取到期任务并设置租约；无可领取任务返回 ErrNotFound 或空工作项。
	ClaimGraphProjection(ctx context.Context, id string, leaseTTL time.Duration) (GraphWork, error)
	// FinishGraphProjection 按同一租约确认写入或保留游标并安排重试；被替代的任务不会提交。
	FinishGraphProjection(ctx context.Context, work GraphWork, retry GraphRetry) error
	// ResumeGraphProjection 按库及生效版本恢复失败任务，返回本次重新排队的数量。
	ResumeGraphProjection(context.Context, DocumentScope, string) (int64, error)
	// ReserveGraphBudget 原子计入两级日预算；超限返回 ErrGraphBudget 并由调用方回滚。
	ReserveGraphBudget(ctx context.Context, scope DocumentScope, inputBytes int, limits GraphBudget) error
	// AuditGraphReservation 记录已授权的系统调用及计入的预算，不收集正文、模型输出或密钥。
	AuditGraphReservation(ctx context.Context, work GraphWork, endpointID string, endpointVersion int) error
	// FinishGraphModelCall 结算当前租约的模型结果与可选用量，重复结算不重复累加。
	FinishGraphModelCall(context.Context, GraphWork, GraphCallResult) error
}

// GraphCallResult 是供应商调用返回后的已脱敏结算。
type GraphCallResult struct {
	Outcome string                    // success、failed 或 denied。
	Code    string                    // 脱敏的失败原因，成功时为空。
	Usage   *modelprovider.TokenUsage // 供应商可核验的用量，未报告时为 nil。
}

// GraphRetry 是同一切片失败后持久化的调度结果，空原因表示本次写入已确认。
type GraphRetry struct {
	Code     string    // 脱敏原因，空值推进成功游标。
	NextAt   time.Time // 可再次调度的时间；暂停时仅供诊断。
	Failures int       // 当前切片累计的可计数失败次数。
	Paused   bool      // 达到上限，等待显式重试或来源重排。
}

// GraphProjectionSource 供后台投递器扫描 PostgreSQL 权威待执行记录。
type GraphProjectionSource interface {
	// PendingGraphProjections 接收页上限，返回当前可领取的尝试 UUID。
	PendingGraphProjections(context.Context, int) ([]string, error)
}

// GraphProjectionTarget 写入或清理一份来源；旧纪元应幂等忽略。
type GraphProjectionTarget interface {
	// WriteGraphSource 输入已复核的来源快照和抽取事实。事实为空时删除该来源的证据。
	WriteGraphSource(context.Context, GraphWork, []modelprovider.Fact) error
}

// GraphProjectionWorker 独立处理图谱增量，失败由 PostgreSQL 游标和退避恢复。
type GraphProjectionWorker struct {
	Auth   *Service              // 文档与模型状态的权威服务。
	Target GraphProjectionTarget // 图谱单切片投影适配器。
	Budget GraphBudget           // 模型外发的固定日预算。
	Logger *slog.Logger          // 统一日志工厂的图谱记录器。
}

// TaskTimeout 返回由部署的模型时限推导出的 Asynq 总时限，给领取、投影及结算预留时间。
func (w GraphProjectionWorker) TaskTimeout() time.Duration {
	return w.Auth.graphModelTimeout + GraphProjectionWriteTimeout + 10*time.Second
}

// Handle 仅消费尝试 UUID。返回大多为空，由数据库巡检重新投递失败或未完成的任务。
func (w GraphProjectionWorker) Handle(ctx context.Context, task *asynq.Task) error {
	var payload documentJob
	if json.Unmarshal(task.Payload(), &payload) != nil || !kbUUID(payload.ID) {
		w.Logger.Warn("图谱任务载荷无效", "event", "graph.invalid_payload")
		return asynq.SkipRetry
	}
	// 1. 在短事务中领取一个来源切片，失效的队列消息直接结束。
	var work GraphWork
	err := w.Auth.store.InWrite(ctx, func(tx Tx) (err error) {
		work, err = tx.ClaimGraphProjection(ctx, payload.ID, w.TaskTimeout()+5*time.Second)
		return err
	})
	if errors.Is(err, ErrNotFound) || (err == nil && work.Chunk == "") {
		return nil
	}
	if err != nil {
		return w.failure(payload.ID, "claim_failed")
	}
	// 2. 有效来源调用当前绑定模型，过期来源只提交空证据。给写入保留完整预算，另留时间确认游标。
	bounded, cancel := context.WithTimeout(ctx, w.TaskTimeout()-5*time.Second)
	reason := w.project(bounded, work)
	cancel()
	retry := graphRetry(work, reason, now())
	if reason != "" && reason != "source_changed" {
		_ = w.failure(payload.ID, reason)
	}
	// 3. 只有当前租约可以确认进度。更新或取消已替换尝试时不会触碰新任务。
	if err := w.Auth.store.InWrite(ctx, func(tx Tx) error {
		return tx.FinishGraphProjection(ctx, work, retry)
	}); err != nil {
		return w.failure(payload.ID, "checkpoint_failed")
	}
	return nil
}

// graphRetry 接收当前切片、失败原因和 UTC 时钟，计算持久化的退避或暂停结果。
func graphRetry(work GraphWork, code string, at time.Time) GraphRetry {
	retry := GraphRetry{Code: code, NextAt: at, Failures: work.Failures}
	// 1. 来源变化和预算等待无需消耗重试次数。
	switch code {
	case "":
		return retry
	case "source_changed":
		retry.NextAt = at.Add(2 * time.Second)
	case "budget_exhausted":
		retry.NextAt = at.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	default:
		// 2. 仍需抽取的切片最多尝试三次，清理任务始终保留可恢复性。
		retry.NextAt = at.Add(time.Minute)
		if work.VisibleFrom > 0 && strings.TrimSpace(work.Text) != "" {
			retry.Failures = min(work.Failures+1, graphMaxAttempts)
			retry.Paused = retry.Failures == graphMaxAttempts
			retry.NextAt = at.Add(time.Minute << (retry.Failures - 1))
		}
	}
	return retry
}

func (w GraphProjectionWorker) project(ctx context.Context, work GraphWork) string {
	if work.VisibleFrom > 0 && !work.Active {
		return "source_changed"
	}
	var facts []modelprovider.Fact
	if work.VisibleFrom > 0 && strings.TrimSpace(work.Text) != "" {
		// 1. 查验当前绑定并调用受统一出站门保护的抽取器。
		call := graphModelCall{auth: w.Auth, work: work, budget: w.Budget, reserved: &atomic.Bool{}, budgetDenied: &atomic.Bool{}}
		binding, _, err := call.verify(ctx, nil)
		if err == nil {
			var extractor modelprovider.GraphExtractor
			extractor, err = w.Auth.kbModelRuntime.GraphExtractor(ctx, binding)
			if err == nil {
				var result modelprovider.GraphExtraction
				result, err = extractor.Extract(context.WithValue(ctx, graphModelCallKey{}, call), work.Text)
				facts = result.Facts
				if call.reserved.Load() {
					outcome := GraphCallResult{Outcome: "success", Usage: result.Usage}
					if err != nil {
						outcome.Outcome, outcome.Code = "failed", graphFailure(err)
						if errors.Is(err, modelprovider.ErrDenied) {
							outcome.Outcome = "denied"
						}
					}
					// 1.1 账本独立于 Neo4j 投影；即使模型超时或来源换版，也结算已经预留的调用。
					auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
					auditErr := w.Auth.store.InWrite(auditCtx, func(tx Tx) error {
						return tx.FinishGraphModelCall(auditCtx, work, outcome)
					})
					cancel()
					if auditErr != nil {
						return "model_audit_unconfirmed"
					}
				}
			}
		}
		if err != nil {
			if call.budgetDenied.Load() {
				return "budget_exhausted"
			}
			return graphFailure(err)
		}
		// 1.2 外发授权在模型响应后还须有效，才能保留派生事实。
		if _, _, err := call.verify(ctx, nil); err != nil {
			return graphFailure(err)
		}
	}
	// 2. 写图前再核验租约和当前来源。更新后的来源由新纪元覆盖旧写入。
	if err := w.Auth.store.ReadKB(ctx, func(r KBReader) error { return checkGraphWork(ctx, r, work) }); err != nil {
		return graphFailure(err)
	}
	if err := w.Target.WriteGraphSource(ctx, work, facts); err != nil {
		return "projection_unconfirmed"
	}
	return ""
}

func graphFailure(err error) string {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, errGraphSourceChanged):
		return "source_changed"
	case errors.Is(err, ErrEgressNotAuthorized), errors.Is(err, ErrEndpointNotApproved), errors.Is(err, ErrModelCredentialStale),
		errors.Is(err, ErrCredentialInvalid), errors.Is(err, modelprovider.ErrDenied):
		return "model_not_authorized"
	case errors.Is(err, context.DeadlineExceeded):
		return "model_timeout"
	case errors.Is(err, context.Canceled):
		return "model_cancelled"
	case errors.Is(err, modelprovider.ErrCredentialRejected):
		return "model_credential_rejected"
	case errors.Is(err, modelprovider.ErrLimited):
		return "model_rate_limited"
	case errors.Is(err, modelprovider.ErrGraphTruncated):
		return "model_output_truncated"
	case errors.Is(err, modelprovider.ErrGraphJSON):
		return "model_json_invalid"
	case errors.Is(err, modelprovider.ErrGraphEvidence):
		return "model_evidence_invalid"
	case errors.Is(err, modelprovider.ErrResponse):
		return "model_response_invalid"
	default:
		return "graph_extraction_failed"
	}
}

var errGraphSourceChanged = errors.New("图谱来源或租约已变化")

func checkGraphWork(ctx context.Context, r KBReader, work GraphWork) error {
	current, err := r.GraphProjection(ctx, work.ID, work.Lease)
	if err != nil {
		return err
	}
	if current != work || (current.VisibleFrom > 0 && !current.Active) {
		return errGraphSourceChanged
	}
	return nil
}

type graphModelCallKey struct{}

type graphModelCall struct {
	auth         *Service     // 当前设置、出站策略和空间凭证入口。
	work         GraphWork    // 本次调用绑定的权限和来源快照。
	budget       GraphBudget  // 当前工作节点的预算配置。
	reserved     *atomic.Bool // 首次出站授权后已计入日预算；TLS 重复复核不再次扣费。
	budgetDenied *atomic.Bool // 出站层统一返回拒绝时，保留预算原因供任务退避。
}

func (c graphModelCall) verify(ctx context.Context, expected *modelruntime.Binding) (binding modelruntime.Binding, secret string, err error) {
	// 1. 准备和发送都复核来源与具体图谱配置，只有发送阶段可以解包凭证。
	verify := func(r KBReader) error {
		if err := checkGraphWork(ctx, r, c.work); err != nil {
			return err
		}
		scope := c.work.Scope
		settings, err := r.KBGraphSettings(ctx, scope)
		if err != nil {
			return err
		}
		if !settings.Enabled || settings.Binding == nil || settings.Version != c.work.SettingsVersion {
			return ErrEgressNotAuthorized
		}
		b := *settings.Binding
		ep, item, err := resolveKBModel(ctx, r, scope.Space, b, string(modelruntime.Graph), true, expected != nil)
		if err != nil {
			return err
		}
		nets, err := validateEndpointNetworks(ep.Category, ep.InternalCIDRs)
		if err != nil {
			return err
		}
		binding = modelruntime.Binding{SpaceID: scope.Space, KBID: scope.KB, EndpointID: ep.ID, Version: ep.Version,
			CredentialID: b.CredentialID, Adapter: ep.Adapter, BaseURL: ep.BaseURL, Model: b.ModelID, InternalNets: nets}
		if expected == nil {
			return nil
		}
		if binding.SpaceID != expected.SpaceID || binding.KBID != expected.KBID || binding.EndpointID != expected.EndpointID ||
			binding.Version != expected.Version || binding.CredentialID != expected.CredentialID || binding.Adapter != expected.Adapter ||
			binding.BaseURL != expected.BaseURL || binding.Model != expected.Model || !slices.Equal(binding.InternalNets, expected.InternalNets) || item.Envelope == nil {
			return ErrEgressNotAuthorized
		}
		raw, err := c.auth.credentialVault.Open(modelKeyBinding(item), *item.Envelope)
		if err != nil {
			return err
		}
		secret = string(raw)
		credentialcrypt.Erase(raw)
		return nil
	}
	if expected == nil || c.reserved.Load() {
		err = c.auth.store.ReadKB(ctx, verify)
		return
	}
	// 2. 首次出站复核和两级预算计入共用事务，拒绝或任一层超额都不会返回密钥。
	err = c.auth.store.InWrite(ctx, func(tx Tx) error {
		if err := verify(tx); err != nil {
			return err
		}
		if err := tx.ReserveGraphBudget(ctx, c.work.Scope, len(c.work.Text), c.budget); err != nil {
			return err
		}
		return tx.AuditGraphReservation(ctx, c.work, binding.EndpointID, binding.Version)
	})
	if err == nil {
		c.reserved.Store(true)
	} else if errors.Is(err, ErrGraphBudget) {
		c.budgetDenied.Store(true)
	}
	return
}

// Dispatch 周期扫描已到期记录并向独立图谱队列发送尝试 UUID，停止时由调用方取消上下文。
func (w GraphProjectionWorker) Dispatch(ctx context.Context, source GraphProjectionSource, queue *asynq.Client) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		ids, err := source.PendingGraphProjections(bounded, 32)
		if err != nil && ctx.Err() == nil {
			_ = w.failure("", "scan_failed")
		}
		for _, id := range ids {
			payload, _ := json.Marshal(documentJob{ID: id})
			_, err := queue.EnqueueContext(bounded, asynq.NewTask(GraphProjectionTask, payload), asynq.Queue(GraphProjectionQueue),
				asynq.Unique(w.TaskTimeout()+6*time.Second), asynq.Timeout(w.TaskTimeout()), asynq.MaxRetry(0))
			if err != nil && !errors.Is(err, asynq.ErrDuplicateTask) && ctx.Err() == nil {
				_ = w.failure(id, "enqueue_failed")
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

func (w GraphProjectionWorker) failure(id, reason string) error {
	w.Logger.Warn("图谱任务未确认", "event", "graph.projection_failed", "attempt_id", id, "code", reason)
	return errors.New("图谱任务未确认")
}
