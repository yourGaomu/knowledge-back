package main

import (
	"context"
	"log/slog"
	"time"

	"myai-knowledge/internal/ingest"
	"myai-knowledge/internal/registry"
	"myai-knowledge/internal/retrieval"
)

// observeFactories 每分钟采集一次内部运行状态；不公开运维 API，不启用未接入的工厂。
func observeFactories(ctx context.Context, logger *slog.Logger, bm25 retrieval.BM25Channel, parser ingest.GRPCParser, reports []func() []registry.Report) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			observeFactoryTick(ctx, logger, bm25, parser, reports)
		}
	}
}

func observeFactoryTick(ctx context.Context, logger *slog.Logger, bm25 retrieval.BM25Channel, parser ingest.GRPCParser, reports []func() []registry.Report) {
	// 1. 只探测已绑定的依赖，不调整发布或检索开关。
	if bm25 != nil {
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := bm25.Check(probe)
		cancel()
		if err != nil && ctx.Err() == nil {
			logger.Warn("关键词检索工厂健康检查未通过", "event", "extensions.probe_failed", "id", retrieval.BM25OpenSearch)
		}
	}
	p, err := parser.Status(ctx)
	if ctx.Err() != nil {
		return
	}
	if err != nil || !p.GetReady() || len(p.GetEngines()) < 1 || len(p.GetEngines()) > 128 {
		logger.Warn("解析工厂状态读取未通过", "event", "extensions.probe_failed", "id", "python_parser_v1")
	} else {
		// 2. 仅输出声明标识和数字，不转发异常、连接或请求内容。
		for _, engine := range p.GetEngines() {
			if registry.ValidID(engine.GetEngineId()) {
				logger.Info("解析工厂运行计数", "event", "extensions.parser_stats", "id", engine.GetEngineId(),
					"ok", engine.GetOk(), "invalid", engine.GetInvalid(), "failed", engine.GetFailed(),
					"canceled", engine.GetCanceled(), "elapsed_ms", engine.GetElapsedMs())
			}
		}
	}
	for _, read := range reports {
		for _, report := range read() {
			logger.Info("扩展工厂运行计数", "event", "extensions.go_stats", "id", report.ID, "capability", report.Capability,
				"work", report.Calls.Work, "health", report.Calls.Health, "in_flight", report.Calls.InFlight)
		}
	}
}
