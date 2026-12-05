package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/ingest"
)

func TestPostgresTextImportAuthorizationIdempotencyAndPipeline(t *testing.T) {
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "文本导入验收", false)
	path := kb + "/documents/text"
	body := `{"title":"差旅报销规则","format":"markdown","content":"# 差旅报销\n\n超过 3000 元须经部门负责人审批。","meta":{"tags":["费用制度"]}}`
	key := uuid.NewString()

	// 1. 能力响应公开字符上限；没有有效会话时不能创建文档或写入原件。
	expect(t, call(f.h, http.MethodGet, "/api/v1/system/capabilities", "", nil, ""), 200, fmt.Sprintf(`"max_chars":%d`, governance.MaxTextImportChars))
	expect(t, call(f.h, http.MethodPost, path, body, nil, origin), 401, "unauthenticated")
	assertCount(t, f.ctx, f.store.DB, 0, `SELECT count(*) FROM knowledge_documents`)
	if len(f.docs.Objects.(testDocumentObjects)) != 0 {
		t.Fatal("未授权文本导入写入了对象存储")
	}

	// 2. 正常导入后，同键同内容返回原文档/版本，同键不同内容被拒绝。
	first := keyedJSON(f.h, path, body, key, &f.owner)
	expect(t, first, http.StatusAccepted, `"source_type":"text"`)
	expect(t, first, http.StatusAccepted, `"processing_status":"queued"`)
	var ids struct {
		Document struct {
			ID     string   `json:"id"`
			Source string   `json:"source_type"`
			Tags   []string `json:"tags"`
		} `json:"document"` // 文本导入后返回的文档摘要。
		Version struct {
			ID string `json:"id"`
		} `json:"version"` // 已登记的首版摘要。
	}
	decodeResponse(t, first, &ids)
	if ids.Document.Source != "text" || len(ids.Document.Tags) != 1 || ids.Document.Tags[0] != "费用制度" {
		t.Fatalf("文本来源或标签不正确：%+v", ids.Document)
	}
	replay := keyedJSON(f.h, path, body, key, &f.owner)
	expect(t, replay, http.StatusAccepted, ids.Version.ID)
	if replay.Body.String() != first.Body.String() {
		t.Fatal("相同幂等操作返回了不同的登记结果")
	}
	changed := `{"title":"差旅报销规则","format":"markdown","content":"改动后的正文"}`
	expect(t, keyedJSON(f.h, path, changed, key, &f.owner), 409, "idempotency_conflict")

	// 3. 不同操作键仍执行同库内容去重；来源筛选区分粘贴文本与文件上传。
	expect(t, keyedJSON(f.h, path, body, uuid.NewString(), &f.owner), 409, "duplicate_document")
	expect(t, call(f.h, http.MethodGet, kb+"/documents?source_type=text", "", &f.owner, ""), 200, ids.Document.ID)
	expect(t, call(f.h, http.MethodGet, kb+"/documents?source_type=upload", "", &f.owner, ""), 200, `"items":[]`)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_documents WHERE source_type='text' AND text_import_key=?`, key)
	if len(f.docs.Objects.(testDocumentObjects)) != 1 {
		t.Fatal("幂等重放或重复内容留下了多余的原件对象")
	}

	// 4. 文本原件进入现有解析、切片和发布任务，不由 HTTP Handler 直接处理正文。
	var attemptID string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_attempts WHERE version_id=?`, ids.Version.ID).Row().Scan(&attemptID); err != nil {
		t.Fatal(err)
	}
	worker := governance.DocumentWorker{Service: f.docs, Logger: f.logger,
		Parser: testDocumentParser(func() []ingest.Block {
			return []ingest.Block{{Text: "差旅报销规则：超过 3000 元须经部门负责人审批。"}}
		}), Chunker: ingest.StructuredChunker{}}
	if err := worker.Handle(f.ctx, publicationTask(governance.DocumentTask, attemptID)); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_blocks WHERE version_id=?`, ids.Version.ID)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_chunks WHERE version_id=?`, ids.Version.ID)

	// 5. 非法格式、空正文和超出公开字符上限的请求不会被接收入库。
	expect(t, keyedJSON(f.h, path, `{"title":"格式错误","format":"html","content":"正文"}`, uuid.NewString(), &f.owner), 422, "validation_failed")
	expect(t, keyedJSON(f.h, path, `{"title":"空正文","format":"text","content":"   "}`, uuid.NewString(), &f.owner), 422, "validation_failed")
	oversized, err := json.Marshal(map[string]string{"title": "超限正文", "format": "text", "content": strings.Repeat("中", governance.MaxTextImportChars+1)})
	if err != nil {
		t.Fatal(err)
	}
	expect(t, keyedJSON(f.h, path, string(oversized), uuid.NewString(), &f.owner), 422, "validation_failed")
}

