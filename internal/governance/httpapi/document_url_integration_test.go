package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/ingest"
)

type urlFetchFixture func(context.Context, string) (governance.URLFetchedContent, error)

func (f urlFetchFixture) Fetch(ctx context.Context, source string) (governance.URLFetchedContent, error) {
	return f(ctx, source)
}

func TestPostgresURLImportAuthorizationAndPipeline(t *testing.T) {
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "公开链接导入验收", false)
	viewer, _ := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "url-viewer@example.test", "viewer").URL, "viewer")
	path := kb + "/documents/url"
	expect(t, call(f.h, http.MethodPost, path, `{}`, &f.owner, origin), 404, "not_found")
	var fetches int
	f.docs.URLFetcher = urlFetchFixture(func(_ context.Context, raw string) (governance.URLFetchedContent, error) {
		fetches++
		if strings.Contains(raw, "/unavailable") {
			return governance.URLFetchedContent{}, governance.ErrURLFetch
		}
		return governance.URLFetchedContent{Filename: "webpage.md", Title: "员工手册", Source: "https://docs.example.org/guide", Data: []byte("# 假期政策\n\n示例正文")}, nil
	})
	router := httpserver.New(f.logger)
	if err := httpapi.Register(router, f.svc, origin, f.logger, f.docs, nil); err != nil {
		t.Fatal(err)
	}
	// 1. 正式能力开启，未授权调用不会访问抓取器。
	expect(t, call(router, http.MethodGet, "/api/v1/system/capabilities", "", nil, ""), 200, `"url_import":true`)
	body := `{"url":"https://docs.example.org/guide?lookup=synthetic","meta":{"tags":["制度"]}}`
	key := uuid.NewString()
	expect(t, keyedJSON(router, path, body, key, &viewer), 404, "not_found")
	if fetches != 0 {
		t.Fatal("未授权请求触发了抓取")
	}
	expect(t, keyedJSON(router, path, `{"url":"https://docs.example.org/unavailable"}`, key, &f.owner), 502, "url_fetch_failed")
	assertCount(t, f.ctx, f.store.DB, 0, `SELECT count(*) FROM knowledge_documents`)

	// 2. 成功时同事务登记文档、URL 来源和首版。相同操作键返回已有结果，冲突请求不访问远端。
	first := keyedJSON(router, path, body, key, &f.owner)
	expect(t, first, 202, `"source_url":"https://docs.example.org/guide"`)
	if strings.Contains(first.Body.String(), "synthetic") {
		t.Fatal("响应包含 URL 查询参数")
	}
	var ids struct {
		Document struct {
			ID string `json:"id"`
		} `json:"document"` // 新登记的文档摘要。
		Version struct {
			ID string `json:"id"`
		} `json:"version"` // 首版摘要。
	}
	decodeResponse(t, first, &ids)
	expect(t, keyedJSON(router, path, body, key, &f.owner), 202, ids.Version.ID)
	expect(t, keyedJSON(router, path, `{"url":"https://docs.example.org/other"}`, key, &f.owner), 409, "idempotency_conflict")
	if fetches != 2 {
		t.Fatalf("同键重试和冲突应跳过抓取，抓取次数为 %d", fetches)
	}
	expect(t, call(router, http.MethodGet, kb+"/documents?source_type=url", "", &f.owner, ""), 200, ids.Document.ID)
	expect(t, call(router, http.MethodGet, kb+"/documents?source_type=upload", "", &f.owner, ""), 200, `"items":[]`)
	expect(t, keyedJSON(router, path, body, uuid.NewString(), &f.owner), 409, "duplicate_document")
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_documents`)
	if objects := f.docs.Objects.(testDocumentObjects); len(objects) != 1 {
		t.Fatal("重复内容留下了多余对象")
	}

	// 3. 正式 Worker 读取同一快照，生成切片并按现有发布流程登记任务。
	var attemptID, strategy string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id,parser_strategy_id FROM knowledge_document_attempts WHERE version_id=?`, ids.Version.ID).Row().Scan(&attemptID, &strategy); err != nil {
		t.Fatal(err)
	}
	if strategy != "grpc_v1" {
		t.Fatalf("解析策略快照未写入：%s", strategy)
	}
	worker := governance.DocumentWorker{Service: f.docs, Logger: f.logger, Chunker: ingest.StructuredChunker{}, Parser: testDocumentParser(func() []ingest.Block {
		return []ingest.Block{{Text: "示例正文"}}
	})}
	if err := worker.Handle(f.ctx, publicationTask(governance.DocumentTask, attemptID)); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_chunks WHERE version_id=?`, ids.Version.ID)
}

// 同键并发请求各自完成下载，登记阶段只能创建一个文档和一个首版。
func TestPostgresURLImportConcurrentReplay(t *testing.T) {
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "并发导入验收", false)
	objects := &lockedFixtureObjects{testDocumentObjects: testDocumentObjects{}}
	f.docs.Objects = objects
	downloaded := make(chan struct{}, 2)
	release := make(chan struct{})
	f.docs.URLFetcher = urlFetchFixture(func(ctx context.Context, _ string) (governance.URLFetchedContent, error) {
		downloaded <- struct{}{}
		select {
		case <-ctx.Done():
			return governance.URLFetchedContent{}, ctx.Err()
		case <-release:
			return governance.URLFetchedContent{Filename: "book.txt", Source: "https://docs.example.org/book.txt", Data: []byte("并发测试正文")}, nil
		}
	})
	router := httpserver.New(f.logger)
	if err := httpapi.Register(router, f.svc, origin, f.logger, f.docs, nil); err != nil {
		t.Fatal(err)
	}
	// 1. 等待两次授权检查均通过并进入抓取，再同时放行。
	path, key := kb+"/documents/url", uuid.NewString()
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			results <- keyedJSON(router, path, `{"url":"https://docs.example.org/book.txt"}`, key, &f.owner)
		}()
	}
	for range 2 {
		select {
		case <-downloaded:
		case <-f.ctx.Done():
			t.Fatal("并发请求未进入抓取")
		}
	}
	close(release)
	// 2. 两个 202 返回同一文档和版本，并回收重复写入的暂存对象。
	first, second := <-results, <-results
	expect(t, first, 202, `"source_type":"url"`)
	expect(t, second, 202, `"source_type":"url"`)
	if first.Body.String() != second.Body.String() {
		t.Fatal("并发幂等请求返回了不同结果")
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_documents`)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_attempts`)
	if len(objects.testDocumentObjects) != 1 {
		t.Fatal("并发幂等请求留下了多余对象")
	}
}

type lockedFixtureObjects struct {
	testDocumentObjects            // 测试对象字节，读取只在并发写入完成后进行。
	mu                  sync.Mutex // 串行化固定测试数据的写入和删除。
}

func (o *lockedFixtureObjects) Put(ctx context.Context, key string, data []byte) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.testDocumentObjects.Put(ctx, key, data)
}

func (o *lockedFixtureObjects) Remove(ctx context.Context, key string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.testDocumentObjects.Remove(ctx, key)
}
