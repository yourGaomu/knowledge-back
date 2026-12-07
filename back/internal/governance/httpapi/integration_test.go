package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/pgstore"
	"myai-knowledge/internal/ingest"
	"myai-knowledge/internal/postgresdb"
)

const origin = "http://127.0.0.1:5173"
const testPassword = "Synthetic#Pass123"

// governanceMigrationCount 包含图谱重试策略迁移 041，供空库初始化和已有库升级验收。
const governanceMigrationCount = 41

type session struct {
	cookie *http.Cookie // Opaque cookie returned by the test server.
	csrf   string       // CSRF token from the matching account response.
}

type issued struct {
	Space struct {
		ID     string `json:"id"`     // UUID of the pending space.
		Status string `json:"status"` // Expected to be pending_owner when issued.
	} `json:"space"` // Space in the create response.
	OwnerInvitation struct {
		URL string `json:"invite_url"` // One-use console invitation URL.
	} `json:"owner_invitation"` // Invitation in the create response.
}

func TestPostgresOwnerActivation(t *testing.T) {
	for _, preexisting := range []bool{false, true} {
		name := "empty_schema"
		if preexisting {
			name = "existing_ingest_schema"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			pool := isolatedDatabase(t, ctx)
			// 1. Exercise both fresh install and upgrade without changing existing document rows.
			if preexisting {
				if err := (ingest.Postgres{DB: pool}).Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				if err := pool.WithContext(ctx).Exec(`INSERT INTO documents(id,space_id,knowledge_base_id) VALUES('legacy','dev','kb')`).Error; err != nil {
					t.Fatal(err)
				}
			}
			store := pgstore.Store{DB: pool}
			for range 2 {
				if err := store.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if preexisting {
				assertCount(t, ctx, pool, 1, `SELECT count(*) FROM documents WHERE id='legacy'`)
			}
			assertCount(t, ctx, pool, governanceMigrationCount, `SELECT count(*) FROM knowledge_governance_migrations`)
			svc, err := governance.NewService(store)
			if err != nil {
				t.Fatal(err)
			}
			if err := svc.Bootstrap(ctx, "PLATFORM@example.test", testPassword); err != nil {
				t.Fatal(err)
			}
			if err := svc.Bootstrap(ctx, "different@example.test", testPassword); err != nil {
				t.Fatal(err)
			}
			assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_accounts`)
			h := governanceRouter(t, svc)
			admin := loginAs(t, h, "platform@example.test")
			// 2. Reject unauthenticated, cross-origin and missing-CSRF creation; keep pending resources invisible.
			const path = "/api/v1/admin/spaces"
			const payload = `{"name":"Engineering","owner_email":"owner@example.test"}`
			expect(t, call(h, "POST", path, payload, nil, origin), 401, "unauthenticated")
			expect(t, call(h, "POST", path, payload, &admin, "http://localhost:9999"), 403, "forbidden")
			withoutCSRF := session{cookie: admin.cookie}
			expect(t, call(h, "POST", path, payload, &withoutCSRF, origin), 403, "forbidden")
			created := call(h, "POST", path, payload, &admin, origin)
			expect(t, created, 201, "")
			var result issued
			if err := json.Unmarshal(created.Body.Bytes(), &result); err != nil || result.Space.Status != "pending_owner" || result.Space.ID == "" {
				t.Fatal("expected a pending space")
			}
			oldToken := invitationToken(t, result.OwnerInvitation.URL)
			spacePath := "/api/v1/spaces/" + result.Space.ID
			expect(t, call(h, "GET", spacePath, "", &admin, ""), 404, "not_found")
			expect(t, call(h, "GET", path, "", &admin, ""), 200, "pending_owner")
			resent := call(h, "POST", path+"/"+result.Space.ID+"/owner-invitation", `{"owner_email":"owner@example.test"}`, &admin, origin)
			expect(t, resent, 201, "")
			var next struct {
				URL string `json:"invite_url"`
			} // Replacement URL returned only on issue.
			if err := json.Unmarshal(resent.Body.Bytes(), &next); err != nil {
				t.Fatal(err)
			}
			token := invitationToken(t, next.URL)
			expect(t, call(h, "GET", "/api/v1/invitations/"+oldToken, "", nil, ""), 410, "invitation_invalid")
			invitePath := "/api/v1/invitations/" + token
			expect(t, call(h, "GET", invitePath, "", nil, ""), 200, `"account_exists":false`)
			assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_invitations WHERE encode(digest,'escape')=?`, token)
			// 3. Two concurrent requests compete to consume the same valid invite.
			const claim = `{"display_name":"First Owner","password":"` + testPassword + `"}`
			responses := make(chan *httptest.ResponseRecorder, 2)
			start := make(chan struct{})
			for range 2 {
				go func() { <-start; responses <- call(h, "POST", invitePath+"/accept", claim, nil, origin) }()
			}
			close(start)
			a, b := <-responses, <-responses
			if a.Code != 200 {
				a, b = b, a
			}
			expect(t, a, 200, `"role":"owner"`)
			expect(t, b, 410, "invitation_invalid")
			owner := readSession(t, a)
			expect(t, call(h, "GET", spacePath, "", &owner, ""), 200, `"status":"active"`)
			expect(t, call(h, "GET", path, "", &owner, ""), 403, "forbidden")
			expect(t, call(h, "GET", path, "", &admin, ""), 200, `"display_name":"First Owner"`)
			assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_memberships WHERE space_id=? AND role='owner'`, result.Space.ID)
			assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_invitations WHERE space_id=? AND status='accepted'`, result.Space.ID)
			assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE space_id=? AND action='space.owner_invitation.accept' AND request_id=?`, result.Space.ID, a.Header().Get("X-Request-Id"))
			assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_accounts WHERE password_hash=?`, testPassword)
			// 4. Existing accounts must prove the bound mailbox through a valid matching session.
			created = call(h, "POST", path, `{"name":"Second","owner_email":"owner@example.test"}`, &admin, origin)
			expect(t, created, 201, "")
			if err := json.Unmarshal(created.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			invitePath = "/api/v1/invitations/" + invitationToken(t, result.OwnerInvitation.URL)
			expect(t, call(h, "GET", invitePath, "", nil, ""), 200, `"account_exists":true`)
			expect(t, call(h, "POST", invitePath+"/accept", `{}`, &admin, origin), 409, "invitation_email_mismatch")
			expect(t, call(h, "POST", invitePath+"/accept", `{}`, &owner, origin), 200, `"role":"owner"`)
			expect(t, call(h, "POST", "/api/v1/auth/logout", "", &owner, origin), 204, "")
			expect(t, call(h, "GET", "/api/v1/auth/me", "", &owner, ""), 401, "unauthenticated")
		})
	}
}

