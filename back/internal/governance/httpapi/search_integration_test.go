package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/retrieval"
)

type testSearchIndex struct {
	target          string                                                       // 与发布账本约定的索引身份。
	recall          func(map[string]int64) ([]governance.SearchCandidate, error) // 测试召回及并发状态切换。
	inspectExcluded func([]string)                                               // 验证召回前下发的撤下版本列表。
}

func (i testSearchIndex) Destination() string { return i.target }
func (i testSearchIndex) Recall(_ context.Context, _ string, seqs map[string]int64, excluded []string, _ string, _ int) ([]governance.SearchCandidate, error) {
	if i.inspectExcluded != nil {
		i.inspectExcluded(excluded)
	}
	return i.recall(seqs)
}

func (f publicationFixture) searchRouter(t *testing.T, index governance.SearchIndex) http.Handler {
	t.Helper()
	h := httpserver.New(f.logger)
	strategies, err := retrieval.NewFusionRegistry()
	if err != nil {
		t.Fatal(err)
	}
	fusion, err := strategies.Build(f.ctx, retrieval.SingleChannel, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	if err := httpapi.Register(h, f.svc, origin, f.logger, f.docs, &governance.SearchService{Auth: f.svc, Index: index, Fusion: fusion}); err != nil {
		t.Fatal(err)
	}
	return h
}

func searchBody(paths ...string) string {
	ids := make([]string, 0, len(paths))
	for _, path := range paths {
		ids = append(ids, fmt.Sprintf("%q", path[strings.LastIndex(path, "/")+1:]))
	}
	return fmt.Sprintf(`{"query":"reimbursement","kb_ids":[%s],"top_k":10,"channels":{"bm25":true,"vector":false,"graph":false},"rerank":"off","debug":true}`, strings.Join(ids, ","))
}

func TestPostgresBM25AuthorizationAndSnapshot(t *testing.T) {
	f := newPublicationFixture(t)
	first := f.makeKB(t, "首个可读库", false)
	second := f.makeKB(t, "第二个可读库", false)
	blocked := f.makeKB(t, "不可读库", false)
	dual := f.makeKB(t, "双通道库", true)
	viewer, user := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "search-viewer@example.test", "viewer").URL, "viewer")
	grant := func(path string, allowed bool) {
		t.Helper()
		w := call(f.h, "PUT", path+"/access-grants/"+user, fmt.Sprintf(`{"content_access":%t,"download_original":false}`, allowed), &f.owner, origin)
		expect(t, w, 200, "")
	}
	grant(first, true)
	grant(second, true)
	grant(dual, true)
	doc, v1, a1 := f.prepare(t, first, "检索来源", &f.owner, 1)
	_, v2, a2 := f.prepare(t, second, "第二个来源", &f.owner, 1)
	_, v3, a3 := f.prepare(t, blocked, "不得返回", &f.owner, 1)
	_, future, ready := f.prepare(t, first, "随后生效", &f.owner, 1)
	const target = "bm25_search:fixture"
	pub := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{target: target, write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil }}}
	publish := func(id string) {
		t.Helper()
		if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, id)); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{a1, a2, a3} {
		publish(id)
	}
	chunk := func(v string) string {
		t.Helper()
		var id string
		if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_chunks WHERE version_id=?`, v).Row().Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	valid, otherValid, forbidden, unpublished := chunk(v1), chunk(v2), chunk(v3), chunk(future)
	firstID, secondID := first[strings.LastIndex(first, "/")+1:], second[strings.LastIndex(second, "/")+1:]
	f.exec(t, `UPDATE knowledge_document_chunks SET index_text='不应返回的索引文本' WHERE id=?`, valid)
	calls := 0
	index := testSearchIndex{target: target}
	index.recall = func(seqs map[string]int64) ([]governance.SearchCandidate, error) {
		calls++
		if !maps.Equal(seqs, map[string]int64{firstID: 1, secondID: 1}) {
			t.Fatalf("授权范围不符：%v", seqs)
		}
		return []governance.SearchCandidate{{ID: forbidden, Score: 9}, {ID: unpublished, Score: 8}, {ID: otherValid, Score: 7}, {ID: valid, Score: 6}}, nil
	}
	path := f.space + "/search"
	h := f.searchRouter(t, index)
	// 1. 未登录、非同源、无权库、跨空间库及当前部署未装配的通道均不得触发召回。
	expect(t, call(h, "GET", "/api/v1/system/capabilities", "", nil, ""), 200, `"search":true`)
	expect(t, call(h, "GET", "/api/v1/auth/me", "", &viewer, ""), 200, `"search.debug"`)
	expect(t, call(h, "GET", first+"/documents/"+doc, "", &viewer, ""), 200, `"searchable":true`)
	expect(t, call(h, "GET", first+"/documents?publish_state=published", "", &viewer, ""), 200, `"searchable":true`)
	expect(t, call(h, "POST", path, searchBody(first), nil, origin), 401, "unauthenticated")
	expect(t, call(h, "POST", path, searchBody(first), &viewer, ""), 403, "forbidden")
	expect(t, call(h, "POST", path, searchBody(first, blocked), &viewer, origin), 404, "not_found")
	platform := loginAs(t, f.h, "publication@example.test")
	foreignSpace, foreignOwner, _ := provisionSpace(t, f.h, &platform, "search-foreign-owner@example.test")
	foreign := f
	foreign.space, foreign.owner = foreignSpace, foreignOwner
	expect(t, call(h, "POST", path, searchBody(first, foreign.makeKB(t, "其他空间", false)), &viewer, origin), 404, "not_found")
	// 1.1 空库没有正式物理目标，显式选用 BM25 时应返回空结果，且不会触发召回。
	expect(t, call(h, "POST", path, searchBody(dual), &viewer, origin), 200, `"hits":[]`)
	expect(t, call(h, "POST", path, strings.Replace(searchBody(first), `"vector":false`, `"vector":true`, 1), &viewer, origin), 503, "search_unavailable")
	if calls != 0 {
		t.Fatal("未通过授权或参数校验的请求触发召回")
	}
	// 2. 索引只提供排序，正文和位置从权威库回查。任何失效候选不得出现在诊断。
	w := call(h, "POST", path, searchBody(first, second), &viewer, origin)
	expect(t, w, 200, `"text":"reimbursement fixture"`)
	expect(t, w, 200, `"block_range":[1,1]`)
	expect(t, w, 200, `"document_id":"`+doc+`"`)
	if w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), forbidden) || strings.Contains(w.Body.String(), unpublished) || strings.Contains(w.Body.String(), "不应返回的索引文本") || strings.Index(w.Body.String(), otherValid) > strings.Index(w.Body.String(), valid) {
		t.Fatal("响应可缓存、排序错误或泄露无效索引内容")
	}
	// 3. 模拟远程调用期间真实提交撤权，服务返回拒绝且不附带已召回正文。
	index.recall = func(map[string]int64) ([]governance.SearchCandidate, error) {
		grant(first, false)
		return []governance.SearchCandidate{{ID: valid, Score: 1}}, nil
	}
	w = call(f.searchRouter(t, index), "POST", path, searchBody(first), &viewer, origin)
	expect(t, w, 404, "not_found")
	if strings.Contains(w.Body.String(), valid) {
		t.Fatal("撤权后响应仍包含候选")
	}
	grant(first, true)
	// 4. 发布切换触发一次重查，从权威切换后的序号返回新版本。
	var round int
	index.recall = func(seqs map[string]int64) ([]governance.SearchCandidate, error) {
		round++
		if seqs[firstID] != int64(round) {
			t.Fatalf("第 %d 轮发布序号不符：%v", round, seqs)
		}
		if round == 1 {
			publish(ready)
			return []governance.SearchCandidate{{ID: valid, Score: 1}}, nil
		}
		return []governance.SearchCandidate{{ID: unpublished, Score: 1}}, nil
	}
	w = call(f.searchRouter(t, index), "POST", path, searchBody(first), &viewer, origin)
	expect(t, w, 200, `"retried_due_to_publish_switch":true`)
	expect(t, w, 200, unpublished)
	if round != 2 || strings.Contains(w.Body.String(), valid) {
		t.Fatal("过期召回混入新快照")
	}
	// 5. 仅撤下而不改变发布序号也触发重查，第二轮排除该版本且不消耗候选额度。
	round = 0
	index.inspectExcluded = func(ids []string) {
		if (round == 0 && len(ids) != 0) || (round == 1 && !slices.Equal(ids, []string{v1})) {
			t.Fatalf("撤下排除项在第 %d 轮不符：%v", round+1, ids)
		}
	}
	index.recall = func(map[string]int64) ([]governance.SearchCandidate, error) {
		round++
		if round == 1 {
			expect(t, call(f.h, "POST", first+"/documents/"+doc+"/withdraw", `{"reason":"并发撤下"}`, &f.owner, origin), 200, `"searchable":false`)
			return []governance.SearchCandidate{{ID: valid, Score: 9}}, nil
		}
		return []governance.SearchCandidate{{ID: unpublished, Score: 1}}, nil
	}
	w = call(f.searchRouter(t, index), "POST", path, searchBody(first), &viewer, origin)
	expect(t, w, 200, `"retried_due_to_publish_switch":true`)
	expect(t, w, 200, unpublished)
	if round != 2 || strings.Contains(w.Body.String(), valid) {
		t.Fatal("撤下后仍返回旧候选")
	}
	index.inspectExcluded = nil
	index.recall = func(map[string]int64) ([]governance.SearchCandidate, error) {
		return nil, errors.New("不可对外返回的索引错误")
	}
	w = call(f.searchRouter(t, index), "POST", path, searchBody(first), &viewer, origin)
	expect(t, w, 503, "search_unavailable")
	if strings.Contains(w.Body.String(), "不可对外返回的索引错误") {
		t.Fatal("底层错误泄漏")
	}
}
