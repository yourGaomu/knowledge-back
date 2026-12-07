// Package modelprovider 定义模型能力端口及首批协议工厂，不负责端点授权、凭证及网络出站。
package modelprovider

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"myai-knowledge/internal/registry"
)

const (
	OpenAIEmbeddings     = "openai_embeddings"      // OpenAI-compatible Embeddings API。
	OpenAIChat           = "openai_chat"            // OpenAI-compatible 文本 Chat API。
	OpenAIMultimodalChat = "openai_multimodal_chat" // OpenAI-compatible 多模态 Chat API。
	CohereRerank         = "cohere_rerank"          // Cohere v2 Rerank API。
	BailianRerank        = "bailian_rerank"         // 百炼原生 DashScope Rerank API。
)

const (
	EmbeddingsOperation = "embeddings"                              // 相对于批准的 OpenAI-compatible Base URL。
	ChatOperation       = "chat/completions"                        // 文本及多模态共用的固定相对操作。
	CohereOperation     = "rerank"                                  // 相对于 Cohere v2 Base URL。
	BailianOperation    = "services/rerank/text-rerank/text-rerank" // 相对于 DashScope 原生 API Base URL。
)

type Capability string

const (
	Embed  Capability = "embedding"
	Rank   Capability = "rerank"
	Chat   Capability = "chat"
	Vision Capability = "vlm"
	Graph  Capability = "graph_extraction"
)

const DefaultGraphTimeout = 60 * time.Second // 图谱抽取默认的单次模型调用上限。

// Protocol 描述注册的能力契约及唯一外发操作，不包含端点地址或凭证。
type Protocol struct {
	Version   int    // 本地适配契约版本，不等同于厂商 API 路径版本。
	Operation string // 连接到已批准 Base URL 时唯一准许的相对路径。
}

type protocolKey struct {
	capability Capability // 此调用所要求的授权用途。
	adapter    string     // 工厂注册 ID。
}

var (
	ErrConfig             = errors.New("模型适配器配置无效")
	ErrInput              = errors.New("模型请求参数无效")
	ErrResponse           = errors.New("模型响应格式或结果无效")
	ErrCall               = errors.New("模型端点调用失败")
	ErrDenied             = errors.New("模型调用未获授权")
	ErrLimited            = registry.ErrLimited
	ErrCredentialRejected = errors.New("模型端点拒绝凭证")
)

// JSONEndpoint 由通过授权的出站边界提供。实现须绑定端点、凭证与调用权限，限制响应大小，不跟随跳转。
// 接口刻意不接收 Base URL 或凭证；协议适配器无法自己连接网络。
type JSONEndpoint interface {
	// PostJSON 向已绑定端点提交固定协议的相对操作路径；输出为解码后的指定结构。
	PostJSON(ctx context.Context, operation string, input, output any) error
}

// Config 是从受信模型 Profile 读取的构造参数，不含网络配置或明文凭证。
type Config struct {
	Endpoint   JSONEndpoint // 已批准、限用途的调用边界。
	Model      string       // Provider 里的模型标识。
	Dimensions int          // 向量契约维度；只在 Embedding 使用。
}

type EmbeddingProvider interface {
	// Embed 按原输入顺序返回向量，每个向量必须符合配置维度。
	Embed(context.Context, []string) ([][]float32, error)
}

// EmbeddingUsage 保存 Embedding 供应商明确报告的 Token 字段；缺失字段不推算。
type EmbeddingUsage struct {
	InputTokens *int64 // 供应商报告的输入 Token 数；未知时为空。
	TotalTokens *int64 // 供应商报告的总 Token 数；未知时为空。
}

// EmbeddingUsageProvider 是可选用量扩展；不实现它的 Provider 仍可通过基础 EmbeddingProvider 工作。
type EmbeddingUsageProvider interface {
	// EmbedWithUsage 生成向量并返回供应商原报用量；用量缺失不影响向量结果。
	// 入参为上下文和有序文本批次；出参为对应向量、可选用量和脱敏错误。
	EmbedWithUsage(context.Context, []string) ([][]float32, *EmbeddingUsage, error)
}

// EmbeddingUsageRecorder 接收每一次 Embedding Provider 调用的用量；usage 为空表示未获供应商用量。
type EmbeddingUsageRecorder interface {
	// RecordEmbeddingCall 记录单次 Provider 结果；实现应线程安全，不能保存文本或向量。
	RecordEmbeddingCall(usage *EmbeddingUsage, callErr error)
}

