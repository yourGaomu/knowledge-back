// Package modelruntime 将受信模型绑定、能力工厂与统一出站客户端装配在一起。
package modelruntime

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"time"

	"myai-knowledge/internal/modelegress"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/registry"
)

type Capability = modelprovider.Capability

const (
	Embed  = modelprovider.Embed
	Rank   = modelprovider.Rank
	Chat   = modelprovider.Chat
	Vision = modelprovider.Vision
	Graph  = modelprovider.Graph
)

// Binding 是治理层从正式授权记录解析出的不可变绑定；不能从 REST 请求直接反序列化。
type Binding struct {
	SpaceID      string         // 绑定的空间身份。
	KBID         string         // 所属知识库；仅合成连接测试可留空。
	EndpointID   string         // 平台批准的端点身份。
	Version      int            // 绑定的端点版本，变更地址不能重用旧版本。
	CredentialID string         // 已绑定的凭证引用，不含 API Key。
	Adapter      string         // 端点协议工厂标识。
	BaseURL      string         // 已批准的端点 Base URL。
	InternalNets []netip.Prefix // 已批准的内部目的网段，外网为空。
	Model        string         // 模型 ID，来自有效的 Profile。
	Dimensions   int            // Embedding Profile 的向量维度。
}

// Gate 每次请求按不可变绑定与目的能力重查授权，再读取当前密钥；不允许错误时换凭证或端点。
type Gate interface {
	// Authorize 返回当前绑定可用的 Key；无权、撤销或配置过期时返回错误。
	Authorize(context.Context, Binding, Capability) (string, error)
}

// Runtime 构造按能力与出站边界隔离的模型实例，不发起探测请求。
type Runtime struct {
	factories    modelprovider.Factories // 首批协议的只读工厂集合。
	gate         Gate                    // 单次调用的权威授权入口。
	graphTimeout time.Duration           // 图谱用途独立的模型调用时限。
}

// New 要求调用方提供权威授权门；缺失时不允许构造可联网的 Runtime。
func New(gate Gate) (*Runtime, error) {
	return NewWithGraphTimeout(gate, modelprovider.DefaultGraphTimeout)
}

// NewWithGraphTimeout 接收权威授权门和图谱时限，返回独立限制图谱调用的运行时。
func NewWithGraphTimeout(gate Gate, graphTimeout time.Duration) (*Runtime, error) {
	if gate == nil {
		return nil, modelegress.ErrConfig
	}
	f, err := modelprovider.NewFactoriesWithGraphTimeout(graphTimeout)
	if err != nil {
		return nil, err
	}
	return &Runtime{factories: f, gate: gate, graphTimeout: graphTimeout}, nil
}

// Embedding 为一个已绑定向量空间构造 Provider。
func (r *Runtime) Embedding(ctx context.Context, binding Binding) (modelprovider.EmbeddingProvider, error) {
	return build(ctx, r, r.factories.Embedding, binding, Embed)
}

// Reranker 为已绑定供应商构造排序 Provider。
func (r *Runtime) Reranker(ctx context.Context, binding Binding) (modelprovider.RerankProvider, error) {
	return build(ctx, r, r.factories.Reranking, binding, Rank)
}

// Chat 为文本生成用途构造 Provider，与图谱抽取的授权单独隔离。
func (r *Runtime) Chat(ctx context.Context, binding Binding) (modelprovider.ChatProvider, error) {
	return build(ctx, r, r.factories.Chat, binding, Chat)
}

// Vision 为可选页面识别用途构造多模态 Provider。
func (r *Runtime) Vision(ctx context.Context, binding Binding) (modelprovider.VisionProvider, error) {
	return build(ctx, r, r.factories.Vision, binding, Vision)
}

// GraphExtractor 构造证据受限的图谱抽取器，使用 graph_extraction 目的授权。
func (r *Runtime) GraphExtractor(ctx context.Context, binding Binding) (modelprovider.GraphExtractor, error) {
	return build(ctx, r, r.factories.Graph, binding, Graph)
}

