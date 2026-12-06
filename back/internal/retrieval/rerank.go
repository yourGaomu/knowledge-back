package retrieval

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"
	"unicode/utf8"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/registry"
)

const (
	RerankPassthrough = "rerank_off"      // 直接返回原融合排序，不发送正文。
	RerankBoundModel  = "rerank_bound_v1" // 只调用已绑定的 Provider，故障回到融合排序。
	maxRerankWindow   = 64
)

type RerankStatus string

const (
	RerankDisabled      RerankStatus = "disabled"
	RerankNotConfigured RerankStatus = "not_configured"
	RerankNoCandidates  RerankStatus = "no_candidates"
	RerankApplied       RerankStatus = "applied"
	RerankTimeout       RerankStatus = "timeout"
	RerankLimited       RerankStatus = "limited"
	RerankFailed        RerankStatus = "failed"
)

var errRerankConfig = errors.New("重排策略配置无效")

// Recheck 由授权用例实现；验证候选的读取权限、发布快照和修订号，不借助索引状态授权。
type Recheck func(context.Context, []governance.SearchMatch) error

type RerankConfig struct {
	Provider modelprovider.RerankProvider // 选定的 Provider；未配置时为空，不查找其他供应商。
	Timeout  time.Duration                // 单次外发超时，范围 (0, 15s]；未配置时必须为零。
	Window   int                          // 最多允许外发的候选条数，1–64；未配置时必须为零。
	MaxChars int                          // 每条候选字符上限；0 表示已由上游限定。
}

type RankedMatch struct {
	Match governance.SearchMatch // 权威切片及原融合分数，重排不覆盖此分数。
	Score *float64               // 重排分数；未使用 Provider 时为空。
}

type RerankResult struct {
	Matches []RankedMatch              // 不超过请求上限的权威结果。
	Status  RerankStatus               // 可公开的执行状态，不含依赖错误或正文。
	Usage   *modelprovider.RerankUsage // 供应商明确报告的用量，仅供权威审计，不序列化给检索调用方。
}

type RerankStrategy interface {
	// Rank 接收查询、已融合并回查的候选及输出上限，结合权威复核返回排序或安全错误。
	Rank(ctx context.Context, query string, fused []governance.SearchMatch, limit int, recheck Recheck) (RerankResult, error)
}

// NewRerankRegistry 注册禁用及绑定模型两种策略，不在构造时验证网络或发起请求。
func NewRerankRegistry() (*registry.Registry[RerankConfig, RerankStrategy], error) {
	return registry.New(
		registry.Entry[RerankConfig, RerankStrategy]{ID: RerankPassthrough,
			Spec: registry.Spec{Version: 1, Capability: "rerank_strategy", Health: registry.LocalReady, Limits: registry.Limits{InputBudget: "候选最多 150 条，输出最多 50 条"}},
			Build: func(_ context.Context, cfg RerankConfig, monitor *registry.Monitor) (RerankStrategy, error) {
				if cfg.Provider != nil || cfg.Window != 0 || cfg.Timeout != 0 {
					return nil, errRerankConfig
				}
				return rerankStrategy{off: true, monitor: monitor}, nil
			}},
		registry.Entry[RerankConfig, RerankStrategy]{ID: RerankBoundModel, Build: buildRerank, Spec: registry.Spec{
			Version: 1, Capability: "rerank_strategy", Health: registry.LocalReady,
			Fields: []registry.Field{{Name: "provider", Type: "reference", Rule: "已绑定模型；不配置则保留融合顺序"},
				{Name: "timeout", Type: "duration", Rule: "配置 Provider 时必填，(0, 15s]"},
				{Name: "window", Type: "integer", Rule: "配置 Provider 时必填，1–64"}},
			Limits: registry.Limits{InputBudget: "候选最多 150 条，最多外发 64 条且遵循 Provider 的运行限额"}}},
	)
}

type rerankStrategy struct {
	cfg     RerankConfig      // 只使用一个明确配置的模型、窗口及期限。
	off     bool              // 显式关闭重排，不向 Provider 发送数据。
	monitor *registry.Monitor // 记录重排应用及回退原因。
}

