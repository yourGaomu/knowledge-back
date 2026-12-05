package httpapi_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/pgstore"
)

func TestPostgresPlatformModelEndpointContractAndScope(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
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
	if err := svc.Bootstrap(ctx, "model-endpoint-admin@example.test", testPassword); err != nil {
		t.Fatal(err)
	}
	h := governanceRouter(t, svc)
	platform := loginAs(t, h, "model-endpoint-admin@example.test")
	spacePath, owner, _ := provisionSpace(t, h, &platform, "model-endpoint-owner@example.test")
	spaceID := strings.TrimPrefix(spacePath, "/api/v1/spaces/")
	const path = "/api/v1/admin/model-endpoints"

	// 1. 平台端点接口采用 allowed_spaces 嵌套契约，并拒绝不存在的选定空间。
	invalidScope := `{"name":"无效范围","adapter":"openai_embeddings","base_url":"https://api.example.test/v1","category":"external","capabilities":["embedding"],"status":"active","allowed_spaces":{"mode":"selected","space_ids":["00000000-0000-0000-0000-000000000000"]},"internal_cidrs":[]}`
	expect(t, call(h, "POST", path, invalidScope, &platform, origin), 422, "validation_failed")
	spaceAdminPath := "/api/v1/admin/spaces/" + spaceID
	expect(t, call(h, "PATCH", spaceAdminPath, `{"status":"archived"}`, &platform, origin), 200, `"status":"archived"`)
	expect(t, call(h, "POST", path, strings.Replace(invalidScope, "00000000-0000-0000-0000-000000000000", spaceID, 1), &platform, origin), 422, "validation_failed")
	expect(t, call(h, "PATCH", spaceAdminPath, `{"status":"active"}`, &platform, origin), 200, `"status":"active"`)

	// 2. 有效空间范围可以创建端点；响应包含内网网段字段但不包含任何共享凭证。
	create := `{"name":"公开 Embedding","adapter":"openai_embeddings","base_url":"https://api.example.test/v1","category":"external","capabilities":["embedding"],"status":"active","allowed_spaces":{"mode":"selected","space_ids":["` + spaceID + `"]},"internal_cidrs":[]}`
	created := call(h, "POST", path, create, &platform, origin)
	expect(t, created, 201, `"allowed_spaces":{"mode":"selected","space_ids":["`+spaceID+`"]}`)
	expect(t, created, 201, `"internal_cidrs":[]`)
	expect(t, created, 201, `"version":1`)
	if strings.Contains(created.Body.String(), "shared_credential") || strings.Contains(created.Body.String(), "api_key") {
		t.Fatalf("端点响应包含未开放的凭证字段：%s", created.Body.String())
	}
	var endpoint struct {
		ID string `json:"id"` // 新建端点 UUID。
	}
	decodeResponse(t, created, &endpoint)
	if endpoint.ID == "" {
		t.Fatal("端点响应缺少 UUID")
	}

	// 3. 嵌套空间范围 PATCH 会正确映射到领域字段并递增版本；空间成员不能修改平台目录。
	updated := call(h, "PATCH", path+"/"+endpoint.ID, `{"name":"公开 Embedding v2","allowed_spaces":{"mode":"all","space_ids":[]}}`, &platform, origin)
	expect(t, updated, 200, `"name":"公开 Embedding v2"`)
	expect(t, updated, 200, `"allowed_spaces":{"mode":"all","space_ids":[]}`)
	expect(t, updated, 200, `"version":2`)
	expect(t, call(h, "PATCH", path+"/"+endpoint.ID, `{"status":"disabled"}`, &owner, origin), 403, "forbidden")

	// 4. 尚未开放的平台共享密钥显式返回 501，且不会写入端点或审计记录。
	withKey := strings.TrimSuffix(create, "}") + `,"shared_api_key":"synthetic-do-not-persist"}`
	expect(t, call(h, "POST", path, withKey, &platform, origin), 501, "model_credentials_unavailable")
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_model_endpoints`)
	assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE changes::text LIKE '%synthetic-do-not-persist%'`)
	assertCount(t, ctx, pool, 2, `SELECT count(*) FROM knowledge_governance_audit WHERE resource_type='model_endpoint' AND target_id=?`, endpoint.ID)
	assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE target_id=? AND changes::text LIKE '%api.example.test%'`, endpoint.ID)
}
