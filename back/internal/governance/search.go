package governance

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"myai-knowledge/internal/ingest"
)

const SearchMaxKBs = 20
const SearchMaxQuery = 1000
const SearchMaxHits = 50
const searchTextLimit = 1200
const maxWithdrawnVersions = 2000

var (
	ErrSearchUnavailable = errors.New("search_unavailable")
	ErrSearchScope       = errors.New("search_scope_unavailable")
	ErrSearchChanged     = errors.New("search_snapshot_changed")
	errNewSearchSnapshot = errors.New("检索期间发布序号变化")
)

type SearchIndex interface {
	// Destination 返回已验证的物理索引名和 UUID，用于对比已发布目标。
	Destination() string
	// Recall 在授权库快照内排除已撤下版本；返回排序候选 ID 和得分，不返回正文。
	Recall(ctx context.Context, space string, seqs map[string]int64, excluded []string, query string, limit int) ([]SearchCandidate, error)
}

// FilteredSearchIndex 是支持标签、文档类型和类型化元数据过滤的可选检索端口。
type FilteredSearchIndex interface {
	RecallWithFilters(context.Context, string, map[string]int64, []string, string, int, SearchFilters) ([]SearchCandidate, error)
}

// VectorSearchIndex 仅接收明确获权的空间、知识库发布序号和排除版本，并返回候选标识。
type VectorSearchIndex interface {
	// Destination 返回向量物理索引身份及 UUID。
	Destination() string
	// ProfileHash 返回当前索引绑定的完整向量 Profile 摘要。
	ProfileHash() string
	// Recall 使用受授权的 Embedding Provider 生成查询向量并检索候选 ID。
	RecallText(context.Context, string, map[string]int64, []string, string, int) ([]SearchCandidate, error)
}

// FilteredVectorSearchIndex 是支持检索过滤的可选向量召回端口。
type FilteredVectorSearchIndex interface {
	RecallTextWithFilters(context.Context, string, map[string]int64, []string, string, int, SearchFilters) ([]SearchCandidate, error)
}

// SearchChannels 是本次请求显式选择的已实现召回通道。
type SearchChannels struct {
	BM25   bool // 是否执行关键词召回。
	Vector bool // 是否执行向量召回。
	Graph  bool // 是否执行图谱证据召回。
}

// SearchMetadataFilter 是已按知识库 Schema 解析过类型的元数据筛选条件。
type SearchMetadataFilter struct {
	Key   string            // 字段键；可为内置字段或当前知识库自定义字段。
	Type  MetadataFieldType // 服务端根据 Schema 补全的字段类型。
	Op    string            // eq、in、range 或 exists。
	Value any               // eq/in 的值；不记录日志。
	GTE   any               // range 的下界；不记录日志。
	LTE   any               // range 的上界；不记录日志。
}

// SearchFilters 描述检索前置过滤；过滤条件不扩大知识库授权范围。
type SearchFilters struct {
	TagsAny       []string               // 文档至少包含其中一个标签。
	DocTypes      []string               // 内置 doc_type 至少匹配其中一个值。
	Metadata      []SearchMetadataFilter // 多条元数据条件按 AND 组合。
	SchemaVersion int                    // 服务端从授权知识库 Schema 读取的版本；不由客户端提交。
}

type SearchCandidate struct {
	ID       string  // 索引返回的切片 UUID，不用于授权。
	Score    float64 // 关键词 BM25 原始相关度。
	Revision int     // 索引修订号；历史未标注的原始版本为 0。
}

type SearchPassage struct {
	ID           string              // PostgreSQL 切片 UUID。
	KB           string              // 权威知识库 UUID。
	Document     string              // 归属文档 UUID。
	Version      string              // 当前生效的文档版本 UUID。
	Number       int                 // 文档内版本号。
	PublishedSeq int64               // 当前来源版本的发布序号，恢复后更新。
	Title        string              // 文档展示标题。
	Format       string              // 解析原件格式，用于来源展示。
	Text         string              // PostgreSQL 权威切片正文，而非索引文本。
	Revision     int                 // 当前权威正文的修订号。
	Source       ingest.Source       // 首个原文位置及标题路径。
	Spans        []ingest.SourceSpan // 版本内来源 IR 区间。
	Tags         []string            // 文档标签，仅供权威过滤复核，不直接序列化到响应。
	Builtin      map[string]any      // 文档内置元数据，仅供权威过滤复核。
	Metadata     map[string]any      // 文档自定义元数据，仅供权威过滤复核。
}

