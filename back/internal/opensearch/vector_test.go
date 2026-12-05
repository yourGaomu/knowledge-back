package opensearch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/governance"
)

type vectorTestEmbedder struct{}

func (vectorTestEmbedder) Embed(_ context.Context, inputs []string) ([][]float32, error) {
	result := make([][]float32, len(inputs))
	for i := range inputs {
		result[i] = []float32{1, 0}
	}
	return result, nil
}

func TestVectorFactoryRequiresExactProfileAndFiltersInsideKNN(t *testing.T) {
	p := embeddingprofile.Profile{Provider: "openai_embeddings", Endpoint: "provider-a:2", Model: "fixture", ModelVersion: "rev1", Preprocessing: "raw-v1", Dimensions: 2, Distance: "cosinesimil", Normalization: "unit_l2"}
	hash, err := p.Hash()
	if err != nil {
		t.Fatal(err)
	}
	if hash != "df27228d5079ce740451b3226add318226313b0f00d3ec03e0707e3fcbe8facf" {
		t.Fatalf("已发布 Profile 的索引身份发生变化：%s", hash)
	}
	other := p
	other.Endpoint = "provider-b:2"
	otherHash, err := other.Hash()
	if err != nil || otherHash == hash {
		t.Fatal("同维不同端点不得复用向量空间")
	}
	name := "vec_chunks_" + hash + "_g2"
	var requests atomic.Int32
	var changed, wrongMapping atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/" + name + "/_settings/index.uuid":
			id := "physical-1"
			if changed.Load() {
				id = "physical-2"
			}
			_, _ = fmt.Fprintf(w, `{"%s":{"settings":{"index.uuid":%q}}}`, name, id)
		case "/" + name + "/_mapping":
			dim := 2
			if wrongMapping.Load() {
				dim = 3
			}
			_, _ = fmt.Fprintf(w, `{"%s":{"mappings":{"_meta":{"profile_hash":%q},"properties":{"space_id":{"type":"keyword"},"kb_id":{"type":"keyword"},"version_id":{"type":"keyword"},"chunk_revision":{"type":"integer"},"visible_from":{"type":"long"},"visible_to":{"type":"long"},"tags":{"type":"keyword"},"metadata_version":{"type":"integer"},"metadata_schema_version":{"type":"integer"},"metadata_attributes":{"type":"nested","properties":{"key":{"type":"keyword"},"type":{"type":"keyword"},"value_keyword":{"type":"keyword"},"value_number":{"type":"double"},"value_date":{"type":"date","format":"strict_date"},"value_boolean":{"type":"boolean"}}},"vector":{"type":"knn_vector","dimension":%d,"method":{"name":"hnsw","engine":"lucene","space_type":"cosinesimil"}}}}}}`, name, hash, dim)
		case "/" + name + "/_bulk":
			data, err := io.ReadAll(r.Body)
			if err != nil || !strings.Contains(string(data), `"vector":[1,0]`) || !strings.Contains(string(data), `"visible_from":2`) {
				t.Errorf("向量发布正文、刷新序号或向量值错误：%s", data)
			}
			_, _ = fmt.Fprintf(w, `{"errors":false,"items":[{"index":{"_id":"chunk_1","_index":%q,"status":201,"_shards":{"successful":1,"failed":0}}}]}`, name)
		case "/" + name + "/_search":
			var req struct {
				Query map[string]map[string]map[string]json.RawMessage `json:"query"` // 检查 k-NN 内过滤而非事后过滤。
				Size  int                                              `json:"size"`  // 明确的候选上限。
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.URL.Query().Get("allow_partial_search_results") != "false" || req.Size != 5 {
				t.Error("向量请求缺少明确的候选上限或查询不完整")
			}
			f := string(req.Query["knn"]["vector"]["filter"])
			for _, part := range []string{`"space_id":"space_a"`, `"kb_id":"kb_1"`, `"kb_id":"kb_2"`, `"visible_from":{"lte":3}`, `"visible_from":{"lte":7}`, `"version_id":["withdrawn_1"]`} {
				if !strings.Contains(f, part) {
					t.Errorf("缺少 k-NN 内授权过滤：%s", part)
				}
			}
			_, _ = fmt.Fprintf(w, `{"timed_out":false,"_shards":{"successful":1,"failed":0},"hits":{"hits":[{"_index":"%s","_id":"chunk_1","_score":0.75,"_source":{"chunk_revision":4}}]}}`, name)
		default:
			t.Errorf("未批准的索引操作：%s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer s.Close()
	f, err := NewVectorRegistry()
	if err != nil {
		t.Fatal(err)
	}
	cfg := VectorConfig{Index: Config{Endpoint: s.URL, Index: name}, Profile: p, Embedder: vectorTestEmbedder{}}
	wrongMapping.Store(true)
	if _, err := f.Build(t.Context(), VectorOpenSearch, cfg); err == nil {
		t.Fatal("接受了错误的物理 mapping")
	}
	wrongMapping.Store(false)
	v, err := f.Build(t.Context(), VectorOpenSearch, cfg)
	if err != nil || v.Destination() != name+":physical-1" {
		t.Fatalf("未绑定物理向量索引：%v", err)
	}
	before := requests.Load()
	q := VectorQuery{Space: "space_a", Sequences: map[string]int64{"kb_1": 3, "kb_2": 7}, Withdrawn: []string{"withdrawn_1"}, ProfileHash: otherHash, Vector: []float32{1, 0}, Limit: 5}
	if _, err := v.Recall(t.Context(), q); err == nil || requests.Load() != before {
		t.Fatal("错误空间向量仍发起请求")
	}
	q.ProfileHash = hash
	if hits, err := v.Recall(t.Context(), q); err != nil || len(hits) != 1 || hits[0].Revision != 4 {
		t.Fatalf("召回或修订号无效：%v / %v", hits, err)
	}
	if err := v.WritePublication(t.Context(), governance.DocumentVersion{ID: "version_1", Scope: governance.DocumentScope{Space: "space_a", KB: "kb_1"}, WriteEpoch: 10}, 2,
		[]governance.PublicationChunk{{ID: "chunk_1", Ordinal: 1, Text: "fixture body", Revision: 1}}); err != nil {
		t.Fatalf("双索引发布未写入向量候选：%v", err)
	}
	changed.Store(true)
	if _, err := v.Recall(t.Context(), q); err == nil {
		t.Fatal("接受了同名重建的索引")
	}
}

func TestVectorMetadataProjectionWritesSchemaVersionWithoutReplacingVector(t *testing.T) {
	// 1. 元数据重投影必须携带 Schema 版本，并且只能更新过滤字段，不能覆盖已有向量。
	hash := strings.Repeat("a", 64)
	name := "vec_chunks_" + hash + "_g2"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + name + "/_settings/index.uuid":
			_, _ = io.WriteString(w, `{"`+name+`":{"settings":{"index.uuid":"physical-1"}}}`)
		case "/" + name + "/_bulk":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("读取向量元数据投影请求失败：%v", err)
				return
			}
			text := string(body)
			if !strings.Contains(text, `"metadata_version":3`) || !strings.Contains(text, `"schema_version":7`) ||
				!strings.Contains(text, `"tags":["finance"]`) || strings.Contains(text, `"vector"`) {
				t.Errorf("向量元数据更新缺少版本/过滤值或覆盖了向量：%s", text)
			}
			_, _ = fmt.Fprintf(w, `{"errors":false,"items":[{"update":{"_id":"chunk_1","_index":%q,"status":200,"result":"updated","_shards":{"successful":1,"failed":0}}}]}`, name)
		default:
			t.Errorf("未批准的 OpenSearch 元数据投影请求：%s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	index := &indexClient{config: Config{Endpoint: server.URL, Index: name}, client: server.Client()}
	adapter := &vectorIndex{index: index, uuid: "physical-1", hash: hash}
	job := governance.DocumentMetadataProjection{
		VectorTarget: name + ":physical-1", VectorProfileHash: hash, Epoch: 9,
		MetadataVersion: 3, MetadataSchemaVersion: 7,
		Chunks: []governance.PublicationChunk{{ID: "chunk_1", Tags: []string{"finance"}, MetadataVersion: 3, MetadataSchemaVersion: 7}},
	}
	if err := adapter.WriteDocumentMetadataProjection(t.Context(), job); err != nil {
		t.Fatalf("向量文档元数据投影失败：%v", err)
	}
}
