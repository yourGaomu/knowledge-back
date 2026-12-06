package opensearch

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"myai-knowledge/internal/governance"
)

const testIndex = "bm25_chunks_eval_cjk_v1_test"

func TestBM25BulkChecksEveryItemAndRefresh(t *testing.T) {
	const item = `{"index":{"_id":"chunk_1","_index":"bm25_chunks_eval_cjk_v1_test","status":201,"_shards":{"successful":1,"failed":0}}}`
	for _, tt := range []struct {
		name     string // 回执场景。
		response string // OpenSearch 回包。
		fail     bool   // 是否拒绝。
	}{
		{"success", `{"errors":false,"items":[` + item + `]}`, false},
		{"missing_item", `{"errors":false,"items":[]}`, true},
		{"wrong_id", `{"errors":false,"items":[` + strings.ReplaceAll(item, "chunk_1", "chunk_2") + `]}`, true},
		{"wrong_index", `{"errors":false,"items":[` + strings.ReplaceAll(item, testIndex, "other") + `]}`, true},
		{"failed_shard", `{"errors":false,"items":[` + strings.ReplaceAll(item, `"failed":0`, `"failed":1`) + `]}`, true},
		{"failed_item", `{"errors":true,"items":[{"index":{"status":429,"error":{"reason":"private text"}}}]}`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/"+testIndex+"/_bulk" || r.URL.Query().Get("refresh") != "wait_for" || r.Header.Get("Content-Type") != "application/x-ndjson" {
					t.Error("Bulk 请求未使用指定索引和刷新策略")
				}
				buf, err := io.ReadAll(r.Body)
				lines := strings.Split(string(buf), "\n")
				if err != nil || len(lines) != 3 || !strings.Contains(lines[0], `"_id":"chunk_1"`) ||
					!strings.Contains(lines[1], `"visible_from":3`) || !strings.Contains(lines[1], `"visible_to":7`) || lines[2] != "" {
					t.Error("投影序号或 NDJSON 格式不符")
				}
				_, _ = io.WriteString(w, tt.response)
			})
			err := b.BulkIndex(context.Background(), []Projection{{ID: "chunk_1", SpaceID: "space_1", KBID: "kb_1", VersionID: "v1", Text: "private text", VisibleFrom: 3, VisibleTo: 7}})
			if (err != nil) != tt.fail || (err != nil && strings.Contains(err.Error(), "private text")) {
				t.Fatalf("异常回执未正确阻断或错误泄漏正文：%v", err)
			}
		})
	}
}

