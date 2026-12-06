package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
)

func TestPostgresAuditsAuthenticatedRESTDenialsWithoutRequestData(t *testing.T) {
	f := newPublicationFixture(t, nil)
	kb := f.makeKB(t, "REST 拒绝审计", false)
	ownerIdentity, err := f.svc.Identity(f.ctx, f.owner.cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	viewer, viewerID := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "rest-audit-viewer@example.test", "viewer").URL, "viewer")
	response := call(f.h, http.MethodPatch, kb, `{"description":"未授权修改"}`, &viewer, origin)
	expect(t, response, http.StatusForbidden, "forbidden")
	requestID := response.Header().Get("X-Request-ID")
	if requestID == "" {
		t.Fatal("失败请求缺少关联 ID")
	}
	spaceID := strings.TrimPrefix(f.space, "/api/v1/spaces/")
	kbID := strings.TrimPrefix(kb, f.space+"/knowledge-bases/")
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit
	    WHERE action='api.request.denied' AND result='denied' AND actor_id=? AND space_id=? AND kb_id=? AND request_id=?
	      AND changes->>'method'='PATCH' AND changes->>'status'='403'
	      AND changes->>'route'='/api/v1/spaces/:space/knowledge-bases/:kb'`, viewerID, spaceID, kbID, requestID)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit
	    WHERE request_id=? AND action='api.request.denied' AND strpos(changes::text,'rest-audit-viewer@example.test')=0`, requestID)
	page, err := f.svc.ListSpaceAuditLogs(f.ctx, f.owner.cookie.Value, spaceID, governance.AuditFilter{KBID: kbID, Actions: []string{"api.request.denied"}, PageSize: 20})
	if err != nil {
		t.Fatalf("按库读取 REST 拒绝审计失败：%v", err)
	}
	found := false
	for _, event := range page.Items {
		if event.Action == "api.request.denied" && event.ActorID != nil && *event.ActorID == viewerID {
			found = true
		}
	}
	if !found {
		t.Fatal("空间审计列表未返回可见知识库的 REST 拒绝事件")
	}

	// 1.1 未匹配的 API 路由使用固定路由模板审计，不记录任意路径或查询参数。
	missing := call(f.h, http.MethodGet, "/api/v1/not-registered?secret=must-not-log", "", &f.owner, origin)
	expect(t, missing, http.StatusNotFound, "not_found")
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit
	    WHERE action='api.request.denied' AND actor_id=? AND request_id=?
	      AND changes->>'route'='/api/v1/*unmatched' AND changes->>'status'='404'
	      AND strpos(changes::text,'not-registered')=0 AND strpos(changes::text,'secret')=0`, ownerIdentity.User.ID, missing.Header().Get("X-Request-ID"))

	// 1.2 已认证的请求格式失败记为 failed；详情不保存提交体内容。
	invalid := call(f.h, http.MethodPatch, kb, `{"unknown_field":"不得进入审计"}`, &f.owner, origin)
	expect(t, invalid, 422, "validation_failed")
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit
	    WHERE action='api.request.failed' AND result='failed' AND request_id=? AND changes->>'status'='422'
	      AND strpos(changes::text,'不得进入审计')=0`, invalid.Header().Get("X-Request-ID"))

	// 1.3 匿名请求不伪造用户或系统身份写入用户失败审计。
	anonymous := call(f.h, http.MethodPatch, kb, `{"description":"anonymous"}`, nil, origin)
	expect(t, anonymous, 401, "unauthenticated")
	assertCount(t, f.ctx, f.store.DB, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE request_id=? AND action LIKE 'api.request.%'`, anonymous.Header().Get("X-Request-ID"))

	// 1.4 Bearer 管理 Token 的拒绝事件仍关联到其持有人，并保留 Token 审计主体引用。
	apiToken, err := f.svc.CreateAPIToken(f.ctx, viewer.cookie.Value, uuid.NewString(), governance.APITokenMutation{Name: "REST 拒绝审计 Token"})
	if err != nil {
		t.Fatalf("创建审计测试管理 Token 失败：%v", err)
	}
	tokenFailure := callBearer(f.h, http.MethodPatch, kb, apiToken.Secret, `{"description":"未授权 Token 修改"}`, origin)
	expect(t, tokenFailure, http.StatusForbidden, "forbidden")
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit
	    WHERE action='api.request.denied' AND actor_type='api_token' AND actor_id=? AND actor_ref=?
	      AND request_id=? AND space_id=? AND kb_id=?`, viewerID, apiToken.Token.ID, tokenFailure.Header().Get("X-Request-ID"), spaceID, kbID)
}
