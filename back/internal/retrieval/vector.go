package retrieval

import (
	"context"
	"errors"
	"math"
	"strings"
	"unicode/utf8"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/opensearch"
)

// VectorRetriever 将原始检索文本按绑定 Profile 嵌入，并将候选召回委托给独立向量索引。
type VectorRetriever struct {
	Index    opensearch.VectorChannel        // 已绑定物理索引和完整 Profile 的检索/发布适配器。
	Embedder modelprovider.EmbeddingProvider // 受统一模型外发 Gate 约束的 Embedding Provider。
	Profile  opensearch.VectorProfile        // 与索引完全一致的预处理、模型、维度和归一化契约。
}

// Destination 返回底层向量索引的具体物理身份。
func (v VectorRetriever) Destination() string { return v.Index.Destination() }

// ProfileHash 返回与底层物理映射绑定的完整向量空间摘要。
func (v VectorRetriever) ProfileHash() string { return v.Index.ProfileHash() }

// RecallText 对查询文本做受限嵌入后，只返回需要从 PostgreSQL 回查的切片候选。
func (v VectorRetriever) RecallText(ctx context.Context, space string, sequences map[string]int64, withdrawn []string, query string, limit int) ([]governance.SearchCandidate, error) {
	if v.Index == nil || v.Embedder == nil || strings.TrimSpace(query) == "" || !utf8.ValidString(query) || utf8.RuneCountInString(query) > governance.SearchMaxQuery || limit < 1 || limit > governance.SearchMaxHits {
		return nil, governance.ErrValidation
	}
	hash, err := v.Profile.Hash()
	if err != nil || hash != v.Index.ProfileHash() {
		return nil, governance.ErrSearchUnavailable
	}
	// 1. Embedding Provider 内部逐次复核用途与凭证；不记录查询文本或向量。
	vectors, err := v.Embedder.Embed(ctx, []string{query})
	if err != nil || len(vectors) != 1 || len(vectors[0]) != v.Profile.Dimensions {
		return nil, governance.ErrSearchUnavailable
	}
	vector := vectors[0]
	norm := 0.0
	for _, component := range vector {
		if math.IsNaN(float64(component)) || math.IsInf(float64(component), 0) {
			return nil, governance.ErrSearchUnavailable
		}
		norm += float64(component) * float64(component)
	}
	if norm == 0 {
		return nil, errors.New("嵌入模型返回零向量")
	}
	if v.Profile.Normalization == "unit_l2" {
		length := float32(math.Sqrt(norm))
		for i := range vector {
			vector[i] /= length
		}
	}
	// 2. OpenSearch 在 k-NN 查询内部执行 space/KB/发布序号/撤下版本过滤。
	return v.Index.Recall(ctx, opensearch.VectorQuery{Space: space, Sequences: sequences, Withdrawn: withdrawn, ProfileHash: hash, Vector: vector, Limit: limit})
}
