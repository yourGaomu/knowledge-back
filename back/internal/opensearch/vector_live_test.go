package opensearch

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestVectorLiveRecall 验证独立 OpenSearch k-NN 测试节点上的真实 Lucene 过滤。
func TestVectorLiveRecall(t *testing.T) {
	endpoint := os.Getenv("KNOWLEDGE_TEST_KNN_URL")
	if endpoint == "" {
		t.Skip("尚未配置带 k-NN 的隔离 OpenSearch 实例")
	}
	p := VectorProfile{Provider: "openai_embeddings", Endpoint: "synthetic-endpoint:1", Model: "test", ModelVersion: uuid.NewString(), Preprocessing: "raw-v1", Dimensions: 2, Distance: "cosinesimil", Normalization: "unit_l2"}
	hash, err := p.Hash()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Endpoint: endpoint, Index: "vec_chunks_" + hash, Username: os.Getenv("KNOWLEDGE_TEST_KNN_USER"), Password: os.Getenv("KNOWLEDGE_TEST_KNN_PASSWORD")}
	b, err := newIndexClient(cfg, vectorIndexName)
	if err != nil {
		t.Fatal(err)
	}
	var created map[string]any
	const mapping = `{"settings":{"index.knn":true,"number_of_shards":1,"number_of_replicas":0},"mappings":{"dynamic":"strict","_meta":{"profile_hash":"PROFILE"},"properties":{"vector":{"type":"knn_vector","dimension":2,"method":{"name":"hnsw","engine":"lucene","space_type":"cosinesimil"}},"space_id":{"type":"keyword"},"kb_id":{"type":"keyword"},"version_id":{"type":"keyword"},"visible_from":{"type":"long"},"visible_to":{"type":"long"},"chunk_revision":{"type":"integer"}}}}`
	if err := b.request(t.Context(), "PUT", "/"+cfg.Index, "application/json", strings.NewReader(strings.ReplaceAll(mapping, "PROFILE", hash)), &created); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var result map[string]any
		if err := b.request(ctx, "DELETE", "/"+cfg.Index, "", nil, &result); err != nil {
			t.Error(err)
		}
	})
	// 1. 候选中不合规的向量与查询更相似，验证过滤确实发生在 k-NN 召回前。
	var rows strings.Builder
	for _, r := range []struct {
		id, space, kb, version string    // 隔离索引内测试标识。
		from, to               int       // 可见起止序号。
		vector                 []float32 // 合成向量。
	}{
		{"expected", "space_a", "kb_1", "visible", 1, 0, []float32{0.8, 0.6}},
		{"other_space", "space_b", "kb_1", "visible", 1, 0, []float32{1, 0}},
		{"other_kb", "space_a", "kb_3", "visible", 1, 0, []float32{1, 0}},
		{"future", "space_a", "kb_1", "visible", 4, 0, []float32{1, 0}},
		{"expired", "space_a", "kb_1", "visible", 1, 3, []float32{1, 0}},
		{"withdrawn", "space_a", "kb_1", "withdrawn", 1, 0, []float32{1, 0}},
	} {
		e := json.NewEncoder(&rows)
		doc := map[string]any{"space_id": r.space, "kb_id": r.kb, "version_id": r.version, "visible_from": r.from, "vector": r.vector, "chunk_revision": 2}
		if r.to > 0 {
			doc["visible_to"] = r.to
		}
		if err := e.Encode(map[string]any{"index": map[string]string{"_id": r.id}}); err != nil {
			t.Fatal(err)
		}
		if err := e.Encode(doc); err != nil {
			t.Fatal(err)
		}
	}
	var bulk bulkResponse
	if err := b.request(t.Context(), "POST", "/"+cfg.Index+"/_bulk?refresh=wait_for", "application/x-ndjson", strings.NewReader(rows.String()), &bulk); err != nil || bulk.Errors == nil || *bulk.Errors || len(bulk.Items) != 6 {
		t.Fatalf("隔离向量索引写入失败：%v", err)
	}
	f, err := NewVectorRegistry()
	if err != nil {
		t.Fatal(err)
	}
	channel, err := f.Build(t.Context(), VectorOpenSearch, VectorConfig{Index: cfg, Profile: p})
	if err != nil {
		t.Fatal(err)
	}
	if err := channel.Check(t.Context()); err != nil {
		t.Fatalf("向量物理索引健康检查未通过：%v", err)
	}
	q := VectorQuery{Space: "space_a", Sequences: map[string]int64{"kb_1": 3, "kb_2": 7}, Withdrawn: []string{"withdrawn"}, ProfileHash: hash, Vector: []float32{1, 0}, Limit: 1}
	if hits, err := channel.Recall(t.Context(), q); err != nil || len(hits) != 1 || hits[0].ID != "expected" || hits[0].Revision != 2 {
		t.Fatalf("真实 k-NN 向量召回不符合权威快照：%v / %v", hits, err)
	}
}

