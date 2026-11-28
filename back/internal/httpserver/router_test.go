package httpserver

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"myai-knowledge/internal/logfactory"
)

func TestRecoveryWritesSafeChineseLog(t *testing.T) {
	dir := t.TempDir()
	factory, err := logfactory.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer factory.Close()
	r := New(factory.Logger("http"))
	// 1. 模拟不可预期异常，检查路由参数、头和值都不会写入响应和日志。
	r.GET("/test/:token", func(*gin.Context) { panic("fake-panic-detail") })
	req := httptest.NewRequest(http.MethodGet, "/test/fake-path-secret", nil)
	req.Header.Set("Authorization", "Bearer fake-auth-secret")
	req.Header.Set("X-Request-ID", "fake-supplied-id")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	id := w.Header().Get("X-Request-ID")
	if w.Code != 500 || uuid.Validate(id) != nil || !strings.Contains(w.Body.String(), id) {
		t.Fatal("异常响应缺少服务端请求 ID 或使用了错误状态码")
	}
	log, err := os.ReadFile(filepath.Join(dir, "log", "log.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"HTTP 请求处理异常", "http.request_panic", "/test/:token", id} {
		if !strings.Contains(string(log), expected) {
			t.Fatalf("日志缺少 %q", expected)
		}
	}
	for _, secret := range []string{"fake-path-secret", "fake-auth-secret", "fake-panic-detail", "fake-supplied-id"} {
		if strings.Contains(w.Body.String(), secret) || strings.Contains(string(log), secret) {
			t.Fatal("响应或日志包含敏感信息")
		}
	}
}

func TestNoAutomaticRedirectOrProxyTrust(t *testing.T) {
	r := New(slog.New(slog.DiscardHandler))
	r.POST("/test", func(c *gin.Context) { c.String(200, c.ClientIP()) })
	request := httptest.NewRequest(http.MethodPost, "/test/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, request)
	if w.Code != 404 || w.Header().Get("Location") != "" {
		t.Fatal("框架不应自动重定向写请求")
	}
	request = httptest.NewRequest(http.MethodPost, "/test", nil)
	request.Header.Set("X-Forwarded-For", "203.0.113.5")
	request.RemoteAddr = "192.0.2.1:32180"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, request)
	if w.Code != 200 || w.Body.String() != "192.0.2.1" {
		t.Fatal("应用不应信任未配置代理的转发头")
	}
}
