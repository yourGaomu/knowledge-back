package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/governance/pgstore"
	"myai-knowledge/internal/httpserver"
)

const newMember = `{"display_name":"Test Member","password":"` + testPassword + `"}`

type issuedMember struct {
	Invitation struct {
		ID string `json:"id"` // Identifier used by management endpoints.
	} `json:"invitation"` // Nonsecret invitation record.
	URL string `json:"invite_url"` // Link returned only on issuance.
}

func TestPostgresUpgradeRetainsPendingOwnerInvite(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool := isolatedDatabase(t, ctx)
	space, issuer, invite := uuid.NewString(), uuid.NewString(), uuid.NewString()
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	digest := sha256.Sum256([]byte(token))
	const first = "001_governance.sql"
	// 1. Install the first migration and seed a pending link in its original schema.
	sql, err := os.ReadFile("../pgstore/migrations/" + first)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(string(sql)).Error; err != nil {
			return err
		}
		if err := tx.Exec(`CREATE TABLE knowledge_governance_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO knowledge_governance_migrations(version) VALUES(?)`, first).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO knowledge_accounts VALUES(?,'legacy-issuer@example.test','Issuer','unused','active','platform_admin',now())`, issuer).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO knowledge_spaces VALUES(?,'Legacy','','pending_owner',now(),now())`, space).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO knowledge_initial_owner_invites(id,digest,space_id,inviter_id,email,status,created_at,expires_at)
		    VALUES(?,?,?,?,'legacy-owner@example.test','pending',now(),now()+interval '1 hour')`, invite, digest[:], space, issuer).Error
	}); err != nil {
		t.Fatal(err)
	}
	// 2. Upgrade without reissuing the link, then redeem it to activate the space.
	h := memberHandler(t, ctx, pool)
	path := "/api/v1/invitations/" + token
	expect(t, call(h, "GET", path, "", nil, ""), 200, `"role":"owner"`)
	w := call(h, "POST", path+"/accept", newMember, nil, origin)
	expect(t, w, 200, `"role":"owner"`)
	s := readSession(t, w)
	expect(t, call(h, "GET", "/api/v1/spaces/"+space, "", &s, ""), 200, `"status":"active"`)
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_invitations WHERE id=? AND digest=? AND role='owner' AND status='accepted'`, invite, digest[:])
}

