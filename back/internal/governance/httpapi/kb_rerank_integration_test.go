package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/retrieval"
)

type observeSearchRerank struct {
	engine *retrieval.SearchRerankEngine // 正式重排执行器，用于检查出站拒绝和融合排序。
	before func()                        // 进入重排后、供应商调用前模拟权限变更。
	calls  int                           // 累计进入策略的次数。
}

func (o *observeSearchRerank) Rank(ctx context.Context, cfg governance.SearchRerankConfig, query string, matches []governance.SearchMatch, limit int, recheck governance.SearchRecheck) (governance.SearchRerankResult, error) {
	o.calls++
	if o.before != nil {
		o.before()
	}
	return o.engine.Rank(ctx, cfg, query, matches, limit, recheck)
}

func TestPostgresKBRerankBindingsAndSearch(t *testing.T) {
	vault, err := credentialcrypt.New("fixture", map[string][]byte{"fixture": bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	defer vault.Close()
	f := newPublicationFixture(t, vault)
	kb := f.makeKB(t, "允许重排的库", false)
	other := f.makeKB(t, "其他库", false)
	platform := loginAs(t, f.h, "publication@example.test")
	admin, _ := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "rerank-admin@example.test", "admin").URL, "admin")
	viewer, viewerID := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "rerank-viewer@example.test", "viewer").URL, "viewer")
	grantPath := kb + "/access-grants/" + viewerID
	const hasGrant = `{"content_access":true,"download_original":false}`
	const noGrant = `{"content_access":false,"download_original":false}`
	expect(t, call(f.h, "PUT", grantPath, hasGrant, &f.owner, origin), 200, "")
	expect(t, call(f.h, "PUT", other+"/access-grants/"+viewerID, hasGrant, &f.owner, origin), 200, "")

	// 1. 只允许当前库内容管理员修改配置，端点与凭证需同空间且用途获批。
	const catalog = "/api/v1/admin/model-endpoints"
	endpointResponse := call(f.h, "POST", catalog,
		`{"name":"隔离重排","adapter":"cohere_rerank","base_url":"https://127.0.0.1/v2","category":"external","capabilities":["rerank"],"status":"active","allowed_spaces":{"mode":"all","space_ids":[]},"internal_cidrs":[]}`,
		&platform, origin)
	expect(t, endpointResponse, 201, "")
	var endpoint struct {
		ID string `json:"id"` // 合成端点 UUID。
	}
	decodeResponse(t, endpointResponse, &endpoint)
	response := call(f.h, "POST", f.space+"/credentials",
		fmt.Sprintf(`{"endpoint_id":%q,"name":"重排合成凭证","api_key":"test-rerank-only-key","verify":false}`, endpoint.ID), &f.owner, origin)
	expect(t, response, 201, "")
	var credential struct {
		ID string `json:"id"` // 合成凭证 UUID。
	}
	decodeResponse(t, response, &credential)
	settings := kb + "/settings"
	policy := f.space + "/egress-policy"
	policyEnabled := fmt.Sprintf(`{"external_enabled":true,"grants":[{"endpoint_id":%q,"endpoint_version":1,"capabilities":["rerank"]}]}`, endpoint.ID)
	save := fmt.Sprintf(`{"expected_settings_version":1,"rerank":{"enabled":true,"binding":{"endpoint_id":%q,"endpoint_version":1,"credential_id":%q,"model_id":"fixture-rerank"},"candidate_limit":2,"max_chars_per_candidate":80,"timeout_ms":1000}}`,
		endpoint.ID, credential.ID)
	expect(t, call(f.h, "GET", settings, "", &viewer, ""), 403, "forbidden")
	expect(t, call(f.h, "GET", settings, "", &admin, ""), 404, "not_found")
	expect(t, call(f.h, "GET", settings, "", &f.owner, ""), 200, `"version":1`)
	expect(t, call(f.h, "PUT", settings, save, &f.owner, origin), 403, "egress_not_authorized")
	expect(t, call(f.h, "PUT", policy, policyEnabled, &f.owner, origin), 200, "")
	expect(t, call(f.h, "PUT", settings, save, &f.owner, origin), 200, `"version":2`)
	expect(t, call(f.h, "PUT", settings, save, &f.owner, origin), 409, "stale_settings_version")

	// 2. 引用会阻止凭证被吊销，同时保护受限库名称。
	credentialPath := f.space + "/credentials/" + credential.ID
	blockedRevoke := call(f.h, "DELETE", credentialPath, "", &admin, origin)
	expect(t, blockedRevoke, 409, "credential_in_use")
	if strings.Contains(blockedRevoke.Body.String(), "允许重排的库") {
		t.Fatal("无受限库内容权限的管理员拿到了库名")
	}
	expect(t, call(f.h, "GET", f.space+"/credentials", "", &f.owner, ""), 200, `"bindings_count":1`)

	// 3. 通过正式发布流程构造权威证据；搜索索引只提供候选标识和分数。
	_, version, attempt := f.prepare(t, kb, "合成重排证据", &f.owner, 1)
	const indexTarget = "bm25_rerank:fixture"
	publisher := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{
		target: indexTarget, write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil },
	}}
	if err := publisher.Handle(f.ctx, publicationTask(governance.PublicationTask, attempt)); err != nil {
		t.Fatal(err)
	}
	var chunkID string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_chunks WHERE version_id=?`, version).Row().Scan(&chunkID); err != nil {
		t.Fatal(err)
	}
	reg, err := retrieval.NewFusionRegistry()
	if err != nil {
		t.Fatal(err)
	}
	fusion, err := reg.Build(f.ctx, retrieval.SingleChannel, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	engine, err := retrieval.NewSearchRerankEngine()
	if err != nil {
		t.Fatal(err)
	}
	observed := &observeSearchRerank{engine: engine}
	h := httpserver.New(f.logger)
	index := testSearchIndex{target: indexTarget, recall: func(map[string]int64) ([]governance.SearchCandidate, error) {
		return []governance.SearchCandidate{{ID: chunkID, Score: 1}}, nil
	}}
	if err := httpapi.Register(h, f.svc, origin, f.logger, f.docs,
		&governance.SearchService{Auth: f.svc, Index: index, Fusion: fusion, Reranker: observed}); err != nil {
		t.Fatal(err)
	}
	expect(t, call(h, http.MethodGet, "/api/v1/system/capabilities", "", nil, ""), 200, `"rerank":true`)
	auto := func(paths ...string) string {
		return strings.Replace(searchBody(paths...), `"rerank":"off"`, `"rerank":"auto"`, 1)
	}
	search := f.space + "/search"
	expect(t, call(h, "POST", search, searchBody(kb), &viewer, origin), 200, `"status":"disabled"`)
	expect(t, call(h, "POST", search, auto(kb, other), &viewer, origin), 200, `"status":"skipped"`)
	if observed.calls != 0 {
		t.Fatal("关闭或多库检索触发了模型策略")
	}
	expect(t, call(h, "POST", search, auto(kb), &viewer, origin), 200, `"text":"reimbursement fixture"`)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE action='kb.rerank.call' AND result='denied'`)

	// 4. 关闭外发或撤销正文访问都应生效，撤权时不能返回候选正文。
	expect(t, call(h, "PUT", policy, `{"external_enabled":false,"grants":[]}`, &f.owner, origin), 200, "")
	expect(t, call(h, "POST", search, auto(kb), &viewer, origin), 200, `"status":"skipped"`)
	if observed.calls != 1 {
		t.Fatal("已关闭外发的查询进入模型策略")
	}
	expect(t, call(h, "PUT", policy, policyEnabled, &f.owner, origin), 200, "")
	observed.before = func() { expect(t, call(h, "PUT", grantPath, noGrant, &f.owner, origin), 200, "") }
	denied := call(h, "POST", search, auto(kb), &viewer, origin)
	expect(t, denied, 404, "not_found")
	if strings.Contains(denied.Body.String(), chunkID) {
		t.Fatal("撤权后返回了召回候选")
	}
	expect(t, call(h, "PUT", settings,
		`{"expected_settings_version":2,"rerank":{"enabled":false,"binding":null,"candidate_limit":2,"max_chars_per_candidate":80,"timeout_ms":1000}}`, &f.owner, origin),
		200, `"version":3`)
	expect(t, call(h, "DELETE", credentialPath, "", &f.owner, origin), 200, `"status":"revoked"`)
}
