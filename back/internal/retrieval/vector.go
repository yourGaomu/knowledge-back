package retrieval

import (
	"context"
	"strings"
	"unicode/utf8"

	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/opensearch"
)

// BoundVectorSearch 打开已经激活的物理向量索引，用同一 Profile 和授权模型构造可筛选召回端口。
type BoundVectorSearch struct {
	Indexes *opensearch.ShadowVectorIndexes // 向量连接工厂，重用索引映射校验和共享限额。
}

// OpenVectorSearch 按已发布的索引名/UUID、完整 Profile 和模型端口返回检索适配器。索引缺失时返回错误。
func (f BoundVectorSearch) OpenVectorSearch(ctx context.Context, target string, profile embeddingprofile.Profile, embedder modelprovider.EmbeddingProvider) (governance.VectorSearchIndex, error) {
	if f.Indexes == nil {
		return nil, governance.ErrSearchUnavailable
	}
	index, err := f.Indexes.OpenBoundVector(ctx, target, profile, nil)
	if err != nil {
		return nil, err
	}
	return VectorRetriever{Index: index, Embedder: embedder, Profile: profile}, nil
}

// VectorRetriever 将原始检索文本按绑定 Profile 嵌入，并将候选召回委托给独立向量索引。
type VectorRetriever struct {
	Index    opensearch.VectorChannel        // 已绑定物理索引和完整 Profile 的检索/发布适配器。
	Embedder modelprovider.EmbeddingProvider // 受统一模型外发 Gate 约束的 Embedding Provider。
	Profile  embeddingprofile.Profile        // 与索引完全一致的预处理、模型、维度和归一化契约。
}

// Destination 返回底层向量索引的具体物理身份。
func (v VectorRetriever) Destination() string { return v.Index.Destination() }

// ProfileHash 返回与底层物理映射绑定的完整向量空间摘要。
func (v VectorRetriever) ProfileHash() string { return v.Index.ProfileHash() }

// RecallText 对查询文本做受限嵌入后，只返回需要从 PostgreSQL 回查的切片候选。
func (v VectorRetriever) RecallText(ctx context.Context, space string, sequences map[string]int64, withdrawn []string, query string, limit int) ([]governance.SearchCandidate, error) {
	return v.RecallTextWithFilters(ctx, space, sequences, withdrawn, query, limit, governance.SearchFilters{})
}

// RecallTextWithFilters 对查询文本做受限嵌入，并将已校验过滤条件交给向量索引内部执行。
func (v VectorRetriever) RecallTextWithFilters(ctx context.Context, space string, sequences map[string]int64, withdrawn []string, query string, limit int, filters governance.SearchFilters) ([]governance.SearchCandidate, error) {
	if v.Index == nil || v.Embedder == nil || strings.TrimSpace(query) == "" || !utf8.ValidString(query) || utf8.RuneCountInString(query) > governance.SearchMaxQuery || limit < 1 || limit > governance.SearchMaxHits {
		return nil, governance.ErrValidation
	}
	hash, err := v.Profile.Hash()
	if err != nil || hash != v.Index.ProfileHash() {
		return nil, governance.ErrSearchUnavailable
	}
	// 1. Embedding Provider 内部逐次复核用途与凭证；不记录查询文本或向量。
	vectors, err := modelprovider.GenerateEmbeddings(ctx, v.Embedder, []string{query})
	if err != nil || len(vectors) != 1 {
		return nil, governance.ErrSearchUnavailable
	}
	vector, err := v.Profile.PrepareVector(vectors[0])
	if err != nil {
		return nil, governance.ErrSearchUnavailable
	}
	// 2. OpenSearch 在 k-NN 查询内部执行 space/KB/发布序号/撤下版本过滤。
	return v.Index.Recall(ctx, opensearch.VectorQuery{Space: space, Sequences: sequences, Withdrawn: withdrawn, ProfileHash: hash, Vector: vector, Limit: limit, Filters: filters})
}
