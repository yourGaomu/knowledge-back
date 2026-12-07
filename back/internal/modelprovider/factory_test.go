package modelprovider

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"myai-knowledge/internal/registry"
)

type fakeEndpoint func(context.Context, string, any, any) error

func (f fakeEndpoint) PostJSON(ctx context.Context, path string, req, resp any) error {
	return f(ctx, path, req, resp)
}

type embeddingUsageRecorderFixture struct {
	calls  int               // Provider 调用次数。
	usages []*EmbeddingUsage // 每次调用对应的可选用量。
	errors []error           // 每次 Provider 调用对应的错误。
}

type legacyEmbeddingFixture struct{}

// Embed 实现旧的基础 Provider 契约，不暴露可选用量扩展。
func (legacyEmbeddingFixture) Embed(_ context.Context, inputs []string) ([][]float32, error) {
	vectors := make([][]float32, len(inputs))
	for i := range vectors {
		vectors[i] = []float32{1, 0}
	}
	return vectors, nil
}

// RecordEmbeddingCall 保存合成调用用量，供用量采集单测检查。
func (r *embeddingUsageRecorderFixture) RecordEmbeddingCall(usage *EmbeddingUsage, callErr error) {
	r.calls++
	r.usages = append(r.usages, usage)
	r.errors = append(r.errors, callErr)
}