func isolatedDatabase(t *testing.T, ctx context.Context) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("KNOWLEDGE_GOVERNANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set KNOWLEDGE_GOVERNANCE_TEST_DATABASE_URL to an isolated PostgreSQL database")
	}
	admin, adminPool, err := postgresdb.Open(ctx, dsn)
	if err != nil {
		t.Fatal("invalid PostgreSQL test configuration")
	}
	t.Cleanup(func() { _ = adminPool.Close() })
	// 1. 只在测试库内创建随机 Schema，标识符来自固定前缀和 UUID。
	schema := "gov_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := admin.WithContext(ctx).Exec(`CREATE SCHEMA ` + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := admin.WithContext(cleanupCtx).Exec(`DROP SCHEMA ` + schema + ` CASCADE`).Error; err != nil {
			t.Error(err)
		}
	})
	// 2. 测试使用和生产入口相同的 GORM 初始化，连接池的每条连接均进入独立 Schema。
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		query := u.Query()
		query.Set("search_path", schema)
		u.RawQuery = query.Encode()
		dsn = u.String()
	} else {
		dsn += " search_path=" + schema
	}
	db, pool, err := postgresdb.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	return db
}

func call(h http.Handler, method, path, body string, s *session, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Origin", origin)
	if s != nil {
		r.AddCookie(s.cookie)
		r.Header.Set("X-CSRF-Token", s.csrf)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func expect(t *testing.T, w *httptest.ResponseRecorder, status int, bodyIncludes string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status = %d, want %d; response=%s", w.Code, status, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), bodyIncludes) {
		t.Fatalf("response does not contain %q", bodyIncludes)
	}
	if w.Header().Get("X-Request-Id") == "" {
		t.Fatal("missing request correlation ID")
	}
}

func loginAs(t *testing.T, h http.Handler, email string) session {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"email": email, "password": testPassword})
	w := call(h, "POST", "/api/v1/auth/login", string(body), nil, origin)
	expect(t, w, 200, "")
	return readSession(t, w)
}

func readSession(t *testing.T, w *httptest.ResponseRecorder) session {
	t.Helper()
	var body struct {
		CSRF string `json:"csrf_token"`
	} // Header token paired with the cookie.
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.CSRF == "" {
		t.Fatal("missing CSRF token")
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == "mk_session" && c.HttpOnly && c.SameSite == http.SameSiteLaxMode {
			return session{cookie: c, csrf: body.CSRF}
		}
	}
	t.Fatal("missing HttpOnly session cookie")
	return session{}
}

func invitationToken(t *testing.T, link string) string {
	t.Helper()
	token, ok := strings.CutPrefix(link, origin+"/invite/")
	if !ok || token == "" {
		t.Fatal("incorrect invitation origin")
	}
	return token
}

func assertCount(t *testing.T, ctx context.Context, pool *gorm.DB, expected int, query string, args ...any) {
	t.Helper()
	var count int
	if err := pool.WithContext(ctx).Raw(query, args...).Row().Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != expected {
		t.Fatalf("count = %d, expected %d", count, expected)
	}
}
