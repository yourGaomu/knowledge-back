package httpapi_test

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/ingest"
)

func TestPostgresBatchesKeepAttemptHistoryAndScope(t *testing.T) {
	f := newPublicationFixture(t)
	kb, other := f.makeKB(t, "批量导入", false), f.makeKB(t, "隔离知识库", false)
	create := kb + "/batches"
	key := uuid.NewString()
	const input = `{"type":"upload","total":4,"meta":{"tags":["批次默认标签"]}}`
	w := keyedJSON(f.h, create, input, key, &f.owner)
	expect(t, w, 201, `"status":"open"`)
	b := batchResult(t, w)
	path := create + "/" + b
	expect(t, keyedJSON(f.h, create, input, key, &f.owner), 201, b)
	expect(t, keyedJSON(f.h, create, `{"type":"upload","total":1}`, key, &f.owner), 409, "idempotency_conflict")
	expect(t, call(f.h, "GET", other+"/batches/"+b+"/items", "", &f.owner, ""), 404, "not_found")
	expect(t, batchUpload(t, f.h, other, b, key, "跨库.txt", "合成文件", &f.owner), 404, "not_found")
	viewer, viewerID := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "batch-viewer@example.test", "viewer").URL, "viewer")
	expect(t, call(f.h, "GET", path, "", &viewer, ""), 404, "not_found")
	expect(t, call(f.h, "PUT", kb+"/access-grants/"+viewerID, `{"content_access":true,"download_original":false}`, &f.owner, origin), 200, "")
	expect(t, call(f.h, "GET", path, "", &viewer, ""), 200, b)
	expect(t, call(f.h, "POST", path+"/close", "", &viewer, origin), 403, "forbidden")
	// 1. 文件、跳过明细和可重放结果都使用同一批次，重复不留下空文档。
	goodKey := uuid.NewString()
	w = batchUpload(t, f.h, kb, b, goodKey, "成功.txt", "可切片的原件", &f.owner)
	expect(t, w, 202, "批次默认标签")
	good := uploadedVersion(t, w)
	expect(t, batchUpload(t, f.h, kb, b, goodKey, "成功.txt", "可切片的原件", &f.owner), 202, good)
	expect(t, batchUpload(t, f.h, kb, b, goodKey, "改名.txt", "可切片的原件", &f.owner), 409, "idempotency_conflict")
	w = batchUpload(t, f.h, kb, b, uuid.NewString(), "失败.txt", "模拟解析失败", &f.owner)
	expect(t, w, 202, "")
	failed := uploadedVersion(t, w)
	dupKey := uuid.NewString()
	expect(t, batchUpload(t, f.h, kb, b, dupKey, "重复.txt", "可切片的原件", &f.owner), 409, "duplicate_document")
	expect(t, batchUpload(t, f.h, kb, b, dupKey, "重复.txt", "可切片的原件", &f.owner), 409, "duplicate_document")
	assertCount(t, f.ctx, f.store.DB, 2, `SELECT count(*) FROM knowledge_documents`)
	assertCount(t, f.ctx, f.store.DB, 3, `SELECT count(*) FROM knowledge_document_batch_items WHERE batch_id=?`, b)
	expect(t, call(f.h, "POST", path+"/retry-failed", "", &f.owner, origin), 409, "batch_state_conflict")
	expect(t, call(f.h, "POST", path+"/close", "", &f.owner, origin), 200, `"unsubmitted":1`)
	expect(t, batchUpload(t, f.h, kb, b, goodKey, "成功.txt", "可切片的原件", &f.owner), 202, good)
	expect(t, batchUpload(t, f.h, kb, b, uuid.NewString(), "迟到.txt", "未登记原件", &f.owner), 409, "batch_state_conflict")
	assertCount(t, f.ctx, f.store.DB, 2, `SELECT count(*) FROM knowledge_documents`)
	// 2. 解析完成不代表已发布；成功、跳过、未送达都不进入重试批次。
	runBatchAttempt(t, f, good, 1, true)
	runBatchAttempt(t, f, failed, 1, false)
	expect(t, call(f.h, "GET", path, "", &f.owner, ""), 200, `"succeeded":1,"failed":1,"skipped":1,"unsubmitted":1,"retryable":1`)
	expect(t, call(f.h, "GET", path+"/items?status=failed", "", &f.owner, ""), 200, "no_text")
	page := call(f.h, "GET", path+"/items?page_size=1", "", &f.owner, "")
	expect(t, page, 200, `"next_cursor":"`)
	var cursor struct {
		Next string `json:"next_cursor"` /* 第二页起始位置。 */
	}
	decodeResponse(t, page, &cursor)
	page2 := call(f.h, "GET", path+"/items?page_size=1&cursor="+cursor.Next, "", &f.owner, "")
	expect(t, page2, 200, `"next_cursor":"`)
	if strings.Contains(page2.Body.String(), cursor.Next) {
		t.Fatal("明细游标返回了上一页记录")
	}
	expect(t, call(f.h, "GET", create+"?status=completed_with_errors&type=upload", "", &f.owner, ""), 200, b)
	// 3. 并发重试只登记一条子批次和一次新尝试，且不改父批次历史。
	answers := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { answers <- call(f.h, "POST", path+"/retry-failed", "", &f.owner, origin) }()
	}
	a, z := <-answers, <-answers
	expect(t, a, 202, `"total":1`)
	expect(t, z, 202, batchResult(t, a))
	child := create + "/" + batchResult(t, a)
	assertCount(t, f.ctx, f.store.DB, 2, `SELECT count(*) FROM knowledge_document_attempts WHERE version_id=?`, failed)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_attempts WHERE version_id=?`, good)
	runBatchAttempt(t, f, failed, 2, true)
	expect(t, call(f.h, "GET", child+"/items", "", &f.owner, ""), 200, `"status":"succeeded"`)
	expect(t, call(f.h, "GET", path, "", &f.owner, ""), 200, `"succeeded":1,"failed":1,"skipped":1,"unsubmitted":1,"retryable":0`)
	expect(t, call(f.h, "GET", path+"/items?status=failed", "", &f.owner, ""), 200, "no_text")
	expect(t, call(f.h, "POST", child+"/retry-failed", "", &f.owner, origin), 409, "no_retryable_items")
	if n := len(f.docs.Objects.(testDocumentObjects)); n != 2 {
		t.Fatalf("重复或失败请求留下了临时对象：%d", n)
	}
}

func TestPostgresSameOriginalReparsePublishAndWithdraw(t *testing.T) {
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "重解析", false)
	doc, root, first := f.prepare(t, kb, "合成原件", &f.owner, 1)
	pub := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{target: "reparse:fixture", write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil }}}
	if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, first)); err != nil {
		t.Fatal(err)
	}
	path := kb + "/documents/" + doc
	reparse := path + "/reparse"
	key := uuid.NewString()
	const input = `{"acknowledge_manual_changes":false}`
	// 1. 同键复用，双击不同键也不能同时创建另一在途版；原件只保存一份。
	w := keyedJSON(f.h, reparse, input, key, &f.owner)
	expect(t, w, 202, `"number":2`)
	v := batchResult(t, w)
	expect(t, keyedJSON(f.h, reparse, input, key, &f.owner), 202, v)
	expect(t, keyedJSON(f.h, reparse, input, uuid.NewString(), &f.owner), 409, "version_state_conflict")
	expect(t, call(f.h, "GET", kb+"/versions/"+v+"/original", "", &f.owner, ""), 200, "测试文件：合成原件")
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_versions WHERE id=? AND original_version_id=? AND dedup_released`, v, root)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_versions WHERE id=? AND NOT dedup_released AND superseded_seq IS NULL`, root)
	// 2. 失败再试，正式发布后才将去重占位从旧版交给新版。
	runBatchAttempt(t, f, v, 1, false)
	expect(t, formalUpload(t, f.h, kb, &f.owner, "相同.txt", "测试文件：合成原件"), 409, "duplicate_document")
	expect(t, call(f.h, "POST", kb+"/versions/"+v+"/retry", "", &f.owner, origin), 202, `"attempt":2`)
	next := runBatchAttempt(t, f, v, 2, true)
	if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, next)); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_versions WHERE id=? AND NOT dedup_released AND superseded_seq IS NULL`, root)
	if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, next)); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_versions WHERE id=? AND NOT dedup_released AND published_seq=2`, v)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_versions WHERE id=? AND superseded_seq=2`, root)
	// 3. 批量事务先校验目标集合；跨库或无效文档不会留下部分版本。
	missing := uuid.NewString()
	makeBatch := func(ids string) *httptest.ResponseRecorder {
		return keyedJSON(f.h, kb+"/batches", fmt.Sprintf(`{"type":"reparse","document_ids":[%s],"acknowledge_manual_changes":false}`, ids), uuid.NewString(), &f.owner)
	}
	expect(t, makeBatch(fmt.Sprintf(`%q,%q`, doc, missing)), 404, "not_found")
	assertCount(t, f.ctx, f.store.DB, 2, `SELECT count(*) FROM knowledge_document_versions WHERE document_id=?`, doc)
	expect(t, makeBatch(fmt.Sprintf(`%q`, doc)), 201, `"type":"reparse"`)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_versions WHERE document_id=? AND number=3 AND original_version_id=?`, doc, root)
	if len(f.docs.Objects.(testDocumentObjects)) != 1 {
		t.Fatal("重解析重复保存了原件")
	}
	expect(t, call(f.h, "POST", path+"/withdraw", `{"reason":"合成撤下"}`, &f.owner, origin), 200, "")
	expect(t, keyedJSON(f.h, reparse, input, uuid.NewString(), &f.owner), 409, "version_state_conflict")
	assertCount(t, f.ctx, f.store.DB, 0, `SELECT count(*) FROM knowledge_document_versions WHERE document_id=? AND NOT dedup_released`, doc)
}

func keyedJSON(h http.Handler, path, body, key string, s *session) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Origin", origin)
	r.Header.Set("X-CSRF-Token", s.csrf)
	r.Header.Set("Idempotency-Key", key)
	r.AddCookie(s.cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func batchUpload(t *testing.T, h http.Handler, kb, batch, key, name, text string, s *session) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	if err := m.WriteField("batch_id", batch); err != nil {
		t.Fatal(err)
	}
	p, err := m.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(p, text); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", kb+"/documents", &body)
	r.Header.Set("Content-Type", m.FormDataContentType())
	r.Header.Set("Origin", origin)
	r.Header.Set("X-CSRF-Token", s.csrf)
	r.Header.Set("Idempotency-Key", key)
	r.AddCookie(s.cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func batchResult(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var r struct {
		ID string `json:"id"` /* 返回的资源 UUID。 */
	}
	decodeResponse(t, w, &r)
	if r.ID == "" {
		t.Fatal("未返回资源 UUID")
	}
	return r.ID
}

func uploadedVersion(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var r struct {
		Version struct {
			ID string `json:"id"` /* 已受理的版本 UUID。 */
		} `json:"version"` /* 上传版本。 */
	}
	decodeResponse(t, w, &r)
	if r.Version.ID == "" {
		t.Fatal("未返回版本 UUID")
	}
	return r.Version.ID
}

func runBatchAttempt(t *testing.T, f publicationFixture, version string, n int, success bool) string {
	t.Helper()
	var id string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_attempts WHERE version_id=? AND number=?`, version, n).Row().Scan(&id); err != nil {
		t.Fatal(err)
	}
	w := governance.DocumentWorker{Service: f.docs, Logger: f.logger, Chunker: ingest.StructuredChunker{}, Parser: testDocumentParser(func() []ingest.Block {
		if !success {
			return nil
		}
		return []ingest.Block{{Text: "用于验证解析成功的合成文本。", Source: ingest.Source{Line: 1}}}
	})}
	if err := w.Handle(f.ctx, publicationTask(governance.DocumentTask, id)); err != nil {
		t.Fatal(err)
	}
	return id
}
