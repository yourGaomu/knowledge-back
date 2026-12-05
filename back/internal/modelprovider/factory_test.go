package modelprovider

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"myai-knowledge/internal/registry"
)

type fakeEndpoint func(context.Context, string, any, any) error

func (f fakeEndpoint) PostJSON(ctx context.Context, path string, req, resp any) error {
	return f(ctx, path, req, resp)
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
	response := `{"data":[{"index":1,"embedding":[0,1]},{"index":0,"embedding":[1,0]}]}`
	endpoint := fixture(t, "embeddings", `{"model":"fixture","input":["a","b"]}`, &response)
	provider, err := f.Embedding.Build(t.Context(), OpenAIEmbeddings, Config{Endpoint: endpoint, Model: "fixture", Dimensions: 2})
	if err != nil {
		t.Fatal(err)
	}
	inputs := []string{"a", "b"}
	if vectors, err := provider.Embed(t.Context(), inputs); err != nil || !reflect.DeepEqual(vectors, [][]float32{{1, 0}, {0, 1}}) {
		t.Fatalf("向量没有按输入位置对齐：%v / %v", vectors, err)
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

func TestRerankFactoriesUseSeparateContracts(t *testing.T) {
	f := factories(t)
	for _, row := range []struct {
		id, path, request, response string // 协议标识、相对路径、合成请求和响应。
	}{
		{CohereRerank, "rerank", `{"model":"fixture","query":"q","documents":["A","B"],"top_n":2}`, `{"results":[{"index":0,"relevance_score":0},{"index":1,"relevance_score":0.9}]}`},
		{BailianRerank, "services/rerank/text-rerank/text-rerank", `{"model":"fixture","input":{"query":"q","documents":["A","B"]},"parameters":{"top_n":2,"return_documents":false}}`, `{"output":{"results":[{"index":0,"relevance_score":0},{"index":1,"relevance_score":0.9}]}}`},
	} {
		t.Run(row.id, func(t *testing.T) {
			provider, err := f.Reranking.Build(t.Context(), row.id, Config{Endpoint: fixture(t, row.path, row.request, &row.response), Model: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			out, err := provider.Rerank(t.Context(), "q", []string{"A", "B"}, 2)
			if err != nil || !reflect.DeepEqual(out, []Reranked{{Index: 1, Score: 0.9}, {Index: 0, Score: 0}}) {
				t.Fatalf("重排没有使用原候选索引：%v / %v", out, err)
			}
			row.response = strings.ReplaceAll(row.response, `"index":1`, `"index":0`)
			if got, err := provider.Rerank(t.Context(), "q", []string{"A", "B"}, 2); got != nil || !errors.Is(err, ErrResponse) {
				t.Fatalf("重复的候选索引未拒绝：%v / %v", got, err)
			}
		})
	}
}

func TestChatAndGraphFactoriesUseSeparateRolesAndVerifyEvidence(t *testing.T) {
	f := factories(t)
	text := "说明：公司甲（Company A）批准制度乙。"
	answer := `[{"subject":"公司甲","predicate":"批准","object":"制度乙","subject_aliases":["Company A"],"object_aliases":[],"evidence":"公司甲（Company A）批准制度乙"}]`
	endpoint := fakeEndpoint(func(_ context.Context, operation string, input, output any) error {
		request := input.(chatRequest)
		if operation != "chat/completions" || request.Stream || request.Messages[0].Role != "system" || request.Messages[1] != (message{Role: "user", Content: text}) || request.Messages[0].Content == text {
			t.Fatal("抽取请求未分离受信指令和文档正文")
		}
		resp := output.(*chatResponse)
		resp.Choices = []chatChoice{{Finish: "stop"}}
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
	if result, err := graph.Extract(t.Context(), text); result.Facts != nil || !errors.Is(err, ErrResponse) {
		t.Fatalf("没有原文出处的别名未拒绝：%v", err)
	}
	answer = strings.ReplaceAll(answer, "批准制度乙", "拒绝制度乙")
	if result, err := graph.Extract(t.Context(), text); result.Facts != nil || result.Usage == nil || !errors.Is(err, ErrResponse) {
		t.Fatalf("无效原文证据未拒绝或供应商用量丢失：%v", err)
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
