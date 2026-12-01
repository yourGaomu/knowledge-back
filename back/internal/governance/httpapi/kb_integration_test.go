package httpapi_test

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPostgresKnowledgeBaseAuthorization(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db := isolatedDatabase(t, ctx)
	h := memberHandler(t, ctx, db)
	platform := loginAs(t, h, "platform@example.test")
	space, owner, _ := provisionSpace(t, h, &platform, "knowledge-owner@example.test")
	other, otherOwner, otherID := provisionSpace(t, h, &platform, "other-owner@example.test")
	admin, adminID := acceptNewMember(t, h, issueMember(t, h, space, &owner, "knowledge-admin@example.test", "admin").URL, "admin")
	viewerMail := "knowledge-viewer@example.test"
	viewer, viewerID := acceptNewMember(t, h, issueMember(t, h, space, &owner, viewerMail, "viewer").URL, "viewer")
	base := space + "/knowledge-bases"
	const contentOnly = `{"content_access":true,"download_original":false}`
	const downloadAlso = `{"content_access":true,"download_original":true}`
	const revoke = `{"content_access":false,"download_original":false}`

	// 1. 验证建库与创建者授权，以及平台管理员、跨空间用户和 Viewer 的拒绝路径。
	expect(t, call(h, "POST", base, `{"name":"拒绝创建"}`, &viewer, origin), 403, "forbidden")
	w := call(h, "POST", base, `{"name":"Private Policies","tags":["制度"],"visibility":"restricted","channels":{"vector":false}}`, &owner, origin)
	expect(t, w, 201, `"granted_explicitly":true`)
	var kb struct {
		ID string `json:"id"`
	} // 建库响应中的库 UUID。
	decodeResponse(t, w, &kb)
	if kb.ID == "" {
		t.Fatal("缺少知识库 ID")
	}
	path := base + "/" + kb.ID
	grants := path + "/access-grants"
	expect(t, call(h, "GET", path, "", &owner, ""), 200, `"vector":false`)
	expect(t, call(h, "POST", base, `{"name":"private POLICIES"}`, &owner, origin), 409, "name_taken")
	expect(t, call(h, "GET", base, "", &platform, ""), 404, "not_found")
	expect(t, call(h, "GET", other+"/knowledge-bases/"+kb.ID+"?view=management", "", &otherOwner, ""), 404, "not_found")
	expect(t, call(h, "PUT", grants+"/"+otherID, contentOnly, &owner, origin), 404, "not_found")
	expect(t, call(h, "GET", grants, "", &viewer, ""), 403, "forbidden")
	expect(t, call(h, "GET", base+"?view=management", "", &viewer, ""), 403, "forbidden")
	expect(t, call(h, "GET", path, "", &admin, ""), 404, "not_found")
	expect(t, call(h, "GET", base, "", &admin, ""), 200, `"items":[]`)
	expect(t, call(h, "GET", space+"/overview", "", &admin, ""), 200, `"kb_count":0`)
	spaceID := strings.TrimPrefix(space, "/api/v1/spaces/")
	expect(t, call(h, "GET", "/api/v1/admin/spaces?q="+spaceID, "", &platform, ""), 200, `"kb_count":1`)

	// 2. 管理视图不返回内容字段，自授必须确认，同一授权重试只记一次审计。
	for _, url := range []string{base + "?view=management", path + "?view=management"} {
		w = call(h, "GET", url, "", &admin, "")
		expect(t, w, 200, `"can_read_content":false`)
		for _, key := range []string{`"stats"`, `"readiness"`, `"published_seq"`, `"channels"`} {
			if strings.Contains(w.Body.String(), key) {
				t.Fatalf("管理响应透出了内容字段 %s", key)
			}
		}
	}
	expect(t, call(h, "PUT", grants+"/"+adminID, contentOnly, &admin, origin), 409, "self_grant_confirmation_required")
	confirm := `{"content_access":true,"download_original":false,"confirm_self_grant":true}`
	expect(t, call(h, "PUT", grants+"/"+adminID, confirm, &admin, origin), 200, `"content_access":true`)
	expect(t, call(h, "PUT", grants+"/"+adminID, confirm, &admin, origin), 200, `"content_access":true`)
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE kb_id=? AND actor_id=? AND target_id=? AND action='kb.access.self_grant' AND changes->>'content_access_after'='true'`, kb.ID, adminID, adminID)
	expect(t, call(h, "GET", path, "", &admin, ""), 200, `"can_download":true`)

	// 3. Viewer 下载是独立授权，撤销或移除成员立即影响同一会话。
	expect(t, call(h, "GET", path, "", &viewer, ""), 404, "not_found")
	expect(t, call(h, "PUT", grants+"/"+viewerID, `{"content_access":false,"download_original":true}`, &admin, origin), 422, "validation_failed")
	expect(t, call(h, "PUT", grants+"/"+viewerID, contentOnly, &admin, origin), 200, `"download_original":false`)
	expect(t, call(h, "GET", path, "", &viewer, ""), 200, `"can_download":false`)
	expect(t, call(h, "PUT", grants+"/"+viewerID, downloadAlso, &admin, origin), 200, `"download_original":true`)
	expect(t, call(h, "GET", path, "", &viewer, ""), 200, `"can_download":true`)
	expect(t, call(h, "PUT", grants+"/"+viewerID, revoke, &admin, origin), 200, `"download_original":false`)
	expect(t, call(h, "GET", path, "", &viewer, ""), 404, "not_found")
	expect(t, call(h, "PUT", grants+"/"+viewerID, downloadAlso, &admin, origin), 200, `"download_original":true`)
	expect(t, call(h, "DELETE", space+"/members/"+viewerID, "", &admin, origin), 204, "")
	assertCount(t, ctx, db, 0, `SELECT count(*) FROM knowledge_base_grants WHERE kb_id=? AND user_id=?`, kb.ID, viewerID)
	expect(t, call(h, "GET", path, "", &viewer, ""), 404, "not_found")
	rejoin := issueMember(t, h, space, &admin, viewerMail, "viewer")
	expect(t, call(h, "POST", inviteAPIPath(t, rejoin.URL)+"/accept", `{}`, &viewer, origin), 200, `"role":"viewer"`)
	expect(t, call(h, "GET", path, "", &viewer, ""), 404, "not_found")

	// 4. 普通库能按角色访问；切为受限不自动给操作者授权，管理视图仍可操作。
	w = call(h, "POST", base, `{"name":"All Staff"}`, &owner, origin)
	expect(t, w, 201, `"visibility":"space_members"`)
	var public struct {
		ID string `json:"id"`
	} // 公开库 UUID。
	decodeResponse(t, w, &public)
	expect(t, call(h, "GET", "/api/v1/admin/spaces?q="+spaceID, "", &platform, ""), 200, `"kb_count":2`)
	publicPath := base + "/" + public.ID
	expect(t, call(h, "GET", publicPath, "", &viewer, ""), 200, `"can_download":false`)
	expect(t, call(h, "PUT", publicPath+"/access-grants/"+viewerID, `{"content_access":false,"download_original":true}`, &owner, origin), 200, `"download_original":true`)
	expect(t, call(h, "GET", publicPath, "", &viewer, ""), 200, `"can_download":true`)
	first := call(h, "GET", base+"?sort=name:asc&page_size=1", "", &owner, "")
	expect(t, first, 200, `"next_cursor":"`+public.ID+`"`)
	expect(t, call(h, "GET", base+"?sort=name:asc&page_size=1&cursor="+public.ID, "", &owner, ""), 200, `"id":"`+kb.ID+`"`)
	expect(t, call(h, "PATCH", publicPath, `{"visibility":"restricted"}`, &owner, origin), 200, `"can_read_content":false`)
	expect(t, call(h, "GET", publicPath, "", &owner, ""), 404, "not_found")
	expect(t, call(h, "GET", publicPath, "", &viewer, ""), 404, "not_found")
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE kb_id=? AND action='kb.visibility.update' AND changes->>'after'='restricted'`, public.ID)
}
