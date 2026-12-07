package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/graphsearch"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/mcpserver"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/retrieval"
)

type graphTestTarget func(governance.GraphWork, []modelprovider.Fact) error

func (f graphTestTarget) WriteGraphSource(_ context.Context, work governance.GraphWork, facts []modelprovider.Fact) error {
	return f(work, facts)
}

func TestPostgresGraphProjectionLifecycle(t *testing.T) {
	vault, err := credentialcrypt.New("fixture", map[string][]byte{"fixture": bytes.Repeat([]byte{6}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(vault.Close)
	f := newPublicationFixture(t, vault)
	kb := f.makeKB(t, "图谱任务验收", false)
	scope := governance.DocumentScope{Space: f.space[strings.LastIndex(f.space, "/")+1:], KB: kb[strings.LastIndex(kb, "/")+1:]}
	path := kb + "/graph/settings"
	expect(t, call(f.h, "GET", path, "", &f.owner, ""), 404, "")
	f.docs.GraphProjectionEnabled = true
	h := httpserver.New(f.logger)
	if err := httpapi.Register(h, f.svc, origin, f.logger, f.docs, nil); err != nil {
		t.Fatal(err)
	}
	platform := loginAs(t, h, "publication@example.test")
	endpoint := call(h, "POST", "/api/v1/admin/model-endpoints",
		`{"name":"图谱测试端点","adapter":"openai_chat","base_url":"https://198.18.0.1/v1","category":"external","capabilities":["graph_extraction"],"status":"active","allowed_spaces":{"mode":"all","space_ids":[]},"internal_cidrs":[]}`,
		&platform, origin)
	expect(t, endpoint, 201, "")
	var resp struct {
		ID string `json:"id"` // 端点或空间凭证 UUID。
	}
	decodeResponse(t, endpoint, &resp)
	binding := governance.KBModelBinding{EndpointID: resp.ID, EndpointVersion: 1, ModelID: "synthetic-graph"}
	credential := call(h, "POST", f.space+"/credentials",
		fmt.Sprintf(`{"endpoint_id":%q,"name":"图谱凭证","api_key":"graph-test-key","verify":false}`, binding.EndpointID), &f.owner, origin)
	expect(t, credential, 201, "")
	decodeResponse(t, credential, &resp)
	binding.CredentialID = resp.ID
	config, err := json.Marshal(binding)
	if err != nil {
		t.Fatal(err)
	}
	enable := fmt.Sprintf(`{"expected_settings_version":1,"enabled":true,"binding":%s}`, config)
	approve := func(enabled bool) {
		t.Helper()
		policy := fmt.Sprintf(`{"external_enabled":%t,"grants":[]}`, enabled)
		if enabled {
			policy = fmt.Sprintf(`{"external_enabled":true,"grants":[{"endpoint_id":%q,"endpoint_version":1,"capabilities":["graph_extraction"]}]}`, binding.EndpointID)
		}
		expect(t, call(h, "PUT", f.space+"/egress-policy", policy, &f.owner, origin), 200, "")
	}
	// 1. 已有发布可追补，默认外发拒绝，受限库不可由无内容权的管理员配置。
	doc, version := publishEmbeddingFixture(t, f, kb, "图谱追补来源", 2)
	expect(t, call(h, "GET", path, "", &f.owner, ""), 200, `"version":1`)
	expect(t, call(h, "PUT", path, enable, &f.owner, origin), 403, "egress_not_authorized")
	approve(true)
	admin, _ := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "graph-admin@example.test", "admin").URL, "admin")
	expect(t, call(h, "PUT", path, enable, &admin, origin), 404, "not_found")
	expect(t, call(h, "PUT", path, enable, &f.owner, origin), 200, `"version":2`)
	expect(t, call(h, "GET", kb, "", &f.owner, ""), 200, `"graph":true`)
	expect(t, call(h, "GET", kb+"/documents?graph_status=pending", "", &f.owner, ""), 200, doc)
	expect(t, call(h, "PUT", path, enable, &f.owner, origin), 409, "stale_settings_version")
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_model_credential_kb_bindings WHERE space_id=? AND kb_id=? AND credential_id=?`, scope.Space, scope.KB, binding.CredentialID)
	t.Run("authorized_read", func(t *testing.T) { verifyGraphRead(t, f, scope, kb, version) })
	get := func(version string, ordinal int) (id string) {
		t.Helper()
		if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT attempt_id FROM knowledge_graph_projections WHERE version_id=? AND ordinal=?`, version, ordinal).Row().Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := get(version, 0)
	var writes []governance.GraphWork
	failNext := true
	worker := governance.GraphProjectionWorker{Auth: f.svc, Logger: f.logger, Target: graphTestTarget(func(work governance.GraphWork, facts []modelprovider.Fact) error {
		if len(facts) != 0 || work.VisibleFrom != 0 || work.Text != "" {
			t.Fatal("撤下清理携带了正文或实体")
		}
		writes = append(writes, work)
		if failNext {
			failNext = false
			return errors.New("合成依赖失败")
		}
		return nil
	}), Budget: governance.GraphBudget{SpaceCalls: 2, KBCalls: 2, SpaceInputBytes: 1024, KBInputBytes: 1024}}
	run := func(id string) {
		t.Helper()
		if err := worker.Handle(f.ctx, publicationTask(governance.GraphProjectionTask, id)); err != nil {
			t.Fatal(err)
		}
	}
	// 2. 已预留后目的地址被出站门拒绝，应结算为拒绝，供应商用量未知。
	run(first)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_graph_model_calls WHERE space_id=? AND kb_id=? AND finished_at IS NOT NULL AND input_tokens IS NULL`, scope.Space, scope.KB)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE request_id=? AND action='kb.graph.call' AND result='denied'`, first)
	f.exec(t, `UPDATE knowledge_graph_projections SET next_at=now() WHERE attempt_id=?`, first)
	// 2.1 取消外发后，不访问供应商或写投影，也不会新增预留。
	approve(false)
	run(first)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_graph_projections WHERE attempt_id=? AND failure_code='model_not_authorized' AND acknowledged_ordinal=0`, first)
	expect(t, call(h, "GET", kb+"/documents/"+doc, "", &f.owner, ""), 200, `"graph_status":"failed"`)
	assertCount(t, f.ctx, f.store.DB, 2, `SELECT count(*) FROM knowledge_graph_daily_usage WHERE calls=1`)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_graph_model_calls WHERE space_id=? AND kb_id=?`, scope.Space, scope.KB)
	// 2.2 连续失败后停投；未授权不能重试，修正配置后由显式操作恢复同一切片。
	for range 2 {
		f.exec(t, `UPDATE knowledge_graph_projections SET next_at=now() WHERE attempt_id=?`, first)
		run(first)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_graph_projections WHERE attempt_id=? AND paused AND failure_count=3 AND acknowledged_ordinal=0`, first)
	f.exec(t, `UPDATE knowledge_graph_projections SET next_at=now() WHERE attempt_id=?`, first)
	ids, err := f.store.PendingGraphProjections(f.ctx, 10)
	if err != nil || slices.Contains(ids, first) {
		t.Fatalf("暂停任务不应参与自动投递：%v", err)
	}
	run(first)
	retryPath := kb + "/versions/" + version + "/graph/retry"
	expect(t, call(h, "POST", retryPath, "", &f.owner, origin), 403, "egress_not_authorized")
	approve(true)
	expect(t, call(h, "POST", retryPath, "", &admin, origin), 404, "not_found")
	expect(t, call(h, "POST", retryPath, "", &f.owner, origin), 202, `"graph_status":"pending"`)
	expect(t, call(h, "POST", retryPath, "", &f.owner, origin), 409, "version_state_conflict")
	if get(version, 0) == first {
		t.Fatal("重试仍沿用旧的队列标识")
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_graph_projections WHERE version_id=? AND NOT paused AND failure_count=0 AND acknowledged_ordinal=0`, version)
	var chunk string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_chunks WHERE version_id=? AND ordinal=2`, version).Row().Scan(&chunk); err != nil {
		t.Fatal(err)
	}
	expect(t, call(h, "POST", kb+"/chunks/"+chunk+"/disable", `{"reason_code":"duplicate","reason":"合成停用"}`, &f.owner, origin), 200, `"revision":2`)
	single := get(version, 2)
	// 3. 撤下产生新尝试；清理失败不推进游标，重试命中同一切片并继续到下一片。
	expect(t, call(h, "POST", kb+"/documents/"+doc+"/withdraw", `{"reason":"图谱撤下验收"}`, &f.owner, origin), 200, "")
	expect(t, call(h, "GET", kb+"/documents/"+doc, "", &f.owner, ""), 200, `"graph_status":"disabled"`)
	clean := get(version, 0)
	if clean == first {
		t.Fatal("撤下未替换旧任务")
	}
	run(first)
	run(clean)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_graph_projections WHERE attempt_id=? AND acknowledged_ordinal=0 AND failure_code='projection_unconfirmed' AND next_at>now()`, clean)
	f.exec(t, `UPDATE knowledge_graph_projections SET next_at=now() WHERE attempt_id=?`, clean)
	run(clean)
	run(clean)
	run(single)
	if len(writes) != 4 || writes[0].Chunk != writes[1].Chunk || writes[0].Epoch != writes[1].Epoch ||
		writes[2].Chunk != chunk || writes[2].Epoch <= writes[3].Epoch || writes[2].Revision != 2 {
		t.Fatalf("图谱重试、切片版本或写入纪元不正确，已写 %d 次", len(writes))
	}
	assertCount(t, f.ctx, f.store.DB, 0, `SELECT count(*) FROM knowledge_graph_projections WHERE version_id=?`, version)
	// 4. 停用图谱会解绑并对仍保留的来源登记清理。
	expect(t, call(h, "PUT", path, `{"expected_settings_version":2,"enabled":false}`, &f.owner, origin), 200, `"binding":null`)
	expect(t, call(h, "GET", kb, "", &f.owner, ""), 200, `"graph":false`)
	assertCount(t, f.ctx, f.store.DB, 0, `SELECT count(*) FROM knowledge_model_credential_kb_bindings WHERE space_id=? AND kb_id=? AND credential_id=?`, scope.Space, scope.KB, binding.CredentialID)
	_ = get(version, 0)
	// 5. 发布替换时同时登记旧版清理和新版本抽取。恢复使用新的发布序号，删除只允许清理。
	approve(true)
	enable = strings.Replace(enable, `"expected_settings_version":1`, `"expected_settings_version":3`, 1)
	expect(t, call(h, "PUT", path, enable, &f.owner, origin), 200, `"version":4`)
	const bm25 = "bm25_shadow_source:fixture"
	f.docs.RestoreTarget = bm25
	publication := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{target: bm25,
		write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil }}}
	publish := func(id string) {
		t.Helper()
		if err := publication.Handle(f.ctx, publicationTask(governance.PublicationTask, id)); err != nil {
			t.Fatal(err)
		}
	}
	restore := func() string {
		t.Helper()
		var cleanupID, restoreID string
		if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT attempt_id FROM knowledge_withdrawal_cleanup WHERE document_id=?`, doc).Row().Scan(&cleanupID); err != nil {
			t.Fatal(err)
		}
		cleaner := governance.WithdrawalCleanupWorker{Auth: f.svc, Logger: f.logger, Index: testCleanupIndex{target: bm25}}
		if err := cleaner.Handle(f.ctx, publicationTask(governance.WithdrawalCleanupTask, cleanupID)); err != nil {
			t.Fatal(err)
		}
		expect(t, call(h, "POST", kb+"/documents/"+doc+"/restore", "", &f.owner, origin), 202, `"restore_state":"pending"`)
		if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT restore_attempt_id FROM knowledge_documents WHERE id=?`, doc).Row().Scan(&restoreID); err != nil {
			t.Fatal(err)
		}
		publish(restoreID)
		return get(version, 0)
	}
	restored := restore()
	expect(t, call(h, "POST", kb+"/chunks/"+chunk+"/enable", "", &f.owner, origin), 200, `"revision":3`)
	priorChunk := get(version, 2)
	second, attempt := f.queueReplacement(t, kb+"/documents/"+doc, "图谱生命周期新版原件")
	f.parseReplacement(t, attempt, "财务部审批新版差旅费")
	publish(attempt)
	publish(attempt)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_versions WHERE id=? AND published_seq IS NOT NULL AND superseded_seq IS NULL`, second)
	old := get(version, 0)
	current := get(second, 0)
	if old == restored {
		t.Fatal("换版未替换旧版抽取任务")
	}
	run(restored)
	run(old)
	run(old)
	run(priorChunk)
	expect(t, call(h, "DELETE", kb+"/documents/"+doc, "", &f.owner, origin), 202, "")
	deleted := get(second, 0)
	if current == deleted {
		t.Fatal("删除未替换新版本的抽取任务")
	}
	run(current)
	run(deleted)
	assertCount(t, f.ctx, f.store.DB, 0, `SELECT count(*) FROM knowledge_graph_projections WHERE version_id IN (?,?)`, version, second)

	t.Run("live_cleanup", func(t *testing.T) {
		verifyGraphQueueCleanup(t, f, scope, second)
	})
}

type graphReadFixture func(governance.GraphQuery) ([]governance.GraphEvidenceCandidate, bool, error)

func (f graphReadFixture) FindGraph(_ context.Context, q governance.GraphQuery) ([]governance.GraphEvidenceCandidate, bool, error) {
	return f(q)
}

type graphBearerTransport struct{ secret string }

func (t graphBearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Header.Set("Authorization", "Bearer "+t.secret)
	return http.DefaultTransport.RoundTrip(req)
}

func verifyGraphRead(t *testing.T, f publicationFixture, scope governance.DocumentScope, kb, version string) {
	t.Helper()
	var chunk string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_chunks WHERE version_id=? AND ordinal=1`, version).Row().Scan(&chunk); err != nil {
		t.Fatal(err)
	}
	candidate := governance.GraphEvidenceCandidate{Relation: uuid.NewString(), KB: scope.KB, Version: version, Chunk: chunk, Revision: 1, Sequence: 1, Settings: 2,
		Subject: "reimbursement", RelationType: "关联", Object: "fixture", Start: 0, End: len("reimbursement fixture"), SeedMatches: 2}
	wrongVersion, wrongSetting, wrongRevision, wrongText, wrongScope := candidate, candidate, candidate, candidate, candidate
	wrongVersion.Version, wrongSetting.Settings, wrongRevision.Revision, wrongText.Subject, wrongScope.KB = uuid.NewString(), 1, 2, "不在原文中", uuid.NewString()
	registry, err := retrieval.NewFusionRegistry()
	if err != nil {
		t.Fatal(err)
	}
	fuse, err := registry.Build(f.ctx, retrieval.RRFV1, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	var beforeResult func()
	var graphErr error
	svc := &governance.SearchService{Auth: f.svc, Fusion: fuse,
		Index: testSearchIndex{target: "bm25_shadow_source:fixture", recall: func(map[string]int64) ([]governance.SearchCandidate, error) {
			return []governance.SearchCandidate{{ID: chunk, Revision: 1, Score: 1}}, nil
		}},
		Graph: graphReadFixture(func(q governance.GraphQuery) ([]governance.GraphEvidenceCandidate, bool, error) {
			calls++
			if q.Space != scope.Space || len(q.Scopes) != 1 || q.Scopes[scope.KB] != (governance.GraphSearchScope{Sequence: 1, Settings: 2}) {
				t.Error("图谱召回作用域不符")
			}
			if beforeResult != nil {
				beforeResult()
			}
			return []governance.GraphEvidenceCandidate{wrongVersion, wrongSetting, wrongRevision, wrongText, wrongScope, candidate}, false, graphErr
		})}
	h := httpserver.New(f.logger)
	if err := httpapi.Register(h, f.svc, origin, f.logger, f.docs, svc); err != nil {
		t.Fatal(err)
	}
	path := kb + "/graph/query"
	request := `{"query":"关于 reimbursement fixture 的关系","top_k":10}`
	res := call(h, "POST", path, request, &f.owner, origin)
	expect(t, res, 200, `"text":"reimbursement fixture"`)
	if strings.Count(res.Body.String(), `"relation_id"`) != 1 {
		t.Fatal("旧版、旧修订或无来源的证据经 REST 返回")
	}
	viewer, viewerID := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "graph-read-viewer@example.test", "viewer").URL, "viewer")
	before := calls
	expect(t, call(h, "POST", path, request, &viewer, origin), 404, "not_found")
	if calls != before {
		t.Fatal("未经授权读取访问了图数据库")
	}
	setGrant := func(allow bool) {
		t.Helper()
		expect(t, call(f.h, "PUT", kb+"/access-grants/"+viewerID, fmt.Sprintf(`{"content_access":%t,"download_original":false}`, allow), &f.owner, origin), 200, "")
	}
	setGrant(true)
	beforeResult = func() { setGrant(false) }
	expect(t, call(h, "POST", path, request, &viewer, origin), 404, "not_found")
	beforeResult = nil
	search := fmt.Sprintf(`{"kb_ids":[%q],"query":"reimbursement fixture","top_k":10,"channels":{"bm25":true,"graph":true},"rerank":"off","debug":true}`, scope.KB)
	expect(t, call(h, "POST", f.space+"/search", search, &f.owner, origin), 200, `"graph":{"rank":1,"score":2}`)
	graphErr = errors.New("隔离 Neo4j 停止")
	expect(t, call(h, "POST", f.space+"/search", search, &f.owner, origin), 200, `"code":"graph_unavailable"`)
	graphErr = nil
	// 1. 官方 MCP 客户端验证图谱工具注册、证据返回、越库拒绝及撤权后的再判定。
	setGrant(true)
	issued, err := f.svc.MCPCreateToken(f.ctx, viewer.cookie.Value, scope.Space, uuid.NewString(), governance.MCPTokenMutation{Name: "图谱只读验收",
		Scope: governance.MCPTokenScope{Mode: "selected", KBIDs: []string{scope.KB}}, Tools: []string{governance.MCPToolQueryGraph}, RateLimitPerMinute: 30, MaxResponseTokens: 4096})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := mcpserver.New(f.svc, f.docs, svc, f.logger)
	if err != nil {
		t.Fatal(err)
	}
	mux := httpserver.New(f.logger)
	mux.Any("/mcp", gin.WrapH(runtime.Handler()))
	server := httptest.NewServer(mux)
	defer server.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "graph-fixture", Version: "1"}, nil)
	stream, err := client.Connect(f.ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp", DisableStandaloneSSE: true, HTTPClient: &http.Client{Transport: graphBearerTransport{secret: issued.Secret}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	listed, err := stream.ListTools(f.ctx, nil)
	if err != nil || len(listed.Tools) != 1 || listed.Tools[0].Name != governance.MCPToolQueryGraph {
		t.Fatalf("MCP 工具目录不符：%v", err)
	}
	read := func(id string, wantError bool) {
		t.Helper()
		out, err := stream.CallTool(f.ctx, &mcp.CallToolParams{Name: governance.MCPToolQueryGraph, Arguments: map[string]any{"kb_id": id, "entity": "reimbursement fixture"}})
		if err != nil || out.IsError != wantError {
			t.Fatalf("MCP 图谱调用状态不符：%v", err)
		}
		data, err := json.Marshal(out.StructuredContent)
		if err != nil || (wantError && strings.Contains(string(data), candidate.Relation)) || (!wantError && strings.Count(string(data), candidate.Relation) != 1) {
			t.Fatal("MCP 事实范围不符")
		}
	}
	read(scope.KB, false)
	read(uuid.NewString(), true)
	setGrant(false)
	denied, err := stream.CallTool(f.ctx, &mcp.CallToolParams{Name: governance.MCPToolQueryGraph, Arguments: map[string]any{"kb_id": scope.KB, "entity": "reimbursement fixture"}})
	if err == nil && (denied == nil || !denied.IsError) {
		t.Fatal("MCP 撤权后仍可查询")
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE action='mcp.tool_call' AND result='success' AND target_id=? AND changes->>'tool'='query_graph'`, issued.Token.ID)

	t.Run("neo4j_postgres", func(t *testing.T) {
		verifyLiveGraphRead(t, f, scope, version, chunk)
	})
}

func verifyLiveGraphRead(t *testing.T, f publicationFixture, scope governance.DocumentScope, version, chunk string) {
	t.Helper()
	if os.Getenv("KNOWLEDGE_TEST_NEO4J_URL") == "" {
		t.Skip("需要隔离 Neo4j")
	}
	cfg := graphsearch.Config{Endpoint: os.Getenv("KNOWLEDGE_TEST_NEO4J_URL"), Database: os.Getenv("KNOWLEDGE_TEST_NEO4J_DATABASE"),
		Username: os.Getenv("KNOWLEDGE_TEST_NEO4J_USER"), Password: os.Getenv("KNOWLEDGE_TEST_NEO4J_PASSWORD")}
	applyGraphFixtureConstraints(t, f.ctx, cfg)
	projects, err := graphsearch.NewProjectionRegistry()
	if err != nil {
		t.Fatal(err)
	}
	writer, err := projects.Build(f.ctx, graphsearch.Neo4jProjection, cfg)
	if err != nil {
		t.Fatal(err)
	}
	channels, err := graphsearch.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	channel, err := channels.Build(f.ctx, graphsearch.Neo4jEvidence, cfg)
	if err != nil {
		t.Fatal(err)
	}
	// 1. 直接投影合成事实，但使用同一个真实 PostgreSQL 已发布来源。
	const source = "reimbursement (RB) fixture"
	f.exec(t, `UPDATE knowledge_document_chunks SET body=?,index_text=? WHERE id=?`, source, source, chunk)
	work := graphsearch.Projection{Space: scope.Space, KB: scope.KB, Chunk: chunk, Version: version, Revision: 1, Epoch: 1, SettingsVersion: 2, VisibleFrom: 1, Text: source,
		Facts: []modelprovider.Fact{{Subject: "reimbursement", SubjectAliases: []string{"RB"}, Object: "fixture", Predicate: "关联", Evidence: source, EndRune: len([]rune(source))}}}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		queryGraphFixture(t, ctx, cfg, `MATCH (n {space_id:$space,kb_id:$kb}) DETACH DELETE n`, map[string]string{"space": scope.Space, "kb": scope.KB})
	})
	if applied, err := writer.Replace(f.ctx, work); err != nil || !applied {
		t.Fatalf("无法写入合成图谱事实：%v", err)
	}
	// 2. 真正经过 Neo4j 词典匹配、参数化一跳查询和 PostgreSQL 证据回查。
	svc := governance.SearchService{Auth: f.svc, Graph: channel}
	result, err := svc.QueryGraph(f.ctx, f.owner.cookie.Value, scope, "请查一下 reimbursement 的关联", 5)
	if err != nil || len(result.Matches) != 1 || result.Matches[0].Passage.ID != chunk || result.Matches[0].Passage.Text != source {
		t.Fatalf("真实图谱读取未返回权威来源：%v", err)
	}
	aliasResult, err := svc.QueryGraph(f.ctx, f.owner.cookie.Value, scope, "RB 关联什么？", 5)
	if err != nil || len(aliasResult.Matches) != 1 || aliasResult.Matches[0].Passage.ID != chunk {
		t.Fatalf("同一当前来源支持的实体别名未用于问句召回：%v", err)
	}
	entityPage, err := svc.BrowseGraphEntities(f.ctx, f.owner.cookie.Value, scope, "", "rb", 25)
	if err != nil || len(entityPage.Items) != 1 || entityPage.Items[0].Name != "reimbursement" ||
		len(entityPage.Items[0].Aliases) != 1 || entityPage.Items[0].Aliases[0] != "rb" {
		t.Fatalf("别名搜索未返回经 PostgreSQL 复核的实体：%+v / %v", entityPage, err)
	}
	// 3. 不输入问句即可逐页浏览。第二条证据允许验证游标和关系过滤。
	secondFact := work.Facts[0]
	secondFact.Predicate = "依赖"
	work.Epoch++
	work.Facts = append(work.Facts, secondFact)
	if applied, err := writer.Replace(f.ctx, work); err != nil || !applied {
		t.Fatalf("写入浏览测试证据失败：%v", err)
	}
	var doc string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT document_id FROM knowledge_document_versions WHERE id=?`, version).Row().Scan(&doc); err != nil {
		t.Fatal(err)
	}
	first, err := svc.BrowseGraph(f.ctx, f.owner.cookie.Value, scope, governance.GraphBrowse{Limit: 1, Entity: "REIMBURSEMENT"})
	if err != nil || len(first.Items) != 1 || first.Next == nil {
		t.Fatalf("首屏分页异常：%+v %v", first, err)
	}
	next, err := svc.BrowseGraph(f.ctx, f.owner.cookie.Value, scope, governance.GraphBrowse{Limit: 1, Document: doc, After: *first.Next})
	if err != nil || len(next.Items) != 1 || next.Next != nil || next.Items[0].Relation == first.Items[0].Relation || next.Version != version || next.Status != "pending" {
		t.Fatalf("文档分页或图谱状态异常：%+v %v", next, err)
	}
	// 4. 验证正式路由直接读取相同数据，并且其他库中的文档 ID 不能通过当前路径读取。
	h := httpserver.New(f.logger)
	if err := httpapi.Register(h, f.svc, origin, f.logger, f.docs, &svc); err != nil {
		t.Fatal(err)
	}
	base := f.space + "/knowledge-bases/" + scope.KB
	expect(t, call(h, "GET", base+"/graph/status", "", &f.owner, ""), 200, `"pending":1`)
	expect(t, call(h, "GET", base+"/graph/entities?q=RB", "", &f.owner, ""), 200, `"aliases":["rb"]`)
	expect(t, call(h, "GET", base+"/graph/evidence?relation_id="+first.Items[0].Relation, "", &f.owner, ""), 200, first.Items[0].Relation)
	expect(t, call(h, "GET", base+"/documents/"+doc+"/graph/evidence", "", &f.owner, ""), 200, `"graph_status":"pending"`)
	expect(t, call(h, "GET", base+"/documents/"+uuid.NewString()+"/graph/evidence", "", &f.owner, ""), 404, "not_found")
	f.exec(t, `UPDATE knowledge_graph_projections SET failure_code='model_json_invalid',failure_count=3,paused=true WHERE version_id=?`, version)
	expect(t, call(h, "GET", base+"/documents/"+doc+"/graph/evidence", "", &f.owner, ""), 200, `"graph_failure":{"code":"model_json_invalid","paused":true}`)
	f.exec(t, `UPDATE knowledge_graph_projections SET failure_code='',failure_count=0,paused=false WHERE version_id=?`, version)
	remove := work
	remove.Epoch++
	remove.VisibleFrom, remove.Facts, remove.Text = 0, nil, ""
	if applied, err := writer.Replace(f.ctx, remove); err != nil || !applied {
		t.Fatalf("无法清理别名来源：%v", err)
	}
	aliasResult, err = svc.QueryGraph(f.ctx, f.owner.cookie.Value, scope, "RB 关联什么？", 5)
	if err != nil || len(aliasResult.Matches) != 0 {
		t.Fatalf("原文证据撤下后别名仍参与问句召回：%v", err)
	}
	entityPage, err = svc.BrowseGraphEntities(f.ctx, f.owner.cookie.Value, scope, "", "rb", 25)
	if err != nil || len(entityPage.Items) != 0 {
		t.Fatalf("别名来源清理后实体列表仍可见：%+v / %v", entityPage.Items, err)
	}
}