type SearchMatch struct {
	Passage     SearchPassage // 已核权并受响应大小限制的片段。
	Score       float64       // 排序策略定义的分数；融合时为 RRF 分数。
	BM25Rank    int           // BM25 内部名次；未参加该通道时为 0。
	BM25Score   float64       // BM25 原始分；未参加该通道时为 0。
	VectorRank  int           // 向量通道内部名次；未参加该通道时为 0。
	VectorScore float64       // 向量通道原始分；未参加该通道时为 0。
	GraphRank   int           // 图谱召回名次；未参加该通道时为 0。
	GraphScore  float64       // 图谱通道的候选原始分。
	RerankScore *float64      // 外部重排分，用于诊断，不覆盖融合分。
}

// SearchFusion 只对已经按授权快照及修订号复核的候选排序。
type SearchFusion interface {
	// Fuse 输入各通道的有序命中和返回上限，输出合并、去重后的权威命中。
	Fuse(channels [][]SearchMatch, limit int) []SearchMatch
}

type SearchResult struct {
	Matches        []SearchMatch      // 按融合策略返回的权威结果，允许为空。
	BM25Results    []SearchMatch      // 通过权威复核的 BM25 原始排序结果。
	VectorResults  []SearchMatch      // 通过权威复核的向量原始排序结果。
	GraphResults   []SearchMatch      // 通过权威复核的图谱原始候选。
	Sequences      map[string]int64   // 本次最终使用的授权库发布序号，含未发布的零序号。
	Recalled       int                // 最终这一轮索引候选数，不包含首轮过期快照。
	BM25Recalled   int                // BM25 通道候选数。
	VectorRecalled int                // 向量通道候选数。
	GraphRecalled  int                // 图谱通道证据候选数。
	GraphDegraded  string             // 图谱通道失败或预算截断的脱敏状态，正常时为空。
	AfterFusion    int                // 权威状态/修订过滤后由融合策略返回的命中数。
	Truncated      bool               // 有切片正文因响应上限被截断。
	Retried        bool               // 曾因发布序号变化重查。
	RecallTime     time.Duration      // 累计索引调用耗时。
	BM25Time       time.Duration      // BM25 通道累计调用耗时。
	VectorTime     time.Duration      // 向量通道累计 Embedding 与召回耗时。
	GraphTime      time.Duration      // 图谱词典匹配和有界召回耗时。
	HydrateTime    time.Duration      // 累计第二阶段授权及正文读取耗时。
	RerankTime     time.Duration      // 单次受控重排及复核耗时。
	RerankStatus   SearchRerankStatus // 重排公开状态。
}

type SearchService struct {
	Auth           *Service                             // 共享治理会话及知识库授权策略。
	Index          SearchIndex                          // 已绑定的 BM25 索引，不可信为权限或原文来源。
	Vector         VectorSearchIndex                    // 明确配置的部署级向量绑定，可选。
	VectorFactory  VectorSearchFactory                  // 打开每库活动向量索引的工厂，可选。
	Graph          GraphSearchIndex                     // 可选的 Neo4j 关系证据通道。
	Fusion         SearchFusion                         // 对核权后的向量分组及各通道名次执行融合。
	Reranker       SearchReranker                       // 选择单库模型绑定时可用的重排策略。
	ObserveSuccess func(context.Context, time.Duration) // 可选运行统计，只接收成功检索的服务端耗时。
}

// Search 使用会话、空间、显式库 UUID 列表与查询文本查找最多 top 条片段。
// 返回权威正文及诊断；授权变化整次拒绝，发布切换最多重查一次，依赖错误可重试。
func (s *SearchService) Search(ctx context.Context, secret, space string, ids []string, query string, top int) (SearchResult, error) {
	return s.SearchWithChannels(ctx, secret, space, ids, query, top, SearchChannels{BM25: true})
}

// SearchWithChannels 在一个授权快照内召回所选通道，经权威回查和修订校验后执行融合。
func (s *SearchService) SearchWithChannels(ctx context.Context, secret, space string, ids []string, query string, top int, channels SearchChannels) (SearchResult, error) {
	return s.SearchWithFilters(ctx, secret, space, ids, query, top, channels, SearchFilters{})
}

