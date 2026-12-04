package ingest

import (
	"context"
	"errors"
	"sort"
)

// ParserRouter 是解析策略的唯一选择入口，负责阻止故障时的隐式回退。
type ParserRouter struct {
	parsers    map[string]Parser // 已注册的策略实现。
	strategies []ParserStrategy  // 只读展示快照。
}

// NewParserRouter 注册 gRPC 必选策略及可选 OpenSandbox 策略。
func NewParserRouter(grpcParser Parser, sandboxParser Parser) (*ParserRouter, error) {
	if grpcParser == nil {
		return nil, errors.New("grpc 解析策略不能为空")
	}
	parsers := map[string]Parser{ParserStrategyGRPCV1: grpcParser}
	strategies := []ParserStrategy{{ID: ParserStrategyGRPCV1, DisplayName: "Python gRPC 解析", Available: true, Status: "ready"}}
	if sandboxParser != nil {
		parsers[ParserStrategyOpenSandboxV1] = sandboxParser
		strategies = append(strategies, ParserStrategy{ID: ParserStrategyOpenSandboxV1, DisplayName: "OpenSandbox 沙盒解析", Available: true, Status: "ready"})
	} else {
		strategies = append(strategies, ParserStrategy{ID: ParserStrategyOpenSandboxV1, DisplayName: "OpenSandbox 沙盒解析", Available: false, Status: "unconfigured"})
	}
	sort.Slice(strategies, func(i, j int) bool { return strategies[i].ID < strategies[j].ID })
	return &ParserRouter{parsers: parsers, strategies: strategies}, nil
}

// Resolve 根据 Attempt 快照返回策略；空标识只兼容迁移前的旧记录并使用默认 gRPC。
func (r *ParserRouter) Resolve(_ context.Context, strategyID string) (Parser, error) {
	if strategyID == "" {
		strategyID = ParserStrategyGRPCV1
	}
	parser, ok := r.parsers[strategyID]
	if !ok {
		return nil, ErrParserStrategyUnavailable
	}
	return parser, nil
}

// Strategies 返回副本，避免调用方修改路由器内部状态。
func (r *ParserRouter) Strategies() []ParserStrategy {
	result := make([]ParserStrategy, len(r.strategies))
	copy(result, r.strategies)
	return result
}

// Check 检查指定策略；未提供专用探针时使用最小合成 Markdown。
func (r *ParserRouter) Check(ctx context.Context, strategyID string) error {
	parser, err := r.Resolve(ctx, strategyID)
	if err != nil {
		return err
	}
	if probe, ok := parser.(ParserProbe); ok {
		return probe.Check(ctx)
	}
	_, err = parser.Parse(ctx, "health.md", []byte("# health\nready"))
	return err
}
