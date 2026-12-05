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
	return p.RecallWithFilters(ctx, space, seqs, excluded, text, limit, governance.SearchFilters{})
}

// RecallWithFilters 在授权快照内执行 BM25 召回，并把类型化过滤放进 OpenSearch 查询。
func (p *Publisher) RecallWithFilters(ctx context.Context, space string, seqs map[string]int64, excluded []string, text string, limit int, filters governance.SearchFilters) ([]governance.SearchCandidate, error) {
	if !validID(space) || len(seqs) < 1 || len(seqs) > governance.SearchMaxKBs || limit < 1 || limit > governance.SearchMaxHits ||
		strings.TrimSpace(text) == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > governance.SearchMaxQuery {
		return nil, errRecallInput
	}
	// 1. 每个知识库的序号单独绑定，不能用最大序号替代各库的生效范围。
	queryFilters, err := authorizedFilters(space, seqs, excluded)
	if err != nil {
		return nil, err
	}
	queryFilters = append(queryFilters, searchFilterClauses(filters)...)
	// 2. 查询前后确认索引身份；旧目标重建时不得返回新索引候选。
	if err := p.verify(ctx); err != nil {
		return nil, err
	}
	hits, err := p.index.search(ctx, text, limit, queryFilters)
	if err != nil {
		return nil, err
	}
	if err := p.verify(ctx); err != nil {
		return nil, err
	}
	return candidatesFromHits(hits), nil
}

func searchFilterClauses(filters governance.SearchFilters) []any {
	clauses := make([]any, 0, 2+len(filters.Metadata))
	if len(filters.Metadata) > 0 && filters.SchemaVersion > 0 {
		clauses = append(clauses, map[string]any{"term": map[string]any{"metadata_schema_version": filters.SchemaVersion}})
	}
	if len(filters.TagsAny) > 0 {
		clauses = append(clauses, map[string]any{"terms": map[string]any{"tags": filters.TagsAny}})
	}
	if len(filters.DocTypes) > 0 {
		clauses = append(clauses, nestedMetadataClause("doc_type", map[string]any{"terms": map[string]any{"metadata_attributes.value_keyword": filters.DocTypes}}))
	}
	for _, filter := range filters.Metadata {
		clauses = append(clauses, nestedMetadataFilterClause(filter))
	}
	return clauses
}

func nestedMetadataClause(key string, valueClause map[string]any) map[string]any {
	return map[string]any{"nested": map[string]any{"path": "metadata_attributes", "query": map[string]any{"bool": map[string]any{"filter": []any{
		map[string]any{"term": map[string]any{"metadata_attributes.key": key}}, valueClause,
	}}}}}
}

func nestedMetadataFilterClause(filter governance.SearchMetadataFilter) map[string]any {
	filters := []any{map[string]any{"term": map[string]any{"metadata_attributes.key": filter.Key}}}
	field := "metadata_attributes.value_keyword"
	switch filter.Type {
	case governance.MetadataNumber:
		field = "metadata_attributes.value_number"
	case governance.MetadataDate:
		field = "metadata_attributes.value_date"
	case governance.MetadataBoolean:
		field = "metadata_attributes.value_boolean"
	}
	switch filter.Op {
	case "eq":
		filters = append(filters, map[string]any{"term": map[string]any{field: filter.Value}})
	case "in":
		filters = append(filters, map[string]any{"terms": map[string]any{field: filter.Value}})
	case "range":
		rangeValue := map[string]any{}
		if filter.GTE != nil {
			rangeValue["gte"] = filter.GTE
		}
		if filter.LTE != nil {
			rangeValue["lte"] = filter.LTE
		}
		filters = append(filters, map[string]any{"range": map[string]any{field: rangeValue}})
	case "exists":
		return map[string]any{"nested": map[string]any{"path": "metadata_attributes", "query": map[string]any{"term": map[string]any{"metadata_attributes.key": filter.Key}}}}
	}
	return map[string]any{"nested": map[string]any{"path": "metadata_attributes", "query": map[string]any{"bool": map[string]any{"filter": filters}}}}
}

func authorizedFilters(space string, seqs map[string]int64, excluded []string) ([]any, error) {
	return authorizedFiltersWithSearch(space, seqs, excluded, governance.SearchFilters{})
}

func authorizedFiltersWithSearch(space string, seqs map[string]int64, excluded []string, searchFilters governance.SearchFilters) ([]any, error) {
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
	filters = append(filters, searchFilterClauses(searchFilters)...)
	return filters, nil
}

func candidatesFromHits(hits []Hit) []governance.SearchCandidate {
	out := make([]governance.SearchCandidate, 0, len(hits))
	for _, hit := range hits {
		out = append(out, governance.SearchCandidate{ID: hit.ID, Score: hit.Score, Revision: hit.Revision})
	}
	return out
}