// SearchWithFilters 在一个授权快照内召回所选通道，经类型化过滤、权威回查和修订校验后执行融合。
// 入参 filters 只能表达当前知识库 Schema 允许的字段；过滤值不写入日志或错误响应。
func (s *SearchService) SearchWithFilters(ctx context.Context, secret, space string, ids []string, query string, top int, channels SearchChannels, filters SearchFilters) (SearchResult, error) {
	return s.searchWithOptions(ctx, secret, space, ids, query, top, channels, filters, false, "")
}

// SearchWithRerank 对单库检索的融合结果按当前授权执行可选重排。
// 入参另外包括请求 UUID 供模型调用审计。返回结果和可公开的重排状态。
func (s *SearchService) SearchWithRerank(ctx context.Context, secret, space string, ids []string, query string, top int, channels SearchChannels, filters SearchFilters, requestID string) (SearchResult, error) {
	if !kbUUID(requestID) {
		return SearchResult{}, ErrValidation
	}
	return s.searchWithOptions(ctx, secret, space, ids, query, top, channels, filters, true, requestID)
}

func (s *SearchService) searchWithOptions(ctx context.Context, secret, space string, ids []string, query string, top int, channels SearchChannels, filters SearchFilters, rerank bool, requestID string) (SearchResult, error) {
	overallStarted := time.Now()
	result := SearchResult{Matches: []SearchMatch{}, BM25Results: []SearchMatch{}, VectorResults: []SearchMatch{}, GraphResults: []SearchMatch{}}
	if s.Fusion == nil || (!channels.BM25 && !channels.Vector && !channels.Graph) || (channels.BM25 && s.Index == nil) || (channels.Vector && s.Vector == nil && s.VectorFactory == nil) || (channels.Graph && s.Graph == nil) {
		return result, ErrSearchUnavailable
	}
	query = strings.TrimSpace(query)
	if !kbUUID(space) || len(ids) < 1 || len(ids) > SearchMaxKBs || query == "" || !kbText(query, SearchMaxQuery) || top < 1 || top > SearchMaxHits {
		return result, ErrValidation
	}
	ids = append([]string(nil), ids...)
	seen := make(map[string]bool, len(ids))
	for i, id := range ids {
		ids[i] = strings.ToLower(id)
		if !kbUUID(id) || seen[ids[i]] {
			return result, ErrValidation
		}
		seen[ids[i]] = true
	}
	space = strings.ToLower(space)
	for round := 0; round < 2; round++ {
		// 1. 在索引调用前收齐所有库的授权快照；任一库不可读则整次拒绝。
		var before searchScopeSnapshot
		var excluded []string
		var rank rerankSelection
		err := s.Auth.kbRead(ctx, secret, space, func(r KBReader, actor User, m Membership) (err error) {
			before, err = s.searchScopes(ctx, r, space, actor.ID, m.Role, ids, channels, filters)
			if err == nil {
				excluded, err = readWithdrawalFilter(ctx, r, space, before.sequences)
			}
			if err == nil {
				rank, err = s.prepareSearchRerank(ctx, r, space, ids, rerank)
			}
			return err
		})
		if err != nil {
			return result, err
		}
		published := make(map[string]int64, len(before.sequences))
		for id, seq := range before.sequences {
			if seq > 0 {
				published[id] = seq
			}
		}
		// 2. 数据库事务已经结束；仅给索引授权范围，不取索引正文。
		recallLimit := min(SearchMaxHits, max(top*2, rank.settings.CandidateLimit))
		var candidates []searchRecallGroup
		if len(published) > 0 && channels.BM25 {
			started := time.Now()
			var bm25 []SearchCandidate
			if !searchFiltersEmpty(before.filters) {
				filtered, ok := s.Index.(FilteredSearchIndex)
				if !ok {
					return result, ErrSearchUnavailable
				}
				bm25, err = filtered.RecallWithFilters(ctx, space, published, excluded, query, recallLimit, before.filters)
			} else {
				bm25, err = s.Index.Recall(ctx, space, published, excluded, query, recallLimit)
			}
			result.BM25Time += time.Since(started)
			candidates = append(candidates, searchRecallGroup{scope: published, hits: bm25})
		}
		if err == nil && len(published) > 0 && channels.Vector {
			var groups []searchRecallGroup
			var elapsed time.Duration
			groups, elapsed, err = s.searchVectorGroups(ctx, secret, space, query, ids, excluded, before, published, recallLimit)
			result.VectorTime += elapsed
			candidates = append(candidates, groups...)
		}
		var graphCandidates []GraphEvidenceCandidate
		result.GraphDegraded = ""
		if err == nil && channels.Graph && len(published) > 0 {
			started := time.Now()
			rows, truncated, graphErr := s.Graph.FindGraph(ctx, GraphQuery{Space: space, Scopes: before.graph, Text: query, Limit: recallLimit})
			result.GraphTime += time.Since(started)
			if graphErr != nil || len(rows) > recallLimit {
				if !channels.BM25 && !channels.Vector {
					return result, ErrSearchUnavailable
				}
				result.GraphDegraded = "graph_unavailable"
			} else {
				graphCandidates = rows
				if truncated {
					result.GraphDegraded = "graph_budget_reached"
				}
			}
		}
		result.RecallTime = result.BM25Time + result.VectorTime + result.GraphTime
		if errors.Is(err, errNewSearchSnapshot) {
			if round == 0 {
				result.Retried = true
				continue
			}
			return result, ErrSearchChanged
		}
		if errors.Is(err, ErrUnauthenticated) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) {
			return result, err
		}
		if err != nil {
			return result, fmt.Errorf("%w: %T", ErrSearchUnavailable, err)
		}
		candidateIDs := make([]string, 0, len(candidates)*top)
		seenCandidates := make(map[string]bool)
		for _, group := range candidates {
			if len(group.hits) > recallLimit {
				return result, ErrSearchUnavailable
			}
			for _, candidate := range group.hits {
				if !kbUUID(candidate.ID) || candidate.ID != strings.ToLower(candidate.ID) || math.IsNaN(candidate.Score) || math.IsInf(candidate.Score, 0) {
					return result, ErrSearchUnavailable
				}
				if !seenCandidates[candidate.ID] {
					candidateIDs = append(candidateIDs, candidate.ID)
					seenCandidates[candidate.ID] = true
				}
			}
		}
		for _, id := range graphCandidateIDs(graphCandidates) {
			if !seenCandidates[id] {
				candidateIDs = append(candidateIDs, id)
			}
		}
		// 3. 使用新事务复核会话、授权、发布范围，按同一快照批量回查真实正文。
		started := time.Now()
		var passages map[string]SearchPassage
		var caller string
		err = s.Auth.kbRead(ctx, secret, space, func(r KBReader, actor User, m Membership) error {
			after, err := s.searchScopes(ctx, r, space, actor.ID, m.Role, ids, channels, filters)
			if err != nil {
				return err
			}
			if !before.matches(after) {
				return errNewSearchSnapshot
			}
			withdrawals, err := readWithdrawalFilter(ctx, r, space, after.sequences)
			if err != nil {
				return err
			}
			if !slices.Equal(excluded, withdrawals) {
				return errNewSearchSnapshot
			}
			if len(candidateIDs) == 0 {
				return nil
			}
			passages, err = r.SearchPassages(ctx, space, ids, candidateIDs)
			if err == nil && !searchFiltersEmpty(after.filters) {
				for id, passage := range passages {
					if !MatchesSearchFilters(after.filters, passage.Tags, passage.Builtin, passage.Metadata) {
						delete(passages, id)
					}
				}
			}
			caller = actor.ID
			return err
		})
		result.HydrateTime += time.Since(started)
		if errors.Is(err, errNewSearchSnapshot) {
			if round == 0 {
				result.Retried = true
				continue
			}
			return result, ErrSearchChanged
		}
		if err != nil {
			return result, err
		}
		// 4. 仅使用权威库返回的候选；被丢弃的 ID 不参与响应或诊断排名。
		result.Sequences = before.sequences
		var ranked, rankedVectors [][]SearchMatch
		for _, group := range candidates {
			matches := make([]SearchMatch, 0, len(group.hits))
			for rank, candidate := range group.hits {
				passage, ok := passages[candidate.ID]
				if !ok || group.scope[passage.KB] == 0 || max(1, candidate.Revision) != passage.Revision {
					continue
				}
				passage.Text, result.Truncated = boundedSearchText(passage.Text, result.Truncated)
				match := SearchMatch{Passage: passage, Score: candidate.Score}
				if group.vector {
					match.VectorRank, match.VectorScore = rank+1, candidate.Score
				} else {
					match.BM25Rank, match.BM25Score = rank+1, candidate.Score
				}
				matches = append(matches, match)
			}
			result.Recalled += len(group.hits)
			if group.vector {
				result.VectorRecalled += len(group.hits)
				rankedVectors = append(rankedVectors, matches)
			} else {
				result.BM25Recalled = len(group.hits)
				result.BM25Results = slices.Clone(matches)
				ranked = append(ranked, matches)
			}
		}
		if len(rankedVectors) > 0 {
			// 4.1 多向量组先各自排名再融合，原始分数不跨 Profile 比较。
			vectors := rankedVectors[0]
			if len(rankedVectors) > 1 {
				vectors = s.Fusion.Fuse(rankedVectors, recallLimit)
				for i := range vectors {
					vectors[i].VectorRank = i + 1
				}
			}
			result.VectorResults = slices.Clone(vectors)
			ranked = append(ranked, vectors)
		}
		if len(graphCandidates) > 0 {
			// 4.2 图谱证据须匹配当前来源修订、发布序号和抽取设置，之后才能参与融合或重排。
			seen := make(map[string]bool, len(graphCandidates))
			for _, row := range graphCandidates {
				passage, ok := verifiedGraphPassage(before.graph, passages, row)
				if !ok || seen[passage.ID] {
					continue
				}
				seen[passage.ID] = true
				passage.Text, result.Truncated = boundedSearchText(passage.Text, result.Truncated)
				score := float64(row.SeedMatches)
				result.GraphResults = append(result.GraphResults, SearchMatch{Passage: passage, Score: score, GraphRank: len(result.GraphResults) + 1, GraphScore: score})
			}
			result.GraphRecalled = len(graphCandidates)
			result.Recalled += len(graphCandidates)
			if len(result.GraphResults) > 0 {
				ranked = append(ranked, result.GraphResults)
			}
		}
		window := top
		if rank.settings.Binding != nil {
			window = min(SearchMaxHits, max(top, rank.settings.CandidateLimit))
		}
		fused := s.Fusion.Fuse(ranked, window)
		result.AfterFusion = len(fused)
		snapshot := searchRerankSnapshot{caller: caller, space: space, ids: ids, channels: channels, filterInput: filters,
			scope: before, withdrawn: excluded}
		started = time.Now()
		rankedSearch, err := s.rankSearch(ctx, secret, requestID, query, top, snapshot, rank, fused)
		if errors.Is(err, errNewSearchSnapshot) {
			return result, ErrSearchChanged
		}
		if err != nil {
			return result, err
		}
		result.Matches, result.RerankStatus = rankedSearch.Matches, rankedSearch.Status
		if result.RerankStatus == "" {
			result.RerankStatus = SearchRerankDisabled
			if rerank {
				result.RerankStatus = SearchRerankSkipped
			}
		}
		if rank.settings.Binding != nil && len(fused) > 0 {
			result.RerankTime = time.Since(started)
		}
		// 5. 最终结果通过核权后计入一次成功检索，内部重试不另外计数。
		if s.ObserveSuccess != nil {
			s.ObserveSuccess(ctx, time.Since(overallStarted))
		}
		return result, nil
	}
	return result, ErrSearchChanged
}