// SearchRerankEngine 使用现有重排工厂，为检索用例接入每次请求的授权模型及预算。
type SearchRerankEngine struct {
	registry *registry.Registry[RerankConfig, RerankStrategy] // 所有请求共用的策略注册与计数。
}

// NewSearchRerankEngine 无入参，返回不持有任何空间凭证的重排执行器。
func NewSearchRerankEngine() (*SearchRerankEngine, error) {
	reg, err := NewRerankRegistry()
	if err != nil {
		return nil, err
	}
	return &SearchRerankEngine{registry: reg}, nil
}

// Rank 接收已批准模型、候选和校验回调，输出只包含原命中及可选重排分。
func (e *SearchRerankEngine) Rank(ctx context.Context, cfg governance.SearchRerankConfig, query string, matches []governance.SearchMatch, limit int, recheck governance.SearchRecheck) (governance.SearchRerankResult, error) {
	// 1. 复用已实现的供应商故障降级、排序和前后复核策略。
	strategy, err := e.registry.Build(ctx, RerankBoundModel, RerankConfig{Provider: cfg.Provider, Timeout: cfg.Timeout,
		Window: cfg.Window, MaxChars: cfg.MaxChars})
	if err != nil {
		return governance.SearchRerankResult{}, err
	}
	result, rankErr := strategy.Rank(ctx, query, matches, limit, Recheck(recheck))
	status := governance.SearchRerankFailed
	switch result.Status {
	case RerankApplied:
		status = governance.SearchRerankApplied
	case RerankNotConfigured:
		status = governance.SearchRerankNotConfigured
	case RerankDisabled, RerankNoCandidates:
		status = governance.SearchRerankSkipped
	}
	out := governance.SearchRerankResult{Status: status, Usage: result.Usage, Matches: make([]governance.SearchMatch, 0, len(result.Matches))}
	for _, item := range result.Matches {
		match := item.Match
		match.RerankScore = item.Score
		out.Matches = append(out.Matches, match)
	}
	return out, rankErr
}

func buildRerank(_ context.Context, cfg RerankConfig, monitor *registry.Monitor) (RerankStrategy, error) {
	if cfg.Provider == nil {
		if cfg.Window != 0 || cfg.Timeout != 0 || cfg.MaxChars != 0 {
			return nil, errRerankConfig
		}
	} else if cfg.Window < 1 || cfg.Window > maxRerankWindow || cfg.Timeout <= 0 || cfg.Timeout > 15*time.Second || cfg.MaxChars < 0 || cfg.MaxChars > 1200 {
		return nil, errRerankConfig
	}
	return rerankStrategy{cfg: cfg, monitor: monitor}, nil
}

// Rank 只把有界的融合前缀发给绑定模型，保留原融合分数，拒绝越权或快照失效。
func (s rerankStrategy) Rank(ctx context.Context, query string, fused []governance.SearchMatch, limit int, recheck Recheck) (result RerankResult, err error) {
	start := time.Now()
	defer func() { s.monitor.Observe(rankOutcome(result.Status, err), start) }()
	if limit < 1 || limit > governance.SearchMaxHits || len(fused) > 3*governance.SearchMaxHits || recheck == nil {
		return RerankResult{}, governance.ErrValidation
	}
	fused = slices.Clone(fused)
	if err := ctx.Err(); err != nil {
		return RerankResult{}, err
	}

	// 1. 关闭、无配置或无候选时不发请求，返回前仍复核可见性。
	status := RerankDisabled
	if !s.off {
		status = RerankNotConfigured
		if s.cfg.Provider != nil && len(fused) != 0 {
			return s.rankBound(ctx, query, fused, limit, recheck)
		}
		if s.cfg.Provider != nil {
			status = RerankNoCandidates
		}
	}
	result = originalOrder(fused, limit, status)
	if err := recheck(ctx, fused[:len(result.Matches)]); err != nil {
		return RerankResult{}, err
	}
	return result, nil
}

