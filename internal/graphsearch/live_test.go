package graphsearch

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestNeo4jLiveEvidence 验证真实 Query API、空间与版本过滤及 Hub 预算；只在隔离库运行。
func TestNeo4jLiveEvidence(t *testing.T) {
	if os.Getenv("KNOWLEDGE_TEST_NEO4J_URL") == "" {
		t.Skip("尚未配置隔离 Neo4j 实例")
	}
	cfg := Config{Endpoint: os.Getenv("KNOWLEDGE_TEST_NEO4J_URL"), Database: os.Getenv("KNOWLEDGE_TEST_NEO4J_DATABASE"),
		Username: os.Getenv("KNOWLEDGE_TEST_NEO4J_USER"), Password: os.Getenv("KNOWLEDGE_TEST_NEO4J_PASSWORD")}
	reg, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	channel, err := reg.Build(t.Context(), Neo4jEvidence, cfg)
	if err != nil {
		t.Fatal(err)
	}
	n := channel.(*neo4j)
	if err := channel.Check(t.Context()); err != nil {
		t.Fatalf("固定只读探针未通过：%v", err)
	}
	run := func(ctx context.Context, cypher string, params map[string]any) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"statement": cypher, "parameters": params})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.callURL, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth(cfg.Username, cfg.Password)
		req.Header.Set("Content-Type", "application/json")
		resp, err := n.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out graphResponse
		if resp.StatusCode != 202 || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out) != nil || len(out.Errors) != 0 {
			t.Fatalf("合成图谱数据操作失败，状态 %d，结果错误个数 %d", resp.StatusCode, len(out.Errors))
		}
	}
	active, blocked, seed, hub := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	s, kb, other, otherSpace, old := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	marker := uuid.NewString()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		run(ctx, `MATCH (n {fixture_id:$id}) DETACH DELETE n`, map[string]any{"id": marker})
	})
	// 1. 仅固定证据能通过库快照、撤下与版本边界检查；高连接度种子单独验证。
	run(t.Context(), `CREATE (a:KnowledgeEntity {fixture_id:$id, space_id:$s, kb_id:$kb, id:$seed, active:true}),
	(h:KnowledgeEntity {fixture_id:$id, space_id:$s, kb_id:$kb, id:$hub, active:true}),
	(f:KnowledgeFact {fixture_id:$id, space_id:$s, kb_id:$kb, active:true}), (a)-[:KNOWLEDGE_EDGE]->(f)
	FOREACH (row IN $rows | CREATE (f)-[:KNOWLEDGE_EVIDENCE]->(:KnowledgeGraphEvidence {fixture_id:$id, space_id:row.space,
	  kb_id:row.kb, version_id:row.version, chunk_id:row.chunk, revision:3, visible_from:row.start, visible_to:row.end}))
	FOREACH (i IN range(1,65) | CREATE (h)-[:KNOWLEDGE_EDGE]->(:KnowledgeFact {fixture_id:$id, space_id:$s, kb_id:$kb, active:true})
	  -[:KNOWLEDGE_EVIDENCE]->(:KnowledgeGraphEvidence {fixture_id:$id, space_id:$s, kb_id:$kb, version_id:$hubVersion,
	  chunk_id:$hubChunk, revision:3, visible_from:1}))`, map[string]any{
		"id": marker, "s": s, "kb": kb, "seed": seed, "hub": hub, "hubVersion": uuid.NewString(), "hubChunk": uuid.NewString(),
		"rows": []map[string]any{
			{"space": s, "kb": kb, "version": uuid.NewString(), "chunk": active, "start": 1, "end": nil},
			{"space": s, "kb": kb, "version": old, "chunk": blocked, "start": 1, "end": nil},
			{"space": s, "kb": other, "version": uuid.NewString(), "chunk": uuid.NewString(), "start": 1, "end": nil},
			{"space": otherSpace, "kb": kb, "version": uuid.NewString(), "chunk": uuid.NewString(), "start": 1, "end": nil},
			{"space": s, "kb": kb, "version": uuid.NewString(), "chunk": uuid.NewString(), "start": 4, "end": nil},
			{"space": s, "kb": kb, "version": uuid.NewString(), "chunk": uuid.NewString(), "start": 1, "end": 3},
		},
	})
	q := Query{Space: s, Sequences: map[string]int64{kb: 3}, Seeds: map[string][]string{kb: {seed, hub}}, Withdrawn: []string{old}, Limit: 4}
	hits, err := channel.Recall(t.Context(), q)
	if err != nil || len(hits) != 1 || hits[0].ID != active || hits[0].Revision != 3 {
		t.Fatalf("真实 Neo4j 返回的有效证据不符：%v / %v", hits, err)
	}
}