func TestBM25SearchScopeAndPublicationRange(t *testing.T) {
	const text = `差旅："部门审批" OR *:*`
	b := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+testIndex+"/_search" || r.URL.Query().Get("allow_partial_search_results") != "false" {
			t.Error("搜索未限定索引或未禁用部分结果")
		}
		var payload struct {
			Source []string `json:"_source"` // 只返回修订号，不读取正文。
			Size   int      `json:"size"`    // 候选数。
			Query  struct {
				Bool struct {
					Must   map[string]map[string]string `json:"must"`   // 文本 match 参数。
					Filter []json.RawMessage            `json:"filter"` // 独立空间、库、可见区间过滤。
				} `json:"bool"`
			} `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Source) != 1 || payload.Source[0] != "chunk_revision" || payload.Size != 5 || payload.Query.Bool.Must["match"]["text"] != text {
			t.Error("查询未作为字面量发送或请求了索引正文")
		}
		expected := []string{`{"term":{"space_id":"space_1"}}`, `{"term":{"kb_id":"kb_1"}}`, `{"range":{"visible_from":{"lte":7}}}`,
			`{"bool":{"minimum_should_match":1,"should":[{"range":{"visible_to":{"gt":7}}},{"bool":{"must_not":{"exists":{"field":"visible_to"}}}}]}}`}
		if len(payload.Query.Bool.Filter) != len(expected) {
			t.Error("过滤条件不全")
		} else {
			for i, f := range payload.Query.Bool.Filter {
				if string(f) != expected[i] {
					t.Errorf("第 %d 个过滤条件不符：%s", i+1, f)
				}
			}
		}
		_, _ = io.WriteString(w, `{"timed_out":false,"_shards":{"successful":1,"failed":0},"hits":{"hits":[{"_index":"`+testIndex+`","_id":"chunk_1","_score":0.25}]}}`)
	})
	hits, err := b.Search(context.Background(), Query{SpaceID: "space_1", KBID: "kb_1", Seq: 7, Text: text, Limit: 5})
	if err != nil || len(hits) != 1 || hits[0] != (Hit{ID: "chunk_1", Score: 0.25}) {
		t.Fatalf("候选转换失败：%v / %v", hits, err)
	}
}

func TestSearchFilterClausesUseNestedTypedMetadataAndTags(t *testing.T) {
	// 1. 标签使用 keyword terms，元数据条件使用同一 nested 对象内的 key 与类型化值。
	clauses := searchFilterClauses(governance.SearchFilters{
		TagsAny:  []string{"财务"},
		DocTypes: []string{"制度"},
		Metadata: []governance.SearchMetadataFilter{
			{Key: "amount", Type: governance.MetadataNumber, Op: "range", GTE: float64(100), LTE: float64(200)},
		},
	})
	encoded, err := json.Marshal(clauses)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, part := range []string{`"tags":["财务"]`, `"metadata_attributes.key":"doc_type"`, `"metadata_attributes.value_keyword":["制度"]`, `"metadata_attributes.key":"amount"`, `"metadata_attributes.value_number":{"gte":100,"lte":200}`} {
		if !strings.Contains(text, part) {
			t.Fatalf("过滤子句缺少 %s：%s", part, text)
		}
	}
}

func TestBM25RejectsPartialSearch(t *testing.T) {
	for _, response := range []string{
		`{"timed_out":true,"_shards":{"successful":1,"failed":0},"hits":{"hits":[]}}`,
		`{"timed_out":false,"_shards":{"successful":1,"failed":1},"hits":{"hits":[]}}`,
		`{"timed_out":false,"_shards":{"successful":1,"failed":0},"hits":{"hits":null}}`,
		`{"timed_out":false,"_shards":{"successful":1,"failed":0},"hits":{"hits":[{"_index":"foreign","_id":"chunk_1","_score":1}]}}`,
	} {
		b := testClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, response) })
		if hits, err := b.Search(context.Background(), Query{SpaceID: "space_1", KBID: "kb_1", Seq: 1, Text: "财务", Limit: 5}); err == nil || len(hits) != 0 {
			t.Fatal("不完整或范围外的结果不应被返回")
		}
	}
}

func TestBM25RefusesUnsafeConfiguration(t *testing.T) {
	for _, cfg := range []Config{
		{Endpoint: "http://example.test:9200", Index: testIndex},
		{Endpoint: "http://127.0.0.1:9200", Index: "bm25_chunks_*"},
		{Endpoint: "https://key:secret@example.test", Index: testIndex},
		{Endpoint: "http://127.0.0.1:9200", Index: testIndex, Username: "operator"},
	} {
		if _, err := NewBM25(cfg); err == nil {
			t.Error("接受了不安全的连接配置")
		}
	}
	if _, err := NewBM25(Config{Endpoint: "https://opensearch.example", Index: testIndex, CACertPEM: []byte("not a certificate")}); err == nil {
		t.Fatal("接受了无效的内部 CA 证书")
	}
	b := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("零发布序号不应发送远端请求")
		w.WriteHeader(500)
	})
	if hits, err := b.Search(context.Background(), Query{SpaceID: "space_1", KBID: "kb_1", Text: "财务", Limit: 5}); err != nil || len(hits) != 0 {
		t.Fatalf("未发布知识库应返回空结果：%v / %v", hits, err)
	}
}

func TestBM25UsesConfiguredCAAndBasicAuthentication(t *testing.T) {
	// 1. 使用测试 HTTPS 服务的证书作为受控 CA，检查 TLS 和 Basic Auth。
	var sawTLS, sawAuth bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawTLS = r.TLS != nil
		user, password, ok := r.BasicAuth()
		sawAuth = ok && user == "knowledge_runtime" && password == "test-only-password"
		_, _ = io.WriteString(w, "{\"ok\":true}")
	}))
	defer server.Close()
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	adapter, err := NewBM25(Config{Endpoint: server.URL, Index: testIndex, Username: "knowledge_runtime", Password: "test-only-password", CACertPEM: certificate})
	if err != nil {
		t.Fatal(err)
	}
	var response map[string]bool
	if err := adapter.request(t.Context(), http.MethodGet, "/", "", nil, &response); err != nil {
		t.Fatalf("可信 CA 的 HTTPS 请求失败：%v", err)
	}
	if !sawTLS || !sawAuth || !response["ok"] {
		t.Fatalf("TLS/Basic Auth 未按配置传输：tls=%t auth=%t response=%v", sawTLS, sawAuth, response)
	}
}

func TestBM25PublisherBindsOnlyCompatiblePhysicalMapping(t *testing.T) {
	// 1. 正式绑定须通过物理 UUID 和 CJK/BM25 严格字段映射双重校验。
	const index = "bm25_chunks_cjk_v1_test"
	validMapping := `{"` + index + `":{"mappings":{"dynamic":"strict","properties":{"space_id":{"type":"keyword"},"kb_id":{"type":"keyword"},"version_id":{"type":"keyword"},"text":{"type":"text","analyzer":"cjk","similarity":"BM25"},"chunk_revision":{"type":"integer"},"visible_from":{"type":"long"},"visible_to":{"type":"long"},"tags":{"type":"keyword"},"metadata_version":{"type":"integer"},"metadata_schema_version":{"type":"integer"},"metadata_attributes":{"type":"nested","properties":{"key":{"type":"keyword"},"type":{"type":"keyword"},"value_keyword":{"type":"keyword"},"value_number":{"type":"double"},"value_date":{"type":"date","format":"strict_date"},"value_boolean":{"type":"boolean"}}}}}}}`
	for _, test := range []struct {
		name    string
		mapping string
		wantErr bool
	}{
		{name: "valid", mapping: validMapping},
		{name: "wrong_analyzer", mapping: strings.Replace(validMapping, `"cjk"`, `"standard"`, 1), wantErr: true},
		{name: "missing_revision", mapping: strings.Replace(validMapping, `,"chunk_revision":{"type":"integer"}`, "", 1), wantErr: true},
		{name: "dynamic_fields", mapping: strings.Replace(validMapping, `"strict"`, `"true"`, 1), wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/" + index + "/_settings/index.uuid":
					_, _ = io.WriteString(w, `{"`+index+`":{"settings":{"index.uuid":"physical-1"}}}`)
				case "/" + index + "/_mapping":
					_, _ = io.WriteString(w, test.mapping)
				default:
					t.Errorf("未批准的索引绑定请求：%s", r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()
			adapter, err := NewBM25(Config{Endpoint: server.URL, Index: index})
			if err != nil {
				t.Fatal(err)
			}
			publisher, err := adapter.BindPublisher(t.Context())
			if (err != nil) != test.wantErr {
				t.Fatalf("BM25 映射校验结果不符：publisher=%v err=%v", publisher, err)
			}
			if !test.wantErr && publisher.Destination() != index+":physical-1" {
				t.Fatalf("物理索引身份未被绑定：%s", publisher.Destination())
			}
		})
	}
}

func testClient(t *testing.T, serve http.HandlerFunc) *BM25 {
	t.Helper()
	server := httptest.NewServer(serve)
	t.Cleanup(server.Close)
	b, err := NewBM25(Config{Endpoint: server.URL, Index: testIndex})
	if err != nil {
		t.Fatal(err)
	}
	return b
}
