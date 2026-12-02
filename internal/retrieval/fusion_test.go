package retrieval

import (
	"math"
	"slices"
	"testing"

	"myai-knowledge/internal/governance"
)

func TestFusionStrategiesPreserveBM25AndMergeRankedChannels(t *testing.T) {
	reg, err := NewFusionRegistry()
	if err != nil {
		t.Fatal(err)
	}
	build := func(id string) governance.SearchFusion {
		t.Helper()
		s, err := reg.Build(t.Context(), id, struct{}{})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	match := func(id string, score float64) governance.SearchMatch {
		return governance.SearchMatch{Passage: governance.SearchPassage{ID: id, Text: id + " source"}, Score: score}
	}
	a, b, c := match("a", 90), match("b", 0.2), match("c", 0.9)
	one := build(SingleChannel).Fuse([][]governance.SearchMatch{{a, b}}, 2)
	if len(one) != 2 || one[0].Passage.ID != "a" || one[0].Score != 90 || one[1].Score != 0.2 {
		t.Fatal("单通道不应重算分数或名次")
	}
	two := build(RRFV1).Fuse([][]governance.SearchMatch{{a, b, b}, {c, b}}, 3)
	ids := make([]string, 0, len(two))
	for _, hit := range two {
		ids = append(ids, hit.Passage.ID)
	}
	if !slices.Equal(ids, []string{"b", "a", "c"}) || math.Abs(two[0].Score-2.0/62.0) > 1e-12 || two[0].Passage.Text != "b source" {
		t.Fatalf("RRF 未按名次去重融合或同分次序不稳定：%v", ids)
	}
}
