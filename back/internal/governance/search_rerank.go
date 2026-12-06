package governance

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/modelruntime"
)

// SearchRerankStatus 是检索诊断中的公开重排状态。
type SearchRerankStatus string

const (
	SearchRerankDisabled      SearchRerankStatus = "disabled"
	SearchRerankNotConfigured SearchRerankStatus = "not_configured"
	SearchRerankSkipped       SearchRerankStatus = "skipped"
	SearchRerankApplied       SearchRerankStatus = "applied"
	SearchRerankFailed        SearchRerankStatus = "failed"
)

// SearchRerankConfig 描述已授权模型及该库的正文和时间预算。
type SearchRerankConfig struct {
	Provider modelprovider.RerankProvider // 由受信配置解析的唯一供应商。
	Timeout  time.Duration                // 此次外发最长时间。
	Window   int                          // 候选外发上限。
	MaxChars int                          // 每条候选的字符上限。
}

// SearchRecheck 是短事务权限检查，不会发起 HTTP 请求。
type SearchRecheck func(context.Context, []SearchMatch) error

// SearchReranker 将已核权结果交由重排策略排序。
type SearchReranker interface {
	// Rank 使用受信配置与查询重排；必须在发送和返回前分别执行 recheck。
	Rank(ctx context.Context, config SearchRerankConfig, query string, matches []SearchMatch, limit int, recheck SearchRecheck) (SearchRerankResult, error)
}

type SearchRerankResult struct {
	Matches []SearchMatch              // 权威融合候选或按同一组候选重新排列的结果。
	Status  SearchRerankStatus         // 稳定的脱敏执行状态。
	Usage   *modelprovider.RerankUsage // 可选供应商用量，仅供调用审计，不进入检索响应。
}

// prepareSearchRerank 绑定当前单库配置；多库检索不会把不同库的正文交给某个库的模型。
func (s *SearchService) prepareSearchRerank(ctx context.Context, r KBReader, space string, ids []string, auto bool) (rerankSelection, error) {
	if !auto {
		return rerankSelection{status: SearchRerankDisabled}, nil
	}
	if len(ids) != 1 || s.Reranker == nil || !s.Auth.SpaceModelsEnabled() {
		return rerankSelection{status: SearchRerankSkipped}, nil
	}
	settings, err := r.KBRerankSettings(ctx, space, ids[0])
	if err != nil {
		return rerankSelection{}, err
	}
	if !settings.Enabled || settings.Binding == nil {
		return rerankSelection{status: SearchRerankNotConfigured}, nil
	}
	endpoint, _, err := resolveKBModel(ctx, r, space, *settings.Binding, string(modelruntime.Rank), true, false)
	if err != nil {
		if errors.Is(err, ErrEndpointNotApproved) || errors.Is(err, ErrEgressNotAuthorized) ||
			errors.Is(err, ErrModelCredentialStale) || errors.Is(err, ErrCredentialInvalid) {
			return rerankSelection{status: SearchRerankSkipped}, nil
		}
		return rerankSelection{}, err
	}
	return rerankSelection{status: SearchRerankSkipped, settings: settings, endpoint: endpoint}, nil
}

type rerankSelection struct {
	status   SearchRerankStatus // 未调用时使用的诊断。
	settings KBRerankSettings   // 从一致快照读取的知识库绑定。
	endpoint ModelEndpoint      // 已批准的端点快照。
}

type kbRerankCallKey struct{}

// kbRerankCall 由检索用例内部构造，REST 请求不能注入该上下文。
type kbRerankCall struct {
	auth      *Service                                                // 权威身份、凭证及配置存储。
	session   string                                                  // 触发本次检索的原会话。
	version   int64                                                   // 当前库重排设置版本。
	verify    func(context.Context, KBReader, User, Membership) error // 按同一快照复核本次外发候选。
	attempted *atomic.Bool                                            // 授权检查通过意味着网络尝试可能已发生。
}

type kbRerankGate struct{}

