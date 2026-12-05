package graphsearch

import (
	"slices"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"myai-knowledge/internal/modelprovider"
)

// TestProjectionAliasesStayBoundToExactSourceEvidence 验证别名规范化、证据绑定和输入预算。
func TestProjectionAliasesStayBoundToExactSourceEvidence(t *testing.T) {
	// 1. 仅允许别名原文出现在同一来源摘录，并以规范词形绑定到该事实证据。
	source := Projection{Space: uuid.NewString(), KB: uuid.NewString(), Version: uuid.NewString(), Chunk: uuid.NewString(),
		Revision: 1, Epoch: 1, SettingsVersion: 2, VisibleFrom: 1, Text: "财务部（ＦＤ）审批差旅费"}
	source.Facts = []modelprovider.Fact{{Subject: "财务部", SubjectAliases: []string{"ＦＤ"}, Predicate: "审批",
		Object: "差旅费", Evidence: source.Text, EndRune: utf8.RuneCountInString(source.Text)}}
	parameters, err := projectionParameters(source)
	if err != nil || len(parameters.Facts) != 1 || !slices.Equal(parameters.Facts[0].SubjectAliases, []string{"fd"}) ||
		len(parameters.Facts[0].ObjectAliases) != 0 {
		t.Fatalf("有效别名未绑定到证据：%+v / %v", parameters.Facts, err)
	}

	// 2. 原文缺少别名或别名数量超过预算时，图谱投影必须在出网前拒绝。
	source.Facts[0].SubjectAliases = []string{"财务简称"}
	if _, err := projectionParameters(source); err != errInput {
		t.Fatalf("无原文依据的别名未拒绝：%v", err)
	}
	source.Facts[0].SubjectAliases = make([]string, 9)
	for i := range source.Facts[0].SubjectAliases {
		source.Facts[0].SubjectAliases[i] = "财务部"
	}
	if _, err := projectionParameters(source); err != errInput {
		t.Fatalf("超过别名预算未拒绝：%v", err)
	}
}