func readWithdrawalFilter(ctx context.Context, r KBReader, space string, seqs map[string]int64) ([]string, error) {
	kbs := make([]string, 0, len(seqs))
	for id, seq := range seqs {
		if seq > 0 {
			kbs = append(kbs, id)
		}
	}
	if len(kbs) == 0 {
		return nil, nil
	}
	ids, err := r.WithdrawnVersions(ctx, space, kbs, maxWithdrawnVersions+1)
	if err != nil {
		return nil, err
	}
	if len(ids) > maxWithdrawnVersions {
		return nil, ErrSearchUnavailable
	}
	return ids, nil
}

// searchScopes 先校验所有库可读，再检查所选通道和已发布索引的物理身份。
func (s *SearchService) searchScopes(ctx context.Context, r KBReader, space, user, role string, ids []string, channels SearchChannels, filters SearchFilters) (searchScopeSnapshot, error) {
	// 1. 全部库通过内容权限后才验证过滤和通道，避免暴露无权库的配置。
	kbs := make([]KnowledgeBase, 0, len(ids))
	for _, id := range ids {
		kb, err := scopedKB(ctx, r, space, id, user, role, false)
		if err != nil {
			return searchScopeSnapshot{}, err
		}
		kbs = append(kbs, kb)
	}
	normalized, err := normalizeSearchFilters(ctx, r, kbs, filters)
	if err != nil {
		return searchScopeSnapshot{}, err
	}
	snapshot := searchScopeSnapshot{sequences: make(map[string]int64, len(kbs)), filters: normalized}
	if channels.Vector {
		snapshot.vectors = make(map[string]vectorSearchBinding, len(kbs))
	}
	// 2. 按请求所选通道验证就绪状态。空库尚未绑定物理索引，按零序号参与但不会召回。
	for _, kb := range kbs {
		if kb.Status != Active || (channels.BM25 && !kb.Channels.BM25) ||
			(channels.Vector && (!kb.Channels.Vector || kb.VectorProfileHash == "")) {
			return searchScopeSnapshot{}, ErrSearchScope
		}
		if channels.BM25 && kb.PublishedSeq > 0 && kb.PublicationTarget != s.Index.Destination() {
			return searchScopeSnapshot{}, ErrSearchUnavailable
		}
		if channels.Vector {
			binding, err := s.vectorSearchBinding(ctx, r, kb)
			if err != nil {
				return searchScopeSnapshot{}, err
			}
			snapshot.vectors[kb.ID] = binding
		}
		if channels.Graph {
			graph, err := r.KBGraphSettings(ctx, DocumentScope{Space: space, KB: kb.ID})
			if err != nil {
				return searchScopeSnapshot{}, err
			}
			if !graph.Enabled {
				return searchScopeSnapshot{}, ErrSearchScope
			}
			if snapshot.graph == nil {
				snapshot.graph = make(map[string]GraphSearchScope, len(kbs))
			}
			snapshot.graph[kb.ID] = GraphSearchScope{Sequence: kb.PublishedSeq, Settings: graph.Version}
		}
		snapshot.sequences[kb.ID] = kb.PublishedSeq
	}
	return snapshot, nil
}

