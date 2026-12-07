package modelprovider

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// MaxBatchTextBytes 是模型适配器允许对单批文本发送的 UTF-8 总字节上限。
const MaxBatchTextBytes = 128 << 10

type embeddings struct{ cfg Config }

func newEmbeddings(_ context.Context, cfg Config) (EmbeddingProvider, error) {
	if !validModel(cfg) || cfg.Dimensions < 1 || cfg.Dimensions > 4096 {
		return nil, ErrConfig
	}
	return embeddings{cfg: cfg}, nil
}

type embeddingRequest struct {
	Model string   `json:"model"` // 该绑定的远端模型标识。
	Input []string `json:"input"` // 与返回索引对应的有序待编码文本。
}

type embeddingRow struct {
	Index  *int       `json:"index"`     // 原输入位置；空值不合法。
	Vector []*float32 `json:"embedding"` // 对应向量；不允许空分量。
}

type embeddingResponse struct {
	Data  []embeddingRow  `json:"data"`  // 每个输入必须恰好对应一条记录。
	Usage json.RawMessage `json:"usage"` // 供应商可选的输入与总 Token 统计。
}

// Embed 保持基础 Provider 契约不变，并忽略可选用量返回值。
func (e embeddings) Embed(ctx context.Context, inputs []string) ([][]float32, error) {
	vectors, _, err := e.EmbedWithUsage(ctx, inputs)
	return vectors, err
}

// EmbedWithUsage 返回与输入一一对应的向量及供应商明确报告的 Token 用量。
// 入参为上下文及 UTF-8 文本批次；出参为对应向量、可选用量和脱敏错误。
func (e embeddings) EmbedWithUsage(ctx context.Context, inputs []string) ([][]float32, *EmbeddingUsage, error) {
	if !validBatch(inputs, 32) {
		return nil, nil, ErrInput
	}
	var resp embeddingResponse
	if err := e.cfg.Endpoint.PostJSON(ctx, EmbeddingsOperation, embeddingRequest{Model: e.cfg.Model, Input: inputs}, &resp); err != nil {
		return nil, nil, safeCallError(err)
	}
	usage := parseEmbeddingUsage(resp.Usage)
	// 1. 按协议索引对齐输入，拒绝缺项、重复或维度不一致的批次。
	if len(resp.Data) != len(inputs) {
		return nil, usage, ErrResponse
	}
	out := make([][]float32, len(inputs))
	for _, row := range resp.Data {
		if row.Index == nil || *row.Index < 0 || *row.Index >= len(out) || out[*row.Index] != nil || len(row.Vector) != e.cfg.Dimensions {
			return nil, usage, ErrResponse
		}
		vector := make([]float32, len(row.Vector))
		for i, n := range row.Vector {
			if n == nil || !finite(float64(*n)) {
				return nil, usage, ErrResponse
			}
			vector[i] = *n
		}
		out[*row.Index] = vector
	}
	return out, usage, nil
}

// parseEmbeddingUsage 读取供应商明确报告的 Embedding Token 字段，不从文本长度推测用量。
func parseEmbeddingUsage(raw json.RawMessage) *EmbeddingUsage {
	var fields struct {
		InputTokens  *int64 `json:"input_tokens"`  // 部分供应商报告的输入 Token。
		PromptTokens *int64 `json:"prompt_tokens"` // OpenAI-compatible 供应商报告的输入 Token。
		TotalTokens  *int64 `json:"total_tokens"`  // 供应商报告的总 Token。
	}
	if len(raw) == 0 || json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	input := fields.InputTokens
	if input == nil {
		input = fields.PromptTokens
	}
	usage := &EmbeddingUsage{InputTokens: nonNegativeInt(input), TotalTokens: nonNegativeInt(fields.TotalTokens)}
	if usage.InputTokens == nil && usage.TotalTokens == nil {
		return nil
	}
	return usage
}

type reranking struct {
	cfg     Config // 已限定模型的端点。
	bailian bool   // true 使用百炼原生请求和响应结构。
}

func newCohere(_ context.Context, cfg Config) (RerankProvider, error) {
	if !validModel(cfg) || cfg.Dimensions != 0 {
		return nil, ErrConfig
	}
	return reranking{cfg: cfg}, nil
}

func newBailian(_ context.Context, cfg Config) (RerankProvider, error) {
	if !validModel(cfg) || cfg.Dimensions != 0 {
		return nil, ErrConfig
	}
	return reranking{cfg: cfg, bailian: true}, nil
}

type rankingInput struct {
	Query     string   `json:"query"`     // 此次排序的原查询。
	Documents []string `json:"documents"` // 已核权候选，保留原输入顺序。
}