// verifyGraphQueueCleanup 使用真实 Redis 与 Neo4j 确认同一个清理任务从源事务收敛到证据删除。
// 输入为当前隔离 PostgreSQL fixture、知识库范围及已经逻辑删除的版本。缺少依赖时跳过。
func verifyGraphQueueCleanup(t *testing.T, f publicationFixture, scope governance.DocumentScope, version string) {
	t.Helper()
	endpoint, redisAddr := os.Getenv("KNOWLEDGE_TEST_NEO4J_URL"), os.Getenv("KNOWLEDGE_TEST_REDIS_ADDR")
	if endpoint == "" || redisAddr == "" {
		t.Skip("需要隔离 Neo4j 与 Redis")
	}
	cfg := graphsearch.Config{Endpoint: endpoint, Database: os.Getenv("KNOWLEDGE_TEST_NEO4J_DATABASE"),
		Username: os.Getenv("KNOWLEDGE_TEST_NEO4J_USER"), Password: os.Getenv("KNOWLEDGE_TEST_NEO4J_PASSWORD")}
	// 1. 通过版本增量回放重新登记清理，种入一份低纪元的合成证据。
	f.exec(t, `SELECT knowledge_mark_graph_projection(?::uuid,0)`, version)
	var id, chunk string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT p.attempt_id,c.id FROM knowledge_graph_projections p
	    JOIN knowledge_document_chunks c ON c.version_id=p.version_id WHERE p.version_id=?`, version).Row().Scan(&id, &chunk); err != nil {
		t.Fatal(err)
	}
	reg, err := graphsearch.NewProjectionRegistry()
	if err != nil {
		t.Fatal(err)
	}
	target, err := reg.Build(f.ctx, graphsearch.Neo4jProjection, cfg)
	if err != nil {
		t.Fatal(err)
	}
	query := func(ctx context.Context, stmt string, params map[string]string) int {
		t.Helper()
		return queryGraphFixture(t, ctx, cfg, stmt, params)
	}
	applyGraphFixtureConstraints(t, f.ctx, cfg)
	params := map[string]string{"space": scope.Space, "kb": scope.KB}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		query(ctx, `MATCH (n {space_id:$space,kb_id:$kb}) DETACH DELETE n`, params)
	})
	const evidenceCount = `MATCH (e:KnowledgeGraphEvidence {space_id:$space,kb_id:$kb}) RETURN count(e)`
	source := graphsearch.Projection{Space: scope.Space, KB: scope.KB, Version: version, Chunk: chunk, Revision: 1, Epoch: 1, VisibleFrom: 1, Text: "财务部审批差旅费",
		Facts: []modelprovider.Fact{{Subject: "财务部", Predicate: "审批", Object: "差旅费", Evidence: "财务部审批差旅费", EndRune: 8}}}
	if applied, err := target.Replace(f.ctx, source); err != nil || !applied || query(f.ctx, evidenceCount, params) != 1 {
		t.Fatalf("合成 Neo4j 证据写入失败：%v", err)
	}
	// 2. 启动独立队列，验证仅发送 UUID，并等待 Neo4j 完成后才确认 PostgreSQL。
	redis := asynq.RedisClientOpt{Addr: redisAddr}
	queue := asynq.NewClient(redis)
	defer queue.Close()
	server := asynq.NewServer(redis, asynq.Config{Concurrency: 1, Queues: map[string]int{governance.GraphProjectionQueue: 1}, TaskCheckInterval: 100 * time.Millisecond})
	worker := governance.GraphProjectionWorker{Auth: f.svc, Target: target, Logger: f.logger}
	if err := server.Start(asynq.HandlerFunc(func(ctx context.Context, task *asynq.Task) error {
		if task.Type() != governance.GraphProjectionTask || !bytes.Equal(task.Payload(), publicationTask(governance.GraphProjectionTask, id).Payload()) {
			t.Error("图谱队列仅允许携带持久化尝试 UUID")
			return asynq.SkipRetry
		}
		return worker.Handle(ctx, task)
	})); err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown()
	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		worker.Dispatch(ctx, f.store, queue)
	}()
	defer func() { cancel(); <-stopped }()
	for {
		var exists bool
		if err := f.store.DB.WithContext(ctx).Raw(`SELECT EXISTS(SELECT 1 FROM knowledge_graph_projections WHERE attempt_id=?)`, id).Row().Scan(&exists); err != nil {
			t.Fatal("图谱队列未完成清理：", err)
		}
		if !exists {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("图谱队列未完成清理")
		case <-time.After(100 * time.Millisecond):
		}
	}
	if query(ctx, evidenceCount, params) != 0 {
		t.Fatal("任务确认后仍残留图谱证据")
	}
	if applied, err := target.Replace(ctx, source); err != nil || applied {
		t.Fatalf("清理后旧写入未被挡住：%v", err)
	}
}

func TestPostgresGraphBudgetChecksBothScopes(t *testing.T) {
	f := newPublicationFixture(t)
	space := f.space[strings.LastIndex(f.space, "/")+1:]
	kb := f.makeKB(t, "图谱预算验收", false)
	scope := governance.DocumentScope{Space: space, KB: kb[strings.LastIndex(kb, "/")+1:]}
	limits := governance.GraphBudget{SpaceCalls: 2, KBCalls: 1, SpaceInputBytes: 100, KBInputBytes: 40}
	reserve := func(scope governance.DocumentScope, size int) error {
		return f.store.InWrite(f.ctx, func(tx governance.Tx) error {
			return tx.ReserveGraphBudget(f.ctx, scope, size, limits)
		})
	}
	if err := reserve(scope, 41); !errors.Is(err, governance.ErrGraphBudget) {
		t.Fatalf("输入字节预算未拒绝：%v", err)
	}
	if err := reserve(scope, 30); err != nil {
		t.Fatal(err)
	}
	if err := reserve(scope, 1); !errors.Is(err, governance.ErrGraphBudget) {
		t.Fatalf("库日请求预算未拒绝：%v", err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_graph_daily_usage WHERE space_id=? AND scope_id=? AND calls=1 AND input_bytes=30 AND usage_day=?`,
		space, uuid.Nil.String(), time.Now().UTC().Format("2006-01-02"))
	second := f.makeKB(t, "图谱预算第二个库", false)
	if err := reserve(governance.DocumentScope{Space: space, KB: second[strings.LastIndex(second, "/")+1:]}, 21); err != nil {
		t.Fatal(err)
	}
	third := f.makeKB(t, "图谱预算第三个库", false)
	if err := reserve(governance.DocumentScope{Space: space, KB: third[strings.LastIndex(third, "/")+1:]}, 1); !errors.Is(err, governance.ErrGraphBudget) {
		t.Fatalf("空间日请求预算未拒绝：%v", err)
	}
	work := governance.GraphWork{ID: uuid.NewString(), Lease: uuid.NewString(), Chunk: uuid.NewString(), Scope: scope, Text: "审计不得保存这段测试正文", SettingsVersion: 2, Ordinal: 1}
	if err := f.store.InWrite(f.ctx, func(tx governance.Tx) error {
		return tx.AuditGraphReservation(f.ctx, work, uuid.NewString(), 1)
	}); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE request_id=? AND action='kb.graph.reserve'
	    AND actor_type='system' AND actor_id IS NULL AND changes->>'input_bytes'=? AND strpos(changes::text,?)=0`, work.ID, fmt.Sprint(len(work.Text)), work.Text)
	reserved := work
	for i := 0; i < 2; i++ {
		if err := f.store.InWrite(f.ctx, func(tx governance.Tx) error {
			return tx.FinishGraphModelCall(f.ctx, reserved, governance.GraphCallResult{Outcome: "failed", Code: "graph_extraction_failed", Usage: &modelprovider.TokenUsage{Input: 41, Output: 12}})
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 同一任务的新租约可独立结算。旧租约的重复结算不会增加用量审计。
	work.Lease = uuid.NewString()
	if err := f.store.InWrite(f.ctx, func(tx governance.Tx) error {
		if err := tx.AuditGraphReservation(f.ctx, work, uuid.NewString(), 1); err != nil {
			return err
		}
		return tx.FinishGraphModelCall(f.ctx, work, governance.GraphCallResult{Outcome: "success"})
	}); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE request_id=? AND action='kb.graph.call' AND result='failed'
		AND changes->>'call_id'=? AND changes->>'input_tokens'='41' AND strpos(changes::text,?)=0`, work.ID, reserved.Lease, work.Text)
	svc := governance.SearchService{Auth: f.svc}
	summary, err := svc.GraphStatusSummary(f.ctx, f.owner.cookie.Value, scope)
	if err != nil || summary.SettledCalls != 2 || summary.UsageReportedCalls != 1 || summary.InputTokens == nil || *summary.InputTokens != 41 || summary.OutputTokens == nil || *summary.OutputTokens != 12 {
		t.Fatalf("调用审计未与已报告用量对齐：%v", err)
	}
}

