package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/graphsearch"
	"myai-knowledge/internal/healthcheck"
	"myai-knowledge/internal/registry"
)

// configureGraphProjection 读取运维配置并装配图谱投影。全部连接参数留空时返回关闭状态。
// 参数为启动上下文、治理服务、正式发布状态和专用日志器；返回 Worker、探针及脱敏运行指标。
func configureGraphProjection(ctx context.Context, auth *governance.Service, publicationEnabled bool, logger *slog.Logger) (*governance.GraphProjectionWorker, healthcheck.CheckFunc, func() []registry.Report, error) {
	cfg := graphsearch.Config{Endpoint: strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_URL")),
		Database: strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_DATABASE")),
		Username: strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_WRITE_USER")), Password: os.Getenv("KNOWLEDGE_NEO4J_WRITE_PASSWORD")}
	// 1. 未配置时保持关闭，部分配置会返回可定位且不含密钥的错误。
	if cfg.Username == "" && cfg.Password == "" {
		return nil, nil, nil, nil
	}
	if !publicationEnabled || !auth.SpaceModelsEnabled() {
		return nil, nil, nil, errors.New("图谱投影需要正式 BM25 发布索引和空间凭证密钥环")
	}
	budget, err := graphBudgetFromEnv()
	if err != nil {
		return nil, nil, nil, err
	}
	// 2. Neo4j 故障由健康探针与任务退避报告，基础检索可继续启动。
	projectors, err := graphsearch.NewProjectionRegistry()
	if err != nil {
		return nil, nil, nil, safeStartupError("注册图谱投影", err)
	}
	projector, err := projectors.Build(ctx, graphsearch.Neo4jProjection, cfg)
	if err != nil {
		return nil, nil, nil, errors.New("Neo4j 图谱投影连接配置无效")
	}
	return &governance.GraphProjectionWorker{Auth: auth, Target: projector, Budget: budget, Logger: logger},
		func(ctx context.Context) (string, error) { return "", projector.Check(ctx) }, projectors.Reports, nil
}

func graphBudgetFromEnv() (governance.GraphBudget, error) {
	const mib = 1 << 20
	var values [4]int
	for i, entry := range []struct {
		key      string
		fallback int
		max      int
	}{
		{"KNOWLEDGE_GRAPH_SPACE_DAILY_CALLS", 10000, 1000000},
		{"KNOWLEDGE_GRAPH_KB_DAILY_CALLS", 2000, 1000000},
		{"KNOWLEDGE_GRAPH_SPACE_DAILY_INPUT_MIB", 32, 8192},
		{"KNOWLEDGE_GRAPH_KB_DAILY_INPUT_MIB", 8, 8192},
	} {
		raw := getEnv(entry.key, strconv.Itoa(entry.fallback))
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > entry.max {
			return governance.GraphBudget{}, errors.New(entry.key + " 超出有效范围")
		}
		values[i] = value
	}
	if values[1] > values[0] || values[3] > values[2] {
		return governance.GraphBudget{}, errors.New("知识库图谱日预算不得超过空间日预算")
	}
	return governance.GraphBudget{SpaceCalls: values[0], KBCalls: values[1], SpaceInputBytes: int64(values[2]) * mib, KBInputBytes: int64(values[3]) * mib}, nil
}

// configureGraphRead 接收已装配的检索和预期 Neo4j 目标，绑定独立只读账号并返回通道和监控。
func configureGraphRead(ctx context.Context, search *governance.SearchService) (graphsearch.Channel, func() []registry.Report, error) {
	user, password := strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_READ_USER")), os.Getenv("KNOWLEDGE_NEO4J_READ_PASSWORD")
	if user == "" && password == "" {
		return nil, nil, nil
	}
	if search == nil || user == "" || password == "" || user == strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_WRITE_USER")) {
		return nil, nil, errors.New("图谱查询需要正式发布索引和独立 Neo4j 只读凭证")
	}
	reg, err := graphsearch.NewRegistry()
	if err != nil {
		return nil, nil, safeStartupError("注册图谱查询", err)
	}
	channel, err := reg.Build(ctx, graphsearch.Neo4jEvidence, graphsearch.Config{Endpoint: strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_URL")),
		Database: strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_DATABASE")), Username: user, Password: password})
	if err != nil {
		return nil, nil, errors.New("Neo4j 图谱查询配置无效")
	}
	return channel, reg.Reports, nil
}
