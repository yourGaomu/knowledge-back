package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/graphsearch"
	"myai-knowledge/internal/healthcheck"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/registry"
)

// graphModelTimeoutFromEnv 返回部署设置的抽取时限，缺省 60 秒，非法值返回配置错误。
func graphModelTimeoutFromEnv() (time.Duration, error) {
	const key = "KNOWLEDGE_GRAPH_MODEL_TIMEOUT_SECONDS"
	value, err := strconv.Atoi(getEnv(key, strconv.Itoa(int(modelprovider.DefaultGraphTimeout/time.Second))))
	if err != nil || value < 15 || value > 65 {
		return 0, errors.New(key + " 必须为 15 至 65 秒")
	}
	return time.Duration(value) * time.Second, nil
}

// configureGraphProjection 读取运维配置并装配图谱投影。全部连接参数留空时返回关闭状态。
// 参数为启动上下文、治理服务、正式发布状态和专用日志器；返回 Worker、探针及脱敏运行指标。
func configureGraphProjection(ctx context.Context, auth *governance.Service, publicationEnabled bool, logger *slog.Logger) (*governance.GraphProjectionWorker, healthcheck.CheckFunc, func() []registry.Report, error) {
	// 1. 完全未配置时保持关闭，且不要求部署一个未启用功能的 CA 文件。
	user, password := strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_WRITE_USER")), os.Getenv("KNOWLEDGE_NEO4J_WRITE_PASSWORD")
	if user == "" && password == "" {
		return nil, nil, nil, nil
	}
	if user == "" || password == "" {
		return nil, nil, nil, errors.New("Neo4j 投影账号和密码必须成对配置")
	}
	// 2. 读取写入账号和受信 CA；证书读取失败时不降级到不校验 TLS 的连接。
	cfg, err := neo4jConfigFromEnv("KNOWLEDGE_NEO4J_WRITE_USER", "KNOWLEDGE_NEO4J_WRITE_PASSWORD")
	if err != nil {
		return nil, nil, nil, err
	}
	if !publicationEnabled || !auth.SpaceModelsEnabled() {
		return nil, nil, nil, errors.New("图谱投影需要正式 BM25 发布索引和空间凭证密钥环")
	}
	budget, err := graphBudgetFromEnv()
	if err != nil {
		return nil, nil, nil, err
	}
	// 3. Neo4j 故障由健康探针与任务退避报告，基础检索可继续启动。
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

// configureGraphRead 接收已装配的检索和预期 Neo4j 目标，绑定查询用途账号并返回通道和监控。
func configureGraphRead(ctx context.Context, search *governance.SearchService) (graphsearch.Channel, func() []registry.Report, error) {
	user, password := strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_READ_USER")), os.Getenv("KNOWLEDGE_NEO4J_READ_PASSWORD")
	if user == "" && password == "" {
		return nil, nil, nil
	}
	if search == nil || user == "" || password == "" || user == strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_WRITE_USER")) {
		return nil, nil, errors.New("图谱查询需要正式发布索引和不同于投影用途的 Neo4j 凭证")
	}
	// 1. 读取查询用途账号连接参数；Community 版本的账号权限仍由 Neo4j 本身决定。
	cfg, err := neo4jConfigFromEnv("KNOWLEDGE_NEO4J_READ_USER", "KNOWLEDGE_NEO4J_READ_PASSWORD")
	if err != nil {
		return nil, nil, err
	}
	reg, err := graphsearch.NewRegistry()
	if err != nil {
		return nil, nil, safeStartupError("注册图谱查询", err)
	}
	channel, err := reg.Build(ctx, graphsearch.Neo4jEvidence, cfg)
	if err != nil {
		return nil, nil, errors.New("Neo4j 图谱查询配置无效")
	}
	return channel, reg.Reports, nil
}

// neo4jConfigFromEnv 读取 Neo4j Query API 连接信息和可选的内部 CA 根证书。
// 入参：usernameKey 与 passwordKey 为部署环境中的账号变量名，分别绑定读或写用途。
// 出参：完整 Neo4j 连接配置；CA 缺失、非普通文件、超限或不可读时返回不含路径和凭证的安全错误。
func neo4jConfigFromEnv(usernameKey, passwordKey string) (graphsearch.Config, error) {
	// 1. 先读取连接及用途专属账号；不在日志或错误中包含凭证值。
	cfg := graphsearch.Config{Endpoint: strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_URL")),
		Database: strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_DATABASE")),
		Username: strings.TrimSpace(os.Getenv(usernameKey)), Password: os.Getenv(passwordKey)}
	// 2. 未配置内部 CA 时继续使用系统根证书；CA 路径仅作为信任扩展。
	caPath := strings.TrimSpace(os.Getenv("KNOWLEDGE_NEO4J_CA_FILE"))
	if caPath == "" {
		return cfg, nil
	}
	info, err := os.Stat(caPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 1<<20 {
		return graphsearch.Config{}, errors.New("Neo4j CA 文件不可读或大小无效")
	}
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		return graphsearch.Config{}, errors.New("无法读取 Neo4j CA 文件")
	}
	cfg.CACertPEM = caPEM
	return cfg, nil
}
