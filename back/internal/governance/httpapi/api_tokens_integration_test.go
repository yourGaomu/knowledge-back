package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/pgstore"
)

func TestPostgresAPITokenLifecycleAndBearerAuthorization(t *testing.T) {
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
	if err := svc.Bootstrap(ctx, "api-token-admin@example.test", testPassword); err != nil {
		t.Fatal(err)
	}
	h := governanceRouter(t, svc)
	admin := loginAs(t, h, "api-token-admin@example.test")
	const path = "/api/v1/me/api-tokens"
	mcpSpacePath, mcpOwner, _ := provisionSpace(t, h, &admin, "api-token-mcp-owner@example.test")
	mcpSpaceID := strings.TrimPrefix(mcpSpacePath, "/api/v1/spaces/")
	expect(t, call(h, "POST", mcpSpacePath+"/knowledge-bases", `{"name":"MCP 凭证隔离测试库"}`, &mcpOwner, origin), 201, "")
	mcpToken, err := svc.MCPCreateToken(ctx, mcpOwner.cookie.Value, mcpSpaceID, uuid.NewString(), governance.MCPTokenMutation{
		Name: "独立 MCP Token", Scope: governance.MCPTokenScope{Mode: "all", KBIDs: []string{}},
		Tools: governance.MCPReadOnlyTools, RateLimitPerMinute: 30, MaxResponseTokens: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 1. MCP 凭证虽使用独立存储摘要，不得因共享网页登录会话表而获 REST 身份。
	expect(t, callBearer(h, "GET", "/api/v1/auth/me", mcpToken.Secret, "", ""), 401, "unauthenticated")

	// 2. 管理清单和签发只接受网页登录会话；过期时长严格匹配前端选项。
	expect(t, call(h, "GET", path, "", nil, ""), 401, "unauthenticated")
	expect(t, call(h, "POST", path, `{"name":"invalid","expires_in_days":14}`, &admin, origin), 422, "validation_failed")
	created := call(h, "POST", path, `{"name":"自动化部署","expires_in_days":30}`, &admin, origin)
	expect(t, created, 201, `"status":"active"`)
	var issued struct {
		Token struct {
			ID     string `json:"id"`     // 新建的 Token UUID。
			Prefix string `json:"prefix"` // 供列表识别的非秘密前缀。
		} `json:"token"` // 脱敏管理视图。
		Secret string `json:"secret"` // 仅签发响应中的完整密钥。
	}
	decodeResponse(t, created, &issued)
	if issued.Token.ID == "" || !strings.HasPrefix(issued.Secret, "mkat_") || !strings.HasPrefix(issued.Secret, issued.Token.Prefix) {
		t.Fatalf("新建 Token 的一次性秘密或前缀不正确：%+v", issued)
	}
	if strings.Contains(created.Body.String(), "secret_digest") {
		t.Fatal("签发响应泄露了数据库摘要字段")
	}

	// 3. Bearer Token 可调用普通管理 REST，但不获准调用浏览器会话专属的 Token 管理接口。
	me := callBearer(h, "GET", "/api/v1/auth/me", issued.Secret, "", "")
	expect(t, me, 200, `"email":"api-token-admin@example.test"`)
	expect(t, me, 200, `"csrf_token":""`)
	expect(t, callBearer(h, "GET", path, issued.Secret, "", ""), 401, "unauthenticated")
	expect(t, callBearer(h, "POST", path, issued.Secret, `{"name":"不能自签","expires_in_days":30}`, ""), 401, "unauthenticated")

	// 4. Bearer 写请求允许无 Origin 的服务端调用；跨源浏览器请求仍被拒绝且不产生副作用。
	spaceBody := `{"name":"Token 创建的空间","owner_email":"api-token-space-owner@example.test"}`
	expect(t, callBearer(h, "POST", "/api/v1/admin/spaces", issued.Secret, spaceBody, ""), 201, "pending_owner")
	expect(t, callBearer(h, "POST", "/api/v1/admin/spaces", issued.Secret,
		`{"name":"不应创建","owner_email":"evil-owner@example.test"}`, "https://evil.example.test"), 403, "forbidden")
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_spaces WHERE name='Token 创建的空间'`)
	assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_spaces WHERE name='不应创建'`)
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE actor_type='api_token' AND actor_ref=? AND action='space.create'`, issued.Token.ID)
	assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE actor_ref=? AND changes::text LIKE ?`, issued.Token.ID, "%"+issued.Secret+"%")

	// 5. Cookie 会话可读取前缀、到期与最近使用信息；完整秘密不进入列表响应。
	listed := call(h, "GET", path, "", &admin, "")
	expect(t, listed, 200, `"prefix":"`+issued.Token.Prefix+`"`)
	if strings.Contains(listed.Body.String(), issued.Secret) || strings.Contains(listed.Body.String(), "secret_digest") {
		t.Fatal("Token 列表泄露完整密钥或数据库摘要")
	}
	if !strings.Contains(listed.Body.String(), `"last_used_at":`) || strings.Contains(listed.Body.String(), `"last_used_at":null`) {
		t.Fatalf("Bearer 成功使用未更新 last_used_at：%s", listed.Body.String())
	}

	// 6. 以 API Token 伪装 Cookie 不可登录，持有人可从 Cookie 会话吊销并立即终止后续请求。
	apiCookie := session{cookie: &http.Cookie{Name: "mk_session", Value: issued.Secret, Path: "/api/v1"}}
	expect(t, call(h, "GET", "/api/v1/auth/me", "", &apiCookie, ""), 401, "unauthenticated")
	expect(t, call(h, "DELETE", path+"/"+issued.Token.ID, "", &admin, origin), 204, "")
	expect(t, callBearer(h, "GET", "/api/v1/auth/me", issued.Secret, "", ""), 401, "unauthenticated")
	listed = call(h, "GET", path, "", &admin, "")
	expect(t, listed, 200, `"status":"revoked"`)
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE action='api_token.create' AND target_id=?`, issued.Token.ID)
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE action='api_token.revoke' AND target_id=?`, issued.Token.ID)

	// 7. 平台停用账号时同一事务撤销其 API Token，旧 Bearer 随即失效。
	userID := uuid.NewString()
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.WithContext(ctx).Exec(`INSERT INTO knowledge_accounts(id,email,display_name,password_hash,status,platform_role,created_at)
	    VALUES(?,?,?,?,?,?,?)`, userID, "api-token-user@example.test", "API Token User", string(passwordHash), governance.Active, "none", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	userSession := loginAs(t, h, "api-token-user@example.test")
	userTokenResponse := call(h, "POST", path, `{"name":"停用时应撤销","expires_in_days":null}`, &userSession, origin)
	expect(t, userTokenResponse, 201, "mkat_")
	var userToken struct {
		Token struct {
			ID string `json:"id"` // 用户 API Token UUID。
		} `json:"token"` // 新建 Token 摘要。
		Secret string `json:"secret"` // 用于确认账号停用后不能继续认证。
	}
	decodeResponse(t, userTokenResponse, &userToken)
	expect(t, call(h, "PATCH", "/api/v1/admin/users/"+userID, `{"status":"disabled"}`, &admin, origin), 200, `"status":"disabled"`)
	expect(t, callBearer(h, "GET", "/api/v1/auth/me", userToken.Secret, "", ""), 401, "unauthenticated")
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_api_tokens WHERE id=? AND status='revoked'`, userToken.Token.ID)
}

func callBearer(h http.Handler, method, path, secret, body, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+secret)
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
