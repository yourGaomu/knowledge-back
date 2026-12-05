// Package retrieval 装配检索渠道独立的排序策略。
package retrieval

import (
	"cmp"
	"context"
	"slices"
	"time"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/registry"
)

const (
	SingleChannel = "single_channel" // 保留单通道的排名及原始分数。
	RRFV1         = "rrf_v1"         // 多路按倒数名次融合，常数为 60。
)

// NewFusionRegistry 注册已实现的排序策略；仅启动层可选择生产使用的策略。
func NewFusionRegistry() (*registry.Registry[struct{}, governance.SearchFusion], error) {
	return registry.New(
		fusion(SingleChannel, 1, singleChannel{}),
		fusion(RRFV1, governance.SearchMaxKBs+2, rrf{}),
	)
}

func fusion(id string, channels int, strategy governance.SearchFusion) registry.Entry[struct{}, governance.SearchFusion] {
	return registry.Entry[struct{}, governance.SearchFusion]{ID: id, Spec: registry.Spec{Version: 1, Capability: "fusion", Health: registry.LocalReady,
		Limits: registry.Limits{InputBudget: "最多 20 个向量组及两个其他通道，每路及输出最多 50 条；单路策略只允许一路"}},
		Build: func(_ context.Context, _ struct{}, m *registry.Monitor) (governance.SearchFusion, error) {
			return observedFusion{strategy: strategy, maxChannels: channels, monitor: m}, nil
		}}
}

type observedFusion struct {
	strategy    governance.SearchFusion // 选定算法，不承担授权检查。
	maxChannels int                     // 此策略允许的通道数量。
	monitor     *registry.Monitor       // 只收集固定分类计数。
}

func (s observedFusion) Fuse(channels [][]governance.SearchMatch, limit int) []governance.SearchMatch {
	start := time.Now()
	if len(channels) < 1 || len(channels) > s.maxChannels || limit < 1 || limit > governance.SearchMaxHits || slices.ContainsFunc(channels, func(hits []governance.SearchMatch) bool {
		return len(hits) > governance.SearchMaxHits
	}) {
		s.monitor.Observe(registry.Invalid, start)
		return []governance.SearchMatch{}
	}
	result := s.strategy.Fuse(channels, limit)
	s.monitor.Observe(registry.OK, start)
	return result
}

type singleChannel struct{}

func (singleChannel) Fuse(channels [][]governance.SearchMatch, limit int) []governance.SearchMatch {
	if len(channels) != 1 || limit < 1 {
		return []governance.SearchMatch{}
	}
	return append([]governance.SearchMatch{}, channels[0][:min(limit, len(channels[0]))]...)
}

type rrf struct{}

// Fuse 按名次合并已过权限和修订检查的结果；输入列表各自已排序。
func (rrf) Fuse(channels [][]governance.SearchMatch, limit int) []governance.SearchMatch {
	if limit < 1 {
		return []governance.SearchMatch{}
	}
	if len(channels) == 1 {
		return singleChannel{}.Fuse(channels, limit)
	}
	// 1. 每个通道每个切片最多贡献一次；不对比不同通道的原始分数。
	byID := make(map[string]governance.SearchMatch)
	for _, channel := range channels {
		seen := make(map[string]bool, len(channel))
		for rank, hit := range channel {
			id := hit.Passage.ID
			if seen[id] {
				continue
			}
			seen[id] = true
			merged, ok := byID[id]
			if !ok {
				merged.Passage = hit.Passage
			}
			if hit.BM25Rank > 0 {
				merged.BM25Rank, merged.BM25Score = hit.BM25Rank, hit.BM25Score
			}
			if hit.VectorRank > 0 {
				merged.VectorRank, merged.VectorScore = hit.VectorRank, hit.VectorScore
			}
			if hit.GraphRank > 0 {
				merged.GraphRank, merged.GraphScore = hit.GraphRank, hit.GraphScore
			}
			merged.Score += 1 / float64(60+rank+1)
			byID[id] = merged
		}
	}
	// 2. 同分按切片 UUID 确定顺序，避免随机 map 顺序影响结果。
	out := make([]governance.SearchMatch, 0, len(byID))
	for _, hit := range byID {
		out = append(out, hit)
	}
	slices.SortFunc(out, func(a, b governance.SearchMatch) int {
		if score := cmp.Compare(b.Score, a.Score); score != 0 {
			return score
		}
		return cmp.Compare(a.Passage.ID, b.Passage.ID)
	})
	return out[:min(limit, len(out))]
}