func boundedSearchText(text string, wasTruncated bool) (string, bool) {
	count := 0
	for index := range text {
		if count == searchTextLimit {
			return text[:index], true
		}
		count++
	}
	return text, wasTruncated
}

func searchFiltersEmpty(filters SearchFilters) bool {
	return len(filters.TagsAny) == 0 && len(filters.DocTypes) == 0 && len(filters.Metadata) == 0
}

func normalizeSearchFilters(ctx context.Context, reader KBReader, kbs []KnowledgeBase, input SearchFilters) (SearchFilters, error) {
	if len(input.TagsAny) > 30 || len(input.DocTypes) > 30 || len(input.Metadata) > 20 || (len(input.Metadata) > 0 && len(kbs) != 1) {
		return SearchFilters{}, ErrValidation
	}
	out := SearchFilters{TagsAny: slices.Clone(input.TagsAny), DocTypes: slices.Clone(input.DocTypes)}
	for _, values := range [][]string{out.TagsAny, out.DocTypes} {
		for _, value := range values {
			if strings.TrimSpace(value) == "" || !utf8.ValidString(value) || utf8.RuneCountInString(value) > 64 {
				return SearchFilters{}, ErrValidation
			}
		}
	}
	if len(input.Metadata) == 0 {
		return out, nil
	}
	schema, err := reader.MetadataSchema(ctx, kbs[0].SpaceID, kbs[0].ID)
	if err != nil {
		return SearchFilters{}, err
	}
	out.SchemaVersion = schema.Version
	definitions, builtinTypes := searchMetadataDefinitions(schema)
	out.Metadata = make([]SearchMetadataFilter, 0, len(input.Metadata))
	for _, filter := range input.Metadata {
		filter.Key = strings.TrimSpace(filter.Key)
		if field, ok := definitions[filter.Key]; ok {
			if !field.Filterable {
				return SearchFilters{}, ErrValidation
			}
			filter.Type = field.Type
		} else {
			filter.Type = builtinTypes[filter.Key]
		}
		if filter.Type == "" || !validateSearchMetadataFilter(filter) {
			return SearchFilters{}, ErrValidation
		}
		out.Metadata = append(out.Metadata, filter)
	}
	return out, nil
}