func rankOutcome(status RerankStatus, err error) registry.Outcome {
	switch {
	case errors.Is(err, context.Canceled):
		return registry.Canceled
	case errors.Is(err, context.DeadlineExceeded) || status == RerankTimeout:
		return registry.Timeout
	case errors.Is(err, modelprovider.ErrDenied):
		return registry.Denied
	case errors.Is(err, governance.ErrValidation):
		return registry.Invalid
	case status == RerankLimited:
		return registry.Limited
	case err != nil || status == RerankFailed:
		return registry.Failed
	default:
		return registry.OK
	}
}

func (s rerankStrategy) rankBound(ctx context.Context, query string, fused []governance.SearchMatch, limit int, recheck Recheck) (RerankResult, error) {
	// 1. 按前缀准备外发正文；复核全部待发送候选，而不只复核最终返回的条目。
	window := min(s.cfg.Window, len(fused))
	maxChars := s.cfg.MaxChars
	if maxChars > 0 {
		maxChars = min(maxChars, modelprovider.MaxBatchTextBytes/(window*utf8.UTFMax))
	}
	texts := make([]string, window)
	for i, hit := range fused[:window] {
		texts[i] = hit.Passage.Text
		if maxChars > 0 {
			n := 0
			for offset := range texts[i] {
				if n == maxChars {
					texts[i] = texts[i][:offset]
					break
				}
				n++
			}
		}
	}
	if err := recheck(ctx, fused[:window]); err != nil {
		return RerankResult{}, err
	}
	bound, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	var scores []modelprovider.Reranked
	var usage *modelprovider.RerankUsage
	var err error
	if provider, ok := s.cfg.Provider.(modelprovider.RerankUsageProvider); ok {
		scores, usage, err = provider.RerankWithUsage(bound, query, texts, window)
	} else {
		scores, err = s.cfg.Provider.Rerank(bound, query, texts, window)
	}
	deadline := bound.Err()
	cancel()
	if ctx.Err() != nil {
		return RerankResult{Usage: usage}, ctx.Err()
	}
	if errors.Is(err, modelprovider.ErrDenied) {
		return RerankResult{Usage: usage}, modelprovider.ErrDenied
	}

	// 2. 只用远端候选索引关联原权威数据；异常时不调用其他模型或返回部分重排。
	status := RerankFailed
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(deadline, context.DeadlineExceeded) {
		status = RerankTimeout
	} else if errors.Is(err, modelprovider.ErrLimited) {
		status = RerankLimited
	}
	result := originalOrder(fused, limit, status)
	result.Usage = usage
	if err == nil && deadline == nil && validRerankScores(scores, window) {
		result.Status = RerankApplied
		for i, ranked := range scores[:min(window, len(result.Matches))] {
			result.Matches[i] = RankedMatch{Match: fused[ranked.Index], Score: &ranked.Score}
		}
	}

	// 3. 返回前重新检查权威权限和代次；包括未外发但仍可能返回的尾部。
	visible := make([]governance.SearchMatch, 0, len(result.Matches))
	for _, match := range result.Matches {
		visible = append(visible, match.Match)
	}
	if err := recheck(ctx, visible); err != nil {
		return RerankResult{Usage: usage}, err
	}
	return result, nil
}

func originalOrder(fused []governance.SearchMatch, limit int, status RerankStatus) RerankResult {
	out := RerankResult{Matches: make([]RankedMatch, 0, min(limit, len(fused))), Status: status}
	for _, hit := range fused[:min(limit, len(fused))] {
		out.Matches = append(out.Matches, RankedMatch{Match: hit})
	}
	return out
}

func validRerankScores(scores []modelprovider.Reranked, window int) bool {
	if len(scores) != window {
		return false
	}
	var seen [maxRerankWindow]bool
	for i, s := range scores {
		if s.Index < 0 || s.Index >= window || seen[s.Index] || math.IsInf(s.Score, 0) || math.IsNaN(s.Score) ||
			(i > 0 && scores[i-1].Score < s.Score) {
			return false
		}
		seen[s.Index] = true
	}
	return true
}