func factories(t *testing.T) Factories {
	t.Helper()
	f, err := NewFactories()
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestProtocolCatalogBindsOperationsToCapabilities(t *testing.T) {
	f := factories(t)
	for _, tc := range []struct {
		capability Capability // 用途决定可通过的授权边界。
		adapter    string     // 要发现的厂商适配器。
		path       string     // 该用途允许的唯一相对路径。
	}{
		{Embed, OpenAIEmbeddings, "embeddings"},
		{Chat, OpenAIChat, "chat/completions"},
		{Graph, OpenAIChat, "chat/completions"},
		{Vision, OpenAIMultimodalChat, "chat/completions"},
		{Rank, CohereRerank, "rerank"},
		{Rank, BailianRerank, "services/rerank/text-rerank/text-rerank"},
	} {
		if got, ok := f.Protocol(tc.capability, tc.adapter); !ok || got != (Protocol{Version: 1, Operation: tc.path}) {
			t.Fatalf("协议声明不符合注册契约：%s / %s / %v", tc.capability, tc.adapter, got)
		}
	}
	if _, ok := f.Protocol(Graph, OpenAIMultimodalChat); ok {
		t.Fatal("不得通过未注册的多模态用途执行图谱抽取")
	}
}

func fixture(t *testing.T, operation, body string, resp *string) fakeEndpoint {
	t.Helper()
	return func(_ context.Context, path string, req, out any) error {
		b, err := json.Marshal(req)
		if err != nil || path != operation || string(b) != body {
			t.Fatalf("协议路径或请求不符：%q / %s / %v", path, b, err)
		}
		return json.Unmarshal([]byte(*resp), out)
	}
}

func TestEmbeddingFactoryAlignsResponsesAndRejectsInvalidBatches(t *testing.T) {
	f := factories(t)
	response := `{"data":[{"index":1,"embedding":[0,1]},{"index":0,"embedding":[1,0]}],"usage":{"prompt_tokens":5,"total_tokens":5}}`
	endpoint := fixture(t, "embeddings", `{"model":"fixture","input":["a","b"]}`, &response)
	provider, err := f.Embedding.Build(t.Context(), OpenAIEmbeddings, Config{Endpoint: endpoint, Model: "fixture", Dimensions: 2})
	if err != nil {
		t.Fatal(err)
	}
	inputs := []string{"a", "b"}
	usageProvider, ok := provider.(EmbeddingUsageProvider)
	if !ok {
		t.Fatal("正式 Embedding 适配器未暴露可选用量接口")
	}
	vectors, usage, err := usageProvider.EmbedWithUsage(t.Context(), inputs)
	if err != nil || !reflect.DeepEqual(vectors, [][]float32{{1, 0}, {0, 1}}) || usage == nil || usage.InputTokens == nil || *usage.InputTokens != 5 || usage.TotalTokens == nil || *usage.TotalTokens != 5 {
		t.Fatalf("向量没有按输入位置对齐：%v / %v", vectors, err)
	}
	if vectors, err := provider.Embed(t.Context(), inputs); err != nil || !reflect.DeepEqual(vectors, [][]float32{{1, 0}, {0, 1}}) {
		t.Fatalf("基础 Embedding Provider 接口不再兼容：%v / %v", vectors, err)
	}
	for _, body := range []string{
		`{"data":[{"index":0,"embedding":[1,0]},{"index":0,"embedding":[0,1]}]}`,
		`{"data":[{"index":0,"embedding":[1,0]},{"index":1,"embedding":[1]}]}`,
		`{"data":[{"index":0,"embedding":[1,0]},{"index":1,"embedding":[null,1]}]}`,
	} {
		response = body
		if got, err := provider.Embed(t.Context(), inputs); got != nil || !errors.Is(err, ErrResponse) {
			t.Fatalf("无效向量批次未拒绝：%v / %v", got, err)
		}
	}
	if _, err := f.Embedding.Build(t.Context(), CohereRerank, Config{}); !errors.Is(err, registry.ErrUnknownFactory) {
		t.Fatalf("允许重排适配器跨能力构造：%v", err)
	}
}

func TestGenerateEmbeddingsReportsKnownAndUnknownUsage(t *testing.T) {
	f := factories(t)
	response := `{"data":[{"index":0,"embedding":[1,0]}],"usage":{"prompt_tokens":7,"total_tokens":7}}`
	provider, err := f.Embedding.Build(t.Context(), OpenAIEmbeddings, Config{Endpoint: fakeEndpoint(func(_ context.Context, _ string, _, out any) error {
		return json.Unmarshal([]byte(response), out)
	}), Model: "fixture", Dimensions: 2})
	if err != nil {
		t.Fatal(err)
	}
	recorder := &embeddingUsageRecorderFixture{}
	ctx := WithEmbeddingUsageRecorder(t.Context(), recorder)
	if _, err := GenerateEmbeddings(ctx, provider, []string{"synthetic"}); err != nil {
		t.Fatal(err)
	}
	response = `{"data":[{"index":0,"embedding":[1,0]},{"index":0,"embedding":[1,0]}]}`
	if _, err := GenerateEmbeddings(ctx, provider, []string{"synthetic"}); !errors.Is(err, ErrResponse) {
		t.Fatalf("无效向量响应未拒绝：%v", err)
	}
	if recorder.calls != 2 || len(recorder.usages) != 2 || len(recorder.errors) != 2 || recorder.usages[0] == nil || recorder.usages[0].InputTokens == nil || *recorder.usages[0].InputTokens != 7 || recorder.usages[1] != nil || !errors.Is(recorder.errors[1], ErrResponse) {
		t.Fatalf("未正确记录已报告及未知的调用用量：%d / %+v", recorder.calls, recorder.usages)
	}
}

func TestGenerateEmbeddingsKeepsLegacyProviderCompatibleAndLedgerConcurrent(t *testing.T) {
	// 1. 不实现可选扩展的历史 Provider 继续工作，且用量按未知记录。
	recorder := &embeddingUsageRecorderFixture{}
	ctx := WithEmbeddingUsageRecorder(t.Context(), recorder)
	if _, err := GenerateEmbeddings(ctx, legacyEmbeddingFixture{}, []string{"synthetic"}); err != nil {
		t.Fatal(err)
	}
	if recorder.calls != 1 || recorder.usages[0] != nil || recorder.errors[0] != nil {
		t.Fatalf("旧 Provider 接口不兼容或未知用量未保留：%+v", recorder)
	}

	// 2. 并发登记的调用、拒绝和已报告 Token 按调用次数准确汇总。
	ledger := NewEmbeddingUsageLedger()
	input, total := int64(5), int64(5)
	usage := &EmbeddingUsage{InputTokens: &input, TotalTokens: &total}
	const workers = 32
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() { ledger.RecordEmbeddingCall(usage, nil) })
	}
	for range 8 {
		wg.Go(func() { ledger.RecordEmbeddingCall(nil, ErrDenied) })
	}
	wg.Wait()
	snapshot := ledger.Snapshot()
	if snapshot.Calls != workers+8 || snapshot.ReportedCalls != workers || snapshot.FailedCalls != 8 || snapshot.DeniedCalls != 8 ||
		snapshot.InputReportedCalls != workers || snapshot.TotalReportedCalls != workers || snapshot.InputTokens != workers*input || snapshot.TotalTokens != workers*total {
		t.Fatalf("并发账本聚合不一致：%+v", snapshot)
	}

	// 3. 无效调用参数不应计作模型请求；大计数饱和以免整数溢出。
	ledger.RecordEmbeddingCall(nil, ErrInput)
	if got := ledger.Snapshot(); got.Calls != workers+8 {
		t.Fatalf("本地参数校验失败被计入模型调用：%+v", got)
	}
	if max := int64(^uint64(0) >> 1); addTokenTotal(max-1, 5) != max {
		t.Fatal("Token 用量累加应饱和而非发生整数溢出")
	}
}