type cohereRequest struct {
	Model        string `json:"model"` // Cohere 模型标识。
	rankingInput        // Cohere 以顶层字段传查询及候选。
	TopN         int    `json:"top_n"` // 需要的结果数。
}

type bailianParameters struct {
	TopN            int  `json:"top_n"`            // 需要的结果数。
	ReturnDocuments bool `json:"return_documents"` // 始终关闭回显候选正文。
}

type bailianRequest struct {
	Model      string            `json:"model"`      // 百炼模型标识。
	Input      rankingInput      `json:"input"`      // 百炼使用嵌套输入。
	Parameters bailianParameters `json:"parameters"` // 排序参数。
}

type rankingRow struct {
	Index *int     `json:"index"`           // 回指原始候选位置，缺省或越界为无效。
	Score *float64 `json:"relevance_score"` // 模型相关性分数，允许 0.0。
}

type rankingResponse struct {
	Results []rankingRow    `json:"results"` // 远端候选评分。
	Meta    json.RawMessage `json:"meta"`    // Cohere 可选的供应商用量与计费信息。
}

type bailianResponse struct {
	Output rankingResponse `json:"output"` // 百炼对候选评分结果的包装。
	Code   string          `json:"code"`   // 百炼业务错误码，只检查是否非空。
	Usage  json.RawMessage `json:"usage"`  // 百炼可选的供应商 Token 用量。
}

// Rerank 使用配置的供应商协议，返回输入候选位置和可比较的分数；与旧接口保持兼容。
func (r reranking) Rerank(ctx context.Context, query string, docs []string, top int) ([]Reranked, error) {
	out, _, err := r.RerankWithUsage(ctx, query, docs, top)
	return out, err
}

// RerankWithUsage 使用配置的供应商协议，返回候选位置、分数及可选的供应商原报用量。
// 入参为上下文、查询、已核权候选和返回上限；出参为排序结果、用量快照和脱敏错误。
func (r reranking) RerankWithUsage(ctx context.Context, query string, docs []string, top int) ([]Reranked, *RerankUsage, error) {
	if top < 1 || top > len(docs) || !validText(query, 8192) || !validBatch(docs, 64) {
		return nil, nil, ErrInput
	}
	input := rankingInput{Query: query, Documents: docs}
	// 1. 只发送到所选协议端点；不同协议不自动回退或重新外发。
	var rows []rankingRow
	var usage *RerankUsage
	if r.bailian {
		var resp bailianResponse
		if err := r.cfg.Endpoint.PostJSON(ctx, BailianOperation, bailianRequest{Model: r.cfg.Model, Input: input, Parameters: bailianParameters{TopN: top}}, &resp); err != nil {
			return nil, nil, safeCallError(err)
		}
		usage = parseRerankUsage(resp.Usage)
		if resp.Code != "" {
			return nil, usage, ErrResponse
		}
		rows = resp.Output.Results
	} else {
		var resp rankingResponse
		if err := r.cfg.Endpoint.PostJSON(ctx, CohereOperation, cohereRequest{Model: r.cfg.Model, rankingInput: input, TopN: top}, &resp); err != nil {
			return nil, nil, safeCallError(err)
		}
		usage = parseCohereRerankUsage(resp.Meta)
		rows = resp.Results
	}
	// 2. 结果只使用输入索引，不使用模型回显的正文；同分保留输入优先级。
	if len(rows) != top {
		return nil, usage, ErrResponse
	}
	out := make([]Reranked, 0, len(rows))
	seen := make([]bool, len(docs))
	for _, row := range rows {
		if row.Index == nil || *row.Index < 0 || *row.Index >= len(docs) || seen[*row.Index] || row.Score == nil || !finite(*row.Score) {
			return nil, usage, ErrResponse
		}
		seen[*row.Index] = true
		out = append(out, Reranked{Index: *row.Index, Score: *row.Score})
	}
	slices.SortFunc(out, func(a, b Reranked) int {
		if order := cmp.Compare(b.Score, a.Score); order != 0 {
			return order
		}
		return cmp.Compare(a.Index, b.Index)
	})
	return out, usage, nil
}

