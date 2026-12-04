package httpapi_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/pgstore"
)

func TestPostgresProfileUpdateAndPasswordChange(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db := isolatedDatabase(t, ctx)
	store := pgstore.Store{DB: db}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	svc, err := governance.NewService(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Bootstrap(ctx, "profile-owner@example.test", testPassword); err != nil {
		t.Fatal(err)
	}
	h := governanceRouter(t, svc)
	current := loginAs(t, h, "profile-owner@example.test")
	otherDevice := loginAs(t, h, "profile-owner@example.test")

	// 1. 仅允许修改显示名称；资料更新返回新值且审计不保存名称正文。
	updated := call(h, "PATCH", "/api/v1/me", `{"display_name":"更新后的名称"}`, &current, origin)
	expect(t, updated, 200, `"display_name":"更新后的名称"`)
	expect(t, updated, 200, `"email":"profile-owner@example.test"`)
	me := call(h, "GET", "/api/v1/auth/me", "", &current, "")
	expect(t, me, 200, `"display_name":"更新后的名称"`)
	expect(t, call(h, "PATCH", "/api/v1/me", `{"display_name":" "}`, &current, origin), 422, "validation_failed")
	expect(t, call(h, "PATCH", "/api/v1/me", `{"email":"attacker@example.test"}`, &current, origin), 422, "validation_failed")

	// 2. 当前密码错误不改变凭证；成功改密保留当前会话并撤销同账号其他设备的会话。
	wrong := call(h, "POST", "/api/v1/me/password", `{"current_password":"incorrect","new_password":"Str0ngPassw0rd#2"}`, &current, origin)
	expect(t, wrong, 403, "invalid_credentials")
	expect(t, call(h, "GET", "/api/v1/auth/me", "", &otherDevice, ""), 200, `"id"`)
	expect(t, call(h, "POST", "/api/v1/me/password", `{"current_password":"`+testPassword+`","new_password":"short"}`, &current, origin), 422, "password_policy")
	changed := call(h, "POST", "/api/v1/me/password", `{"current_password":"`+testPassword+`","new_password":"Str0ngPassw0rd#2"}`, &current, origin)
	expect(t, changed, 204, "")
	expect(t, call(h, "GET", "/api/v1/auth/me", "", &current, ""), 200, `"display_name":"更新后的名称"`)
	expect(t, call(h, "GET", "/api/v1/auth/me", "", &otherDevice, ""), 401, "unauthenticated")

	// 3. 新密码可用于登录，旧密码失效；审计仅记录字段变化，不含任一密码值。
	oldBody, _ := json.Marshal(map[string]string{"email": "profile-owner@example.test", "password": testPassword})
	expect(t, call(h, "POST", "/api/v1/auth/login", string(oldBody), nil, origin), 401, "invalid_credentials")
	newBody, _ := json.Marshal(map[string]string{"email": "profile-owner@example.test", "password": "Str0ngPassw0rd#2"})
	newLogin := call(h, "POST", "/api/v1/auth/login", string(newBody), nil, origin)
	expect(t, newLogin, 200, `"display_name":"更新后的名称"`)
	assertCount(t, ctx, db, 2, `SELECT count(*) FROM knowledge_governance_audit WHERE action='account.update' AND target_id=(SELECT id FROM knowledge_accounts WHERE email=?)`, "profile-owner@example.test")
	assertCount(t, ctx, db, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE action='account.update' AND changes::text LIKE '%' || ? || '%'`, "Str0ngPassw0rd#2")
}