func TestPostgresMemberGovernance(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	pool := isolatedDatabase(t, ctx)
	h := memberHandler(t, ctx, pool)
	platform := loginAs(t, h, "platform@example.test")
	path, owner, ownerID := provisionSpace(t, h, &platform, "owner@example.test")
	otherPath, outsider, outsiderID := provisionSpace(t, h, &platform, "outside@example.test")

	// 1. Accept regular invitations and verify that neither unrelated spaces nor platform roles confer access.
	adminInvite := issueMember(t, h, path, &owner, "admin@example.test", "admin")
	admin, adminID := acceptNewMember(t, h, adminInvite.URL, "admin")
	viewerInvite := issueMember(t, h, path, &admin, "viewer@example.test", "viewer")
	viewer, viewerID := acceptNewMember(t, h, viewerInvite.URL, "viewer")
	expect(t, call(h, "GET", path+"/members", "", &outsider, ""), 404, "not_found")
	expect(t, call(h, "GET", path+"/members", "", &platform, ""), 404, "not_found")
	expect(t, call(h, "GET", path+"/members?q=VIEWER&role=viewer", "", &viewer, ""), 200, viewerID)
	expect(t, call(h, "GET", path+"/invitations", "", &viewer, ""), 403, "forbidden")

	// 2. Enforce role boundaries and retire links on reissue, preserving historical records.
	expect(t, call(h, "PATCH", path+"/members/"+ownerID, `{"role":"editor"}`, &admin, origin), 409, "owner_transfer_required")
	expect(t, call(h, "DELETE", path+"/members/"+ownerID, "", &owner, origin), 409, "owner_transfer_required")
	expect(t, call(h, "PATCH", path+"/members/"+adminID, `{"role":"viewer"}`, &admin, origin), 403, "forbidden")
	expect(t, call(h, "PATCH", path+"/members/"+viewerID, `{"role":"admin"}`, &admin, origin), 403, "forbidden")
	expect(t, call(h, "POST", path+"/invitations", `{"emails":["other@example.test"],"role":"admin"}`, &admin, origin), 403, "forbidden")
	expect(t, call(h, "POST", path+"/invitations", `{"emails":["VIEWER@example.test"],"role":"editor"}`, &owner, origin), 201, "already_member")
	pending := issueMember(t, h, path, &admin, "pending@example.test", "editor")
	expect(t, call(h, "POST", path+"/invitations", `{"emails":["PENDING@example.test"],"role":"viewer"}`, &owner, origin), 201, "invitation_pending")
	expect(t, call(h, "DELETE", otherPath+"/invitations/"+pending.Invitation.ID, "", &outsider, origin), 404, "not_found")
	w := call(h, "POST", path+"/invitations/"+pending.Invitation.ID+"/resend", "", &admin, origin)
	expect(t, w, 200, `"ok":true`)
	var replacement issuedMember
	decodeResponse(t, w, &replacement)
	if replacement.Invitation.ID == "" || replacement.Invitation.ID == pending.Invitation.ID || replacement.URL == pending.URL {
		t.Fatal("reissue must keep history and replace the link")
	}
	expect(t, call(h, "GET", inviteAPIPath(t, pending.URL), "", nil, ""), 410, "invitation_invalid")
	list := call(h, "GET", path+"/invitations?status=pending", "", &admin, "")
	expect(t, list, 200, replacement.Invitation.ID)
	for _, secret := range []string{`"token"`, `"invite_url"`, `"digest"`, `"revocation_reason"`, invitationToken(t, replacement.URL)} {
		if strings.Contains(list.Body.String(), secret) {
			t.Fatal("invitation list exposed private data")
		}
	}
	for range 2 {
		expect(t, call(h, "DELETE", path+"/invitations/"+replacement.Invitation.ID, "", &admin, origin), 204, "")
	}
	expect(t, call(h, "POST", inviteAPIPath(t, replacement.URL)+"/accept", newMember, nil, origin), 410, "invitation_invalid")

	// 3. Race two transfers. The former Owner retains Viewer issuance, but no longer Admin issuance.
	dropped := issueMember(t, h, path, &owner, "incoming-admin@example.test", "admin")
	kept := issueMember(t, h, path, &owner, "incoming-viewer@example.test", "viewer")
	transfer := path + "/ownership-transfer"
	expect(t, call(h, "POST", transfer, targetBody(outsiderID), &owner, origin), 404, "not_found")
	expect(t, call(h, "POST", transfer, targetBody(viewerID), &admin, origin), 403, "forbidden")
	responses := make(chan *httptest.ResponseRecorder, 2)
	start := make(chan struct{})
	for _, id := range []string{adminID, viewerID} {
		go func() { <-start; responses <- call(h, "POST", transfer, targetBody(id), &owner, origin) }()
	}
	close(start)
	a, b := <-responses, <-responses
	if a.Code != 200 {
		a, b = b, a
	}
	expect(t, a, 200, `"previous_owner"`)
	expect(t, b, 403, "forbidden")
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_memberships m JOIN knowledge_accounts u ON m.user_id=u.id WHERE m.space_id=? AND m.role='owner' AND u.status='active'`, strings.TrimPrefix(path, "/api/v1/spaces/"))
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE action='space.ownership_transfer' AND request_id=?`, a.Header().Get("X-Request-Id"))
	expect(t, call(h, "GET", inviteAPIPath(t, dropped.URL), "", nil, ""), 410, "invitation_reissue_required")
	expect(t, call(h, "GET", inviteAPIPath(t, kept.URL), "", nil, ""), 200, `"role":"viewer"`)

	// 4. Read the current Owner from PostgreSQL and reuse the original sessions after role change and removal.
	var promoted string
	if err := pool.WithContext(ctx).Raw(`SELECT target_id FROM knowledge_governance_audit WHERE request_id=?`, a.Header().Get("X-Request-Id")).Row().Scan(&promoted); err != nil {
		t.Fatal(err)
	}
	newOwner := &viewer
	if promoted == adminID {
		newOwner = &admin
	} else if promoted != viewerID {
		t.Fatal("unexpected transfer target")
	}
	expect(t, call(h, "PATCH", path+"/members/"+ownerID, `{"role":"editor"}`, newOwner, origin), 200, `"role":"editor"`)
	expect(t, call(h, "POST", inviteAPIPath(t, kept.URL)+"/accept", newMember, nil, origin), 410, "invitation_reissue_required")
	expect(t, call(h, "POST", path+"/invitations", `{"emails":["other@example.test"],"role":"viewer"}`, &owner, origin), 403, "forbidden")
	// 4.1. Promote and issue again to verify that removal also revokes pending links directly.
	expect(t, call(h, "PATCH", path+"/members/"+ownerID, `{"role":"admin"}`, newOwner, origin), 200, `"role":"admin"`)
	removedInvite := issueMember(t, h, path, &owner, "after-removal@example.test", "editor")
	w = call(h, "DELETE", path+"/members/"+ownerID, "", newOwner, origin)
	expect(t, w, 204, "")
	expect(t, call(h, "GET", inviteAPIPath(t, removedInvite.URL), "", nil, ""), 410, "invitation_reissue_required")
	expect(t, call(h, "GET", path+"/members", "", &owner, ""), 404, "not_found")
	expect(t, call(h, "GET", "/api/v1/auth/me", "", &owner, ""), 200, `"memberships":[]`)
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE action='member.remove' AND target_id=? AND request_id=?`, ownerID, w.Header().Get("X-Request-Id"))
}

func memberHandler(t *testing.T, ctx context.Context, pool *gorm.DB) http.Handler {
	t.Helper()
	store := pgstore.Store{DB: pool}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	svc, err := governance.NewService(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Bootstrap(ctx, "platform@example.test", testPassword); err != nil {
		t.Fatal(err)
	}
	return governanceRouter(t, svc)
}

func governanceRouter(t *testing.T, svc *governance.Service) http.Handler {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	h := httpserver.New(logger)
	if err := httpapi.Register(h, svc, origin, logger, nil, nil); err != nil {
		t.Fatal(err)
	}
	return h
}

func provisionSpace(t *testing.T, h http.Handler, platform *session, email string) (string, session, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": "Test Space", "owner_email": email})
	w := call(h, "POST", "/api/v1/admin/spaces", string(body), platform, origin)
	expect(t, w, 201, "pending_owner")
	var result issued
	decodeResponse(t, w, &result)
	s, id := acceptNewMember(t, h, result.OwnerInvitation.URL, "owner")
	return "/api/v1/spaces/" + result.Space.ID, s, id
}

func acceptNewMember(t *testing.T, h http.Handler, url, role string) (session, string) {
	t.Helper()
	w := call(h, "POST", inviteAPIPath(t, url)+"/accept", newMember, nil, origin)
	expect(t, w, 200, `"role":"`+role+`"`)
	var body struct {
		User struct {
			ID string `json:"id"` // Account created by the invitation.
		} `json:"user"` // Authenticated account reference.
	}
	decodeResponse(t, w, &body)
	if body.User.ID == "" {
		t.Fatal("missing member id")
	}
	return readSession(t, w), body.User.ID
}

func issueMember(t *testing.T, h http.Handler, path string, actor *session, email, role string) issuedMember {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"emails": []string{email}, "role": role})
	w := call(h, "POST", path+"/invitations", string(body), actor, origin)
	expect(t, w, 201, `"ok":true`)
	var result struct {
		Results []issuedMember `json:"results"` // Single-email batch result.
	}
	decodeResponse(t, w, &result)
	if len(result.Results) != 1 || result.Results[0].Invitation.ID == "" || result.Results[0].URL == "" {
		t.Fatal("expected one invitation and link")
	}
	return result.Results[0]
}

func inviteAPIPath(t *testing.T, url string) string {
	t.Helper()
	return "/api/v1/invitations/" + invitationToken(t, url)
}

func targetBody(id string) string { return `{"target_user_id":"` + id + `"}` }

func decodeResponse(t *testing.T, w *httptest.ResponseRecorder, target any) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), target); err != nil {
		t.Fatal("could not decode response")
	}
}
