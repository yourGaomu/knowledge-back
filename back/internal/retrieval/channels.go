package retrieval

import (
	"context"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/graphsearch"
	"myai-knowledge/internal/opensearch"
	"myai-knowledge/internal/registry"
)

const BM25OpenSearch = "opensearch_bm25"

type BM25Channel interface {
	governance.SearchIndex
	governance.PublicationIndex
	governance.WithdrawalCleanupIndex
	governance.ChunkProjectionIndex
	governance.DocumentMetadataProjectionIndex
	// Check 验证已绑定的物理索引身份，不提交检索正文。
	Check(context.Context) error
}

// ChannelFactories 统一发现已实现通道；查询入参保持各自类型，不能混用向量和文本模型。
type ChannelFactories struct {
	BM25   *registry.Registry[opensearch.Config, BM25Channel]                    // 关键词发布、召回及投影清理。
	Vector *registry.Registry[opensearch.VectorConfig, opensearch.VectorChannel] // 独立向量 Profile 召回。
	Graph  *registry.Registry[graphsearch.Config, graphsearch.Channel]           // 限域图谱证据召回。
}

// NewChannelFactories 构造类型化通道注册表，不自动连接、切换或开启检索能力。
func NewChannelFactories() (f ChannelFactories, err error) {
	if f.BM25, err = registry.New(registry.Entry[opensearch.Config, BM25Channel]{ID: BM25OpenSearch, Build: bindBM25,
		Spec: opensearch.RecallSpec("bm25_recall", "授权范围内最多 50 个候选；写入依旧由队列与批次预算约束", "具体 BM25 物理索引", nil)}); err != nil {
		return ChannelFactories{}, err
	}
	if f.Vector, err = opensearch.NewVectorRegistry(); err != nil {
		return ChannelFactories{}, err
	}
	if f.Graph, err = graphsearch.NewRegistry(); err != nil {
		return ChannelFactories{}, err
	}
	return f, nil
}

func bindBM25(ctx context.Context, cfg opensearch.Config, monitor *registry.Monitor) (BM25Channel, error) {
	adapter, err := opensearch.NewBM25(cfg)
	if err != nil {
		return nil, err
	}
	p, err := adapter.BindPublisher(ctx)
	if err != nil {
		return nil, err
	}
	return monitoredBM25{Publisher: p, monitor: monitor}, nil
}

type monitoredBM25 struct {
	*opensearch.Publisher                   // 已绑定的物理库；发布端口的行为不变。
	monitor               *registry.Monitor // 共用的在线召回与探针限额。
}

func (b monitoredBM25) Check(ctx context.Context) error {
	_, err := registry.Run(ctx, b.monitor, true, nil, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, b.Publisher.Check(ctx)
	})
	return err
}

func (b monitoredBM25) Recall(ctx context.Context, space string, seqs map[string]int64, excluded []string, query string, limit int) ([]governance.SearchCandidate, error) {
	return b.RecallWithFilters(ctx, space, seqs, excluded, query, limit, governance.SearchFilters{})
}

// RecallWithFilters 通过统一 Registry 监控执行带类型化过滤的 BM25 召回。
func (b monitoredBM25) RecallWithFilters(ctx context.Context, space string, seqs map[string]int64, excluded []string, query string, limit int, filters governance.SearchFilters) ([]governance.SearchCandidate, error) {
	return registry.Run(ctx, b.monitor, false, opensearch.ClassifyRecall, func(ctx context.Context) ([]governance.SearchCandidate, error) {
		return b.Publisher.RecallWithFilters(ctx, space, seqs, excluded, query, limit, filters)
	})
}