// EmbeddingUsageSnapshot 是一次业务操作中多次 Provider 调用的用量汇总及字段覆盖数。
type EmbeddingUsageSnapshot struct {
	Calls              int   // 已执行的 Embedding Provider 调用数。
	ReportedCalls      int   // 至少报告一个用量字段的调用数。
	InputReportedCalls int   // 报告输入 Token 数的调用数。
	TotalReportedCalls int   // 报告总 Token 数的调用数。
	FailedCalls        int   // Provider 返回失败的调用数。
	DeniedCalls        int   // Provider 被外发 Gate 拒绝的调用数。
	InputTokens        int64 // 已报告输入 Token 数的合计；仅覆盖已报告调用。
	TotalTokens        int64 // 已报告总 Token 数的合计；仅覆盖已报告调用。
}

// EmbeddingUsageLedger 并发汇总一次操作的模型用量，不保存输入文本或返回向量。
type EmbeddingUsageLedger struct {
	mu      sync.Mutex
	summary EmbeddingUsageSnapshot
}

// NewEmbeddingUsageLedger 创建空用量账本。
func NewEmbeddingUsageLedger() *EmbeddingUsageLedger { return &EmbeddingUsageLedger{} }

// RecordEmbeddingCall 以锁保护地累加一次调用及供应商明确报告的用量字段。
func (l *EmbeddingUsageLedger) RecordEmbeddingCall(usage *EmbeddingUsage, callErr error) {
	if l == nil {
		return
	}
	if errors.Is(callErr, ErrInput) || errors.Is(callErr, ErrConfig) {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.summary.Calls++
	if callErr != nil {
		l.summary.FailedCalls++
	}
	if errors.Is(callErr, ErrDenied) {
		l.summary.DeniedCalls++
	}
	if usage == nil {
		return
	}
	inputValid := usage.InputTokens != nil && *usage.InputTokens >= 0
	totalValid := usage.TotalTokens != nil && *usage.TotalTokens >= 0
	if inputValid || totalValid {
		l.summary.ReportedCalls++
	}
	if inputValid {
		l.summary.InputReportedCalls++
		l.summary.InputTokens = addTokenTotal(l.summary.InputTokens, *usage.InputTokens)
	}
	if totalValid {
		l.summary.TotalReportedCalls++
		l.summary.TotalTokens = addTokenTotal(l.summary.TotalTokens, *usage.TotalTokens)
	}
}

// addTokenTotal 饱和累加非负 Token 数，避免长任务或异常 Provider 造成整数溢出。
func addTokenTotal(current, next int64) int64 {
	max := int64(^uint64(0) >> 1)
	if next > max-current {
		return max
	}
	return current + next
}

// Snapshot 返回当前汇总的值副本，不暴露内部同步状态。
func (l *EmbeddingUsageLedger) Snapshot() EmbeddingUsageSnapshot {
	if l == nil {
		return EmbeddingUsageSnapshot{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.summary
}

type embeddingUsageRecorderKey struct{}

// WithEmbeddingUsageRecorder 将受信的内部用量记录器绑定到一次业务调用上下文。
func WithEmbeddingUsageRecorder(ctx context.Context, recorder EmbeddingUsageRecorder) context.Context {
	if recorder == nil {
		return ctx
	}
	return context.WithValue(ctx, embeddingUsageRecorderKey{}, recorder)
}

// GenerateEmbeddings 通过基础或可选扩展接口生成向量，并向当前受信记录器报告一次调用。
// 入参为上下文、已绑定 Provider 和有序文本；出参为按输入顺序排列的向量及脱敏错误。
func GenerateEmbeddings(ctx context.Context, provider EmbeddingProvider, inputs []string) ([][]float32, error) {
	if provider == nil {
		return nil, ErrConfig
	}
	if usageProvider, ok := provider.(EmbeddingUsageProvider); ok {
		vectors, usage, err := usageProvider.EmbedWithUsage(ctx, inputs)
		recordEmbeddingCall(ctx, usage, err)
		return vectors, err
	}
	vectors, err := provider.Embed(ctx, inputs)
	recordEmbeddingCall(ctx, nil, err)
	return vectors, err
}

func recordEmbeddingCall(ctx context.Context, usage *EmbeddingUsage, callErr error) {
	recorder, _ := ctx.Value(embeddingUsageRecorderKey{}).(EmbeddingUsageRecorder)
	if recorder != nil {
		recorder.RecordEmbeddingCall(usage, callErr)
	}
}

type RerankProvider interface {
	// Rerank 为已复核授权的候选重排，结果指向输入位置，不返回远端切片正文。
	Rerank(context.Context, string, []string, int) ([]Reranked, error)
}

// RerankUsage 保存重排供应商明确返回的用量字段；未提供的字段保持 nil，不做推算。
type RerankUsage struct {
	InputTokens        *int64   // 供应商报告的输入 Token 数；未知时为空。
	OutputTokens       *int64   // 供应商报告的输出 Token 数；未知时为空。
	TotalTokens        *int64   // 供应商报告的总 Token 数；未知时为空。
	BilledInputTokens  *int64   // 供应商报告的计费输入 Token 数；未知时为空。
	BilledOutputTokens *int64   // 供应商报告的计费输出 Token 数；未知时为空。
	SearchUnits        *float64 // 供应商报告的搜索计费单位；未知时为空。
}

// RerankUsageProvider 是可选的重排用量扩展；不实现它的旧适配器仍可通过 RerankProvider 工作。
type RerankUsageProvider interface {
	// RerankWithUsage 对已授权候选执行重排并返回供应商原报用量；用量缺失不影响排序结果。
	// 入参为上下文、查询、候选正文和结果上限；出参为候选索引及分数、可选用量和脱敏错误。
	RerankWithUsage(context.Context, string, []string, int) ([]Reranked, *RerankUsage, error)
}

type ChatProvider interface {
	// Complete 输入受信指令和用户内容，返回非流式文本或安全错误。
	Complete(ctx context.Context, instruction, text string) (string, error)
}

type VisionProvider interface {
	// ReadPage 输入受信指令和页面图像；图像内联，不接受任意远程 URL。
	ReadPage(ctx context.Context, instruction string, page ImagePage) (string, error)
}

type ImagePage struct {
	MediaType string // image/png 或 image/jpeg。
	Bytes     []byte // 已选页图的二进制内容。
}

type Reranked struct {
	Index int     // 相对于输入候选列表的零基位置。
	Score float64 // 该模型输出的相关性分数，仅供同一次调用内比较。
}

// Fact 是待审查的图谱抽取事实，证据必须在一个源切片内定位。
type Fact struct {
	Subject        string   // 关系起点实体。
	Predicate      string   // 关系类别或关系名称。
	Object         string   // 关系终点实体。
	SubjectAliases []string // 同一证据中明确出现的起点实体简称或别名。
	ObjectAliases  []string // 同一证据中明确出现的终点实体简称或别名。
	Evidence       string   // 可在输入原文逐字找到的证据。
	StartRune      int      // 零基 Unicode 起始偏移，包含此位置。
	EndRune        int      // Unicode 结束偏移，不含此位置。
}

type GraphExtractor interface {
	// Extract 接收已授权切片原文，返回核实的事实及可选供应商用量。事实校验失败时仍可返回用量。
	Extract(context.Context, string) (GraphExtraction, error)
}

// TokenUsage 表示供应商明确报告且字段一致的 Token 用量。
type TokenUsage struct {
	Input  int64 // 输入 Token 数。
	Output int64 // 输出 Token 数。
}

// GraphExtraction 是单次图谱模型调用的有界结果。
type GraphExtraction struct {
	Facts []Fact      // 原文验证通过的事实，失败时为空。
	Usage *TokenUsage // 可选供应商用量，未返回或无效时为空。
}

// Factories 分别装配能力，避免通过错误的协议构造其他能力或回退到默认供应商。
type Factories struct {
	Embedding *registry.Registry[Config, EmbeddingProvider] // 只认 Embedding 适配器标识。
	Reranking *registry.Registry[Config, RerankProvider]    // 只认 Rerank 适配器标识。
	Chat      *registry.Registry[Config, ChatProvider]      // 只认文本 Chat 标识。
	Vision    *registry.Registry[Config, VisionProvider]    // 只认接受页图的标识。
	Graph     *registry.Registry[Config, GraphExtractor]    // 只认图谱抽取实现标识。
	protocols map[protocolKey]Protocol                      // 与构造器同处注册的协议声明。
}

// NewFactories 注册 V1 协议，构造器不发出探测或其他网络请求。
func NewFactories() (f Factories, err error) {
	return NewFactoriesWithGraphTimeout(DefaultGraphTimeout)
}

// NewFactoriesWithGraphTimeout 按给定图谱时限注册能力，返回工厂集合或注册错误。
func NewFactoriesWithGraphTimeout(graphTimeout time.Duration) (f Factories, err error) {
	f.protocols = make(map[protocolKey]Protocol)
	if f.Embedding, err = registry.New(register(&f, Embed, OpenAIEmbeddings, EmbeddingsOperation, newEmbeddings)); err != nil {
		return Factories{}, err
	}
	if f.Reranking, err = registry.New(
		register(&f, Rank, CohereRerank, CohereOperation, newCohere),
		register(&f, Rank, BailianRerank, BailianOperation, newBailian),
	); err != nil {
		return Factories{}, err
	}
	if f.Chat, err = registry.New(register(&f, Chat, OpenAIChat, ChatOperation, newTextChat)); err != nil {
		return Factories{}, err
	}
	if f.Vision, err = registry.New(register(&f, Vision, OpenAIMultimodalChat, ChatOperation, newVision)); err != nil {
		return Factories{}, err
	}
	graph := register(&f, Graph, OpenAIChat, ChatOperation, func(_ context.Context, cfg Config) (GraphExtractor, error) {
		if !validModel(cfg) || cfg.Dimensions != 0 {
			return nil, ErrConfig
		}
		return chatExtractor{chat: chatAdapter{cfg: cfg, graph: true}}, nil
	})
	graph.Spec.Limits.Timeout = graphTimeout
	if f.Graph, err = registry.New(graph); err != nil {
		return Factories{}, err
	}
	return f, nil
}

func register[T any](f *Factories, capability Capability, adapter, operation string, build func(context.Context, Config) (T, error)) registry.Entry[Config, T] {
	f.protocols[protocolKey{capability: capability, adapter: adapter}] = Protocol{Version: 1, Operation: operation}
	fields := []registry.Field{{Name: "model", Type: "string", Required: true, Rule: "模型 ID，最多 200 字节"},
		{Name: "endpoint", Type: "reference", Required: true, Rule: "经平台批准且绑定凭证、用途的出站端口"}}
	if capability == Embed {
		fields = append(fields, registry.Field{Name: "dimensions", Type: "integer", Required: true, Rule: "1–4096"})
	}
	return registry.Entry[Config, T]{ID: adapter, Spec: registry.Spec{Version: 1, Capability: string(capability), Fields: fields,
		Health: registry.PolicyPreflight, Limits: registry.Limits{Timeout: 15 * time.Second, MaxInFlight: 8, PerSecond: 16, Burst: 16,
			InputBudget: "协议各自校验文本及批量；出站请求和响应各不超过 8 MiB"}},
		Build: func(ctx context.Context, cfg Config, _ *registry.Monitor) (T, error) { return build(ctx, cfg) }}
}

// Reports 汇总各模型用途的出站操作与预检计数。
func (f Factories) Reports() []registry.Report {
	return slices.Concat(f.Embedding.Reports(), f.Reranking.Reports(), f.Chat.Reports(), f.Vision.Reports(), f.Graph.Reports())
}

// Protocol 返回指定能力与适配器的契约声明；未注册组合返回 false，不回退到别的用途。
func (f Factories) Protocol(capability Capability, adapter string) (Protocol, bool) {
	p, ok := f.protocols[protocolKey{capability: capability, adapter: adapter}]
	return p, ok
}

func validModel(cfg Config) bool {
	return cfg.Endpoint != nil && strings.TrimSpace(cfg.Model) == cfg.Model && validText(cfg.Model, 200) && !strings.ContainsAny(cfg.Model, "\t\r\n")
}

// safeCallError 只保留可判断的错误类别，避免上层意外输出供应商原始响应。
func safeCallError(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, ErrDenied):
		return ErrDenied
	case errors.Is(err, ErrLimited):
		return ErrLimited
	case errors.Is(err, ErrCredentialRejected):
		return ErrCredentialRejected
	default:
		return ErrCall
	}
}