func TestPostgresTextImportAllowsMissingIdempotencyKey(t *testing.T) {
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "无幂等键文本导入", false)
	response := call(f.h, http.MethodPost, kb+"/documents/text",
		`{"title":"临时说明","format":"text","content":"没有幂等键的文本正文"}`, &f.owner, origin)
	expect(t, response, http.StatusAccepted, `"source_type":"text"`)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_documents
	    WHERE source_type='text' AND text_import_key IS NULL AND text_import_fingerprint IS NULL`)
}

func TestPostgresTextImportConcurrentReplayCreatesOneDocument(t *testing.T) {
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "并发文本导入", false)
	objects := &textImportBarrierObjects{testDocumentObjects: testDocumentObjects{}, started: make(chan struct{}, 2), release: make(chan struct{})}
	f.docs.Objects = objects
	path, key := kb+"/documents/text", uuid.NewString()
	body := `{"title":"并发制度","format":"text","content":"相同幂等键同时提交的正文"}`
	results := make(chan string, 2)

	// 1. 同一操作的两个请求同时通过初始读取，并在对象保存前等待对方到达。
	for range 2 {
		go func() { results <- keyedJSON(f.h, path, body, key, &f.owner).Body.String() }()
	}
	for range 2 {
		select {
		case <-objects.started:
		case <-f.ctx.Done():
			t.Fatal("并发请求未同时到达原件暂存阶段")
		}
	}
	close(objects.release)

	// 2. 放行后仅一笔事务创建文档，另一笔读取相同幂等记录并回收暂存副本。
	first, second := <-results, <-results
	if first != second {
		t.Fatalf("同键并发返回了不同结果：%s / %s", first, second)
	}
	if !strings.Contains(first, `"source_type":"text"`) || !strings.Contains(first, `"processing_status":"queued"`) {
		t.Fatalf("并发文本导入响应无效：%s", first)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_documents WHERE text_import_key=?`, key)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_versions WHERE document_id=(SELECT id FROM knowledge_documents WHERE text_import_key=?)`, key)
	objects.mu.Lock()
	defer objects.mu.Unlock()
	if len(objects.testDocumentObjects) != 1 {
		t.Fatalf("并发幂等请求留下了 %d 个原件对象", len(objects.testDocumentObjects))
	}
}

func TestPostgresTextSourceMigrationBackfillsExistingDocuments(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db := isolatedDatabase(t, ctx)
	schema := "text_source_migration_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := db.WithContext(ctx).Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.WithContext(context.Background()).Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Errorf("清理迁移测试 Schema 失败：%v", err)
		}
	})
	migration, err := os.ReadFile("../pgstore/migrations/019_document_text_import.sql")
	if err != nil {
		t.Fatal(err)
	}
	urlDoc, uploadDoc := uuid.NewString(), uuid.NewString()
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL search_path TO " + schema).Error; err != nil {
			return err
		}
		if err := tx.Exec(`CREATE TABLE knowledge_documents (
		    id uuid PRIMARY KEY, space_id uuid NOT NULL, kb_id uuid NOT NULL, created_by uuid NOT NULL,
		    source_url text CHECK (length(source_url) BETWEEN 1 AND 2048),
		    url_import_key uuid, url_import_fingerprint text
		)`).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO knowledge_documents(id,space_id,kb_id,created_by,source_url,url_import_key,url_import_fingerprint)
		    VALUES(?,?,?,?,'https://docs.example.test/guide',?,repeat('a',64)),(?,?,?, ?,NULL,NULL,NULL)`,
			urlDoc, uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(),
			uploadDoc, uuid.NewString(), uuid.NewString(), uuid.NewString()).Error; err != nil {
			return err
		}
		if err := tx.Exec(string(migration)).Error; err != nil {
			return err
		}
		var urlType, uploadType string
		if err := tx.Raw(`SELECT source_type FROM knowledge_documents WHERE id=?`, urlDoc).Row().Scan(&urlType); err != nil {
			return err
		}
		if err := tx.Raw(`SELECT source_type FROM knowledge_documents WHERE id=?`, uploadDoc).Row().Scan(&uploadType); err != nil {
			return err
		}
		if urlType != "url" || uploadType != "upload" {
			return fmt.Errorf("来源迁移回填错误：URL=%q，文件=%q", urlType, uploadType)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

type textImportBarrierObjects struct {
	testDocumentObjects               // 保存合成原件内容。
	mu                  sync.Mutex    // 保护并发测试中的原件映射。
	started             chan struct{} // 通知测试请求已到达 Put。
	release             chan struct{} // 在两个请求均到达后放行写入。
}

func (o *textImportBarrierObjects) Put(ctx context.Context, key string, data []byte) error {
	o.started <- struct{}{}
	select {
	case <-o.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.testDocumentObjects.Put(ctx, key, data)
}

func (o *textImportBarrierObjects) Get(ctx context.Context, key string) ([]byte, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.testDocumentObjects.Get(ctx, key)
}

func (o *textImportBarrierObjects) Open(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	data, err := o.Get(ctx, key)
	if err != nil {
		return nil, 0, err
	}
	return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
}

func (o *textImportBarrierObjects) Remove(ctx context.Context, key string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.testDocumentObjects.Remove(ctx, key)
}
