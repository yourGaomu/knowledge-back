package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/pgstore"
	"myai-knowledge/internal/ingest"
)

type testCleanupIndex struct {
	target string // 隔离索引身份。
}

func TestPostgresDocumentDeleteHidesDocumentAndRetainsOriginal(t *testing.T) {
	// 1. 在受限库登记待解析文档，分别验证角色与知识库内容授权。
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "逻辑删除", false)
	editor, editorID := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "delete-editor@example.test", "editor").URL, "editor")
	viewer, viewerID := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "delete-viewer@example.test", "viewer").URL, "viewer")
	admin, adminID := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "delete-admin@example.test", "admin").URL, "admin")
	const readAccess = `{"content_access":true,"download_original":false}`
	for _, memberID := range []string{editorID, viewerID} {
		expect(t, call(f.h, http.MethodPut, kb+"/access-grants/"+memberID, readAccess, &f.owner, origin), http.StatusOK, "")
	}
	created := formalUpload(t, f.h, kb, &f.owner, "待删除.txt", "待删除原件")
	expect(t, created, http.StatusAccepted, `"processing_status":"queued"`)
	var result struct {
		Document struct {
			ID string `json:"id"` // 待删除逻辑文档 UUID。
		} `json:"document"`
	}
	decodeResponse(t, created, &result)
	path := kb + "/documents/" + result.Document.ID
	expect(t, call(f.h, http.MethodDelete, path, "", &editor, origin), http.StatusForbidden, "forbidden")
	expect(t, call(f.h, http.MethodDelete, path, "", &viewer, origin), http.StatusForbidden, "forbidden")
	expect(t, call(f.h, http.MethodDelete, path, "", &admin, origin), http.StatusNotFound, "not_found")
	expect(t, call(f.h, http.MethodPut, kb+"/access-grants/"+adminID, readAccess, &f.owner, origin), http.StatusOK, "")

	// 2. 已授权的 Admin 删除后，文档和在途解析一并退出业务视图。
	deleted := call(f.h, http.MethodDelete, path, "", &admin, origin)
	expect(t, deleted, http.StatusAccepted, result.Document.ID)
	expect(t, call(f.h, http.MethodGet, path, "", &f.owner, ""), http.StatusNotFound, "not_found")
	expect(t, call(f.h, http.MethodGet, kb+"/documents", "", &f.owner, ""), http.StatusOK, `"items":[]`)

	// 3. 保留原件与历史审计，未到保留期限的任务既不会投递，也不能通过旧队列载荷领取。
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_documents WHERE id=? AND deleted_at IS NOT NULL`, result.Document.ID)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_versions WHERE document_id=? AND status='cancelled' AND dedup_released`, result.Document.ID)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE action='doc.delete' AND target_id=?`, result.Document.ID)
	var taskID string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT task_id FROM knowledge_document_deletion_tasks WHERE document_id=? AND purge_after IS NULL AND NOT done`, result.Document.ID).Row().Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	pending, err := f.store.PendingDocumentDeletions(f.ctx, 10)
	if err != nil || len(pending) != 0 {
		t.Fatalf("待保留的原件进入清理队列：%v / %v", pending, err)
	}
	worker := governance.DocumentDeletionWorker{Auth: f.svc, Objects: f.docs.Objects, Logger: f.logger}
	if err := worker.Handle(f.ctx, publicationTask(governance.DocumentDeletionTask, taskID)); err != nil {
		t.Fatal(err)
	}
	if len(f.docs.Objects.(testDocumentObjects)) != 1 {
		t.Fatal("逻辑删除后原件未保留")
	}
}