// searchMetadataDefinitions 合并可过滤自定义字段与固定内置字段，避免依赖 Schema 响应中附带的展示副本。
func searchMetadataDefinitions(schema MetadataSchema) (map[string]MetadataField, map[string]MetadataFieldType) {
	// 1. 先读取知识库当前自定义定义；内置键在 Schema 写入时已被保留键校验拒绝。
	custom := make(map[string]MetadataField, len(schema.Fields))
	for _, field := range schema.Fields {
		custom[field.Key] = field
	}
	// 2. 内置筛选类型由服务端常量提供，PG 未创建 Schema 行时也保持可筛选。
	builtin := make(map[string]MetadataFieldType, len(builtinMetadataDefinitions))
	for _, field := range builtinMetadataDefinitions {
		builtin[field.Key] = field.Type
	}
	return custom, builtin
}

func validateSearchMetadataFilter(filter SearchMetadataFilter) bool {
	switch filter.Op {
	case "exists":
		return filter.Value == nil && filter.GTE == nil && filter.LTE == nil
	case "eq":
		return validSearchValue(filter.Type, filter.Value)
	case "in":
		values, ok := filter.Value.([]any)
		if !ok || filter.Type != MetadataKeyword || len(values) == 0 || len(values) > 50 {
			return false
		}
		for _, value := range values {
			if !validSearchValue(filter.Type, value) {
				return false
			}
		}
		return true
	case "range":
		if filter.Type != MetadataNumber && filter.Type != MetadataDate {
			return false
		}
		return (filter.GTE != nil || filter.LTE != nil) && (filter.GTE == nil || validSearchValue(filter.Type, filter.GTE)) && (filter.LTE == nil || validSearchValue(filter.Type, filter.LTE))
	default:
		return false
	}
}