func TestRerankFactoriesUseSeparateContracts(t *testing.T) {
	f := factories(t)
	for _, row := range []struct {
		id, path, request, response string // 协议标识、相对路径、合成请求和响应。
	}{
		{CohereRerank, "rerank", `{"model":"fixture","query":"q","documents":["A","B"],"top_n":2}`, `{"results":[{"index":0,"relevance_score":0},{"index":1,"relevance_score":0.9}],"meta":{"tokens":{"input_tokens":16,"output_tokens":0},"billed_units":{"input_tokens":12,"output_tokens":0,"search_units":1.5}}}`},
		{BailianRerank, "services/rerank/text-rerank/text-rerank", `{"model":"fixture","input":{"query":"q","documents":["A","B"]},"parameters":{"top_n":2,"return_documents":false}}`, `{"output":{"results":[{"index":0,"relevance_score":0},{"index":1,"relevance_score":0.9}]},"usage":{"total_tokens":21}}`},
	} {
		t.Run(row.id, func(t *testing.T) {
			provider, err := f.Reranking.Build(t.Context(), row.id, Config{Endpoint: fixture(t, row.path, row.request, &row.response), Model: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			usageProvider, ok := provider.(RerankUsageProvider)
			if !ok {
				t.Fatal("正式重排适配器未暴露可选用量接口")
			}
			out, usage, err := usageProvider.RerankWithUsage(t.Context(), "q", []string{"A", "B"}, 2)
			if err != nil || !reflect.DeepEqual(out, []Reranked{{Index: 1, Score: 0.9}, {Index: 0, Score: 0}}) {
				t.Fatalf("重排没有使用原候选索引：%v / %v", out, err)
			}
			if row.id == CohereRerank && (usage == nil || usage.InputTokens == nil || *usage.InputTokens != 16 || usage.BilledInputTokens == nil || *usage.BilledInputTokens != 12 || usage.SearchUnits == nil || *usage.SearchUnits != 1.5) {
				t.Fatalf("Cohere 明确报告的用量未保留：%+v", usage)
			}
			if row.id == BailianRerank && (usage == nil || usage.TotalTokens == nil || *usage.TotalTokens != 21) {
				t.Fatalf("百炼明确报告的用量未保留：%+v", usage)
			}
			row.response = strings.ReplaceAll(row.response, `"index":1`, `"index":0`)
			if got, err := provider.Rerank(t.Context(), "q", []string{"A", "B"}, 2); got != nil || !errors.Is(err, ErrResponse) {
				t.Fatalf("重复的候选索引未拒绝：%v / %v", got, err)
			}
		})
	}
}

func TestRerankUsageIsOptionalAndMalformedValuesAreIgnored(t *testing.T) {
	f := factories(t)
	response := `{"results":[{"index":0,"relevance_score":0.9}],"meta":{"tokens":{"input_tokens":-1},"billed_units":{"input_tokens":"bad","search_units":-3}}}`
	endpoint := fakeEndpoint(func(_ context.Context, operation string, _, output any) error {
		if operation != CohereOperation {
			t.Fatalf("使用了错误的重排操作：%s", operation)
		}
		return json.Unmarshal([]byte(response), output)
	})
	provider, err := f.Reranking.Build(t.Context(), CohereRerank, Config{Endpoint: endpoint, Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	out, usage, err := provider.(RerankUsageProvider).RerankWithUsage(t.Context(), "q", []string{"A"}, 1)
	if err != nil || !reflect.DeepEqual(out, []Reranked{{Index: 0, Score: 0.9}}) || usage != nil {
		t.Fatalf("可选的无效用量影响了重排或进入审计：%v / %+v / %v", out, usage, err)
	}
}

func TestChatAndGraphFactoriesUseSeparateRolesAndVerifyEvidence(t *testing.T) {
	f := factories(t)
	text := "说明：公司甲（Company A）批准制度乙。"
	answer := `[{"subject":"公司甲","predicate":"批准","object":"制度乙","subject_aliases":["Company A"],"object_aliases":[],"evidence":"公司甲（Company A）批准制度乙"}]`
	finish := "stop"
	endpoint := fakeEndpoint(func(_ context.Context, operation string, input, output any) error {
		request := input.(chatRequest)
		if operation != "chat/completions" || request.Stream || request.Messages[0].Role != "system" || request.Messages[1] != (message{Role: "user", Content: text}) || request.Messages[0].Content == text {
			t.Fatal("抽取请求未分离受信指令和文档正文")
		}
		resp := output.(*chatResponse)
		resp.Choices = []chatChoice{{Finish: finish}}
		resp.Choices[0].Message.Content = answer
		resp.Usage = json.RawMessage(`{"prompt_tokens":41,"completion_tokens":12,"total_tokens":53}`)
		return nil
	})
	config := Config{Endpoint: endpoint, Model: "fixture"}
	provider, err := f.Chat.Build(t.Context(), OpenAIChat, config)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := provider.Complete(t.Context(), "输出 JSON", text); err != nil || got != answer {
		t.Fatalf("聊天协议响应无效：%v", err)
	}
	graph, err := f.Graph.Build(t.Context(), OpenAIChat, config)
	if err != nil {
		t.Fatal(err)
	}
	extraction, err := graph.Extract(t.Context(), text)
	if err != nil || len(extraction.Facts) != 1 || extraction.Facts[0].StartRune != 3 ||
		extraction.Facts[0].EndRune != 3+utf8.RuneCountInString("公司甲（Company A）批准制度乙") ||
		!reflect.DeepEqual(extraction.Facts[0].SubjectAliases, []string{"Company A"}) || extraction.Usage == nil ||
		*extraction.Usage != (TokenUsage{Input: 41, Output: 12}) {
		t.Fatalf("证据的 Unicode 范围或用量不正确：%v", err)
	}
	answer = strings.Replace(answer, "Company A", "not present", 1)
	if result, err := graph.Extract(t.Context(), text); result.Facts != nil || !errors.Is(err, ErrGraphEvidence) {
		t.Fatalf("没有原文出处的别名未拒绝：%v", err)
	}
	answer = strings.ReplaceAll(answer, "批准制度乙", "拒绝制度乙")
	if result, err := graph.Extract(t.Context(), text); result.Facts != nil || result.Usage == nil || !errors.Is(err, ErrGraphEvidence) {
		t.Fatalf("无效原文证据未拒绝或供应商用量丢失：%v", err)
	}
	answer = "不是 JSON"
	if result, err := graph.Extract(t.Context(), text); result.Usage == nil || !errors.Is(err, ErrGraphJSON) {
		t.Fatalf("缺少图谱 JSON 错误分类或用量：%v", err)
	}
	finish = "length"
	if result, err := graph.Extract(t.Context(), text); result.Usage == nil || !errors.Is(err, ErrGraphTruncated) {
		t.Fatalf("缺少图谱截断错误分类或用量：%v", err)
	}
}

// TestGraphEvidenceMapsProviderLineWrapToExactSource 验证模型重排 PDF 折行后仍映射到原文。
func TestGraphEvidenceMapsProviderLineWrapToExactSource(t *testing.T) {
	f := factories(t)
	inputText := "说明：传输控制协议（Transmission\nControl Protocol，TCP）用于传输。"
	originalEvidence := "传输控制协议（Transmission\nControl Protocol，TCP）"
	answer := `[{"subject":"传输控制协议","predicate":"英文名称","object":"TCP","subject_aliases":["Transmission Control Protocol"],"object_aliases":[],"evidence":"传输控制协议（Transmission Control Protocol，TCP）"}]`
	endpoint := fakeEndpoint(func(_ context.Context, operation string, input, output any) error {
		request := input.(chatRequest)
		if operation != ChatOperation || request.Messages[1] != (message{Role: "user", Content: inputText}) {
			t.Fatal("图谱模型请求未保留解析器提供的原文")
		}
		response := output.(*chatResponse)
		response.Choices = []chatChoice{{Finish: "stop"}}
		response.Choices[0].Message.Content = answer
		return nil
	})
	graph, err := f.Graph.Build(t.Context(), OpenAIChat, Config{Endpoint: endpoint, Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	// 1. 模型证据里的空格可对应 PDF 解析正文中的换行，但写入结果必须使用原文及原文坐标。
	extraction, err := graph.Extract(t.Context(), inputText)
	start := utf8.RuneCountInString(inputText[:strings.Index(inputText, "传输控制协议")])
	if err != nil || len(extraction.Facts) != 1 || extraction.Facts[0].Evidence != originalEvidence ||
		extraction.Facts[0].StartRune != start || extraction.Facts[0].EndRune != start+utf8.RuneCountInString(originalEvidence) {
		t.Fatalf("折行证据没有映射回原文：%+v / %v", extraction.Facts, err)
	}
	if !reflect.DeepEqual(extraction.Facts[0].SubjectAliases, []string{"Transmission Control Protocol"}) {
		t.Fatalf("原文支持的跨行别名没有保留：%v", extraction.Facts[0].SubjectAliases)
	}
	// 2. 证据内容发生非空白变化时仍拒绝；不同空白形态重复出现时也拒绝歧义定位。
	answer = strings.Replace(answer, "Control Protocol，TCP", "Control Protocol，UDP", 1)
	if _, err := graph.Extract(t.Context(), inputText); !errors.Is(err, ErrGraphEvidence) {
		t.Fatalf("非空白字符被改写的证据未拒绝：%v", err)
	}
	answer = strings.Replace(answer, "Control Protocol，UDP", "Control Protocol，TCP", 1)
	inputText += " / " + strings.ReplaceAll(originalEvidence, "\n", " ")
	if _, err := graph.Extract(t.Context(), inputText); !errors.Is(err, ErrGraphEvidence) {
		t.Fatalf("可匹配到多个原文位置的证据未拒绝：%v", err)
	}
}

func TestChatUsageUnknownWhenMissingOrInvalid(t *testing.T) {
	for _, raw := range []string{"", "null", `{}`, `{"prompt_tokens":0,"completion_tokens":0}`, `{"prompt_tokens":3,"completion_tokens":-1,"total_tokens":2}`, `{"prompt_tokens":4,"completion_tokens":5,"total_tokens":8}`, `{"prompt_tokens":"1","completion_tokens":2,"total_tokens":3}`} {
		if got := parseChatUsage(json.RawMessage(raw)); got != nil {
			t.Fatalf("应报告未知用量：%s", raw)
		}
	}
	if got := parseChatUsage(json.RawMessage(`{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}`)); got == nil || *got != (TokenUsage{}) {
		t.Fatal("供应商明确报告零用量时应保留零值")
	}
}

func TestEmbeddingUsageUnknownWhenMissingOrInvalid(t *testing.T) {
	for _, raw := range []string{"", "null", `{}`, `{"prompt_tokens":-1,"total_tokens":-1}`, `{"prompt_tokens":"3","total_tokens":3}`} {
		if got := parseEmbeddingUsage(json.RawMessage(raw)); got != nil {
			t.Fatalf("应将无效或未报告的 Embedding 用量视为未知：%s / %+v", raw, got)
		}
	}
	if got := parseEmbeddingUsage(json.RawMessage(`{"prompt_tokens":0,"total_tokens":0}`)); got == nil || got.InputTokens == nil || *got.InputTokens != 0 || got.TotalTokens == nil || *got.TotalTokens != 0 {
		t.Fatal("供应商明确报告零用量时应保留零值")
	}
}

func TestVisionFactoryInlinesImagesAndRedactsCallErrors(t *testing.T) {
	f := factories(t)
	calls := 0
	endpoint := fakeEndpoint(func(_ context.Context, operation string, input, _ any) error {
		calls++
		data, err := json.Marshal(input)
		if err != nil || operation != "chat/completions" || !strings.Contains(string(data), `"image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}`) {
			t.Fatal("没有构造内联的多模态协议")
		}
		return errors.New("供应商原始响应不得上抛")
	})
	vision, err := f.Vision.Build(t.Context(), OpenAIMultimodalChat, Config{Endpoint: endpoint, Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vision.ReadPage(t.Context(), "读页", ImagePage{MediaType: "image/png", Bytes: []byte("https://example.test/image")}); !errors.Is(err, ErrInput) || calls != 0 {
		t.Fatalf("接受无效图片或请求发生在校验之前：%v / %d", err, calls)
	}
	if _, err := vision.ReadPage(t.Context(), "读页", ImagePage{MediaType: "image/png", Bytes: []byte("\x89PNG\r\n\x1a\n")}); err != ErrCall || calls != 1 {
		t.Fatalf("模型调用未脱敏或发生重试：%v / %d", err, calls)
	}
}
