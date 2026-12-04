package httpapi_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/pgstore"
)

func TestPostgresPlatformUserManagementAndInvites(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool := isolatedDatabase(t, ctx)
	store := pgstore.Store{DB: pool}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	svc, err := governance.NewService(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Bootstrap(ctx, "platform-users@example.test", testPassword); err != nil {
		t.Fatal(err)
	}
	h := governanceRouter(t, svc)
	platform := loginAs(t, h, "platform-users@example.test")
	me := call(h, "GET", "/api/v1/auth/me", "", &platform, "")
	var self struct {
		User struct {
			ID string `json:"id"` // 当前平台管理员账号 UUID。
		} `json:"user"` // 当前账号摘要。
	}
	if err := json.Unmarshal(me.Body.Bytes(), &self); err != nil {
		t.Fatal(err)
	}

	// 1. 平台管理员可以查看账号及空间关系；登录时间从 PostgreSQL 权威字段返回。
	list := call(h, "GET", "/api/v1/admin/users?page_size=20", "", &platform, "")
	expect(t, list, 200, `"last_login_at"`)
	expect(t, list, 200, `"platform_role":"platform_admin"`)

	// 2. 平台管理员在活动空间可邀请 Admin；新成员接受后只获得空间成员关系。
	space1, owner1, owner1ID := provisionSpace(t, h, &platform, "first-owner@example.test")
	space2, _, _ := provisionSpace(t, h, &platform, "second-owner@example.test")
	space2ID := strings.TrimPrefix(space2, "/api/v1/spaces/")
	editorInvite := issueMember(t, h, space1, &owner1, "space-editor@example.test", "editor")
	_, editorID := acceptNewMember(t, h, editorInvite.URL, "editor")
	adminInvite := call(h, "POST", "/api/v1/admin/users/invitations", `{"email":"cross-space-admin@example.test","space_id":"`+space2ID+`","role":"admin"}`, &platform, origin)
	expect(t, adminInvite, 201, `"invite_url"`)
	var issued struct {
		URL string `json:"invite_url"` // 平台管理员生成的一次性加入链接。
	}
	if err := json.Unmarshal(adminInvite.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	adminSession, adminID := acceptNewMember(t, h, issued.URL, "admin")
	expect(t, call(h, "GET", space2+"/members", "", &adminSession, ""), 200, adminID)
	expect(t, call(h, "GET", space1+"/members", "", &adminSession, ""), 404, "not_found")
	// 3. 管理员用户列表返回成员空间、准确角色及邀请接受后自动登录时间；游标分页不重复记录。
	var listed struct {
		Items []struct {
			ID          string    `json:"id"`            // 被检索账号 UUID。
			LastLoginAt time.Time `json:"last_login_at"` // 邀请接受后自动登录的时间。
			Spaces      []struct {
				SpaceID string `json:"space_id"` // 成员关系对应的空间 UUID。
				Role    string `json:"role"`     // 账号在目标空间中的有效角色。
			} `json:"spaces"` // 用户当前拥有的空间成员关系。
		} `json:"items"` // 按 UUID 游标返回的用户列表。
	}
	users := call(h, "GET", "/api/v1/admin/users?q=cross-space-admin%40example.test", "", &platform, "")
	expect(t, users, 200, `"last_login_at"`)
	if err := json.Unmarshal(users.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || listed.Items[0].ID != adminID || listed.Items[0].LastLoginAt.IsZero() {
		t.Fatalf("user listing does not contain the invited account and its login time: %+v", listed.Items)
	}
	if len(listed.Items[0].Spaces) != 1 || listed.Items[0].Spaces[0].SpaceID != space2ID || listed.Items[0].Spaces[0].Role != "admin" {
		t.Fatalf("user listing returned an incorrect membership summary: %+v", listed.Items[0].Spaces)
	}
	var firstPage struct {
		Items []struct {
			ID string `json:"id"` // 当前页账号 UUID。
		} `json:"items"` // 当前页账号摘要。
		Next *string `json:"next_cursor"` // 下一页游标；末页为空。
	}
	page := call(h, "GET", "/api/v1/admin/users?page_size=1", "", &platform, "")
	expect(t, page, 200, `"next_cursor":"`)
	if err := json.Unmarshal(page.Body.Bytes(), &firstPage); err != nil {
		t.Fatal(err)
	}
	if len(firstPage.Items) != 1 || firstPage.Next == nil {
		t.Fatalf("expected one item and a next cursor, got %+v", firstPage)
	}
	secondPage := call(h, "GET", "/api/v1/admin/users?page_size=1&cursor="+*firstPage.Next, "", &platform, "")
	expect(t, secondPage, 200, `"items":[`)
	var second struct {
		Items []struct {
			ID string `json:"id"` // 下一页账号 UUID。
		} `json:"items"` // 下一页账号摘要。
	}
	if err := json.Unmarshal(secondPage.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if len(second.Items) != 1 || second.Items[0].ID == firstPage.Items[0].ID {
		t.Fatalf("cursor pagination repeated or omitted the next account: first=%+v second=%+v", firstPage, second)
	}

	// 4. 平台管理员不得用普通成员邀请入口授予 Owner，也不能邀请进入未激活空间。
	expect(t, call(h, "POST", "/api/v1/admin/users/invitations", `{"email":"forbidden-owner@example.test","space_id":"`+space2ID+`","role":"owner"}`, &platform, origin), 422, "validation_failed")
	pending := call(h, "POST", "/api/v1/admin/spaces", `{"name":"等待 Owner","owner_email":"pending-owner@example.test"}`, &platform, origin)
	expect(t, pending, 201, "pending_owner")
	var pendingCreated struct {
		Space struct {
			ID string `json:"id"` // 待激活空间 UUID。
		} `json:"space"` // 新建空间摘要。
	}
	if err := json.Unmarshal(pending.Body.Bytes(), &pendingCreated); err != nil {
		t.Fatal(err)
	}
	expect(t, call(h, "POST", "/api/v1/admin/users/invitations", `{"email":"pending-space-member@example.test","space_id":"`+pendingCreated.Space.ID+`","role":"viewer"}`, &platform, origin), 409, "space_pending_owner")

	// 5. 启用另一平台管理员后可撤销其角色；空间 Owner 账号停用前必须先交接。
	expect(t, call(h, "PATCH", "/api/v1/admin/users/"+adminID, `{"platform_role":"platform_admin"}`, &platform, origin), 200, `"platform_role":"platform_admin"`)
	expect(t, call(h, "PATCH", "/api/v1/admin/users/"+self.User.ID, `{"status":"disabled"}`, &platform, origin), 403, "forbidden")
	expect(t, call(h, "PATCH", "/api/v1/admin/users/"+owner1ID, `{"status":"disabled"}`, &platform, origin), 409, "owner_transfer_required")
	expect(t, call(h, "PATCH", "/api/v1/admin/users/"+owner1ID, `{"status":"disabled"}`, &platform, origin), 409, `"name":"Test Space"`)

	// 6. Owner 交接后可以停用原账号；停用同步撤销会话，最后一名平台管理员不能被移除。
	expect(t, call(h, "POST", space1+"/ownership-transfer", `{"target_user_id":"`+editorID+`"}`, &owner1, origin), 200, `"role":"owner"`)
	expect(t, call(h, "PATCH", "/api/v1/admin/users/"+owner1ID, `{"status":"disabled"}`, &platform, origin), 200, `"status":"disabled"`)
	expect(t, call(h, "GET", "/api/v1/auth/me", "", &owner1, ""), 401, "unauthenticated")
	expect(t, call(h, "PATCH", "/api/v1/admin/users/"+adminID, `{"platform_role":"none"}`, &platform, origin), 200, `"platform_role":"none"`)
	expect(t, call(h, "PATCH", "/api/v1/admin/users/"+self.User.ID, `{"platform_role":"none"}`, &platform, origin), 409, "last_platform_admin")
	assertCount(t, ctx, pool, 2, `SELECT count(*) FROM knowledge_governance_audit WHERE action='account.update' AND target_id=?`, adminID)
}
