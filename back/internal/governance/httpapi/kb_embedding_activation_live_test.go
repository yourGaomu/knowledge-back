package httpapi_test

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/opensearch"
)

type syntheticEmbeddingVectors struct{}

// Embed 返回用于隔离 OpenSearch 联调的确定性二维向量，不进行网络请求。
func (syntheticEmbeddingVectors) Embed(_ context.Context, texts []string) ([][]float32, error) {
	vectors := make([][]float32, len(texts))
	for i := range vectors {
		vectors[i] = []float32{1, 0}
	}
	return vectors, nil
}

type syntheticShadowVectors struct {
	indexes *opensearch.ShadowVectorIndexes // 真实 OpenSearch 工厂，只替换向量生成端口。
}

// OpenShadow 打开真实物理索引并使用本地合成向量，避免外发测试文档。
func (s syntheticShadowVectors) OpenShadow(ctx context.Context, name, expected string, profile embeddingprofile.Profile, _ modelprovider.EmbeddingProvider) (governance.ShadowVectorIndex, error) {
	return s.indexes.OpenShadow(ctx, name, expected, profile, syntheticEmbeddingVectors{})
}

func TestEmbeddingActivationLive(t *testing.T) {
	endpoint, redisAddr := os.Getenv("KNOWLEDGE_TEST_KNN_URL"), os.Getenv("KNOWLEDGE_TEST_REDIS_ADDR")
	if endpoint == "" || redisAddr == "" {
		t.Skip("需要隔离 OpenSearch k-NN 与 Redis")
	}
	f, kb, scope, input := embeddingFixture(t)
	_, version := publishEmbeddingFixture(t, f, kb, "真实影子索引的合成来源", 1)
	approveEmbedding(t, f, input)
	settings, err := f.svc.RequestKBEmbeddingRebuild(f.ctx, f.owner.cookie.Value, scope, uuid.NewString(), 1, input)
	if err != nil || settings.Pending == nil {
		t.Fatalf("重建受理失败：%v", err)
	}
	job := settings.Pending
	name := embeddingprofile.ShadowIndexName(job.ProfileHash, job.ID)
	connection := opensearch.Config{Endpoint: endpoint, Index: name, Username: os.Getenv("KNOWLEDGE_TEST_KNN_USER"), Password: os.Getenv("KNOWLEDGE_TEST_KNN_PASSWORD")}
	registry, err := opensearch.NewVectorRegistry()
	if err != nil {
		t.Fatal(err)
	}
	indexes, err := opensearch.NewShadowVectorIndexes(connection, registry)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, strings.TrimRight(endpoint, "/")+"/"+name, nil)
		if err != nil {
			t.Error(err)
			return
		}
		if connection.Username != "" {
			req.SetBasicAuth(connection.Username, connection.Password)
		}
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			t.Error("清理测试索引失败")
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
			t.Errorf("清理测试索引返回 %d", resp.StatusCode)
		}
	})
	// 1. 真实 Asynq 只接收任务 UUID，分别触发重建与切换。
	worker, err := governance.NewEmbeddingBackfillWorker(f.svc, syntheticShadowVectors{indexes: indexes}, f.logger)
	if err != nil {
		t.Fatal(err)
	}
	redis := asynq.RedisClientOpt{Addr: redisAddr}
	queue := asynq.NewClient(redis)
	defer queue.Close()
	server := asynq.NewServer(redis, asynq.Config{Concurrency: 1, Queues: map[string]int{governance.PublicationQueue: 1}, TaskCheckInterval: 100 * time.Millisecond})
	mux := asynq.NewServeMux()
	for kind, handle := range map[string]asynq.HandlerFunc{governance.EmbeddingBackfillTask: worker.Handle, governance.EmbeddingActivationTask: worker.Activate} {
		mux.HandleFunc(kind, func(ctx context.Context, task *asynq.Task) error {
			if string(task.Payload()) != string(publicationTask(kind, job.ID).Payload()) {
				t.Error("重建队列载荷必须只有尝试 UUID")
				return asynq.SkipRetry
			}
			return handle(ctx, task)
		})
	}
	if err := server.Start(mux); err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown()
	ctx, cancel := context.WithCancel(f.ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		worker.Dispatch(ctx, f.store, queue)
	}()
	defer func() { cancel(); <-stopped }()
	// 2. 等 PostgreSQL 确认活动绑定，随后从已绑定的真实 OpenSearch 物理目标进行 k-NN 召回。
	var active *governance.KBEmbeddingRebuild
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for active == nil {
		select {
		case <-ctx.Done():
			t.Fatal("真实队列未完成重建和切换")
		case <-ticker.C:
			settings, err := f.svc.KBEmbeddingSettings(ctx, f.owner.cookie.Value, scope)
			if err != nil {
				t.Fatal(err)
			}
			active = settings.Active
		}
	}
	if active.ID != job.ID || active.BaseWritten != 1 || active.Status != "completed" {
		t.Fatalf("切换结果不正确：%+v", active)
	}
	if err := f.store.RequireVectorProfile(ctx, "", true); err != nil {
		t.Fatalf("已切换的实例无法通过启动校验：%v", err)
	}
	vector, err := indexes.OpenBoundVector(ctx, active.ShadowTarget, active.Profile, nil)
	if err != nil {
		t.Fatal(err)
	}
	hits, err := vector.Recall(ctx, opensearch.VectorQuery{Space: scope.Space, Sequences: map[string]int64{scope.KB: 1}, ProfileHash: active.ProfileHash, Vector: []float32{1, 0}, Limit: 2})
	if err != nil || len(hits) != 1 {
		t.Fatalf("实际影子索引未返回已发布切片：%v %v", hits, err)
	}
	assertCount(t, ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_chunks WHERE id=? AND version_id=?`, hits[0].ID, version)
}
