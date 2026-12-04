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

func TestPostgresPlatformAdminUpdatesSpaceSafely(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	if err := svc.Bootstrap(ctx, "platform-space-admin@example.test", testPassword); err != nil {
		t.Fatal(err)
	}
	h := governanceRouter(t, svc)
	platform := loginAs(t, h, "platform-space-admin@example.test")
	path, owner, ownerID := provisionSpace(t, h, &platform, "space-admin-owner@example.test")
	spaceID := strings.TrimPrefix(path, "/api/v1/spaces/")
	adminPath := "/api/v1/admin/spaces/" + spaceID

	// 1. 平台管理员可以更新空间资料；成员会话不能借该平台管理接口写入。
	expect(t, call(h, "PATCH", adminPath, `{"name":"变更后的空间","description":"新的描述"}`, &platform, origin), 200, `"name":"变更后的空间"`)
	expect(t, call(h, "PATCH", adminPath, `{"name":"成员越权修改"}`, &owner, origin), 403, "forbidden")

	// 2. 活动空间可以归档；重新激活前必须仍有有效 Owner。
	expect(t, call(h, "PATCH", adminPath, `{"status":"archived"}`, &platform, origin), 200, `"status":"archived"`)
	expect(t, call(h, "PATCH", adminPath, `{"status":"active"}`, &platform, origin), 200, `"status":"active"`)
	expect(t, call(h, "PATCH", adminPath, `{"status":"archived"}`, &platform, origin), 200, `"status":"archived"`)
	if err := pool.WithContext(ctx).Exec(`UPDATE knowledge_accounts SET status='disabled' WHERE id=?`, ownerID).Error; err != nil {
		t.Fatal(err)
	}
	expect(t, call(h, "PATCH", adminPath, `{"status":"active"}`, &platform, origin), 409, "owner_transfer_required")

	// 3. 待首位 Owner 激活的空间仍可编辑资料，但禁止管理员绕过邀请流程手动切换状态。
	pending := call(h, "POST", "/api/v1/admin/spaces", `{"name":"待激活空间","owner_email":"pending-space-owner@example.test"}`, &platform, origin)
	expect(t, pending, 201, "pending_owner")
	var created struct {
		Space struct {
			ID string `json:"id"` // 待激活空间 UUID。
		} `json:"space"` // 新建空间摘要。
	}
	if err := json.Unmarshal(pending.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	pendingPath := "/api/v1/admin/spaces/" + created.Space.ID
	expect(t, call(h, "PATCH", pendingPath, `{"description":"可编辑的说明"}`, &platform, origin), 200, `"description":"可编辑的说明"`)
	expect(t, call(h, "PATCH", pendingPath, `{"status":"active"}`, &platform, origin), 409, "space_pending_owner")
	expect(t, call(h, "PATCH", pendingPath, `{"status":"pending_owner"}`, &platform, origin), 422, "validation_failed")
	expect(t, call(h, "PATCH", pendingPath, `{}`, &platform, origin), 422, "validation_failed")

	// 4. 资料与状态变更都写入治理审计，审计内容不保存空间描述正文。
	assertCount(t, ctx, pool, 4, `SELECT count(*) FROM knowledge_governance_audit WHERE action='space.update' AND space_id=?`, spaceID)
	assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE action='space.update' AND space_id=? AND changes::text LIKE '%新的描述%'`, spaceID)

}
