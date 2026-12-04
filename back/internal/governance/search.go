package governance

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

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

// VectorSearchIndex 仅接收明确获权的空间、知识库发布序号和排除版本，并返回候选标识。
type VectorSearchIndex interface {
	// Destination 返回向量物理索引身份及 UUID。
	Destination() string
	// ProfileHash 返回当前索引绑定的完整向量 Profile 摘要。
	ProfileHash() string
	// Recall 使用受授权的 Embedding Provider 生成查询向量并检索候选 ID。
	RecallText(context.Context, string, map[string]int64, []string, string, int) ([]SearchCandidate, error)
}

// SearchChannels 是本次请求显式选择的已实现召回通道。
type SearchChannels struct {
	BM25   bool // 是否执行关键词召回。
	Vector bool // 是否执行向量召回。
}

type SearchCandidate struct {
	ID       string  // 索引返回的切片 UUID，不用于授权。
	Score    float64 // 关键词 BM25 原始相关度。
	Revision int     // 索引修订号；历史未标注的原始版本为 0。
}

type SearchPassage struct {
	ID       string              // PostgreSQL 切片 UUID。
	KB       string              // 权威知识库 UUID。
	Document string              // 归属文档 UUID。
	Version  string              // 当前生效的文档版本 UUID。
	Number   int                 // 文档内版本号。
	Title    string              // 文档展示标题。
	Format   string              // 解析原件格式，用于来源展示。
	Text     string              // PostgreSQL 权威切片正文，而非索引文本。
	Revision int                 // 当前权威正文的修订号。
	Source   ingest.Source       // 首个原文位置及标题路径。
	Spans    []ingest.SourceSpan // 版本内来源 IR 区间。
}

type SearchMatch struct {
	Passage     SearchPassage // 已核权并受响应大小限制的片段。
	Score       float64       // 排序策略定义的分数；融合时为 RRF 分数。
	BM25Rank    int           // BM25 内部名次；未参加该通道时为 0。
	BM25Score   float64       // BM25 原始分；未参加该通道时为 0。
	VectorRank  int           // 向量通道内部名次；未参加该通道时为 0。
	VectorScore float64       // 向量通道原始分；未参加该通道时为 0。
}

// SearchFusion 只对已经按授权快照及修订号复核的候选排序。
type SearchFusion interface {
	// Fuse 输入各通道的有序命中和返回上限，输出合并、去重后的权威命中。
	Fuse(channels [][]SearchMatch, limit int) []SearchMatch
}

type SearchResult struct {
	Matches        []SearchMatch    // 按融合策略返回的权威结果，允许为空。
	BM25Results    []SearchMatch    // 通过权威复核的 BM25 原始排序结果。
	VectorResults  []SearchMatch    // 通过权威复核的向量原始排序结果。
	Sequences      map[string]int64 // 本次最终使用的授权库发布序号，含未发布的零序号。
	Recalled       int              // 最终这一轮索引候选数，不包含首轮过期快照。
	BM25Recalled   int              // BM25 通道候选数。
	VectorRecalled int              // 向量通道候选数。
	AfterFusion    int              // 权威状态/修订过滤后由融合策略返回的命中数。
	Truncated      bool             // 有切片正文因响应上限被截断。
	Retried        bool             // 曾因发布序号变化重查。
	RecallTime     time.Duration    // 累计索引调用耗时。
	BM25Time       time.Duration    // BM25 通道累计调用耗时。
	VectorTime     time.Duration    // 向量通道累计 Embedding 与召回耗时。
	HydrateTime    time.Duration    // 累计第二阶段授权及正文读取耗时。
}

type SearchService struct {
	Auth   *Service          // 共享治理会话及知识库授权策略。
	Index  SearchIndex       // 已绑定的 BM25 索引，不可信为权限或原文来源。
	Vector VectorSearchIndex // 已绑定的完整向量 Profile 索引；未装配时为空。
	Fusion SearchFusion      // 启动时解析的排序策略；正式入口仍只允许单通道。
}

// Search 使用会话、空间、显式库 UUID 列表与查询文本查找最多 top 条片段。
// 返回权威正文及诊断；授权变化整次拒绝，发布切换最多重查一次，依赖错误可重试。
func (s *SearchService) Search(ctx context.Context, secret, space string, ids []string, query string, top int) (SearchResult, error) {
	return s.SearchWithChannels(ctx, secret, space, ids, query, top, SearchChannels{BM25: true})
}