func TestPostgresDocumentDeleteCapturesUncommittedPublicationTarget(t *testing.T) {
	// 1. 首次发布写入索引时按 Owner 身份删除，让事务先锁定并保留未提交目标。
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "首发期间删除", false)
	docID, _, attemptID := f.prepare(t, kb, "未完成首发文档", &f.owner, 1)
	const target = "bm25_delete:fixture"
	publisher := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{
		target: target,
		write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error {
			expect(t, call(f.h, http.MethodDelete, kb+"/documents/"+docID, "", &f.owner, origin), http.StatusAccepted, "")
			return nil
		},
	}}
	if err := publisher.Handle(f.ctx, publicationTask(governance.PublicationTask, attemptID)); err != nil {
		t.Fatal(err)
	}
	f.state(t, attemptID, "blocked", "document_withdrawn", 0, 0, 0)

	// 2. 清理 Worker 无需等待知识库首次发布，即可为残留切片写入清理屏障。
	var cleanupID string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT attempt_id FROM knowledge_withdrawal_cleanup WHERE document_id=? AND target=?`, docID, target).Row().Scan(&cleanupID); err != nil {
		t.Fatal(err)
	}
	clean := governance.WithdrawalCleanupWorker{Auth: f.svc, Logger: f.logger, Index: testCleanupIndex{target: target}}
	if err := clean.Handle(f.ctx, publicationTask(governance.WithdrawalCleanupTask, cleanupID)); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_withdrawal_cleanup WHERE attempt_id=? AND done AND cursor_id IS NOT NULL`, cleanupID)
}

func (s testCleanupIndex) Destination() string { return s.target }
func (s testCleanupIndex) CleanWithdrawal(context.Context, governance.WithdrawalCleanup, []governance.CleanupChunk) error {
	return nil
}

func TestPostgresRestoreAbortReleasesReservation(t *testing.T) {
	f := newPublicationFixture(t)
	const target = "bm25_restore:fixture"
	f.docs.RestoreTarget = target
	kb := f.makeKB(t, "受控恢复", false)
	doc, version, first := f.prepare(t, kb, "恢复原件", &f.owner, 1)
	_, _, other := f.prepare(t, kb, "同库后续文档", &f.owner, 1)
	path := kb + "/documents/" + doc
	admin, adminID := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "restore-admin@example.test", "admin").URL, "admin")
	expect(t, call(f.h, "PUT", kb+"/access-grants/"+adminID, `{"content_access":true,"download_original":false}`, &f.owner, origin), 200, "")
	var onWrite func()
	pub := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{target: target, write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error {
		if onWrite != nil {
			onWrite()
		}
		return nil
	}}}
	clean := governance.WithdrawalCleanupWorker{Auth: f.svc, Logger: f.logger, Index: testCleanupIndex{target: target}}
	id := func(query string, value string) (out string) {
		t.Helper()
		if err := f.store.DB.WithContext(f.ctx).Raw(query, value).Row().Scan(&out); err != nil {
			t.Fatal(err)
		}
		return
	}
	cleanup := func() string {
		t.Helper()
		cid := id(`SELECT attempt_id FROM knowledge_withdrawal_cleanup WHERE document_id=?`, doc)
		if err := clean.Handle(f.ctx, publicationTask(governance.WithdrawalCleanupTask, cid)); err != nil {
			t.Fatal(err)
		}
		return cid
	}
	run := func(a string) {
		t.Helper()
		if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, a)); err != nil {
			t.Fatal(err)
		}
	}
	restore := func(s *session) string {
		t.Helper()
		expect(t, call(f.h, "POST", path+"/restore", "", s, origin), 202, `"restore_state":"pending"`)
		return id(`SELECT restore_attempt_id FROM knowledge_documents WHERE id=?`, doc)
	}
	run(first)
	// 1. 恢复期间禁止重新提交同一哈希；原件和版本保持原样。
	expect(t, call(f.h, "POST", path+"/withdraw", `{"reason":"暂时撤回"}`, &f.owner, origin), 200, "")
	initialCleanup := cleanup()
	a := restore(&admin)
	expect(t, formalUpload(t, f.h, kb, &f.owner, "重复.txt", "测试文件：恢复原件"), 409, "duplicate_document")
	// 2. 在索引调用中将 Admin 降为 Editor；确认恢复中止、重建清理且释放占用的库序号。
	onWrite = func() {
		expect(t, call(f.h, "PATCH", f.space+"/members/"+adminID, `{"role":"editor"}`, &f.owner, origin), 200, `"role":"editor"`)
	}
	run(a)
	onWrite = nil
	f.state(t, a, "blocked", "authorization_or_resource_changed", 0, 0, 1)
	expect(t, call(f.h, "GET", path, "", &f.owner, ""), 200, `"restore_state":"blocked"`)
	expect(t, call(f.h, "POST", path+"/restore", "", &admin, origin), 403, "forbidden")
	if cid := cleanup(); cid == initialCleanup {
		t.Fatal("部分恢复未被新的清理代次接管")
	}
	run(other)
	f.state(t, other, "completed", "", 2, 1, 2)
	// 3. 恢复写入期间再次撤下，同一尝试的迟到确认不能提交。
	b := restore(&f.owner)
	onWrite = func() {
		expect(t, call(f.h, "POST", path+"/withdraw", `{"reason":"再次紧急撤回"}`, &f.owner, origin), 200, "再次紧急撤回")
	}
	run(b)
	onWrite = nil
	f.state(t, b, "blocked", "document_withdrawn", 0, 0, 2)
	run(b)
	// 4. 若撤下后另一条文档已占用原哈希，不允许恢复出第二条有效文档。
	expect(t, formalUpload(t, f.h, kb, &f.owner, "相同原件.txt", "测试文件：恢复原件"), 202, "")
	expect(t, call(f.h, "POST", path+"/restore", "", &f.owner, origin), 409, "duplicate_document")
	expect(t, call(f.h, "GET", kb+"/versions/"+version+"/original", "", &f.owner, ""), 200, "测试文件：恢复原件")
}

