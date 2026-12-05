package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/opensearch"
)

// main 创建一个与当前部署 Embedding Profile 绑定的空向量物理索引。
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "向量索引初始化失败：", err)
		os.Exit(1)
	}
}

func run() error {
	// 1. 只读取 OpenSearch 连接和无密钥的模型 Profile 身份；不发起 Embedding 外发。
	endpoint := strings.TrimSpace(os.Getenv("KNOWLEDGE_OPENSEARCH_URL"))
	if endpoint == "" {
		return errors.New("缺少 KNOWLEDGE_OPENSEARCH_URL")
	}
	dimensions, err := strconv.Atoi(os.Getenv("KNOWLEDGE_EMBEDDING_DIMENSIONS"))
	if err != nil || dimensions < 1 || dimensions > embeddingprofile.MaxDimensions {
		return errors.New("KNOWLEDGE_EMBEDDING_DIMENSIONS 必须为 1–4096 的整数")
	}
	base := strings.TrimSuffix(strings.TrimSpace(os.Getenv("KNOWLEDGE_EMBEDDING_BASE_URL")), "/")
	model := strings.TrimSpace(os.Getenv("KNOWLEDGE_EMBEDDING_MODEL"))
	version := strings.TrimSpace(os.Getenv("KNOWLEDGE_EMBEDDING_MODEL_VERSION"))
	if base == "" || model == "" || version == "" {
		return errors.New("请先配置 Embedding Base URL、模型 ID 和模型版本")
	}
	profile := embeddingprofile.Profile{Provider: modelprovider.OpenAIEmbeddings, Endpoint: base + "#deployment-v1", Model: model, ModelVersion: version,
		Preprocessing: embeddingprofile.ChunkTextV1, Dimensions: dimensions, Distance: "cosinesimil", Normalization: "unit_l2"}
	hash, err := profile.Hash()
	if err != nil {
		return errors.New("Embedding Profile 无效")
	}
	index := strings.TrimSpace(os.Getenv("KNOWLEDGE_OPENSEARCH_VECTOR_INDEX"))
	if index == "" {
		index = "vec_chunks_" + hash
	}
	config := opensearch.Config{Endpoint: endpoint, Index: "bm25_chunks_vector_admin",
		Username: os.Getenv("KNOWLEDGE_OPENSEARCH_USER"), Password: os.Getenv("KNOWLEDGE_OPENSEARCH_PASSWORD")}
	// 2. PUT 只创建指定的空物理索引；同名索引不会被覆盖或清理。
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := opensearch.CreateVectorIndex(ctx, config, profile, index); err != nil {
		return err
	}
	fmt.Println("已创建向量物理索引：", index)
	fmt.Println("Profile SHA-256：", hash)
	return nil
}