// Authorize 从当前请求上下文取权威复核条件，为唯一模型绑定读取最新有效凭证。
func (kbRerankGate) Authorize(ctx context.Context, binding modelruntime.Binding, capability modelruntime.Capability) (string, error) {
	call, ok := ctx.Value(kbRerankCallKey{}).(kbRerankCall)
	if !ok || capability != modelruntime.Rank || binding.KBID == "" {
		return "", ErrEgressNotAuthorized
	}
	var key string
	err := call.auth.kbRead(ctx, call.session, binding.SpaceID, func(r KBReader, actor User, member Membership) error {
		// 1. 在当前读快照中核验会话、范围、内容版本、修订及待发候选。
		if err := call.verify(ctx, r, actor, member); err != nil {
			return err
		}
		settings, err := r.KBRerankSettings(ctx, binding.SpaceID, binding.KBID)
		if err != nil {
			return err
		}
		expected := KBModelBinding{EndpointID: binding.EndpointID, EndpointVersion: binding.Version, CredentialID: binding.CredentialID, ModelID: binding.Model}
		if settings.Version != call.version || !settings.Enabled || settings.Binding == nil || *settings.Binding != expected {
			return ErrEgressNotAuthorized
		}
		// 2. 按当前外发策略和同一端点验证凭证，再在 Go 内存中短暂解包。
		endpoint, item, err := resolveKBModel(ctx, r, binding.SpaceID, expected, string(capability), true, true)
		if err != nil {
			return err
		}
		if item.Envelope == nil || endpoint.BaseURL != binding.BaseURL || endpoint.Adapter != binding.Adapter {
			return ErrEgressNotAuthorized
		}
		raw, err := call.auth.credentialVault.Open(modelKeyBinding(item), *item.Envelope)
		if err != nil {
			return err
		}
		key = string(raw)
		credentialcrypt.Erase(raw)
		return nil
	})
	if err != nil {
		return "", err
	}
	call.attempted.Store(true)
	return key, nil
}

type searchRerankSnapshot struct {
	caller      string              // 本次检索经过授权的 actor UUID。
	space       string              // 查询所属空间。
	ids         []string            // 调用方明确选择的库 UUID。
	channels    SearchChannels      // 本次用于重新确认范围的通道。
	filterInput SearchFilters       // 客户端指定值，必须在各快照重新规范化。
	scope       searchScopeSnapshot // 召回时使用的发布序号、向量绑定和过滤条件。
	withdrawn   []string            // 召回时排除的版本。
}

func (s *SearchService) recheckSearchRerank(ctx context.Context, r KBReader, actor User, member Membership, snapshot searchRerankSnapshot, matches []SearchMatch) error {
	// 1. 查验检索边界和当前可见版本，避免重排期间泄露已删除、换版或撤权的数据。
	if actor.ID != snapshot.caller {
		return ErrForbidden
	}
	scope, err := s.searchScopes(ctx, r, snapshot.space, actor.ID, member.Role, snapshot.ids, snapshot.channels, snapshot.filterInput)
	if err != nil {
		return err
	}
	if !snapshot.scope.matches(scope) {
		return errNewSearchSnapshot
	}
	withdrawn, err := readWithdrawalFilter(ctx, r, snapshot.space, scope.sequences)
	if err != nil {
		return err
	}
	if !slices.Equal(snapshot.withdrawn, withdrawn) {
		return errNewSearchSnapshot
	}
	if len(matches) == 0 {
		return nil
	}
	ids := make([]string, 0, len(matches))
	for _, match := range matches {
		ids = append(ids, match.Passage.ID)
	}
	passages, err := r.SearchPassages(ctx, snapshot.space, snapshot.ids, ids)
	if err != nil {
		return err
	}
	for _, match := range matches {
		current, ok := passages[match.Passage.ID]
		if !ok || current.Version != match.Passage.Version || current.Revision != match.Passage.Revision ||
			!MatchesSearchFilters(scope.filters, current.Tags, current.Builtin, current.Metadata) {
			return errNewSearchSnapshot
		}
	}
	return nil
}

