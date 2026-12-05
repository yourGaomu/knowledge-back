package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"gorm.io/gorm"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/governance/pgstore"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/ingest"
)

type testDocumentObjects map[string][]byte

func (o testDocumentObjects) Put(_ context.Context, key string, data []byte) error {
	o[key] = bytes.Clone(data)
	return nil
}
func (o testDocumentObjects) Get(_ context.Context, key string) ([]byte, error) {
	data, ok := o[key]
	if !ok {
		return nil, io.ErrUnexpectedEOF
	}
	return data, nil
}
func (o testDocumentObjects) Open(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	data, err := o.Get(ctx, key)
	if err != nil {
		return nil, 0, err
	}
	return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
}
func (o testDocumentObjects) Remove(_ context.Context, key string) error { delete(o, key); return nil }

type testDocumentParser func() []ingest.Block

func (f testDocumentParser) Parse(context.Context, string, []byte) ([]ingest.Block, error) {
	return f(), nil
}

func TestPostgresDocumentStructureMigrationKeepsExistingIR(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool := isolatedDatabase(t, ctx)
	version := uuid.NewString()
	// 1. 构造 004 迁移时已存在的正式文档和派生产物。
	if err := pool.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`CREATE TABLE knowledge_governance_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`).Error; err != nil {
			return err
		}
		for _, name := range []string{"001_governance.sql", "002_member_governance.sql", "003_knowledge_base_access.sql", "004_documents.sql"} {
			sql, err := os.ReadFile("../pgstore/migrations/" + name)
			if err != nil {
				return err
			}
			if err := tx.Exec(string(sql)).Error; err != nil {
				return err
			}
			if err := tx.Exec(`INSERT INTO knowledge_governance_migrations(version) VALUES(?)`, name).Error; err != nil {
				return err
			}
		}
		actor, space, kb, doc := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
		for _, record := range []struct {
			query string
			args  []any
		}{
			{`INSERT INTO knowledge_accounts VALUES(?,'fixture@example.test','合成账号','unused','active','platform_admin',now())`, []any{actor}},
			{`INSERT INTO knowledge_spaces VALUES(?,'合成空间','','pending_owner',now(),now())`, []any{space}},
			{`INSERT INTO knowledge_bases VALUES(?,?,'合成库','','[]',?,'active','space_members',true,false,false,now(),now())`, []any{space, kb, actor}},
			{`INSERT INTO knowledge_documents VALUES(?,?,?,'原始制度','[]',?,now(),now())`, []any{doc, space, kb, actor}},
			{`INSERT INTO knowledge_document_versions VALUES(?,?,?,?,1,'旧.md',repeat('a',64),1,now(),?,'completed',1,1,'')`, []any{version, space, kb, doc, actor}},
			{`INSERT INTO knowledge_document_blocks VALUES(?,1,'原有文本','{"line":1}')`, []any{version}},
			{`INSERT INTO knowledge_document_chunks VALUES(?,?,1,'原有文本','{"line":1}')`, []any{uuid.NewString(), version}},
		} {
			if err := tx.Exec(record.query, record.args...).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// 2. 升级后保留正文和旧定位；不为既有版本伪造区间或检索文本。
	if err := (pgstore.Store{DB: pool}).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_document_blocks WHERE version_id=? AND body='原有文本' AND source->>'line'='1' AND structure='{}'::jsonb`, version)
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_document_chunks WHERE version_id=? AND body='原有文本' AND source->>'line'='1' AND source_spans='[]'::jsonb AND index_text=''`, version)
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_document_versions WHERE id=? AND status='completed' AND published_seq IS NULL`, version)
	assertCount(t, ctx, pool, 1, `SELECT count(*) FROM knowledge_bases WHERE published_seq=0 AND publication_target IS NULL`)
	assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_publications`)
}

