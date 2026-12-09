package graphsearch

import (
	"slices"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/modelprovider"
)

// TestNeo4jWriteUsesIndependentTimeout 验证投影与查询分别使用各自的客户端时限。
func TestNeo4jWriteUsesIndependentTimeout(t *testing.T) {
	// 1. 构造两个能力的客户端，只检查配置，无需连接真实数据库。
	cfg := Config{Endpoint: "http://127.0.0.1:7474", Database: "neo4j", Username: "test", Password: "test"}
	reads, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	writes, err := NewProjectionRegistry()
	if err != nil {
		t.Fatal(err)
	}
	reader, err := reads.Build(t.Context(), Neo4jEvidence, cfg)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := writes.Build(t.Context(), Neo4jProjection, cfg)
	if err != nil {
		t.Fatal(err)
	}
	// 2. 读侧保持原时限，写侧 HTTP 时限覆盖任务预留的写入预算。
	if reader.(*neo4j).client.Timeout != 6*time.Second || writer.(*neo4j).client.Timeout != governance.GraphProjectionWriteTimeout {
		t.Fatal("Neo4j 读写客户端时限未独立设置")
	}
}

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
	// 1.1 PDF 在别名中间折行时保留原文坐标，并用去折行后的别名建立索引。
	source.Text = "财务部（Ｆ\nＤ）审批差旅费"
	source.Facts[0].Evidence = source.Text
	source.Facts[0].EndRune = utf8.RuneCountInString(source.Text)
	parameters, err = projectionParameters(source)
	if err != nil || len(parameters.Facts) != 1 || !slices.Equal(parameters.Facts[0].SubjectAliases, []string{"fd"}) {
		t.Fatalf("原文折行的别名未写入：%v", err)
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

// TestProjectionAcceptsWhitespaceWrappedEntityNames 验证实体名称可折行而证据及坐标仍精确绑定原文。
func TestProjectionAcceptsWhitespaceWrappedEntityNames(t *testing.T) {
	// 1. 模型可将 PDF 折行的实体名称回报为普通空格，但证据本身必须是切片的精确原文区间。
	text := "传输控制协议（Transmission\nControl Protocol，TCP）"
	start := len([]rune("传输控制协议（"))
	evidenceEnd := len([]rune(text))
	source := Projection{Space: uuid.NewString(), KB: uuid.NewString(), Version: uuid.NewString(), Chunk: uuid.NewString(),
		Revision: 1, Epoch: 1, SettingsVersion: 2, VisibleFrom: 1, Text: text,
		Facts: []modelprovider.Fact{{Subject: "Transmission Control Protocol", Predicate: "有简称", Object: "TCP",
			Evidence: string([]rune(text)[start:evidenceEnd]), StartRune: start, EndRune: evidenceEnd}}}
	parameters, err := projectionParameters(source)
	if err != nil || len(parameters.Facts) != 1 || parameters.Facts[0].Subject != "transmission control protocol" {
		t.Fatalf("实体折行未按空白规范化校验：%+v / %v", parameters.Facts, err)
	}
	// 2. 仅实体空白形态可规范化；原文证据内容或坐标不匹配时仍拒绝投影。
	source.Facts[0].Object = "UDP"
	if _, err := projectionParameters(source); err != errInput {
		t.Fatalf("原文不支持的实体未拒绝：%v", err)
	}
}