// SearchWithChannels 在一个授权快照内并行召回所选通道，经权威回查和修订校验后执行融合。
func (s *SearchService) SearchWithChannels(ctx context.Context, secret, space string, ids []string, query string, top int, channels SearchChannels) (SearchResult, error) {
	result := SearchResult{Matches: []SearchMatch{}, BM25Results: []SearchMatch{}, VectorResults: []SearchMatch{}}
	if s.Fusion == nil || (!channels.BM25 && !channels.Vector) || (channels.BM25 && s.Index == nil) || (channels.Vector && s.Vector == nil) {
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
		var before map[string]int64
		var excluded []string
		err := s.Auth.kbRead(ctx, secret, space, func(r KBReader, actor User, m Membership) (err error) {
			before, err = s.searchScopes(ctx, r, space, actor.ID, m.Role, ids, channels)
			if err == nil {
				excluded, err = readWithdrawalFilter(ctx, r, space, before)
			}
			return err
		})
		if err != nil {
			return result, err
		}
		published := make(map[string]int64, len(before))
		for id, seq := range before {
			if seq > 0 {
				published[id] = seq
			}
		}
		// 2. 数据库事务已经结束；仅给索引授权范围，不取索引正文。
		var candidates [][]SearchCandidate
		if len(published) > 0 && channels.BM25 {
			started := time.Now()
			var bm25 []SearchCandidate
			bm25, err = s.Index.Recall(ctx, space, published, excluded, query, min(SearchMaxHits, top*2))
			result.BM25Time += time.Since(started)
			candidates = append(candidates, bm25)
		}
		if err == nil && len(published) > 0 && channels.Vector {
			started := time.Now()
			var vector []SearchCandidate
			vector, err = s.Vector.RecallText(ctx, space, published, excluded, query, min(SearchMaxHits, top*2))
			result.VectorTime += time.Since(started)
			candidates = append(candidates, vector)
		}
		result.RecallTime = result.BM25Time + result.VectorTime
		if err != nil {
			return result, fmt.Errorf("%w: %T", ErrSearchUnavailable, err)
		}
		candidateIDs := make([]string, 0, len(candidates)*top)
		seenCandidates := make(map[string]bool)
		for _, channelHits := range candidates {
			if len(channelHits) > min(SearchMaxHits, top*2) {
				return result, ErrSearchUnavailable
			}
			for _, candidate := range channelHits {
				if !kbUUID(candidate.ID) || candidate.ID != strings.ToLower(candidate.ID) || math.IsNaN(candidate.Score) || math.IsInf(candidate.Score, 0) {
					return result, ErrSearchUnavailable
				}
				if !seenCandidates[candidate.ID] {
					candidateIDs = append(candidateIDs, candidate.ID)
					seenCandidates[candidate.ID] = true
				}
			}
		}
		// 3. 使用新事务复核会话、授权、发布范围，按同一快照批量回查真实正文。
		started := time.Now()
		var passages map[string]SearchPassage
		err = s.Auth.kbRead(ctx, secret, space, func(r KBReader, actor User, m Membership) error {
			after, err := s.searchScopes(ctx, r, space, actor.ID, m.Role, ids, channels)
			if err != nil {
				return err
			}
			if !maps.Equal(before, after) {
				return errNewSearchSnapshot
			}
			withdrawals, err := readWithdrawalFilter(ctx, r, space, after)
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
		result.Sequences = before
		var ranked [][]SearchMatch
		for channelIndex, channelHits := range candidates {
			matches := make([]SearchMatch, 0, len(channelHits))
			for rank, candidate := range channelHits {
				passage, ok := passages[candidate.ID]
				if !ok || max(1, candidate.Revision) != passage.Revision {
					continue
				}
				count := 0
				for index := range passage.Text {
					if count == searchTextLimit {
						passage.Text = passage.Text[:index]
						result.Truncated = true
						break
					}
					count++
				}
				match := SearchMatch{Passage: passage, Score: candidate.Score}
				if channels.BM25 && channelIndex == 0 {
					match.BM25Rank, match.BM25Score = rank+1, candidate.Score
				} else {
					match.VectorRank, match.VectorScore = rank+1, candidate.Score
				}
				matches = append(matches, match)
			}
			result.Recalled += len(channelHits)
			if channels.BM25 && channelIndex == 0 {
				result.BM25Recalled = len(channelHits)
				result.BM25Results = slices.Clone(matches)
			} else {
				result.VectorRecalled = len(channelHits)
				result.VectorResults = slices.Clone(matches)
			}
			ranked = append(ranked, matches)
		}
		result.Matches = s.Fusion.Fuse(ranked, top)
		result.AfterFusion = len(result.Matches)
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

// searchScopes 先校验所有库可读，再检查 BM25 首批支持范围及物理索引身份。
func (s *SearchService) searchScopes(ctx context.Context, r KBReader, space, user, role string, ids []string, channels SearchChannels) (map[string]int64, error) {
	kbs := make([]KnowledgeBase, 0, len(ids))
	for _, id := range ids {
		kb, err := scopedKB(ctx, r, space, id, user, role, false)
		if err != nil {
			return nil, err
		}
		kbs = append(kbs, kb)
	}
	seqs := make(map[string]int64, len(kbs))
	for _, kb := range kbs {
		if kb.Status != Active || (channels.BM25 && !kb.Channels.BM25) || (channels.Vector && (!kb.Channels.Vector || s.Vector == nil || kb.VectorProfileHash != s.Vector.ProfileHash())) {
			return nil, ErrSearchScope
		}
		if kb.Channels.Vector && (kb.VectorProfileHash == "" || kb.VectorTarget == "") {
			return nil, ErrSearchScope
		}
		if channels.BM25 && kb.PublishedSeq > 0 && kb.PublicationTarget != s.Index.Destination() {
			return nil, ErrSearchUnavailable
		}
		if channels.Vector && kb.PublishedSeq > 0 && kb.VectorTarget != s.Vector.Destination() {
			return nil, ErrSearchUnavailable
		}
		seqs[kb.ID] = kb.PublishedSeq
	}
	return seqs, nil
}
