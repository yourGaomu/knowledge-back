package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"myai-knowledge/internal/credentialcrypt"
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
	vault, err := credentialcrypt.New("test", map[string][]byte{"test": bytes.Repeat([]byte{0x42}, credentialcrypt.KeyBytes)})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := governance.NewServiceWithVectorProfile(store, "", vault)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Bootstrap(ctx, "model-endpoint-admin@example.test", testPassword); err != nil {
		t.Fatal(err)
	}
	h := governanceRouter(t, svc)
	platform := loginAs(t, h, "model-endpoint-admin@example.test")
	spacePath, owner, _ := provisionSpace(t, h, &platform, "model-endpoint-owner@example.test")
	otherSpacePath, otherOwner, _ := provisionSpace(t, h, &platform, "model-endpoint-other@example.test")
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
	create := `{"name":"公开重排端点","adapter":"cohere_rerank","base_url":"https://api.example.test/v2","category":"external","capabilities":["rerank"],"status":"active","allowed_spaces":{"mode":"selected","space_ids":["` + spaceID + `"]},"internal_cidrs":[]}`
	created := call(h, "POST", path, create, &platform, origin)
	expect(t, created, 201, `"allowed_spaces":{"mode":"selected","space_ids":["`+spaceID+`"]}`)
	expect(t, created, 201, `"internal_cidrs":[]`)
	expect(t, created, 201, `"version":1`)
	if strings.Contains(created.Body.String(), "api_key") || !strings.Contains(created.Body.String(), `"shared_credential_available":false`) {
		t.Fatalf("端点响应必须只公开共享凭证是否可用，不回显凭证：%s", created.Body.String())
	}
	var endpoint struct {
		ID string `json:"id"` // 新建端点 UUID。
	}
	decodeResponse(t, created, &endpoint)
	if endpoint.ID == "" {
		t.Fatal("端点响应缺少 UUID")
	}

	// 3. 嵌套空间范围 PATCH 会正确映射到领域字段并递增版本；空间成员不能修改平台目录。
	updated := call(h, "PATCH", path+"/"+endpoint.ID, `{"name":"公开 Embedding v2","allowed_spaces":{"mode":"selected","space_ids":["`+spaceID+`"]}}`, &platform, origin)
	expect(t, updated, 200, `"name":"公开 Embedding v2"`)
	expect(t, updated, 200, `"allowed_spaces":{"mode":"selected","space_ids":["`+spaceID+`"]}`)
	expect(t, updated, 200, `"version":2`)
	expect(t, call(h, "PATCH", path+"/"+endpoint.ID, `{"status":"disabled"}`, &owner, origin), 403, "forbidden")

	// 4. 平台共享密钥只以信封密文落库；范围内空间看到掩码摘要，范围外空间不能发现端点或凭证。
	sharedKey := "synthetic-platform-key-never-persist"
	rotated := call(h, "PATCH", path+"/"+endpoint.ID, `{"shared_api_key":"`+sharedKey+`"}`, &platform, origin)
	expect(t, rotated, 200, `"shared_credential_available":true`)
	expect(t, rotated, 200, `"version":2`)
	if strings.Contains(rotated.Body.String(), sharedKey) || strings.Contains(rotated.Body.String(), "api_key") {
		t.Fatalf("平台端点响应泄露共享凭证明文：%s", rotated.Body.String())
	}
	spaceEndpoints := call(h, "GET", spacePath+"/model-endpoints", "", &owner, "")
	expect(t, spaceEndpoints, 200, `"shared_credential_available":true`)
	spaceCredentials := call(h, "GET", spacePath+"/credentials", "", &owner, "")
	expect(t, spaceCredentials, 200, `"owner":"platform_shared"`)
	if strings.Contains(spaceCredentials.Body.String(), sharedKey) {
		t.Fatalf("空间凭证列表泄露平台共享密钥：%s", spaceCredentials.Body.String())
	}
	var credentials []struct {
		ID    string `json:"id"`
		Owner string `json:"owner"`
	}
	decodeResponse(t, spaceCredentials, &credentials)
	if len(credentials) != 1 || credentials[0].Owner != "platform_shared" {
		t.Fatalf("知识库范围内应只有平台共享凭证：%+v", credentials)
	}
	createdKB := call(h, "POST", spacePath+"/knowledge-bases", `{"name":"共享凭证引用测试"}`, &owner, origin)
	expect(t, createdKB, 201, "")
	var kb struct {
		ID string `json:"id"`
	}
	decodeResponse(t, createdKB, &kb)
	kbSettingsPath := spacePath + "/knowledge-bases/" + kb.ID + "/settings"
	bindBody := fmt.Sprintf(`{"expected_settings_version":1,"rerank":{"enabled":false,"binding":{"endpoint_id":%q,"endpoint_version":2,"credential_id":%q,"model_id":"fixture-rerank"},"candidate_limit":5,"max_chars_per_candidate":128,"timeout_ms":1000}}`, endpoint.ID, credentials[0].ID)
	expect(t, call(h, "PUT", kbSettingsPath, bindBody, &owner, origin), 200, `"credential_id":"`+credentials[0].ID+`"`)
	spaceCredentials = call(h, "GET", spacePath+"/credentials", "", &owner, "")
	expect(t, spaceCredentials, 200, `"bindings_count":1`)
	if err := pool.Exec(`UPDATE knowledge_platform_model_credentials SET status='revoked',envelope=NULL WHERE id=?`, credentials[0].ID).Error; err == nil {
		t.Fatal("PostgreSQL 应通过触发器拒绝直接吊销仍被知识库绑定的共享凭证")
	}
	otherEndpoints := call(h, "GET", otherSpacePath+"/model-endpoints", "", &otherOwner, "")
	expect(t, otherEndpoints, 200, "[]")
	otherCredentials := call(h, "GET", otherSpacePath+"/credentials", "", &otherOwner, "")
	expect(t, otherCredentials, 200, "[]")
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_platform_model_credentials WHERE endpoint_id=? AND status='active' AND envelope IS NOT NULL`, endpoint.ID)
	assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_platform_model_credentials WHERE envelope::text LIKE '%' || ? || '%'`, sharedKey)
	assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE changes::text LIKE '%' || ? || '%'`, sharedKey)
	// 5. 全局引用存在时拒绝吊销；解除绑定后平台管理员才可吊销。
	blocked := call(h, "DELETE", path+"/"+endpoint.ID+"/shared-credential", "", &owner, origin)
	expect(t, blocked, 403, "forbidden")
	blocked = call(h, "DELETE", path+"/"+endpoint.ID+"/shared-credential", "", &platform, origin)
	expect(t, blocked, 409, "credential_in_use")
	unbound := `{"expected_settings_version":2,"rerank":{"enabled":false,"binding":null,"candidate_limit":5,"max_chars_per_candidate":128,"timeout_ms":1000}}`
	expect(t, call(h, "PUT", kbSettingsPath, unbound, &owner, origin), 200, `"binding":null`)
	revoked := call(h, "DELETE", path+"/"+endpoint.ID+"/shared-credential", "", &platform, origin)
	expect(t, revoked, 204, "")
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_platform_model_credentials WHERE endpoint_id=? AND status='revoked' AND envelope IS NULL`, endpoint.ID)
	verifyPath := path + "/" + endpoint.ID + "/shared-credential/verify"
	expect(t, call(h, "POST", verifyPath, `{"capability":"rerank"}`, &owner, origin), 403, "forbidden")
	expect(t, call(h, "POST", verifyPath, `{"capability":"rerank"}`, &platform, origin), 422, "credential_invalid")
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_model_endpoints`)
	assertCount(t, ctx, pool, 4, `SELECT count(*) FROM knowledge_governance_audit WHERE resource_type='model_endpoint' AND target_id=?`, endpoint.ID)
	assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE target_id=? AND changes::text LIKE '%api.example.test%'`, endpoint.ID)
}