func TestPostgresDocumentLifecycleMigrationRetainsPublishedVersion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db := isolatedDatabase(t, ctx)
	store := pgstore.Store{DB: db}
	actor, space, kb, doc, version, attempt := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	withdrawn, last, inFlight, oldAttempt := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	// 1. 用真实的 001–006 文件建立已发布首版的升级前状态。
	if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`CREATE TABLE knowledge_governance_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`).Error; err != nil {
			return err
		}
		for _, name := range []string{"001_governance.sql", "002_member_governance.sql", "003_knowledge_base_access.sql", "004_documents.sql", "005_document_structure.sql", "006_publications.sql"} {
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
		for _, row := range []struct {
			query string // 迁移前结构对应的参数化写入。
			args  []any  // 对应的合成标识。
		}{
			{`INSERT INTO knowledge_accounts VALUES(?,'migration@example.test','合成账号','unused','active','platform_admin',now())`, []any{actor}},
			{`INSERT INTO knowledge_spaces VALUES(?,'合成空间','','pending_owner',now(),now())`, []any{space}},
			{`INSERT INTO knowledge_bases VALUES(?,?,'合成库','','[]',?,'active','space_members',true,false,false,now(),now(),1,'bm25_upgrade:fixture')`, []any{space, kb, actor}},
			{`INSERT INTO knowledge_documents VALUES(?,?,?,'已发布手册','[]',?,now(),now())`, []any{doc, space, kb, actor}},
			{`INSERT INTO knowledge_document_versions VALUES(?,?,?,?,1,'手册.md',repeat('a',64),1,now(),?,'completed',1,1,'',1)`, []any{version, space, kb, doc, actor}},
			{`INSERT INTO knowledge_document_attempts(id,version_id,number,actor_id,request_id,trigger,status,created_at) VALUES(?,?,1,?,?,'upload','completed',now())`, []any{attempt, version, actor, uuid.NewString()}},
			{`INSERT INTO knowledge_publications(attempt_id,space_id,kb_id,seq,target,status,acknowledged_ordinal,next_at,published_at) VALUES(?,?,?,1,'bm25_upgrade:fixture','completed',1,now(),now())`, []any{attempt, space, kb}},
		} {
			if err := tx.Exec(row.query, row.args...).Error; err != nil {
				return err
			}
		}
		// 2. 使用 007 的真实结构构造带旧解析租约的撤下记录。
		const lifecycle = "007_document_lifecycle.sql"
		migration, err := os.ReadFile("../pgstore/migrations/" + lifecycle)
		if err != nil {
			return err
		}
		if err := tx.Exec(string(migration)).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO knowledge_governance_migrations(version) VALUES(?)`, lifecycle).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO knowledge_documents(id,space_id,kb_id,title,tags,created_by,created_at,updated_at,withdrawn_at,withdrawn_by,withdrawal_reason)
		    VALUES(?,?,?,'已撤下手册','[]',?,now(),now(),now(),?,'合成撤下')`, withdrawn, space, kb, actor, actor).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO knowledge_document_versions(id,space_id,kb_id,document_id,number,filename,sha256,size_bytes,created_at,created_by,status,attempt,chunk_count,published_seq,dedup_released)
		    VALUES(?,?,?,?,1,'旧版.md',repeat('b',64),1,now(),?,'completed',1,1,1,true),
		          (?,?,?,?,2,'新版.md',repeat('c',64),1,now(),?,'processing',1,0,NULL,true)`, last, space, kb, withdrawn, actor, inFlight, space, kb, withdrawn, actor).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO knowledge_document_attempts(id,version_id,number,actor_id,request_id,trigger,status,created_at,lease_id,lease_until)
		    VALUES(?,?,1,?,?,'upload','processing',now(),?,now()+interval '1 minute')`, oldAttempt, inFlight, actor, uuid.NewString(), uuid.NewString()).Error; err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// 3. 先停在真实 008，确认历史撤下修复在 009 之前已经提交。
	if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		const name = "008_document_restore.sql"
		sql, err := os.ReadFile("../pgstore/migrations/" + name)
		if err != nil {
			return err
		}
		if err := tx.Exec(string(sql)).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO knowledge_governance_migrations(version) VALUES(?)`, name).Error
	}); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, db, 8, `SELECT count(*) FROM knowledge_governance_migrations`)
	// 4. 升级到 009 保留既有发布及撤下记录；旧版仍指向自身原件。
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.ReadKB(ctx, func(tx governance.KBReader) error {
		d, err := tx.Document(ctx, governance.DocumentScope{Space: space, KB: kb}, doc)
		if err != nil {
			return err
		}
		if d.Current == nil || d.Current.ID != version || d.Latest.ID != version || d.Current.PublishedSeq != 1 || d.Current.PublishedAt == nil || d.SearchTarget != "bm25_upgrade:fixture" || d.Withdrawal != nil {
			t.Fatalf("升级丢失已发布首版状态：%+v", d)
		}
		if d.Current.OriginalID != "" || d.Current.ObjectKey() != "knowledge/"+space+"/"+kb+"/"+doc+"/"+version+"/original" {
			t.Fatal("升级改变了旧版本的原件路径")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM knowledge_publications WHERE attempt_id=? AND closed_ordinal=0 AND acknowledged_ordinal=1 AND status='completed'`, attempt)
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM knowledge_withdrawal_cleanup WHERE document_id=? AND target='bm25_upgrade:fixture' AND NOT done`, withdrawn)
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM knowledge_document_metadata_projections p
	    JOIN knowledge_documents d ON d.id=p.document_id WHERE p.document_id=? AND p.target='bm25_upgrade:fixture'
	      AND p.version_id=? AND p.metadata_version=1 AND p.schema_version=1 AND d.metadata_sync='pending'`, doc, version)
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM knowledge_document_attempts WHERE id=? AND status='cancelled' AND lease_id IS NULL AND lease_until IS NULL`, oldAttempt)
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM knowledge_document_versions WHERE id=? AND status='cancelled' AND error_code='document_withdrawn'`, inFlight)
	assertCount(t, ctx, db, governanceMigrationCount, `SELECT count(*) FROM knowledge_governance_migrations`)
	assertCount(t, ctx, db, 1, `SELECT count(*) FROM knowledge_documents WHERE id=? AND source_url IS NULL`, doc)
	assertCount(t, ctx, db, 0, `SELECT count(*) FROM knowledge_batch_item_state`)
}

