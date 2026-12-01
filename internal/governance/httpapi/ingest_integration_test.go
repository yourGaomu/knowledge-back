package httpapi_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/governance/pgstore"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/ingest"
)

type failingObjectStore struct{ ingest.ObjectStore }

func (failingObjectStore) Get(context.Context, string) ([]byte, error) {
	panic("synthetic-private-object-error")
}

func TestPostgresGinRoutesAndIngestTransaction(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db := isolatedDatabase(t, ctx)
	repo := ingest.Postgres{DB: db}
	if err := repo.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	// 1. 在真实数据库领取任务，并验证切片冲突会回滚状态和全部切片。
	const space, kb = "dev-test", "kb-test"
	v, err := repo.CreateVersion(ctx, kb, ingest.Version{ID: uuid.NewString(), DocumentID: uuid.NewString(), SpaceID: space, Filename: "test.md", SHA256: "synthetic"}, true)
	if err != nil {
		t.Fatal(err)
	}
	task := ingest.Work{VersionID: v.ID, Attempt: 1}
	lease := uuid.NewString()
	if _, err := repo.Claim(ctx, task, lease); err != nil {
		t.Fatal(err)
	}
	chunk := ingest.Chunk{Ordinal: 1, Text: "测试中文内容", Source: ingest.Source{Line: 2}}
	if err := repo.Finish(ctx, task, lease, []ingest.Chunk{chunk, chunk}, ""); err == nil {
		t.Fatal("重复切片应使事务失败")
	}
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM document_versions WHERE id=? AND status='processing' AND lease_id=?`, v.ID, lease)
	assertCount(t, ctx, db, 0, `SELECT count(*) FROM chunks WHERE version_id=?`, v.ID)
	if err := repo.Finish(ctx, task, "stale-lease", []ingest.Chunk{chunk}, ""); !errors.Is(err, ingest.ErrConflict) {
		t.Fatal("旧租约不应完成写入")
	}
	if err := repo.Finish(ctx, task, lease, []ingest.Chunk{chunk}, ""); err != nil {
		t.Fatal(err)
	}
	// 2. 两组业务路由挂载在同一个 Gin 实例；各自只接受对应认证方式。
	store := pgstore.Store{DB: db}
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
	logger := slog.New(slog.DiscardHandler)
	r := httpserver.New(logger)
	if err := httpapi.Register(r, svc, origin, logger, nil, nil); err != nil {
		t.Fatal(err)
	}
	const token = "SyntheticDevelopmentToken"
	ingest.API{Repo: repo, SpaceID: space, KnowledgeBaseID: kb, Token: token, Logger: logger}.Register(r)
	platform := loginAs(t, r, "platform@example.test")
	expect(t, call(r, http.MethodGet, "/healthz", "", nil, ""), 200, `"ok"`)
	expect(t, call(r, http.MethodGet, "/api/v1/admin/runtime-config", "", nil, ""), 401, "unauthenticated")
	expect(t, call(r, http.MethodGet, "/api/v1/admin/runtime-config", "", &platform, ""), 200, `"upload"`)
	expect(t, call(r, http.MethodGet, "/api/v1/nonexistent", "", &platform, ""), 404, "not_found")
	expect(t, call(r, http.MethodPost, "/api/v1/nonexistent", "", &platform, ""), 403, "forbidden")
	path := "/v1/versions/" + v.ID
	expect(t, call(r, http.MethodGet, path, "", &platform, ""), 401, "")
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	expect(t, w, 200, chunk.Text)
	expect(t, w, 200, `"line":2`)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	expect(t, w, 401, "unauthenticated")

	// 3. 模拟对象存储异常，确认队列只能归档脱敏后的失败说明。
	queued, err := repo.CreateVersion(ctx, kb, ingest.Version{ID: uuid.NewString(), DocumentID: v.DocumentID, SpaceID: space, Filename: "new.md", SHA256: "synthetic"}, false)
	if err != nil {
		t.Fatal(err)
	}
	worker := ingest.Worker{Repo: repo, Objects: failingObjectStore{}, Logger: logger}
	payload := []byte(`{"version_id":"` + queued.ID + `","attempt":1}`)
	if err := worker.Handle(ctx, asynq.NewTask(ingest.TaskName, payload)); err == nil ||
		!strings.Contains(err.Error(), "处理入库任务失败") || strings.Contains(err.Error(), "synthetic-private-object-error") {
		t.Fatal("队列任务异常必须转换成脱敏错误")
	}
}