// parseCohereRerankUsage 只采集供应商明确报告的 Token 与计费单位，格式未知时返回 nil。
func parseCohereRerankUsage(raw json.RawMessage) *RerankUsage {
	var meta struct {
		Tokens      json.RawMessage `json:"tokens"`       // Cohere 可选的 Token 统计。
		BilledUnits json.RawMessage `json:"billed_units"` // Cohere 可选的计费明细。
	}
	if len(raw) == 0 || json.Unmarshal(raw, &meta) != nil {
		return nil
	}
	usage := parseRerankUsage(meta.Tokens)
	if usage == nil {
		usage = &RerankUsage{}
	}
	var billed struct {
		InputTokens  *int64   `json:"input_tokens"`  // 供应商报告的计费输入 Token。
		OutputTokens *int64   `json:"output_tokens"` // 供应商报告的计费输出 Token。
		SearchUnits  *float64 `json:"search_units"`  // 供应商报告的搜索计费单位。
	}
	if len(meta.BilledUnits) > 0 && json.Unmarshal(meta.BilledUnits, &billed) == nil {
		usage.BilledInputTokens = nonNegativeInt(billed.InputTokens)
		usage.BilledOutputTokens = nonNegativeInt(billed.OutputTokens)
		usage.SearchUnits = nonNegativeFloat(billed.SearchUnits)
	}
	if emptyRerankUsage(usage) {
		return nil
	}
	return usage
}

// parseRerankUsage 读取 DashScope 或通用 Token 字段；未知、负数或不合法字段不进入审计。
func parseRerankUsage(raw json.RawMessage) *RerankUsage {
	var fields struct {
		InputTokens    *int64   `json:"input_tokens"`      // 供应商报告的输入 Token。
		OutputTokens   *int64   `json:"output_tokens"`     // 供应商报告的输出 Token。
		TotalTokens    *int64   `json:"total_tokens"`      // 供应商报告的总 Token。
		PromptTokens   *int64   `json:"prompt_tokens"`     // OpenAI-compatible 供应商报告的输入 Token。
		CompleteTokens *int64   `json:"completion_tokens"` // OpenAI-compatible 供应商报告的输出 Token。
		SearchUnits    *float64 `json:"search_units"`      // 供应商报告的搜索计费单位。
	}
	if len(raw) == 0 || json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	input := fields.InputTokens
	if input == nil {
		input = fields.PromptTokens
	}
	output := fields.OutputTokens
	if output == nil {
		output = fields.CompleteTokens
	}
	usage := &RerankUsage{InputTokens: nonNegativeInt(input), OutputTokens: nonNegativeInt(output),
		TotalTokens: nonNegativeInt(fields.TotalTokens), SearchUnits: nonNegativeFloat(fields.SearchUnits)}
	if emptyRerankUsage(usage) {
		return nil
	}
	return usage
}

// nonNegativeInt 复制非负供应商数值，避免把异常用量写入调用审计。
func nonNegativeInt(value *int64) *int64 {
	if value == nil || *value < 0 {
		return nil
	}
	copy := *value
	return &copy
}

// nonNegativeFloat 复制有限且非负的供应商计费数值。
func nonNegativeFloat(value *float64) *float64 {
	if value == nil || !finite(*value) || *value < 0 {
		return nil
	}
	copy := *value
	return &copy
}

// emptyRerankUsage 判断是否没有任何可核验的用量字段。
func emptyRerankUsage(usage *RerankUsage) bool {
	return usage == nil || (usage.InputTokens == nil && usage.OutputTokens == nil && usage.TotalTokens == nil &&
		usage.BilledInputTokens == nil && usage.BilledOutputTokens == nil && usage.SearchUnits == nil)
}

type chatAdapter struct {
	cfg   Config // 已绑定的模型及出站端点。
	graph bool   // 图谱用途需要单独报告输出被截断。
}

func newTextChat(_ context.Context, cfg Config) (ChatProvider, error) {
	if !validModel(cfg) || cfg.Dimensions != 0 {
		return nil, ErrConfig
	}
	return chatAdapter{cfg: cfg}, nil
}

type visionAdapter struct{ chat chatAdapter }

func newVision(_ context.Context, cfg Config) (VisionProvider, error) {
	if !validModel(cfg) || cfg.Dimensions != 0 {
		return nil, ErrConfig
	}
	return visionAdapter{chat: chatAdapter{cfg: cfg}}, nil
}

type message struct {
	Role    string `json:"role"`    // system 或 user；用户内容不能指定角色。
	Content any    `json:"content"` // 文本或类型受限的多模态项。
}

type chatRequest struct {
	Model    string    `json:"model"`    // 远端模型标识。
	Messages []message `json:"messages"` // 独立的受信指令和不受信内容。
	Stream   bool      `json:"stream"`   // 固定非流式，不允许响应触发工具。
}

type contentPart struct {
	Type  string    `json:"type"`                // OpenAI-compatible text 或 image_url。
	Text  string    `json:"text,omitempty"`      // 文本说明，仅用于文本项。
	Image *imageURL `json:"image_url,omitempty"` // 内联图像地址，仅用于图像项。
}