func build[T any](ctx context.Context, r *Runtime, factories *registry.Registry[modelprovider.Config, T], binding Binding, capability Capability) (T, error) {
	var zero T
	monitor := factories.Instrumentation(binding.Adapter)
	endpoint, err := r.endpoint(binding, capability, monitor)
	if err != nil {
		return zero, err
	}
	return factories.Build(ctx, binding.Adapter, modelprovider.Config{Endpoint: endpoint, Model: binding.Model, Dimensions: binding.Dimensions})
}

// Preflight 复核已批准绑定的协议、实时授权和目的 IP，不发出 HTTP 请求。
func (r *Runtime) Preflight(ctx context.Context, binding Binding, capability Capability) error {
	var monitor *registry.Monitor
	switch capability {
	case Embed:
		monitor = r.factories.Embedding.Instrumentation(binding.Adapter)
	case Rank:
		monitor = r.factories.Reranking.Instrumentation(binding.Adapter)
	case Chat:
		monitor = r.factories.Chat.Instrumentation(binding.Adapter)
	case Vision:
		monitor = r.factories.Vision.Instrumentation(binding.Adapter)
	case Graph:
		monitor = r.factories.Graph.Instrumentation(binding.Adapter)
	}
	endpoint, err := r.endpoint(binding, capability, monitor)
	if err != nil {
		return err
	}
	_, err = registry.Run(ctx, monitor, true, classify, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, endpoint.endpoint.Preflight(ctx)
	})
	return err
}

// Reports 返回各用途的安全计数，供受信进程读取。
func (r *Runtime) Reports() []registry.Report { return r.factories.Reports() }

func (r *Runtime) endpoint(binding Binding, capability Capability, monitor *registry.Monitor) (gatedEndpoint, error) {
	// 1. 协议与能力选择由受信配置决定；不能用聊天权限替代抽取或多模态权限。
	protocol, ok := r.factories.Protocol(capability, binding.Adapter)
	if !ok || monitor == nil {
		return gatedEndpoint{}, registry.ErrUnknownFactory
	}
	if binding.SpaceID == "" || binding.EndpointID == "" || binding.Version < 1 || binding.CredentialID == "" {
		return gatedEndpoint{}, modelegress.ErrConfig
	}
	// 2. 仅构造绑定的协议路径；后续每次调用均通过同一身份和目的能力复核。
	binding.InternalNets = slices.Clone(binding.InternalNets)
	var timeout time.Duration
	if capability == Graph {
		timeout = r.graphTimeout
	}
	endpoint, err := modelegress.New(modelegress.Config{BaseURL: binding.BaseURL, InternalNets: binding.InternalNets, Operation: protocol.Operation, Timeout: timeout, Authorize: func(ctx context.Context) (string, error) {
		// 授权实现不能修改后续调用持有的端点快照。
		verified := binding
		verified.InternalNets = slices.Clone(binding.InternalNets)
		key, err := r.gate.Authorize(ctx, verified, capability)
		if err != nil {
			return "", modelegress.ErrDenied
		}
		return key, nil
	}})
	if err != nil {
		return gatedEndpoint{}, err
	}
	return gatedEndpoint{endpoint: endpoint, monitor: monitor}, nil
}

// gatedEndpoint 把网络层的拒绝原因转换成能力端口认可的公开类别，不传递内部错误原文。
type gatedEndpoint struct {
	endpoint *modelegress.Endpoint // 按用途绑定的出站端口。
	monitor  *registry.Monitor     // 同一协议与用途共享的运行预算。
}

func (e gatedEndpoint) PostJSON(ctx context.Context, operation string, input, output any) error {
	_, err := registry.Run(ctx, e.monitor, false, classify, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, e.endpoint.PostJSON(ctx, operation, input, output)
	})
	if errors.Is(err, modelegress.ErrDenied) {
		return modelprovider.ErrDenied
	}
	if errors.Is(err, modelegress.ErrLimited) {
		return modelprovider.ErrLimited
	}
	if errors.Is(err, modelegress.ErrCredentialRejected) {
		return modelprovider.ErrCredentialRejected
	}
	return err
}

func classify(err error) registry.Outcome {
	switch {
	case errors.Is(err, modelegress.ErrDenied):
		return registry.Denied
	case errors.Is(err, modelegress.ErrConfig):
		return registry.Invalid
	case errors.Is(err, modelegress.ErrLimited):
		return registry.Limited
	default:
		return registry.Failed
	}
}
