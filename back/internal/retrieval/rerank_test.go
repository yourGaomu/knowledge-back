package retrieval

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/registry"
)

type rerankFixture func(context.Context, string, []string, int) ([]modelprovider.Reranked, error)

func (f rerankFixture) Rerank(ctx context.Context, query string, docs []string, limit int) ([]modelprovider.Reranked, error) {
	return f(ctx, query, docs, limit)
}

type usageRerankFixture struct {
	result []modelprovider.Reranked   // 合成供应商排序结果。
	usage  *modelprovider.RerankUsage // 合成供应商明确报告的用量。
	err    error                      // 合成供应商错误。
}

// Rerank 保持基础 Provider 接口可用，并返回合成排序结果。
func (f usageRerankFixture) Rerank(context.Context, string, []string, int) ([]modelprovider.Reranked, error) {
	return f.result, f.err
}

// RerankWithUsage 返回合成排序结果和用量，用于验证审计信息不会丢失。
func (f usageRerankFixture) RerankWithUsage(context.Context, string, []string, int) ([]modelprovider.Reranked, *modelprovider.RerankUsage, error) {
	return f.result, f.usage, f.err
}

func TestRerankRegistryPreservesAuthoritativeDataAndBoundsEgress(t *testing.T) {
	r, err := NewRerankRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Build(t.Context(), "typo", RerankConfig{}); !errors.Is(err, registry.ErrUnknownFactory) {
		t.Fatalf("未知策略不能回退：%v", err)
	}
	fused := fixtureMatches()
	var order []string
	provider := rerankFixture(func(_ context.Context, query string, docs []string, n int) ([]modelprovider.Reranked, error) {
		order = append(order, "provider")
		if query != "制度" || !slices.Equal(docs, []string{"正文a", "正文b"}) || n != 2 {
			t.Fatal("模型只应收到已复核的前缀正文")
		}
		return []modelprovider.Reranked{{Index: 1, Score: 0.9}, {Index: 0, Score: 0.1}}, nil
	})
	s, err := r.Build(t.Context(), RerankBoundModel, RerankConfig{Provider: provider, Window: 2, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	recheck := func(_ context.Context, hits []governance.SearchMatch) error {
		var ids string
		for _, hit := range hits {
			ids += hit.Passage.ID
		}
		order = append(order, ids)
		return nil
	}
	res, err := s.Rank(t.Context(), "制度", fused, 3, recheck)
	if err != nil || res.Status != RerankApplied || len(res.Matches) != 3 || !slices.Equal(order, []string{"ab", "provider", "bac"}) {
		t.Fatalf("未正确约束外发并在返回前复核：%v / %v / %v", res.Status, order, err)
	}
	a, b, c := res.Matches[0], res.Matches[1], res.Matches[2]
	if a.Match.Passage.Text != "正文b" || a.Match.Score != 0.8 || a.Score == nil || *a.Score != 0.9 ||
		b.Match.Passage.Text != "正文a" || b.Score == nil || *b.Score != 0.1 || c.Match.Passage.ID != "c" || c.Score != nil || fused[0].Passage.ID != "a" {
		t.Fatal("重排必须保留候选的权威来源和原融合分数")
	}
}

func TestRerankStrategyFallsBackOnlyForProviderFailure(t *testing.T) {
	r, err := NewRerankRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string                   // 合成故障场景。
		out  []modelprovider.Reranked // 供应商结果，可为无效候选。
		err  error                    // 供应商返回的安全错误。
		want RerankStatus             // 预期降级分类。
	}{
		{name: "供应商失败", err: modelprovider.ErrCall, want: RerankFailed},
		{name: "超时", err: context.DeadlineExceeded, want: RerankTimeout},
		{name: "重复结果", out: []modelprovider.Reranked{{Index: 1, Score: 1}, {Index: 1, Score: 0}}, want: RerankFailed},
		{name: "外发被撤权", err: modelprovider.ErrDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			model := rerankFixture(func(context.Context, string, []string, int) ([]modelprovider.Reranked, error) {
				calls++
				return tc.out, tc.err
			})
			s, err := r.Build(t.Context(), RerankBoundModel, RerankConfig{Provider: model, Window: 2, Timeout: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			fused := fixtureMatches()
			res, err := s.Rank(t.Context(), "制度", fused, 2, func(context.Context, []governance.SearchMatch) error { return nil })
			if calls != 1 {
				t.Fatal("重排不允许重复外发")
			}
			if tc.err == modelprovider.ErrDenied {
				if err != tc.err || len(res.Matches) != 0 {
					t.Fatalf("撤权不能降级为成功：%v / %v", res.Status, err)
				}
				return
			}
			if err != nil || res.Status != tc.want || len(res.Matches) != 2 || res.Matches[0].Match.Passage.ID != "a" || res.Matches[1].Score != nil {
				t.Fatalf("失败不能返回半套重排：%v / %v", res.Status, err)
			}
		})
	}
}

func TestRerankStrategyNeverBypassesRecheck(t *testing.T) {
	r, err := NewRerankRegistry()
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	s, err := r.Build(t.Context(), RerankBoundModel, RerankConfig{Window: 2, Timeout: time.Second, Provider: rerankFixture(func(context.Context, string, []string, int) ([]modelprovider.Reranked, error) {
		calls++
		return nil, modelprovider.ErrCall
	})})
	if err != nil {
		t.Fatal(err)
	}
	for _, failAt := range []int{1, 2} {
		checks, before := 0, calls
		res, err := s.Rank(t.Context(), "制度", fixtureMatches(), 2, func(context.Context, []governance.SearchMatch) error {
			checks++
			if checks == failAt {
				return governance.ErrForbidden
			}
			return nil
		})
		if err != governance.ErrForbidden || len(res.Matches) != 0 || calls-before != failAt-1 {
			t.Fatalf("第 %d 次授权失败仍外发或返回结果", failAt)
		}
	}
	for id, want := range map[string]RerankStatus{RerankPassthrough: RerankDisabled, RerankBoundModel: RerankNotConfigured} {
		s, err := r.Build(t.Context(), id, RerankConfig{})
		if err != nil {
			t.Fatal(err)
		}
		verified := 0
		res, err := s.Rank(t.Context(), "制度", fixtureMatches(), 1, func(_ context.Context, hits []governance.SearchMatch) error {
			verified += len(hits)
			return nil
		})
		if err != nil || verified != 1 || res.Status != want || len(res.Matches) != 1 || res.Matches[0].Score != nil {
			t.Fatalf("禁用或未配置模型时仍应复核并返回原排序：%v / %v", res.Status, err)
		}
	}
}

func TestRerankUsageSurvivesPostCallAuthorizationFailure(t *testing.T) {
	r, err := NewRerankRegistry()
	if err != nil {
		t.Fatal(err)
	}
	inputTokens, searchUnits := int64(23), 1.5
	usage := &modelprovider.RerankUsage{InputTokens: &inputTokens, SearchUnits: &searchUnits}
	provider := usageRerankFixture{result: []modelprovider.Reranked{{Index: 1, Score: 0.9}, {Index: 0, Score: 0.1}}, usage: usage}
	strategy, err := r.Build(t.Context(), RerankBoundModel, RerankConfig{Provider: provider, Window: 2, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	checks := 0
	result, err := strategy.Rank(t.Context(), "制度", fixtureMatches(), 2, func(context.Context, []governance.SearchMatch) error {
		checks++
		if checks == 2 {
			return governance.ErrForbidden
		}
		return nil
	})
	if !errors.Is(err, governance.ErrForbidden) || checks != 2 || result.Usage != usage {
		t.Fatalf("发送后撤权不能丢失供应商用量或暴露结果：%+v / %v / checks=%d", result, err, checks)
	}

	engine, err := NewSearchRerankEngine()
	if err != nil {
		t.Fatal(err)
	}
	checks = 0
	searchResult, err := engine.Rank(t.Context(), governance.SearchRerankConfig{Provider: provider, Window: 2, Timeout: time.Second},
		"制度", fixtureMatches(), 2, func(_ context.Context, _ []governance.SearchMatch) error {
			checks++
			if checks == 2 {
				return governance.ErrForbidden
			}
			return nil
		})
	if !errors.Is(err, governance.ErrForbidden) || searchResult.Usage != usage {
		t.Fatalf("应用层错误路径丢失供应商用量：%+v / %v", searchResult, err)
	}
}

func fixtureMatches() []governance.SearchMatch {
	return []governance.SearchMatch{
		{Passage: governance.SearchPassage{ID: "a", Text: "正文a", Revision: 3}, Score: 1},
		{Passage: governance.SearchPassage{ID: "b", Text: "正文b", Revision: 4}, Score: 0.8},
		{Passage: governance.SearchPassage{ID: "c", Text: "正文c", Revision: 1}, Score: 0.6},
	}
}

func TestSearchRerankEngineBoundsUnicodeWithoutTruncatingReturnedEvidence(t *testing.T) {
	engine, err := NewSearchRerankEngine()
	if err != nil {
		t.Fatal(err)
	}
	fused := fixtureMatches()
	fused[0].Passage.Text = strings.Repeat("文", 120)
	provider := rerankFixture(func(_ context.Context, _ string, docs []string, top int) ([]modelprovider.Reranked, error) {
		if top != 2 || docs[0] != strings.Repeat("文", 64) || docs[1] != fused[1].Passage.Text {
			t.Fatal("外发正文未按 Unicode 字符上限截断")
		}
		return []modelprovider.Reranked{{Index: 1, Score: 1}, {Index: 0, Score: 0.5}}, nil
	})
	cfg := governance.SearchRerankConfig{Provider: provider, Timeout: time.Second, Window: 2, MaxChars: 64}
	out, err := engine.Rank(t.Context(), cfg, "重排样例", fused, 2, func(context.Context, []governance.SearchMatch) error { return nil })
	if err != nil || out.Status != governance.SearchRerankApplied || out.Matches[0].Passage.ID != "b" ||
		out.Matches[1].Passage.Text != fused[0].Passage.Text || out.Matches[1].RerankScore == nil {
		t.Fatalf("重排丢失权威正文或排序：%s / %v", out.Status, err)
	}
}
