package opensearch

import (
	"context"
	"errors"
	"strings"

	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/registry"
)

// ShadowVectorIndexes 创建或重开具有独立物理代次的向量索引。
type ShadowVectorIndexes struct {
	connection Config                                          // 受信任的 OpenSearch 连线配置，索引名由任务提供。
	registry   *registry.Registry[VectorConfig, VectorChannel] // 共享的向量协议与运行限额。
}

// NewShadowVectorIndexes 使用受信 OpenSearch 配置和向量工厂建立影子索引适配器，不发起网络请求。
func NewShadowVectorIndexes(connection Config, factories *registry.Registry[VectorConfig, VectorChannel]) (*ShadowVectorIndexes, error) {
	if factories == nil {
		return nil, errors.New("影子索引缺少向量工厂")
	}
	return &ShadowVectorIndexes{connection: connection, registry: factories}, nil
}

// OpenShadow 根据完整 Profile、影子索引名及已固定的物理身份返回写入适配器。
// expected 为空时允许创建；已固定身份时索引缺失或 UUID 不符均返回错误。
func (s *ShadowVectorIndexes) OpenShadow(ctx context.Context, name, expected string, profile embeddingprofile.Profile, embedder modelprovider.EmbeddingProvider) (governance.ShadowVectorIndex, error) {
	// 1. 影子索引只接受完整 Profile 下的显式代次，禁止把未版本化的现行索引作为重建目标。
	hash, err := profile.Hash()
	if err != nil || !vectorIndexName.MatchString(name) || !strings.HasPrefix(name, "vec_chunks_"+hash+"_r") {
		return nil, errors.New("影子索引代次或 Profile 无效")
	}
	if expected != "" && !strings.HasPrefix(expected, name+":") {
		return nil, errors.New("影子索引名与已保存的物理目标不一致")
	}
	if expected != "" {
		return s.OpenBoundVector(ctx, expected, profile, embedder)
	}
	index := s.connection
	index.Index = name
	cfg := VectorConfig{Index: index, Profile: profile, Embedder: embedder}
	bound, bindErr := s.registry.Build(ctx, VectorOpenSearch, cfg)
	// 2. 首次领取可能在创建后中断，因此可以重开已有且通过映射检查的索引。创建请求不会覆盖既有索引。
	if bindErr != nil && ctx.Err() == nil {
		createErr := CreateVectorIndex(ctx, index, profile, name)
		bound, bindErr = s.registry.Build(ctx, VectorOpenSearch, cfg)
		if bindErr != nil && createErr != nil {
			return nil, createErr
		}
	}
	if bindErr != nil {
		return nil, bindErr
	}
	return bound, nil
}

// OpenBoundVector 只打开 PostgreSQL 已绑定的索引。输入为具体名和 UUID、完整 Profile、可选模型，返回已验证的适配器。
func (s *ShadowVectorIndexes) OpenBoundVector(ctx context.Context, target string, profile embeddingprofile.Profile, embedder modelprovider.EmbeddingProvider) (VectorChannel, error) {
	// 1. 已绑定目标必须有具体物理名称和 UUID，禁止别名和自动创建。
	name, uuid, ok := strings.Cut(target, ":")
	if !ok || uuid == "" || strings.Contains(uuid, ":") || !vectorIndexName.MatchString(name) {
		return nil, errors.New("向量索引缺少已绑定的物理身份")
	}
	index := s.connection
	index.Index = name
	bound, err := s.registry.Build(ctx, VectorOpenSearch, VectorConfig{Index: index, Profile: profile, Embedder: embedder})
	if err != nil {
		return nil, err
	}
	if bound.Destination() != target {
		return nil, errors.New("向量索引物理 UUID 已改变")
	}
	return bound, nil
}

// OpenVectorMaintenance 按具体物理目标和 Profile 打开已绑定的维护端口；没有正文外发的操作可传空模型。
func (s *ShadowVectorIndexes) OpenVectorMaintenance(ctx context.Context, target string, profile embeddingprofile.Profile, embedder modelprovider.EmbeddingProvider) (governance.VectorMaintenanceIndex, error) {
	return s.OpenBoundVector(ctx, target, profile, embedder)
}
