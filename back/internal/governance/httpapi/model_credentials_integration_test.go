package httpapi_test

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/pgstore"
)

func TestPostgresSpaceModelCredentialsAndEgress(t *testing.T) {
	ctx := t.Context()
	db := isolatedDatabase(t, ctx)
	store := pgstore.Store{DB: db}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	vault, err := credentialcrypt.New("test-v1", map[string][]byte{"test-v1": bytes.Repeat([]byte{3}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	defer vault.Close()
	svc, err := governance.NewServiceWithVectorProfile(store, "", vault)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Bootstrap(ctx, "byok-platform@example.test", testPassword); err != nil {
		t.Fatal(err)
	}
	h := governanceRouter(t, svc)
	platform := loginAs(t, h, "byok-platform@example.test")
	space, owner, _ := provisionSpace(t, h, &platform, "byok-owner@example.test")
	other, otherOwner, _ := provisionSpace(t, h, &platform, "other-byok-owner@example.test")
	spaceID := strings.TrimPrefix(space, "/api/v1/spaces/")
	viewer, _ := acceptNewMember(t, h, issueMember(t, h, space, &owner, "byok-viewer@example.test", "viewer").URL, "viewer")
	admin, _ := acceptNewMember(t, h, issueMember(t, h, space, &owner, "byok-admin@example.test", "admin").URL, "admin")

	// 1. 只有活动空间管理者可管理凭证，平台账号或其他空间身份不会继承内容授权。
	expect(t, call(h, "GET", "/api/v1/system/capabilities", "", nil, ""), http.StatusOK, `"byok":true`)
	expect(t, call(h, "GET", "/api/v1/auth/me", "", &owner, ""), http.StatusOK, `"model.manage"`)
	expect(t, call(h, "GET", space+"/credentials", "", &viewer, ""), http.StatusForbidden, "forbidden")
	expect(t, call(h, "GET", space+"/credentials", "", &platform, ""), http.StatusNotFound, "not_found")
	expect(t, call(h, "GET", space+"/egress-policy", "", &admin, ""), http.StatusOK, `"external_enabled":false`)

	const catalog = "/api/v1/admin/model-endpoints"
	endpointResponse := call(h, "POST", catalog,
		fmt.Sprintf(`{"name":"合成向量端点","adapter":"openai_embeddings","base_url":"https://127.0.0.1/v1","category":"external","capabilities":["embedding"],"status":"active","allowed_spaces":{"mode":"selected","space_ids":[%q]},"internal_cidrs":[]}`, spaceID),
		&platform, origin)
	expect(t, endpointResponse, http.StatusCreated, "")
	var endpoint struct {
		ID string `json:"id"` // 平台批准的合成端点。
	}
	decodeResponse(t, endpointResponse, &endpoint)
	expect(t, call(h, "GET", other+"/model-endpoints", "", &otherOwner, ""), http.StatusOK, "[]")
	expect(t, call(h, "GET", space+"/model-endpoints", "", &owner, ""), http.StatusOK, endpoint.ID)

	// 2. 默认关闭外发，允许先加密录入。列表、日志与数据库均不得出现完整密钥。
	const key = "fixture-testing-alpha-key-7580"
	body := fmt.Sprintf(`{"endpoint_id":%q,"endpoint_version":1,"name":"空间测试密钥","api_key":%q,"verify":false}`, endpoint.ID, key)
	expect(t, call(h, "POST", other+"/credentials", body, &otherOwner, origin), http.StatusNotFound, "endpoint_not_approved")
	if _, err := svc.CreateSpaceModelCredential(ctx, owner.cookie.Value, spaceID, endpoint.ID,
		"11111111-1111-4111-8111-111111111111", "外发拒绝测试", governance.ModelCredentialInput{APIKey: key, Verify: true}); err != governance.ErrEgressNotAuthorized {
		t.Fatalf("空间外发默认关闭时创建凭证应返回 ErrEgressNotAuthorized，实际：%T %v", err, err)
	}
	expect(t, call(h, "POST", space+"/credentials", strings.Replace(body, `"verify":false`, `"verify":true`, 1), &owner, origin),
		http.StatusForbidden, "egress_not_authorized")
	created := call(h, "POST", space+"/credentials", body, &admin, origin)
	expect(t, created, http.StatusCreated, `"masked_key":"****7580"`)
	if strings.Contains(created.Body.String(), key) || strings.Contains(created.Body.String(), "ciphertext") {
		t.Fatal("凭证响应透露了完整密钥或密文")
	}
	var credential struct {
		ID string `json:"id"` // 已加密保存的凭证 UUID。
	}
	decodeResponse(t, created, &credential)
	path := space + "/credentials/" + credential.ID
	expect(t, call(h, "GET", other+"/credentials", "", &otherOwner, ""), http.StatusOK, "[]")
	expect(t, call(h, "DELETE", other+"/credentials/"+credential.ID, "", &otherOwner, origin), http.StatusNotFound, "not_found")
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM knowledge_model_credentials WHERE id=? AND envelope->>'key_version'='test-v1' AND envelope->>'ciphertext' IS NOT NULL`, credential.ID)
	assertCount(t, ctx, db, 0, `SELECT count(*) FROM knowledge_model_credentials WHERE id=? AND envelope::text LIKE ?`, credential.ID, "%"+key+"%")

	// 3. 空间允许 embedding 后外发层仍拒绝回环目的；失败的轮换应保留原 Key。
	policyBody := fmt.Sprintf(`{"external_enabled":true,"grants":[{"endpoint_id":%q,"endpoint_version":1,"capabilities":["embedding"]}]}`, endpoint.ID)
	expect(t, call(h, "PUT", space+"/egress-policy", policyBody, &owner, origin), http.StatusOK, `"endpoint_version":1`)
	expect(t, call(h, "POST", path+"/verify", `{"model_id":"fixture-embed"}`, &owner, origin), http.StatusOK, `"code":"egress_not_authorized"`)
	expect(t, call(h, "POST", path+"/rotate", `{"api_key":"fixture-invalid-new-0110","verify":true}`, &owner, origin), http.StatusForbidden, "egress_not_authorized")
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM knowledge_model_credentials WHERE id=? AND status='active' AND masked_key='****7580'`, credential.ID)
	assertCount(t, ctx, db, 2, `SELECT count(*) FROM knowledge_governance_audit WHERE target_id=? AND action='model.credential.verify' AND result='denied'`, credential.ID)

	// 4. 地址变化使旧授权和凭证均失效，管理员必须确认新版本后才能轮换。
	expect(t, call(h, "PATCH", catalog+"/"+endpoint.ID, `{"base_url":"https://127.0.0.2/v1"}`, &platform, origin), http.StatusOK, `"version":2`)
	expect(t, call(h, "GET", space+"/egress-policy", "", &owner, ""), http.StatusOK, `"grants":[]`)
	expect(t, call(h, "PUT", space+"/egress-policy", policyBody, &owner, origin), http.StatusConflict, "stale_model_credential")
	expect(t, call(h, "POST", path+"/verify", "", &owner, origin), http.StatusConflict, "stale_model_credential")
	expect(t, call(h, "POST", path+"/rotate", `{"api_key":"fixture-rotation-key-9174","verify":false}`, &owner, origin), http.StatusConflict, "stale_model_credential")
	expect(t, call(h, "POST", path+"/rotate", `{"api_key":"fixture-rotation-key-9174","verify":false,"endpoint_version":2}`, &owner, origin),
		http.StatusOK, `"masked_key":"****9174"`)
	expect(t, call(h, "DELETE", path, "", &owner, origin), http.StatusOK, `"status":"revoked"`)
	expect(t, call(h, "DELETE", path, "", &owner, origin), http.StatusOK, `"status":"revoked"`)
	expect(t, call(h, "POST", path+"/verify", "", &owner, origin), http.StatusUnprocessableEntity, "credential_invalid")
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM knowledge_model_credentials WHERE id=? AND status='revoked' AND envelope IS NULL`, credential.ID)
	assertCount(t, ctx, db, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE changes::text LIKE '%fixture-%'`)
	expect(t, call(h, "GET", space+"/audit-logs?resource_type=model_credential", "", &owner, ""), http.StatusOK, "model.credential.revoke")
}
