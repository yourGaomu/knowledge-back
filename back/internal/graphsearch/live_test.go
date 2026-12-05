package graphsearch

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/modelprovider"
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
	run := func(t testing.TB, ctx context.Context, cypher string, params map[string]any) graphResponse {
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
		return out
	}
	active, blocked, seed, hub := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	s, kb, other, otherSpace, old := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	marker := uuid.NewString()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		run(t, ctx, `MATCH (n {fixture_id:$id}) DETACH DELETE n`, map[string]any{"id": marker})
	})
	// 1. 仅固定证据能通过库快照、撤下与版本边界检查；高连接度种子单独验证。
	run(t, t.Context(), `CREATE (a:KnowledgeEntity {fixture_id:$id, space_id:$s, kb_id:$kb, id:$seed, active:true}),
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

	t.Run("projection", func(t *testing.T) {
		schema, err := os.ReadFile("../../deploy/neo4j-constraints.cypher")
		if err != nil {
			t.Fatal(err)
		}
		for _, stmt := range strings.Split(string(schema), "\n") {
			if strings.HasPrefix(stmt, "CREATE CONSTRAINT ") {
				run(t, t.Context(), strings.TrimSuffix(strings.TrimSpace(stmt), ";"), nil)
			}
		}
		reg, err := NewProjectionRegistry()
		if err != nil {
			t.Fatal(err)
		}
		writer, err := reg.Build(t.Context(), Neo4jProjection, cfg)
		if err != nil {
			t.Fatal(err)
		}
		p := Projection{Space: uuid.NewString(), KB: uuid.NewString(), Version: uuid.NewString(), Chunk: uuid.NewString(),
			Revision: 1, Epoch: 1, VisibleFrom: 2, SettingsVersion: 2, Text: "财务部（财务处）审批差旅费"}
		p.Facts = []modelprovider.Fact{{Subject: "财务部", SubjectAliases: []string{"财务处"}, Predicate: "审批", Object: "差旅费", Evidence: p.Text, EndRune: utf8.RuneCountInString(p.Text)}}
		other := p
		other.Version, other.Chunk = uuid.NewString(), uuid.NewString()
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			run(t, ctx, `MATCH (n {space_id:$s, kb_id:$kb}) DETACH DELETE n`, map[string]any{"s": p.Space, "kb": p.KB})
		})
		write := func(source Projection, want bool) {
			t.Helper()
			got, err := writer.Replace(t.Context(), source)
			if err != nil || got != want {
				t.Fatalf("写入纪元 %d：已应用 %v，期望 %v，错误 %v", source.Epoch, got, want, err)
			}
		}
		if _, err := writer.Replace(t.Context(), Projection{Space: p.Space, KB: p.KB, Version: p.Version, Chunk: p.Chunk,
			Revision: 1, Epoch: 2, VisibleFrom: 2, Text: "伪造证据", Facts: p.Facts}); err != errInput {
			t.Fatalf("伪造证据未拒绝：%v", err)
		}
		// 1. 两个来源同时写入同一个事实，只有一份关系、两份可独立撤下的证据。
		var wg sync.WaitGroup
		for _, source := range []Projection{p, other} {
			wg.Go(func() {
				if got, err := writer.Replace(t.Context(), source); err != nil || !got {
					t.Errorf("并发来源写入失败：已应用 %v，错误 %v", got, err)
				}
			})
		}
		wg.Wait()
		write(p, false)
		params, err := projectionParameters(p)
		if err != nil {
			t.Fatal(err)
		}
		q := Query{Space: p.Space, Sequences: map[string]int64{p.KB: 2}, Seeds: map[string][]string{p.KB: {params.Facts[0].SubjectID}}, Limit: 4}
		assertEvidence := func(want ...string) {
			t.Helper()
			hits, err := channel.Recall(t.Context(), q)
			if err != nil || len(hits) != len(want) {
				t.Fatalf("证据条数不符：%v / %v", hits, err)
			}
			for _, hit := range hits {
				if hit.Revision != 1 || (hit.ID != p.Chunk && hit.ID != other.Chunk) || (len(want) == 1 && hit.ID != want[0]) {
					t.Fatalf("返回了错误的证据：%v", hits)
				}
			}
		}
		assertEvidence(p.Chunk, other.Chunk)
		// 1.1 当前生效证据内出现的别名可以分页查到，并保留对应原文出处。
		entityRows, err := channel.ScanEntities(t.Context(), governance.DocumentScope{Space: p.Space, KB: p.KB},
			governance.GraphSearchScope{Sequence: 2, Settings: 2}, "", "财务处", 10)
		if err != nil || len(entityRows) != 1 || entityRows[0].ID != params.Facts[0].SubjectID ||
			len(entityRows[0].Aliases) != 1 || entityRows[0].Aliases[0].Name != "财务处" ||
			entityRows[0].Aliases[0].Evidence.Subject != "财务部" {
			t.Fatalf("真实 Neo4j 实体别名或来源不符：%+v / %v", entityRows, err)
		}
		find := func(settings int64, count int) {
			t.Helper()
			rows, truncated, err := channel.FindGraph(t.Context(), governance.GraphQuery{Space: p.Space, Scopes: map[string]governance.GraphSearchScope{p.KB: {Sequence: 2, Settings: settings}}, Text: "报销差旅费需要谁审批？", Limit: 5})
			if err != nil || truncated || len(rows) != count {
				t.Fatalf("有界关系召回不符：%d 条，截断 %v，错误 %v", len(rows), truncated, err)
			}
			for _, row := range rows {
				if row.Subject != "财务部" || row.Object != "差旅费" || row.RelationType != "审批" || row.Settings != settings || row.Sequence != 2 || row.End != utf8.RuneCountInString(p.Text) {
					t.Fatal("图谱关系或证据定位不符")
				}
			}
		}
		find(2, 2)
		find(3, 0)
		// 2. 撤下一份证据不影响其他来源，迟到的旧任务不能恢复证据。
		remove := p
		remove.Epoch, remove.VisibleFrom, remove.Facts, remove.Text = 3, 0, nil, ""
		write(remove, true)
		p.Epoch = 2
		write(p, false)
		assertEvidence(other.Chunk)
		find(2, 1)
		// 3. 最后一份证据撤下后，关系与孤立实体一并清理，来源屏障继续保留。
		other.Epoch, other.VisibleFrom, other.Facts, other.Text = 2, 0, nil, ""
		write(other, true)
		assertEvidence()
		find(2, 0)
		counts := run(t, t.Context(), `MATCH (n {space_id:$s, kb_id:$kb}) RETURN labels(n)[0] AS label, count(n) AS count ORDER BY label`,
			map[string]any{"s": p.Space, "kb": p.KB})
		if got, _ := json.Marshal(counts.Data.Values); string(got) != `[["KnowledgeGraphScope",1],["KnowledgeGraphSource",2]]` {
			t.Fatalf("有残留证据或缺少写入屏障：%s", got)
		}
	})
}