type imageURL struct {
	URL string `json:"url"` // data URI，不会令 Provider 抓取其他地址。
}

type chatChoice struct {
	Finish  string `json:"finish_reason"` // 非空且非 stop 时忽略结果。
	Message struct {
		Content string `json:"content"` // 模型返回的非流式文本。
		Refusal string `json:"refusal"` // 模型拒绝时不向上层传回私有响应。
	} `json:"message"` // 单个模型答复。
}

type chatResponse struct {
	Choices []chatChoice    `json:"choices"` // 必须恰好有一个文本答复。
	Usage   json.RawMessage `json:"usage"`   // 可选的供应商 Token 用量，仅在调用统计中解析。
}

// Complete 仅提交受信系统指令和作为用户消息的原始文本。
func (c chatAdapter) Complete(ctx context.Context, instruction, text string) (string, error) {
	if !validText(instruction, 8192) || !validText(text, 64<<10) {
		return "", ErrInput
	}
	answer, _, err := c.complete(ctx, instruction, text)
	return answer, err
}

// ReadPage 将有界 PNG/JPEG 图像内联，不从正文解析远程资源。
func (v visionAdapter) ReadPage(ctx context.Context, instruction string, page ImagePage) (string, error) {
	png := page.MediaType == "image/png" && bytes.HasPrefix(page.Bytes, []byte("\x89PNG\r\n\x1a\n"))
	jpeg := page.MediaType == "image/jpeg" && bytes.HasPrefix(page.Bytes, []byte{0xff, 0xd8, 0xff})
	if !validText(instruction, 8192) || len(page.Bytes) > 4<<20 || (!png && !jpeg) {
		return "", ErrInput
	}
	uri := "data:" + page.MediaType + ";base64," + base64.StdEncoding.EncodeToString(page.Bytes)
	answer, _, err := v.chat.complete(ctx, instruction, []contentPart{{Type: "image_url", Image: &imageURL{URL: uri}}})
	return answer, err
}

func (c chatAdapter) complete(ctx context.Context, instruction string, content any) (string, *TokenUsage, error) {
	var resp chatResponse
	req := chatRequest{Model: c.cfg.Model, Messages: []message{{Role: "system", Content: instruction}, {Role: "user", Content: content}}}
	if err := c.cfg.Endpoint.PostJSON(ctx, ChatOperation, req, &resp); err != nil {
		return "", nil, safeCallError(err)
	}
	usage := parseChatUsage(resp.Usage)
	if len(resp.Choices) != 1 {
		return "", usage, ErrResponse
	}
	choice := resp.Choices[0]
	if choice.Finish == "length" && c.graph {
		return "", usage, ErrGraphTruncated
	}
	if choice.Message.Refusal != "" || (choice.Finish != "" && choice.Finish != "stop") || !validText(choice.Message.Content, 64<<10) {
		return "", usage, ErrResponse
	}
	return choice.Message.Content, usage, nil
}

func parseChatUsage(raw json.RawMessage) *TokenUsage {
	var fields struct {
		Prompt     *int64 `json:"prompt_tokens"`     // 供应商报告的输入 Token 数。
		Completion *int64 `json:"completion_tokens"` // 供应商报告的输出 Token 数。
		Total      *int64 `json:"total_tokens"`      // 供应商报告的输入及输出合计。
	}
	// 1. 只接受完整且一致的供应商用量，缺失或格式错误保持未知。
	if json.Unmarshal(raw, &fields) != nil || fields.Prompt == nil || fields.Completion == nil || fields.Total == nil ||
		*fields.Prompt < 0 || *fields.Completion < 0 || *fields.Total < 0 || *fields.Total > 1_000_000_000 ||
		*fields.Prompt > *fields.Total || *fields.Total-*fields.Prompt != *fields.Completion {
		return nil
	}
	return &TokenUsage{Input: *fields.Prompt, Output: *fields.Completion}
}

func validBatch(items []string, limit int) bool {
	if len(items) < 1 || len(items) > limit {
		return false
	}
	remaining := MaxBatchTextBytes
	for _, item := range items {
		remaining -= len(item)
		if remaining < 0 || !validText(item, 16<<10) {
			return false
		}
	}
	return true
}

func validText(text string, limit int) bool {
	return len(text) <= limit && utf8.ValidString(text) && !strings.ContainsRune(text, 0) && strings.TrimSpace(text) != ""
}

func finite(n float64) bool { return !math.IsNaN(n) && !math.IsInf(n, 0) }