func (s *SearchService) rankSearch(ctx context.Context, secret, requestID, query string, top int, snapshot searchRerankSnapshot, selected rerankSelection, matches []SearchMatch) (SearchRerankResult, error) {
	original := SearchRerankResult{Matches: matches[:min(top, len(matches))], Status: selected.status}
	if selected.settings.Binding == nil || len(matches) == 0 {
		return original, nil
	}
	// 1. 准备安全复核回调；供应商调用完成后使用一个新事务再执行。
	recheck := func(ctx context.Context, items []SearchMatch) error {
		return s.Auth.kbRead(ctx, secret, snapshot.space, func(r KBReader, actor User, member Membership) error {
			return s.recheckSearchRerank(ctx, r, actor, member, snapshot, items)
		})
	}
	settings, endpoint := selected.settings, selected.endpoint
	nets, err := validateEndpointNetworks(endpoint.Category, slices.Clone(endpoint.InternalCIDRs))
	if err != nil {
		original.Status = SearchRerankFailed
		return original, recheck(ctx, original.Matches)
	}
	b := settings.Binding
	binding := modelruntime.Binding{SpaceID: snapshot.space, KBID: snapshot.ids[0], EndpointID: endpoint.ID, Version: endpoint.Version,
		CredentialID: b.CredentialID, Adapter: endpoint.Adapter, BaseURL: endpoint.BaseURL, InternalNets: nets, Model: b.ModelID}
	provider, err := s.Auth.kbModelRuntime.Reranker(ctx, binding)
	if err != nil {
		original.Status = SearchRerankFailed
		return original, recheck(ctx, original.Matches)
	}
	window := min(settings.CandidateLimit, len(matches))
	var attempted atomic.Bool
	contextCall := kbRerankCall{auth: s.Auth, session: secret, version: settings.Version, attempted: &attempted,
		verify: func(ctx context.Context, r KBReader, actor User, member Membership) error {
			return s.recheckSearchRerank(ctx, r, actor, member, snapshot, matches[:window])
		}}
	// 2. 明确绑定后才运行重排。若模型不可用，保留验证后的原融合排序。
	started := time.Now()
	out, rankErr := s.Reranker.Rank(context.WithValue(ctx, kbRerankCallKey{}, contextCall),
		SearchRerankConfig{Provider: provider, Timeout: time.Duration(settings.TimeoutMS) * time.Millisecond,
			Window: window, MaxChars: settings.MaxChars}, query, matches, top, recheck)
	if attempted.Load() || errors.Is(rankErr, modelprovider.ErrDenied) {
		if err := s.auditSearchRerank(ctx, requestID, snapshot, binding, out.Status, rankErr, window, time.Since(started), out.Usage); err != nil {
			original.Status = SearchRerankFailed
			return original, recheck(ctx, original.Matches)
		}
	}
	if errors.Is(rankErr, modelprovider.ErrDenied) {
		original.Status = SearchRerankSkipped
		return original, recheck(ctx, original.Matches)
	}
	if rankErr != nil {
		return SearchRerankResult{}, rankErr
	}
	return out, recheck(ctx, out.Matches)
}

func (s *SearchService) auditSearchRerank(ctx context.Context, requestID string, snapshot searchRerankSnapshot, binding modelruntime.Binding, status SearchRerankStatus, rankErr error, count int, elapsed time.Duration, usage *modelprovider.RerankUsage) error {
	// 1. 审计不保存查询、候选或模型响应。客户端断开后也尽力完成已发起调用的记录。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	outcome := "failed"
	if rankErr == nil && status == SearchRerankApplied {
		outcome = "success"
	} else if errors.Is(rankErr, modelprovider.ErrDenied) || errors.Is(rankErr, ErrForbidden) || errors.Is(rankErr, ErrNotFound) {
		outcome = "denied"
	}
	changes := rerankAuditDetails(binding, count, elapsed, usage)
	return s.Auth.store.InWrite(ctx, func(tx Tx) error {
		return tx.AuditKBResult(ctx, snapshot.caller, snapshot.space, binding.KBID, requestID, "kb.rerank.call", binding.KBID, outcome,
			changes)
	})
}

// rerankAuditDetails 生成不含查询、候选正文或模型响应的重排审计细节。
func rerankAuditDetails(binding modelruntime.Binding, count int, elapsed time.Duration, usage *modelprovider.RerankUsage) map[string]any {
	changes := map[string]any{"endpoint_id": binding.EndpointID, "endpoint_version": binding.Version, "adapter": binding.Adapter, "capability": "rerank",
		"candidate_count": count, "latency_ms": elapsed.Milliseconds(), "usage_reported": usage != nil}
	if usage == nil {
		return changes
	}
	// 1. 仅持久化供应商明确报告的数字；未知字段不推算，也不写入敏感输入或输出。
	if usage.InputTokens != nil {
		changes["input_tokens"] = *usage.InputTokens
	}
	if usage.OutputTokens != nil {
		changes["output_tokens"] = *usage.OutputTokens
	}
	if usage.TotalTokens != nil {
		changes["total_tokens"] = *usage.TotalTokens
	}
	if usage.BilledInputTokens != nil {
		changes["billed_input_tokens"] = *usage.BilledInputTokens
	}
	if usage.BilledOutputTokens != nil {
		changes["billed_output_tokens"] = *usage.BilledOutputTokens
	}
	if usage.SearchUnits != nil {
		changes["search_units"] = *usage.SearchUnits
	}
	return changes
}
