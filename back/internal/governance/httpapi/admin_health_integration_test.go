package httpapi_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hibiken/asynq"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/governance/pgstore"
	"myai-knowledge/internal/healthcheck"
	"myai-knowledge/internal/httpserver"
)

type emptyHealthInspector struct{}

func (emptyHealthInspector) GetQueueInfo(string) (*asynq.QueueInfo, error) {
	return nil, asynq.ErrQueueNotFound
}

func (emptyHealthInspector) ListArchivedTasks(string, ...asynq.ListOption) ([]*asynq.TaskInfo, error) {
	return nil, asynq.ErrQueueNotFound
}

func TestAdminHealthEndpointRequiresPlatformAdmin(t *testing.T) {
	// 1. 在隔离 PostgreSQL Schema 中创建平台管理员和真实健康路由。
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	if err := svc.Bootstrap(ctx, "health-admin@example.test", testPassword); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	router := httpserver.New(logger)
	reporter := healthcheck.NewReporter(healthcheck.Dependencies{
		Postgres:    func(context.Context) (string, error) { return "", nil },
		WorkerReady: func() bool { return true },
		Inspector:   emptyHealthInspector{},
		QueueNames:  []string{"knowledge-documents"},
	})
	if err := httpapi.RegisterWithHealth(router, svc, origin, logger, nil, nil, httpapi.RuntimeConfig{}, reporter); err != nil {
		t.Fatal(err)
	}

	// 2. 匿名请求必须拒绝；已登录平台管理员可读取脱敏报告，普通 API 不依赖模拟状态。
	const path = "/api/v1/admin/health"
	expect(t, call(router, http.MethodGet, path, "", nil, ""), http.StatusUnauthorized, "unauthenticated")
	admin := loginAs(t, router, "health-admin@example.test")
	expect(t, call(router, http.MethodGet, path, "", &admin, ""), http.StatusOK, `"components"`)
}
