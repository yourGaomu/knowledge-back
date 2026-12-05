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
	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/governance"
)

// TestVectorLiveRecall 验证独立 OpenSearch k-NN 测试节点上的真实 Lucene 过滤。
func TestVectorLiveRecall(t *testing.T) {
	endpoint := os.Getenv("KNOWLEDGE_TEST_KNN_URL")
	if endpoint == "" {
		t.Skip("尚未配置带 k-NN 的隔离 OpenSearch 实例")
	}
	p := embeddingprofile.Profile{Provider: "openai_embeddings", Endpoint: "synthetic-endpoint:1", Model: "test", ModelVersion: uuid.NewString(), Preprocessing: "raw-v1", Dimensions: 2, Distance: "cosinesimil", Normalization: "unit_l2"}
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
	const mapping = `{"settings":{"index.knn":true,"number_of_shards":1,"number_of_replicas":0},"mappings":{"dynamic":"strict","_meta":{"profile_hash":"PROFILE"},"properties":{"vector":{"type":"knn_vector","dimension":2,"method":{"name":"hnsw","engine":"lucene","space_type":"cosinesimil"}},"space_id":{"type":"keyword"},"kb_id":{"type":"keyword"},"version_id":{"type":"keyword"},"visible_from":{"type":"long"},"visible_to":{"type":"long"},"chunk_revision":{"type":"integer"},"tags":{"type":"keyword"},"metadata_version":{"type":"integer"},"metadata_schema_version":{"type":"integer"},"metadata_attributes":{"type":"nested","properties":{"key":{"type":"keyword"},"type":{"type":"keyword"},"value_keyword":{"type":"keyword"},"value_number":{"type":"double"},"value_date":{"type":"date","format":"strict_date"},"value_boolean":{"type":"boolean"}}}}}}`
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
	p := embeddingprofile.Profile{Provider: "openai_embeddings", Endpoint: "synthetic-endpoint:1", Model: "test", ModelVersion: uuid.NewString(), Preprocessing: "raw-v1", Dimensions: 2, Distance: "cosinesimil", Normalization: "unit_l2"}
	hash, err := p.Hash()
	if err != nil {
		t.Fatal(err)
	}
	name := embeddingprofile.ShadowIndexName(hash, uuid.NewString())
	cfg := Config{Endpoint: endpoint, Index: "bm25_chunks_vector_admin", Username: os.Getenv("KNOWLEDGE_TEST_KNN_USER"), Password: os.Getenv("KNOWLEDGE_TEST_KNN_PASSWORD")}
	// 1. 通过正式工厂为合成 Profile 创建独立物理代次。
	factories, err := NewVectorRegistry()
	if err != nil {
		t.Fatal(err)
	}
	shadows, err := NewShadowVectorIndexes(cfg, factories)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := shadows.OpenShadow(t.Context(), name, name+":expected-uuid", p, nil); err == nil {
		t.Fatal("已固定 UUID 的缺失影子索引被重新创建")
	}
	channel, err := shadows.OpenShadow(t.Context(), name, "", p, vectorTestEmbedder{})
	if err != nil {
		t.Fatalf("隔离 OpenSearch 拒绝影子索引 mapping：%v", err)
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

	// 2. 重开已建索引时复用原物理身份，重启后必须匹配固定 UUID。
	if channel.ProfileHash() != hash || channel.Destination() == "" {
		t.Fatalf("向量物理目标或 Profile 摘要未保留：%s / %s", channel.Destination(), channel.ProfileHash())
	}
	for _, expected := range []string{"", channel.Destination()} {
		reopened, err := shadows.OpenShadow(t.Context(), name, expected, p, vectorTestEmbedder{})
		if err != nil || reopened.Destination() != channel.Destination() {
			t.Fatalf("重开影子索引未能复用具体物理身份：%v", err)
		}
	}
	if _, err := shadows.OpenShadow(t.Context(), name, name+":different-uuid", p, nil); err == nil {
		t.Fatal("影子索引接受了不同的已绑定 UUID")
	}
	if err := channel.Check(t.Context()); err != nil {
		t.Fatalf("向量索引身份健康探针失败：%v", err)
	}
	// 3. 用正式写入方法刷新合成切片，低纪元的迟到写入必须无法覆盖当前投影。
	scope := governance.DocumentScope{Space: uuid.NewString(), KB: uuid.NewString()}
	v := governance.DocumentVersion{Scope: scope, ID: uuid.NewString(), WriteEpoch: 281474976710658}
	chunk := governance.PublicationChunk{ID: uuid.NewString(), Ordinal: 1, Text: "synthetic backfill sample", Revision: 2, MetadataVersion: 1, MetadataSchemaVersion: 1}
	if err := channel.WritePublication(t.Context(), v, 3, []governance.PublicationChunk{chunk}); err != nil {
		t.Fatalf("影子索引未确认真实批次写入：%v", err)
	}
	v.WriteEpoch--
	chunk.Disabled = true
	if err := channel.WritePublication(t.Context(), v, 3, []governance.PublicationChunk{chunk}); err == nil {
		t.Fatal("更早写入纪元覆盖了已确认的向量切片")
	}
	reader, err := factories.Build(t.Context(), VectorOpenSearch, VectorConfig{Index: Config{Endpoint: endpoint, Index: name, Username: cfg.Username, Password: cfg.Password}, Profile: p})
	if err != nil {
		t.Fatal(err)
	}
	q := VectorQuery{Space: scope.Space, Sequences: map[string]int64{scope.KB: 3}, ProfileHash: hash, Vector: []float32{1, 0}, Limit: 1}
	hits, err := reader.Recall(t.Context(), q)
	if err != nil || len(hits) != 1 || hits[0].ID != chunk.ID || hits[0].Revision != 2 {
		t.Fatalf("已确认批次未保持原始可见序号和修订：%+v %v", hits, err)
	}
	q.Sequences[scope.KB] = 2
	if hits, err := reader.Recall(t.Context(), q); err != nil || len(hits) != 0 {
		t.Fatalf("切片在原发布序号前可见：%+v %v", hits, err)
	}
	// 4. 重放写入新纪元屏障时只有切片 ID，撤下后不再召回。恢复按再次发布的序号打开。
	v.WriteEpoch += 2
	cleanup, err := shadows.OpenVectorMaintenance(t.Context(), channel.Destination(), p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := cleanup.CleanWithdrawal(t.Context(), governance.WithdrawalCleanup{Scope: scope, Epoch: v.WriteEpoch, VectorTarget: channel.Destination(), VectorProfileHash: hash},
		[]governance.CleanupChunk{{ID: chunk.ID, Version: v.ID}}); err != nil {
		t.Fatalf("重放未能写入无正文屏障：%v", err)
	}
	q.Sequences[scope.KB] = 3
	if hits, err := reader.Recall(t.Context(), q); err != nil || len(hits) != 0 {
		t.Fatalf("切片撤下后仍然可召回：%+v %v", hits, err)
	}
	v.WriteEpoch++
	chunk.Disabled = false
	if err := channel.WritePublication(t.Context(), v, 4, []governance.PublicationChunk{chunk}); err != nil {
		t.Fatalf("重放未能恢复切片：%v", err)
	}
	if hits, err := reader.Recall(t.Context(), q); err != nil || len(hits) != 0 {
		t.Fatalf("切片在恢复序号前可见：%+v %v", hits, err)
	}
	q.Sequences[scope.KB] = 4
	if hits, err := reader.Recall(t.Context(), q); err != nil || len(hits) != 1 || hits[0].ID != chunk.ID {
		t.Fatalf("按新发布序号未召回已恢复切片：%+v %v", hits, err)
	}
}