func validSearchValue(fieldType MetadataFieldType, value any) bool {
	switch fieldType {
	case MetadataKeyword:
		text, ok := value.(string)
		return ok && strings.TrimSpace(text) != "" && utf8.ValidString(text) && utf8.RuneCountInString(text) <= MaxMetadataValueLength
	case MetadataNumber:
		number, ok := metadataNumber(value)
		return ok && !math.IsNaN(number) && !math.IsInf(number, 0)
	case MetadataDate:
		text, ok := value.(string)
		if !ok {
			return false
		}
		_, err := time.Parse("2006-01-02", text)
		return err == nil
	case MetadataBoolean:
		_, ok := value.(bool)
		return ok
	default:
		return false
	}
}

// MatchesSearchFilters 在 PostgreSQL 权威回查后执行第二次过滤，防止旧索引误返回已不匹配文档。
func MatchesSearchFilters(filters SearchFilters, tags []string, builtin, custom map[string]any) bool {
	if len(filters.TagsAny) > 0 && !slices.ContainsFunc(filters.TagsAny, func(want string) bool { return slices.Contains(tags, want) }) {
		return false
	}
	if len(filters.DocTypes) > 0 {
		docType, _ := builtin["doc_type"].(string)
		if !slices.Contains(filters.DocTypes, docType) {
			return false
		}
	}
	for _, filter := range filters.Metadata {
		value, exists := builtin[filter.Key]
		if !exists {
			value, exists = custom[filter.Key]
		}
		if !matchesMetadataFilter(filter, value, exists) {
			return false
		}
	}
	return true
}

func matchesMetadataFilter(filter SearchMetadataFilter, value any, exists bool) bool {
	if filter.Op == "exists" {
		return exists && value != nil
	}
	if !exists || value == nil {
		return false
	}
	switch filter.Op {
	case "eq":
		return reflect.DeepEqual(value, filter.Value)
	case "in":
		for _, item := range filter.Value.([]any) {
			if reflect.DeepEqual(value, item) {
				return true
			}
		}
		return false
	case "range":
		if filter.Type == MetadataDate {
			actual, _ := value.(string)
			if filter.GTE != nil && actual < filter.GTE.(string) {
				return false
			}
			if filter.LTE != nil && actual > filter.LTE.(string) {
				return false
			}
			return true
		}
		actual, ok := metadataNumber(value)
		if !ok {
			return false
		}
		if filter.GTE != nil {
			n, _ := metadataNumber(filter.GTE)
			if actual < n {
				return false
			}
		}
		if filter.LTE != nil {
			n, _ := metadataNumber(filter.LTE)
			if actual > n {
				return false
			}
		}
		return true
	default:
		return false
	}
}