func queryGraphFixture(t testing.TB, ctx context.Context, cfg graphsearch.Config, stmt string, params map[string]string) int {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"statement": stmt, "parameters": params})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(cfg.Endpoint, "/")+"/db/"+cfg.Database+"/query/v2", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(cfg.Username, cfg.Password)
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var result struct {
		Data struct {
			Values [][]int `json:"values"` // 单列计数结果。清理语句无返回行。
		} `json:"data"` // Query API 返回数据。
		Errors []json.RawMessage `json:"errors"` // 仅统计错误条数。
	}
	if resp.StatusCode != http.StatusAccepted || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result) != nil || len(result.Errors) > 0 {
		t.Fatalf("隔离 Neo4j 核验失败，状态 %d", resp.StatusCode)
	}
	if len(result.Data.Values) == 0 {
		return 0
	}
	return result.Data.Values[0][0]
}

func applyGraphFixtureConstraints(t testing.TB, ctx context.Context, cfg graphsearch.Config) {
	t.Helper()
	schema, err := os.ReadFile("../../../deploy/neo4j-constraints.cypher")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range strings.Split(string(schema), "\n") {
		if strings.HasPrefix(stmt, "CREATE CONSTRAINT ") || strings.HasPrefix(stmt, "CREATE INDEX ") {
			queryGraphFixture(t, ctx, cfg, strings.TrimSuffix(strings.TrimSpace(stmt), ";"), nil)
		}
	}
}