func TestPostgresFormalDocumentFlow(t *testing.T) {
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
	if err := svc.Bootstrap(ctx, "platform@example.test", testPassword); err != nil {
		t.Fatal(err)
	}
	objects := testDocumentObjects{}
	docs := &governance.DocumentService{Auth: svc, Objects: objects, MetadataFilteringEnabled: true}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	h := httpserver.New(logger)
	if err := httpapi.Register(h, svc, origin, logger, docs, nil); err != nil {
		t.Fatal(err)
	}
	platform := loginAs(t, h, "platform@example.test")
	space, owner, _ := provisionSpace(t, h, &platform, "docs-owner@example.test")
	viewer, viewerID := acceptNewMember(t, h, issueMember(t, h, space, &owner, "docs-viewer@example.test", "viewer").URL, "viewer")
	editor, editorID := acceptNewMember(t, h, issueMember(t, h, space, &owner, "docs-editor@example.test", "editor").URL, "editor")
	base := space + "/knowledge-bases"
	makeKB := func(name string) string {
		w := call(h, "POST", base, `{"name":"`+name+`","visibility":"restricted"}`, &owner, origin)
		expect(t, w, 201, "")
		var k struct {
			ID string `json:"id"`
		}
		decodeResponse(t, w, &k)
		return base + "/" + k.ID
	}
	kb := makeKB("Scoped docs")
	other := makeKB("Other docs")
	tagsPath := kb + "/tags"
	// 1. 标签目录与正文访问使用同一知识库权限；空目录稳定返回数组，受限库不泄漏标签。
	expect(t, call(h, "GET", tagsPath, "", &owner, ""), 200, `"tags":[]`)
	expect(t, call(h, "GET", tagsPath, "", &viewer, ""), 404, "not_found")
	expect(t, call(h, "GET", tagsPath+"?q="+strings.Repeat("a", 65), "", &owner, ""), 422, "validation_failed")
	grant := func(id, text string) {
		t.Helper()
		expect(t, call(h, "PUT", kb+"/access-grants/"+id, text, &owner, origin), 200, "")
	}
	const read = `{"content_access":true,"download_original":false}`
	const download = `{"content_access":true,"download_original":true}`
	const revoke = `{"content_access":false,"download_original":false}`
	grant(viewerID, read)
	grant(editorID, read)
	expect(t, call(h, "GET", tagsPath, "", &viewer, ""), 200, `"tags":[]`)
	const original = "原件独有内容"
	// 1. 仅可编辑成员能上传。重复上传不留多余对象；相同原件可上传至另一库。
	expect(t, formalUpload(t, h, kb, &viewer, "制度.pdf", original), 403, "forbidden")
	w := formalUpload(t, h, kb, &editor, "制度.pdf", original)
	expect(t, w, 202, `"processing_status":"queued"`)
	// 2. 标签来自 PostgreSQL 文档权威数据；支持子串补全并返回按文档去重的计数。
	expect(t, call(h, "GET", tagsPath, "", &owner, ""), 200, `"name":"合成","count":1`)
	expect(t, call(h, "GET", tagsPath, "", &viewer, ""), 200, `"name":"合成","count":1`)
	expect(t, call(h, "GET", tagsPath+"?q=%E5%90%88", "", &owner, ""), 200, `"name":"合成","count":1`)
	expect(t, call(h, "GET", tagsPath+"?q=%E4%B8%8D%E5%AD%98%E5%9C%A8", "", &owner, ""), 200, `"tags":[]`)
	expect(t, call(h, "GET", other+"/tags", "", &owner, ""), 200, `"tags":[]`)
	var result struct {
		Document struct {
			ID string `json:"id"`
		} `json:"document"` // 登记的文档 UUID。
		Version struct {
			ID string `json:"id"`
		} `json:"version"` // 排队版本 UUID。
	}
	decodeResponse(t, w, &result)
	docID, vID := result.Document.ID, result.Version.ID
	vPath := kb + "/versions/" + vID
	// 2. 文档元数据写入先按库 Schema 校验，再按 metadata_version 原子保存；Editor 可编辑但 Viewer 不可写。
	metadataSchema := call(h, "PUT", kb+"/metadata-fields", `{"expected_schema_version":1,"fields":[{"key":"department","label":"适用部门","type":"keyword","required":false,"filterable":true,"enum_values":["财务","研发"]},{"key":"amount","label":"金额","type":"number","required":false,"filterable":true}]}`, &owner, origin)
	expect(t, metadataSchema, 200, `"version":2`)
	patchBody := `{"metadata":{"department":"财务","amount":125.5},"expected_metadata_version":1}`
	patched := call(h, "PATCH", kb+"/documents/"+docID, patchBody, &editor, origin)
	expect(t, patched, 200, `"metadata_version":2`)
	expect(t, patched, 200, `"department":"财务"`)
	expect(t, call(h, "PATCH", kb+"/documents/"+docID, patchBody, &editor, origin), 409, "stale_metadata_version")
	expect(t, call(h, "PATCH", kb+"/documents/"+docID, `{"metadata":{"department":"销售"},"expected_metadata_version":2}`, &editor, origin), 422, "validation_failed")
	expect(t, call(h, "PATCH", kb+"/documents/"+docID, `{"metadata":{"department":"研发"},"expected_metadata_version":2}`, &viewer, origin), 403, "forbidden")
	var metadataJSON []byte
	var metadataVersion int
	var metadataSync string
	if err := db.WithContext(ctx).Raw(`SELECT metadata_values,metadata_version,metadata_sync FROM knowledge_documents WHERE id=?`, docID).Row().Scan(&metadataJSON, &metadataVersion, &metadataSync); err != nil {
		t.Fatal(err)
	}
	var persistedMetadata map[string]any
	if err := json.Unmarshal(metadataJSON, &persistedMetadata); err != nil || metadataVersion != 2 || persistedMetadata["department"] != "财务" || metadataSync != "synced" {
		t.Fatalf("元数据权威状态不正确：version=%d sync=%s values=%s err=%v", metadataVersion, metadataSync, metadataJSON, err)
	}
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE action='doc.metadata.update' AND target_id=?`, docID)
	assertCount(t, ctx, db, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE action='doc.metadata.update' AND target_id=? AND changes::text LIKE '%财务%'`, docID)
	duplicate := formalUpload(t, h, kb, &owner, "副本.pdf", original)
	expect(t, duplicate, 409, `"existing_document_id":"`+docID+`"`)
	if len(objects) != 1 {
		t.Fatal("重复提交残留对象")
	}
	expect(t, formalUpload(t, h, other, &owner, "其他.pdf", original), 202, "")
	expect(t, call(h, "GET", other+"/tags", "", &owner, ""), 200, `"name":"合成","count":1`)
	expect(t, call(h, "GET", tagsPath, "", &owner, ""), 200, `"name":"合成","count":1`)
	expect(t, call(h, "GET", other+"/versions/"+vID+"/ir", "", &owner, ""), 404, "not_found")
	expect(t, call(h, "GET", vPath+"/ir", "", &viewer, ""), 409, "version_state_conflict")
	expect(t, call(h, "GET", vPath+"/original", "", &viewer, ""), 403, "forbidden")

	// 2. 领取任务只使用尝试 ID；生成的块和切片与终态一起提交。
	getAttempt := func(version string) string {
		t.Helper()
		var id string
		if err := db.WithContext(ctx).Raw(`SELECT id FROM knowledge_document_attempts WHERE version_id=? ORDER BY number DESC LIMIT 1`, version).Row().Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	parsings := 0
	worker := governance.DocumentWorker{Service: docs, Logger: logger, Chunker: ingest.StructuredChunker{}, Parser: testDocumentParser(func() []ingest.Block {
		parsings++
		return []ingest.Block{{Text: "派生文本一", Source: ingest.Source{Page: 1}},
			{Text: "第一页续段", Source: ingest.Source{Page: 1}}, {Text: "派生文本二", Source: ingest.Source{Page: 2}}}
	})}
	run := func(id string) {
		t.Helper()
		if err := worker.Handle(ctx, asynq.NewTask(governance.DocumentTask, []byte(`{"attempt_id":"`+id+`"}`))); err != nil {
			t.Fatal(err)
		}
	}
	attempt := getAttempt(vID)
	run(attempt)
	run(attempt)
	if parsings != 1 {
		t.Fatal("已完成任务被重复执行")
	}
	expect(t, call(h, "GET", kb+"/documents?processing_status=completed&format=pdf&q=%E5%88%B6&page_size=1", "", &viewer, ""), 200, docID)
	expect(t, call(h, "GET", kb+"/documents/"+docID, "", &viewer, ""), 200, `"current_version":null`)
	expect(t, call(h, "GET", kb+"/documents/"+docID+"/versions", "", &viewer, ""), 200, vID)
	expect(t, call(h, "GET", vPath+"/attempts", "", &viewer, ""), 200, attempt)
	w = call(h, "GET", vPath+"/ir?limit=1", "", &viewer, "")
	expect(t, w, 200, `"next_from":1`)
	if strings.Contains(w.Body.String(), original) {
		t.Fatal("预览返回了原件")
	}
	expect(t, call(h, "GET", vPath+"/ir?from=2", "", &viewer, ""), 200, `"page":2`)
	w = call(h, "GET", vPath+"/chunks?page_size=1", "", &viewer, "")
	expect(t, w, 200, `"next_cursor":"1"`)
	expect(t, w, 200, `"block_range":[1,2]`)
	var indexText string
	var spanCount int
	if err := db.WithContext(ctx).Raw(`SELECT index_text,jsonb_array_length(source_spans) FROM knowledge_document_chunks WHERE version_id=? AND ordinal=1`, vID).Row().Scan(&indexText, &spanCount); err != nil {
		t.Fatal(err)
	}
	if indexText != "派生文本一\n第一页续段" || spanCount != 2 {
		t.Fatalf("切片派生正文和来源未入库: %q / %d", indexText, spanCount)
	}
	grant(viewerID, download)
	w = call(h, "GET", vPath+"/original?disposition=inline", "", &viewer, "")
	expect(t, w, 200, original)
	if !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("原件下载头不安全")
	}
	grant(viewerID, read)
	expect(t, call(h, "GET", vPath+"/original", "", &viewer, ""), 403, "forbidden")
	expect(t, call(h, "GET", vPath+"/ir", "", &viewer, ""), 200, "派生文本")
	grant(viewerID, revoke)
	expect(t, call(h, "GET", vPath+"/ir", "", &viewer, ""), 404, "not_found")

	// 3. 发起人失权时取消排队任务，不读取原件或调用解析器；管理员可创建新尝试。
	w = formalUpload(t, h, kb, &editor, "补充.txt", "补充正文")
	expect(t, w, 202, "")
	decodeResponse(t, w, &result)
	vID = result.Version.ID
	vPath = kb + "/versions/" + vID
	old := getAttempt(vID)
	grant(editorID, revoke)
	run(old)
	if parsings != 1 {
		t.Fatal("失权后仍运行解析器")
	}
	expect(t, call(h, "GET", vPath, "", &owner, ""), 200, "authorization_changed")
	expect(t, call(h, "POST", vPath+"/retry", "", &owner, origin), 202, `"attempt":2`)
	second := getAttempt(vID)
	if second == old {
		t.Fatal("重试复用了旧尝试")
	}
	run(old)
	run(second)
	expect(t, call(h, "GET", vPath, "", &owner, ""), 200, `"processing_status":"completed"`)
}

func formalUpload(t *testing.T, h http.Handler, kb string, s *session, name, text string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	if err := m.WriteField("meta", `{"tags":["合成"]}`); err != nil {
		t.Fatal(err)
	}
	part, err := m.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, text); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", kb+"/documents", &body)
	r.Header.Set("Content-Type", m.FormDataContentType())
	r.Header.Set("Origin", origin)
	r.AddCookie(s.cookie)
	r.Header.Set("X-CSRF-Token", s.csrf)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
