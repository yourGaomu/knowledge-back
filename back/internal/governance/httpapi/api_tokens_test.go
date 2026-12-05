package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAPITokenCreateRequestRequiresExplicitExpiryChoice(t *testing.T) {
	// 1. 缺少有效期字段与显式 null 分别处理，避免无意创建永不过期凭证。
	var missing apiTokenCreateRequest
	if err := json.Unmarshal([]byte(`{"name":"缺失有效期"}`), &missing); err != nil {
		t.Fatal(err)
	}
	if _, err := missing.governanceMutation(); err == nil {
		t.Fatal("省略 expires_in_days 应被拒绝")
	}
	var neverExpires apiTokenCreateRequest
	if err := json.Unmarshal([]byte(`{"name":"永不过期","expires_in_days":null}`), &neverExpires); err != nil {
		t.Fatal(err)
	}
	mutation, err := neverExpires.governanceMutation()
	if err != nil || mutation.ExpiresInDays != nil {
		t.Fatalf("显式 null 未映射为永不过期：%+v err=%v", mutation, err)
	}
	var stringValue apiTokenCreateRequest
	if err := json.Unmarshal([]byte(`{"name":"字符串","expires_in_days":"30"}`), &stringValue); err != nil {
		t.Fatal(err)
	}
	if _, err := stringValue.governanceMutation(); err == nil {
		t.Fatal("字符串有效期不应被接受")
	}
}

func TestBearerSecretParsingAndCookiePrecedence(t *testing.T) {
	// 1. 只接受单段 Bearer Token；畸形 Authorization 不得被当作凭证值。
	for _, header := range []string{"Bearer ", "Bearer mkat_secret extra", "Bearer  mkat_secret", "Basic mkat_secret"} {
		r := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
		r.Header.Set("Authorization", header)
		if got := bearerSecret(r); got != "" {
			t.Fatalf("畸形 Authorization %q 被解析为 %q", header, got)
		}
	}
	r := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	r.Header.Set("Authorization", "Bearer mkat_secret")
	if got := bearerSecret(r); got != "mkat_secret" {
		t.Fatalf("Bearer Token 解析结果=%q", got)
	}
	r.Header.Set("Authorization", "bearer mkat_secret")
	if got := bearerSecret(r); got != "mkat_secret" {
		t.Fatalf("HTTP 认证 scheme 应忽略大小写，解析结果=%q", got)
	}

	// 2. 同时存在 Cookie 与 Bearer 时，身份提取优先 Cookie；入口中间件会拒绝歧义请求。
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "browser-session"})
	if got := cookieSecret(r); got != "browser-session" {
		t.Fatalf("Cookie 优先级错误：%q", got)
	}
	if got := sessionCookieSecret(r); got != "browser-session" {
		t.Fatalf("会话 Cookie 提取错误：%q", got)
	}
}