func uploadReplacement(t *testing.T, h http.Handler, path string, s *session, text string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	p, err := m.CreateFormFile("file", "新版.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(p, text); err != nil {
		t.Fatal(err)
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", path+"/versions", &body)
	r.Header.Set("Content-Type", m.FormDataContentType())
	r.Header.Set("Origin", origin)
	r.Header.Set("X-CSRF-Token", s.csrf)
	r.AddCookie(s.cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func (f publicationFixture) queueReplacement(t *testing.T, path, text string) (version, attempt string) {
	t.Helper()
	w := uploadReplacement(t, f.h, path, &f.owner, text)
	expect(t, w, 202, `"processing_status":"queued"`)
	var out struct {
		ID string `json:"id"` /* 新版 UUID。 */
	}
	decodeResponse(t, w, &out)
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_attempts WHERE version_id=?`, out.ID).Row().Scan(&attempt); err != nil {
		t.Fatal(err)
	}
	return out.ID, attempt
}

func (f publicationFixture) parseReplacement(t *testing.T, id, text string) {
	t.Helper()
	w := governance.DocumentWorker{Service: f.docs, Logger: f.logger, Chunker: ingest.StructuredChunker{}, Parser: testDocumentParser(func() []ingest.Block {
		if text == "" {
			return nil
		}
		return []ingest.Block{{Text: text, Source: ingest.Source{Line: 1}}}
	})}
	if err := w.Handle(f.ctx, publicationTask(governance.DocumentTask, id)); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresDocumentReplacementAndWithdrawal(t *testing.T) {
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "生命周期", false)
	doc, v1, a1 := f.prepare(t, kb, "原版", &f.owner, 1)
	path := kb + "/documents/" + doc
	const target = "bm25_lifecycle:fixture"
	var write func(governance.DocumentVersion, int64, []governance.PublicationChunk) error
	write = func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil }
	worker := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{target: target, write: func(v governance.DocumentVersion, seq int64, rows []governance.PublicationChunk) error {
		return write(v, seq, rows)
	}}}
	run := func(id string) {
		t.Helper()
		if err := worker.Handle(f.ctx, publicationTask(governance.PublicationTask, id)); err != nil {
			t.Fatal(err)
		}
	}
	assertCurrent := func(id string) {
		t.Helper()
		expect(t, call(f.h, "GET", path, "", &f.owner, ""), 200, `"current_version":{"id":"`+id+`"`)
	}
	run(a1)
	// 1. 预处理失败与暂未发布不影响旧版；处理中不能并发开另一个新版。
	failed, af := f.queueReplacement(t, path, "损坏的文件")
	expect(t, uploadReplacement(t, f.h, path, &f.owner, "竞争请求"), 409, "version_state_conflict")
	f.parseReplacement(t, af, "")
	expect(t, call(f.h, "GET", kb+"/versions/"+failed, "", &f.owner, ""), 200, `"processing_status":"failed"`)
	assertCurrent(v1)
	v3, a3 := f.queueReplacement(t, path, "待发布原件")
	f.parseReplacement(t, a3, "新版本正文")
	run(a3)
	assertCurrent(v1)
	// 2. 旧索引关闭失败时不推进 KB 序号；重试复用同一序号。
	write = func(v governance.DocumentVersion, seq int64, _ []governance.PublicationChunk) error {
		if v.ID != v1 || v.PublishedSeq != 1 || seq != 2 {
			t.Fatal("旧版关闭区间不符")
		}
		return errors.New("模拟关闭失败")
	}
	run(a3)
	f.state(t, a3, "pending", "index_unconfirmed", 2, 1, 1)
	assertCurrent(v1)
	write = func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil }
	f.exec(t, `UPDATE knowledge_publications SET next_at=now()-interval '1 second' WHERE attempt_id=?`, a3)
	run(a3)
	assertCurrent(v3)
	expect(t, call(f.h, "GET", kb+"/versions/"+v1, "", &f.owner, ""), 200, `"publish_state":"superseded"`)
	// 3. 在远程索引写入返回前撤下。旧租约不可提交；同库另一个文档可继续发布。
	v4, a4 := f.queueReplacement(t, path, "撤下中的新版原件")
	f.parseReplacement(t, a4, "不应在线可见")
	_, _, other := f.prepare(t, kb, "不应被阻塞", &f.owner, 1)
	editor, user := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "lifecycle-editor@example.test", "editor").URL, "editor")
	expect(t, call(f.h, "PUT", kb+"/access-grants/"+user, `{"content_access":true,"download_original":false}`, &f.owner, origin), 200, "")
	expect(t, call(f.h, "POST", path+"/withdraw", `{"reason":"禁止编辑者撤下"}`, &editor, origin), 403, "forbidden")
	write = func(v governance.DocumentVersion, _ int64, _ []governance.PublicationChunk) error {
		if v.ID != v4 {
			t.Fatal("意外发布版本")
		}
		expect(t, call(f.h, "POST", path+"/withdraw", `{"reason":"紧急撤回制度"}`, &f.owner, origin), 200, `"publish_state":"withdrawn"`)
		return nil
	}
	run(a4)
	f.state(t, a4, "blocked", "document_withdrawn", 0, 0, 2)
	write = func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil }
	run(a4)
	run(other)
	f.state(t, other, "completed", "", 3, 1, 3)
	expect(t, call(f.h, "GET", kb+"/documents?withdrawn=true&publish_state=withdrawn", "", &f.owner, ""), 200, doc)
	expect(t, call(f.h, "GET", path, "", &f.owner, ""), 200, `"searchable":false`)
	expect(t, uploadReplacement(t, f.h, path, &f.owner, "已撤下不能换版"), 409, "version_state_conflict")
	// 4. 撤下释放同库有效哈希，但不删除可授权下载的历史原件。
	expect(t, call(f.h, "GET", kb+"/versions/"+v3+"/original", "", &f.owner, ""), 200, "待发布原件")
	expect(t, formalUpload(t, f.h, kb, &f.owner, "再次提交.txt", "待发布原件"), 202, `"processing_status":"queued"`)
}

func TestPostgresDocumentReplacementArchivesUnpublishedOriginal(t *testing.T) {
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "升级后的普通文档", false)
	doc, v1, a1 := f.prepare(t, kb, "迁移前旧版", &f.owner, 1)
	// 1. 模拟 006 之前完成解析、但没有生成发布账本的旧记录。
	f.exec(t, `DELETE FROM knowledge_publications WHERE attempt_id=?`, a1)
	path := kb + "/documents/" + doc
	v2, a2 := f.queueReplacement(t, path, "全新文件")
	f.parseReplacement(t, a2, "新原件内容")
	worker := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{target: "bm25_upgrade:fixture", write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil }}}
	if err := worker.Handle(f.ctx, publicationTask(governance.PublicationTask, a2)); err != nil {
		t.Fatal(err)
	}
	// 2. 新版提交后，旧原件进入历史且可重新上传，无须伪造已发布序号。
	expect(t, call(f.h, "GET", path, "", &f.owner, ""), 200, `"current_version":{"id":"`+v2+`"`)
	expect(t, call(f.h, "GET", kb+"/versions/"+v1, "", &f.owner, ""), 200, `"publish_state":"superseded"`)
	f.queueReplacement(t, path, "测试文件：迁移前旧版")
}