// TestVectorLiveProvisioningAndProfileBinding 验证隔离集群真实接受正式建索引 CLI 使用的 Profile Mapping。
func TestVectorLiveProvisioningAndProfileBinding(t *testing.T) {
	endpoint := os.Getenv("KNOWLEDGE_TEST_KNN_URL")
	if endpoint == "" {
		t.Skip("尚未配置带 k-NN 的隔离 OpenSearch 实例")
	}
	p := VectorProfile{Provider: "openai_embeddings", Endpoint: "synthetic-endpoint:1", Model: "test", ModelVersion: uuid.NewString(), Preprocessing: "raw-v1", Dimensions: 2, Distance: "cosinesimil", Normalization: "unit_l2"}
	hash, err := p.Hash()
	if err != nil {
		t.Fatal(err)
	}
	name := "vec_chunks_" + hash
	cfg := Config{Endpoint: endpoint, Index: "bm25_chunks_vector_admin", Username: os.Getenv("KNOWLEDGE_TEST_KNN_USER"), Password: os.Getenv("KNOWLEDGE_TEST_KNN_PASSWORD")}
	// 1. 创建仅含合成 Profile 的空物理索引，不接触 Embedding 服务或生产数据。
	if err := CreateVectorIndex(t.Context(), cfg, p, name); err != nil {
		t.Fatalf("隔离 OpenSearch 拒绝正式向量索引 mapping：%v", err)
	}
	t.Cleanup(func() {
		client, err := newIndexClient(Config{Endpoint: endpoint, Index: name, Username: cfg.Username, Password: cfg.Password}, vectorIndexName)
		if err != nil {
			t.Errorf("隔离向量索引清理客户端初始化失败：%v", err)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var result map[string]any
		if err := client.request(ctx, http.MethodDelete, "/"+name, "", nil, &result); err != nil {
			t.Errorf("隔离向量索引清理失败：%v", err)
		}
	})

	// 2. 使用正式注册工厂绑定新索引，确认完整 Profile、UUID 及 k-NN 过滤 mapping 均可读。
	factories, err := NewVectorRegistry()
	if err != nil {
		t.Fatal(err)
	}
	channel, err := factories.Build(t.Context(), VectorOpenSearch, VectorConfig{Index: Config{Endpoint: endpoint, Index: name, Username: cfg.Username, Password: cfg.Password}, Profile: p})
	if err != nil {
		t.Fatalf("正式向量适配器未绑定已创建索引：%v", err)
	}
	if channel.ProfileHash() != hash || channel.Destination() == "" {
		t.Fatalf("向量物理目标或 Profile 摘要未保留：%s / %s", channel.Destination(), channel.ProfileHash())
	}
	if err := channel.Check(t.Context()); err != nil {
		t.Fatalf("向量索引身份健康探针失败：%v", err)
	}
}
