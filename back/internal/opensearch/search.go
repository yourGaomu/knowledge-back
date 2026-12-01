package opensearch

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/registry"
)

var errRecallInput = errors.New("正式检索参数或授权快照无效")

// ClassifyRecall 将输入错误与依赖错误区分，禁止指标包含错误详情。
func ClassifyRecall(err error) registry.Outcome {
	if errors.Is(err, errRecallInput) {
		return registry.Invalid
	}
	return registry.Failed
}

// Recall 在发布器绑定的物理索引查询同空间的授权库快照。
// 入参 seqs 仅包含正序号，返回统一 BM25 排序；索引错代或分片异常时返回失败。
func (p *Publisher) Recall(ctx context.Context, space string, seqs map[string]int64, excluded []string, text string, limit int) ([]governance.SearchCandidate, error) {
	if !validID(space) || len(seqs) < 1 || len(seqs) > governance.SearchMaxKBs || limit < 1 || limit > governance.SearchMaxHits ||
		strings.TrimSpace(text) == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > governance.SearchMaxQuery {
		return nil, errRecallInput
	}
	// 1. 每个知识库的序号单独绑定，不能用最大序号替代各库的生效范围。
	filters, err := authorizedFilters(space, seqs, excluded)
	if err != nil {
		return nil, err
	}
	// 2. 查询前后确认索引身份；旧目标重建时不得返回新索引候选。
	if err := p.verify(ctx); err != nil {
		return nil, err
	}
	hits, err := p.index.search(ctx, text, limit, filters)
	if err != nil {
		return nil, err
	}
	if err := p.verify(ctx); err != nil {
		return nil, err
	}
	return candidatesFromHits(hits), nil
}

func authorizedFilters(space string, seqs map[string]int64, excluded []string) ([]any, error) {
	if !validID(space) || len(seqs) < 1 || len(seqs) > governance.SearchMaxKBs || len(excluded) > 2000 {
		return nil, errRecallInput
	}
	scopes := make([]any, 0, len(seqs))
	for _, id := range slices.Sorted(maps.Keys(seqs)) {
		if !validID(id) || seqs[id] < 1 {
			return nil, errRecallInput
		}
		scopes = append(scopes, map[string]any{"bool": map[string]any{"filter": kbSnapshotFilter(id, seqs[id])}})
	}
	filters := []any{map[string]any{"term": map[string]string{"space_id": space}}, map[string]any{"bool": map[string]any{"minimum_should_match": 1, "should": scopes}}}
	if len(excluded) > 0 {
		for _, id := range excluded {
			if !validID(id) {
				return nil, errRecallInput
			}
		}
		filters = append(filters, map[string]any{"bool": map[string]any{"must_not": map[string]any{"terms": map[string][]string{"version_id": excluded}}}})
	}
	return filters, nil
}

func candidatesFromHits(hits []Hit) []governance.SearchCandidate {
	out := make([]governance.SearchCandidate, 0, len(hits))
	for _, hit := range hits {
		out = append(out, governance.SearchCandidate{ID: hit.ID, Score: hit.Score, Revision: hit.Revision})
	}
	return out
}
