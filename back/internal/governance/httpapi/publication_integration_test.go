package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/governance/pgstore"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/ingest"
	"myai-knowledge/internal/opensearch"
)

type testPublicationIndex struct {
	target string                                                                       // 模拟物理索引身份。
	write  func(governance.DocumentVersion, int64, []governance.PublicationChunk) error // 记录批次并注入错误。
}

type testMetadataProjectionIndex struct {
	target string                                            // 模拟已绑定的 BM25 物理索引身份。
	write  func(governance.DocumentMetadataProjection) error // 检查投影并注入并发状态变化。
}

func (s testMetadataProjectionIndex) Destination() string { return s.target }
func (s testMetadataProjectionIndex) WriteDocumentMetadataProjection(_ context.Context, job governance.DocumentMetadataProjection) error {
	return s.write(job)
}

func (s testPublicationIndex) Destination() string { return s.target }
func (s testPublicationIndex) WritePublication(_ context.Context, v governance.DocumentVersion, seq int64, rows []governance.PublicationChunk) error {
	return s.write(v, seq, rows)
}

type publicationFixture struct {
	ctx    context.Context             // 为隔离测试限定总时长。
	store  pgstore.Store               // 真实 PostgreSQL 适配器。
	svc    *governance.Service         // 正式授权入口。
	docs   *governance.DocumentService // 测试原件和解析接入。
	h      http.Handler                // 已注册正式路由的 Gin 服务。
	logger *slog.Logger                // 测试专用日志接收器。
	space  string                      // 空间 REST 路径。
	owner  session                     // 已完成激活的空间 Owner。
}

func newPublicationFixture(t *testing.T, vaults ...*credentialcrypt.Vault) publicationFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	t.Cleanup(cancel)
	store := pgstore.Store{DB: isolatedDatabase(t, ctx)}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	svc, err := governance.NewServiceWithVectorProfile(store, "", vaults...)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Bootstrap(ctx, "publication@example.test", testPassword); err != nil {
		t.Fatal(err)
	}
	docs := &governance.DocumentService{Auth: svc, Objects: testDocumentObjects{}, MetadataFilteringEnabled: true}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	h := httpserver.New(logger)
	if err := httpapi.Register(h, svc, origin, logger, docs, nil); err != nil {
		t.Fatal(err)
	}
	platform := loginAs(t, h, "publication@example.test")
	space, owner, _ := provisionSpace(t, h, &platform, "publication-owner@example.test")
	return publicationFixture{ctx, store, svc, docs, h, logger, space, owner}
}

func (f publicationFixture) makeKB(t *testing.T, name string, vector bool) string {
	t.Helper()
	base := f.space + "/knowledge-bases"
	w := call(f.h, "POST", base, fmt.Sprintf(`{"name":%q,"visibility":"restricted","channels":{"bm25":true,"vector":false}}`, name), &f.owner, origin)
	expect(t, w, 201, "")
	var k struct {
		ID string `json:"id"`
	} // 新库的 UUID。
	decodeResponse(t, w, &k)
	if vector {
		// 1.1 在无 Embedding/物理索引的隔离 fixture 中模拟已声明但未就绪的双通道 KB。
		f.exec(t, `UPDATE knowledge_bases SET vector=true,vector_profile_hash=repeat('a',64) WHERE id=?`, k.ID)
	}
	return base + "/" + k.ID
}

func (f publicationFixture) prepare(t *testing.T, kb, name string, actor *session, count int) (docID, versionID, attemptID string) {
	t.Helper()
	w := formalUpload(t, f.h, kb, actor, name+".pdf", "测试文件："+name)
	expect(t, w, 202, "")
	var ids struct {
		Document struct {
			ID string `json:"id"`
		} `json:"document"` // 正式文档 UUID。
		Version struct {
			ID string `json:"id"`
		} `json:"version"` // 正式版本 UUID。
	}
	decodeResponse(t, w, &ids)
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_attempts WHERE version_id=?`, ids.Version.ID).Row().Scan(&attemptID); err != nil {
		t.Fatal(err)
	}
	parser := testDocumentParser(func() []ingest.Block {
		blocks := make([]ingest.Block, count)
		for i := range blocks {
			blocks[i] = ingest.Block{Text: "reimbursement fixture", Source: ingest.Source{Page: uint32(i + 1)}}
		}
		return blocks
	})
	wk := governance.DocumentWorker{Service: f.docs, Logger: f.logger, Parser: parser, Chunker: ingest.StructuredChunker{}}
	if err := wk.Handle(f.ctx, publicationTask(governance.DocumentTask, attemptID)); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_publications WHERE attempt_id=? AND seq IS NULL`, attemptID)
	assertCount(t, f.ctx, f.store.DB, count, `SELECT count(*) FROM knowledge_document_chunks WHERE version_id=?`, ids.Version.ID)
	return ids.Document.ID, ids.Version.ID, attemptID
}

func publicationTask(kind, id string) *asynq.Task {
	return asynq.NewTask(kind, []byte(fmt.Sprintf(`{"attempt_id":%q}`, id)))
}

func (f publicationFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if err := f.store.DB.WithContext(f.ctx).Exec(query, args...).Error; err != nil {
		t.Fatal(err)
	}
}

func (f publicationFixture) state(t *testing.T, id, status, code string, seq int, ack int, visible int) {
	t.Helper()
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_publications p JOIN knowledge_bases k ON (k.space_id,k.id)=(p.space_id,p.kb_id)
	    WHERE p.attempt_id=? AND p.status=? AND p.failure_code=? AND COALESCE(p.seq,0)=? AND p.acknowledged_ordinal=? AND k.published_seq=?`, id, status, code, seq, ack, visible)
}

func TestPostgresPublicationRetryAndReadState(t *testing.T) {
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "关键词库", false)
	doc, version, first := f.prepare(t, kb, "多批次", &f.owner, governance.PublicationBatch+1)
	_, _, second := f.prepare(t, kb, "随后发布", &f.owner, 1)
	detail := kb + "/documents/" + doc
	var saved []governance.PublicationChunk
	var calls int
	index := testPublicationIndex{target: "bm25_fixture:uuid1", write: func(v governance.DocumentVersion, seq int64, rows []governance.PublicationChunk) error {
		calls++
		switch calls {
		case 1:
			if seq != 1 || v.ID != version || len(rows) != governance.PublicationBatch {
				t.Fatal("首次预留或批次不符")
			}
			saved = slices.Clone(rows)
			return errors.New("模拟部分 Bulk 写入")
		case 2:
			if seq != 1 || v.ID != version || !reflect.DeepEqual(rows, saved) {
				t.Fatal("重试没有复用首批写入身份和内容")
			}
		case 3:
			if seq != 1 || v.ID != version || len(rows) != 1 || rows[0].Ordinal != governance.PublicationBatch+1 {
				t.Fatal("末批未从检查点继续")
			}
		case 4:
			if seq != 2 || v.ID == version {
				t.Fatal("下一份文档未使用下一发布序号")
			}
		default:
			t.Fatal("重复投递触发额外索引写入")
		}
		return nil
	}}
	var logs bytes.Buffer
	w := governance.PublicationWorker{Auth: f.svc, Index: index, Logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	run := func(id string) {
		t.Helper()
		if err := w.Handle(f.ctx, publicationTask(governance.PublicationTask, id)); err != nil {
			t.Fatal(err)
		}
	}
	// 1. 首批部分失败与重投都不能推进游标；其他任务不能越过预留序号。
	expect(t, call(f.h, "GET", detail, "", &f.owner, ""), 200, `"current_version":null`)
	run(first)
	run(first)
	run(second)
	f.state(t, first, "pending", "index_unconfirmed", 1, 0, 0)
	var requestID string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT request_id FROM knowledge_document_attempts WHERE id=?`, first).Row().Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	if text := logs.String(); !strings.Contains(text, `"request_id":"`+requestID+`"`) || !strings.Contains(text, `"attempt_id":"`+first+`"`) || strings.Contains(text, "模拟部分 Bulk 写入") {
		t.Fatal("发布失败日志缺少关联标识或未脱敏")
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_publications WHERE attempt_id=? AND next_at>now()`, first)
	ids, err := f.store.PendingPublications(f.ctx, index.target, "", "", false, 10)
	if err != nil || len(ids) != 0 {
		t.Fatalf("重试尚未到期或序号已被占用：%v / %v", ids, err)
	}
	expect(t, call(f.h, "GET", kb+"/documents?publish_state=publishing", "", &f.owner, ""), 200, doc)
	expect(t, call(f.h, "GET", kb+"/documents?publish_state=published", "", &f.owner, ""), 200, `"items":[]`)
	// 2. 用同一任务重试。首批刷新后仅增加检查点，末批后才原子可见。
	f.exec(t, `UPDATE knowledge_publications SET next_at=now()-interval '1 second' WHERE attempt_id=?`, first)
	ids, err = f.store.PendingPublications(f.ctx, index.target, "", "", false, 10)
	if err != nil || !slices.Equal(ids, []string{first}) {
		t.Fatalf("到期任务不符：%v / %v", ids, err)
	}
	run(first)
	f.state(t, first, "pending", "", 1, governance.PublicationBatch, 0)
	run(first)
	f.state(t, first, "completed", "", 1, governance.PublicationBatch+1, 1)
	res := call(f.h, "GET", detail, "", &f.owner, "")
	expect(t, res, 200, `"current_version":{"id":"`+version+`"`)
	expect(t, res, 200, `"publish_state":"published"`)
	expect(t, res, 200, `"published_at":"`)
	expect(t, res, 200, `"searchable":false`)
	expect(t, call(f.h, "GET", kb+"/documents?publish_state=published", "", &f.owner, ""), 200, doc)
	expect(t, call(f.h, "GET", kb, "", &f.owner, ""), 200, `"published_seq":1`)
	expect(t, call(f.h, "GET", f.space+"/overview", "", &f.owner, ""), 200, `"published_document_count":1`)
	// 3. 同名目标变化不得接管已有快照；重复成功任务没有第二次副作用。
	w.Index = testPublicationIndex{target: "bm25_fixture:uuid2", write: index.write}
	run(second)
	f.state(t, second, "pending", "target_or_sequence_changed", 0, 0, 1)
	f.exec(t, `UPDATE knowledge_publications SET next_at=now()-interval '1 second' WHERE attempt_id=?`, second)
	w.Index = index
	run(first)
	run(second)
	f.state(t, second, "completed", "", 2, 1, 2)
}

func TestPostgresMetadataProjectionExpiredLeaseCannotMarkSynced(t *testing.T) {
	// 1. 准备已发布文档及过滤 Schema，确保 PATCH 会登记真实 PostgreSQL 投影任务。
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "元数据租约库", false)
	schema := call(f.h, "PUT", kb+"/metadata-fields", `{"expected_schema_version":1,"fields":[{"key":"department","label":"部门","type":"keyword","required":false,"filterable":true}]}`, &f.owner, origin)
	expect(t, schema, 200, `"version":2`)
	documentID, _, attemptID := f.prepare(t, kb, "元数据租约", &f.owner, 1)
	publisher := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{
		target: "bm25_fixture:uuid1", write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil },
	}}
	if err := publisher.Handle(f.ctx, publicationTask(governance.PublicationTask, attemptID)); err != nil {
		t.Fatalf("文档初次发布失败：%v", err)
	}
	patch := call(f.h, "PATCH", kb+"/documents/"+documentID,
		`{"metadata":{"department":"财务"},"expected_metadata_version":1}`, &f.owner, origin)
	expect(t, patch, 200, `"metadata_version":2`)
	var projectionID string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT attempt_id FROM knowledge_document_metadata_projections WHERE document_id=?`, documentID).Row().Scan(&projectionID); err != nil {
		t.Fatal(err)
	}

	// 2. 模拟索引写入期间另一个 Worker 接管租约；旧 Worker 完成时不得确认新租约。
	replacementLease := uuid.NewString()
	index := testMetadataProjectionIndex{target: "bm25_fixture:uuid1", write: func(job governance.DocumentMetadataProjection) error {
		if job.MetadataVersion != 2 || job.MetadataSchemaVersion != 2 || len(job.Chunks) != 1 {
			t.Fatalf("投影未绑定当前元数据快照：version=%d schema=%d chunks=%d", job.MetadataVersion, job.MetadataSchemaVersion, len(job.Chunks))
		}
		return f.store.DB.WithContext(f.ctx).Exec(`UPDATE knowledge_document_metadata_projections SET lease_id=?,lease_until=now()+interval '5 minutes' WHERE attempt_id=?`, replacementLease, job.ID).Error
	}}
	worker := governance.DocumentMetadataProjectionWorker{Auth: f.svc, Index: index, Logger: f.logger}
	task := asynq.NewTask(governance.DocumentMetadataProjectionTask, []byte(fmt.Sprintf(`{"attempt_id":%q}`, projectionID)))
	if err := worker.Handle(f.ctx, task); err != nil {
		t.Fatalf("过期租约处理应无副作用地结束：%v", err)
	}

	// 3. 数据库状态必须保持待同步，并保留新 Worker 的租约供其继续收敛。
	var metadataSync, savedLease string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT d.metadata_sync,p.lease_id::text FROM knowledge_documents d
	    JOIN knowledge_document_metadata_projections p ON p.document_id=d.id WHERE d.id=?`, documentID).Row().Scan(&metadataSync, &savedLease); err != nil {
		t.Fatal(err)
	}
	if metadataSync != "pending" || savedLease != replacementLease {
		t.Fatalf("过期租约错误地完成了投影：metadata_sync=%s lease=%s", metadataSync, savedLease)
	}
}

func TestPostgresPublicationLeaseAndAuthorization(t *testing.T) {
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "受限关键词库", false)
	editor, id := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "publication-editor@example.test", "editor").URL, "editor")
	grant := func(access bool) {
		t.Helper()
		expect(t, call(f.h, "PUT", kb+"/access-grants/"+id, fmt.Sprintf(`{"content_access":%t,"download_original":false}`, access), &f.owner, origin), 200, "")
	}
	grant(true)
	_, _, first := f.prepare(t, kb, "撤权与租约", &editor, 1)
	_, _, second := f.prepare(t, kb, "后续文档", &f.owner, 1)
	dual := f.makeKB(t, "双通道库", true)
	_, _, dualID := f.prepare(t, dual, "未就绪", &f.owner, 1)
	var writes int
	var w governance.PublicationWorker
	run := func(id string) {
		t.Helper()
		if err := w.Handle(f.ctx, publicationTask(governance.PublicationTask, id)); err != nil {
			t.Fatal(err)
		}
	}
	w = governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{target: "bm25_fixture:uuid1", write: func(_ governance.DocumentVersion, _ int64, _ []governance.PublicationChunk) error {
		writes++
		switch writes {
		case 1:
			// 同一任务与同库其他任务在写索引期间均不可领；可开启另一短事务，证明未持有治理锁。
			run(first)
			run(second)
			f.exec(t, `UPDATE knowledge_publications SET lease_until=now()-interval '1 second' WHERE attempt_id=?`, first)
		case 2:
			grant(false)
		default:
			t.Fatal("不可发布的任务触发了索引调用")
		}
		return nil
	}}}
	run(dualID)
	f.state(t, dualID, "pending", "channels_not_ready", 0, 0, 0)
	run(first)
	f.state(t, first, "pending", "", 1, 0, 0)
	run(first)
	f.state(t, first, "blocked", "authorization_or_resource_changed", 1, 0, 0)
	run(second)
	f.state(t, second, "pending", "", 0, 0, 0)
	if writes != 2 {
		t.Fatalf("发布适配器调用次数不符：%d", writes)
	}
}

// TestPublicationLive 用真实队列和 OpenSearch 验证首版发布，标准分词不用于中文质量评测。
func TestPublicationLive(t *testing.T) {
	endpoint, redis := os.Getenv("KNOWLEDGE_TEST_OPENSEARCH_URL"), os.Getenv("KNOWLEDGE_TEST_REDIS_ADDR")
	if endpoint == "" || redis == "" {
		t.Skip("需要隔离 OpenSearch 和 Redis 测试实例")
	}
	f := newPublicationFixture(t)
	name := "bm25_chunks_smoke_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	alias := name + "_alias"
	cfg := opensearch.Config{Endpoint: endpoint, Index: name, Username: os.Getenv("KNOWLEDGE_TEST_OPENSEARCH_USER"), Password: os.Getenv("KNOWLEDGE_TEST_OPENSEARCH_PASSWORD")}
	b, err := opensearch.NewBM25(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// 1. 创建随机命名的独立物理索引和别名，由测试负责清理。
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request := func(ctx context.Context, method, path, body string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(endpoint, "/")+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Username != "" {
			req.SetBasicAuth(cfg.Username, cfg.Password)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal("隔离 OpenSearch 请求失败")
		}
		defer res.Body.Close()
		return res.StatusCode
	}
	if err := b.CreateIndex(f.ctx); err != nil {
		t.Fatalf("按正式映射创建隔离索引失败：%v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if status := request(ctx, "DELETE", "/"+name, ""); status != 200 {
			t.Errorf("清理隔离索引失败：%d", status)
		}
	})
	if status := request(f.ctx, "PUT", "/"+name+"/_alias/"+alias, "{}"); status != 200 {
		t.Fatalf("创建隔离索引别名失败：%d", status)
	}
	publisher, err := b.BindPublisher(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	aliasConfig := cfg
	aliasConfig.Index = alias
	aliasAdapter, err := opensearch.NewBM25(aliasConfig)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := aliasAdapter.BindPublisher(f.ctx); err == nil {
		t.Fatal("发布目标接受了别名")
	}
	f.docs.RestoreTarget = publisher.Destination()

	// 2. 上传走正式 REST 和解析提交；真实 Redis 只投递尝试 ID。
	kb := f.makeKB(t, "真实发布联调", false)
	expect(t, call(f.h, "PUT", kb+"/metadata-fields",
		`{"expected_schema_version":1,"fields":[{"key":"department","label":"部门","type":"keyword","required":false,"filterable":true}]}`,
		&f.owner, origin), 200, `"version":2`)
	doc, version, id := f.prepare(t, kb, "真实索引", &f.owner, 2)
	queueConfig := asynq.RedisClientOpt{Addr: redis}
	queue := asynq.NewClient(queueConfig)
	defer queue.Close()
	worker := governance.PublicationWorker{Auth: f.svc, Index: publisher, Logger: f.logger}
	server := asynq.NewServer(queueConfig, asynq.Config{Concurrency: 1, Queues: map[string]int{governance.PublicationQueue: 1}, TaskCheckInterval: 100 * time.Millisecond})
	mux := asynq.NewServeMux()
	handled := make(chan error, 1)
	mux.HandleFunc(governance.PublicationTask, func(ctx context.Context, task *asynq.Task) error {
		var err error
		if string(task.Payload()) != string(publicationTask(governance.PublicationTask, id).Payload()) {
			err = errors.New("正式发布队列载荷不是唯一尝试标识")
		} else {
			err = worker.Handle(ctx, task)
		}
		select {
		case handled <- err:
		default:
		}
		return err
	})
	if err := server.Start(mux); err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown()
	dispatchCtx, stop := context.WithCancel(f.ctx)
	dispatched := make(chan struct{})
	go func() {
		defer close(dispatched)
		worker.Dispatch(dispatchCtx, f.store, queue)
	}()
	defer func() { stop(); <-dispatched }()
	select {
	case err := <-handled:
		if err != nil {
			t.Fatal(err)
		}
	case <-f.ctx.Done():
		t.Fatal("未收到真实 Redis 发布任务")
	}
	f.state(t, id, "completed", "", 1, 2, 1)
	var scope governance.DocumentScope
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT space_id,kb_id FROM knowledge_document_versions WHERE id=?`, version).Row().Scan(&scope.Space, &scope.KB); err != nil {
		t.Fatal(err)
	}
	hits, err := b.Search(f.ctx, opensearch.Query{SpaceID: scope.Space, KBID: scope.KB, Seq: 1, Text: "reimbursement", Limit: 5})
	if err != nil || len(hits) != 2 {
		t.Fatalf("发布后未立即读到切片：%v %v", hits, err)
	}
	// 2.1 正式 REST 检索只从 PostgreSQL 返回正文和来源。
	h := f.searchRouter(t, publisher)
	res := call(h, "POST", f.space+"/search", searchBody(kb), &f.owner, origin)
	expect(t, res, 200, `"returned":2`)
	expect(t, res, 200, `"text":"reimbursement fixture"`)
	// 2.2 只改元数据并消费持久化投影任务，验证真实 BM25 过滤变化且原版本仍可召回。
	path := kb + "/documents/" + doc
	expect(t, call(h, "PATCH", path, `{"metadata":{"department":"财务"},"expected_metadata_version":1}`, &f.owner, origin),
		200, `"metadata_version":2`)
	var metadataJob string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT attempt_id FROM knowledge_document_metadata_projections WHERE document_id=?`, doc).Row().Scan(&metadataJob); err != nil {
		t.Fatal(err)
	}
	metadataWorker := governance.DocumentMetadataProjectionWorker{Auth: f.svc, Logger: f.logger, Index: publisher}
	if err := metadataWorker.Handle(f.ctx, publicationTask(governance.DocumentMetadataProjectionTask, metadataJob)); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_documents WHERE id=? AND metadata_sync='synced'`, doc)
	filtered := strings.TrimSuffix(searchBody(kb), "}") + `,"filters":{"metadata":[{"key":"department","op":"eq","value":"财务"}]}}`
	res = call(h, "POST", f.space+"/search", filtered, &f.owner, origin)
	expect(t, res, 200, `"returned":2`)
	expect(t, res, 200, `"version_id":"`+version+`"`)
	expect(t, call(h, "POST", f.space+"/search", strings.Replace(filtered, "财务", "研发", 1), &f.owner, origin), 200, `"hits":[]`)

	// 2.3 在同一隔离物理索引测试多库快照：另一个库的高序号不得提前暴露本库投影。
	secondKB, later, future := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if err := b.BulkIndex(f.ctx, []opensearch.Projection{
		{ID: later, SpaceID: scope.Space, KBID: secondKB, VersionID: uuid.NewString(), Text: "reimbursement fixture", VisibleFrom: 2},
		{ID: future, SpaceID: scope.Space, KBID: scope.KB, VersionID: uuid.NewString(), Text: "reimbursement fixture", VisibleFrom: 2},
	}); err != nil {
		t.Fatal(err)
	}
	multi, err := publisher.Recall(f.ctx, scope.Space, map[string]int64{scope.KB: 1, secondKB: 2}, nil, "reimbursement", 5)
	if err != nil || len(multi) != 3 || !slices.ContainsFunc(multi, func(x governance.SearchCandidate) bool { return x.ID == later }) ||
		slices.ContainsFunc(multi, func(x governance.SearchCandidate) bool { return x.ID == future }) {
		t.Fatalf("多库召回未使用独立发布序号：%v / %v", multi, err)
	}
	// 2.4 真实换版分两阶段刷新；切换前只召回旧版，切换后旧版连 Top-K 都不占用。
	stop()
	<-dispatched
	replacement, attempt := f.queueReplacement(t, path, "真实换版原件")
	f.parseReplacement(t, attempt, "updated reimbursement guidance")
	task := publicationTask(governance.PublicationTask, attempt)
	if err := worker.Handle(f.ctx, task); err != nil {
		t.Fatal(err)
	}
	expect(t, call(h, "POST", f.space+"/search", searchBody(kb), &f.owner, origin), 200, `"returned":2`)
	if err := worker.Handle(f.ctx, task); err != nil {
		t.Fatal(err)
	}
	res = call(h, "POST", f.space+"/search", searchBody(kb), &f.owner, origin)
	expect(t, res, 200, `"version_id":"`+replacement+`"`)
	// 2.5 旧发布消息不能用低写版本盖掉已关闭的旧版区间。
	var oldChunk string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_chunks WHERE version_id=? AND ordinal=1`, version).Row().Scan(&oldChunk); err != nil {
		t.Fatal(err)
	}
	if err := publisher.WritePublication(f.ctx, governance.DocumentVersion{Scope: scope, ID: version, WriteEpoch: (1 << 32) + 1}, 1, []governance.PublicationChunk{{ID: oldChunk, Ordinal: 1, Text: "reimbursement fixture"}}); err == nil {
		t.Fatal("迟到的旧写入覆盖了关闭区间")
	}
	after, err := publisher.Recall(f.ctx, scope.Space, map[string]int64{scope.KB: 2}, nil, "reimbursement", 10)
	if err != nil || len(after) != 2 || slices.ContainsFunc(after, func(x governance.SearchCandidate) bool { return x.ID == oldChunk }) {
		t.Fatalf("关闭后的历史版本仍占候选：%v %v", after, err)
	}
	// 2.6 未清理索引即撤下，召回与权威回查都应排除该版本。
	expect(t, call(h, "POST", path+"/withdraw", `{"reason":"隔离测试撤下"}`, &f.owner, origin), 200, `"publish_state":"withdrawn"`)
	res = call(h, "POST", f.space+"/search", searchBody(kb), &f.owner, origin)
	expect(t, res, 200, `"hits":[]`)
	expect(t, res, 200, `"bm25":1`)
	// 2.7 恢复必须等待清理完成，清理写入去除正文并挡住迟到的发布。
	var cleanupID, restoreID, replacementChunk string
	for _, row := range []struct {
		query string  // 从隔离 PostgreSQL 读取权威任务或切片 UUID。
		arg   string  // 查询限定的版本或文档。
		out   *string // 查询结果接收字段。
	}{
		{`SELECT attempt_id FROM knowledge_withdrawal_cleanup WHERE document_id=?`, doc, &cleanupID},
		{`SELECT id FROM knowledge_document_chunks WHERE version_id=?`, replacement, &replacementChunk},
	} {
		if err := f.store.DB.WithContext(f.ctx).Raw(row.query, row.arg).Row().Scan(row.out); err != nil {
			t.Fatal(err)
		}
	}
	expect(t, call(h, "POST", path+"/restore", "", &f.owner, origin), 202, `"restore_state":"pending"`)
	expect(t, call(h, "POST", path+"/restore", "", &f.owner, origin), 202, `"searchable":false`)
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT restore_attempt_id FROM knowledge_documents WHERE id=?`, doc).Row().Scan(&restoreID); err != nil {
		t.Fatal(err)
	}
	restore := publicationTask(governance.PublicationTask, restoreID)
	if err := worker.Handle(f.ctx, restore); err != nil {
		t.Fatal(err)
	}
	f.state(t, restoreID, "pending", "", 0, 0, 2)
	cleanup := governance.WithdrawalCleanupWorker{Auth: f.svc, Index: publisher, Logger: f.logger}
	cleanupTask := publicationTask(governance.WithdrawalCleanupTask, cleanupID)
	if err := cleanup.Handle(f.ctx, cleanupTask); err != nil {
		t.Fatal(err)
	}
	var cleanupEpoch, oldEpoch int64
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT c.write_epoch,p.write_epoch FROM knowledge_withdrawal_cleanup c JOIN knowledge_publications p ON p.attempt_id=? WHERE c.attempt_id=? AND c.done`, attempt, cleanupID).Row().Scan(&cleanupEpoch, &oldEpoch); err != nil {
		t.Fatal(err)
	}
	if err := publisher.WritePublication(f.ctx, governance.DocumentVersion{Scope: scope, ID: replacement, WriteEpoch: oldEpoch}, 2,
		[]governance.PublicationChunk{{ID: replacementChunk, Ordinal: 1, Text: "迟到写回的正文"}}); err == nil {
		t.Fatal("旧发布写入覆盖了撤下屏障")
	}
	req, err := http.NewRequestWithContext(f.ctx, "GET", endpoint+"/"+name+"/_source/"+replacementChunk, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Username != "" {
		req.SetBasicAuth(cfg.Username, cfg.Password)
	}
	source, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(source.Body)
	source.Body.Close()
	if err != nil || source.StatusCode != 200 || bytes.Contains(data, []byte(`"text"`)) || bytes.Contains(data, []byte(`"visible_from"`)) {
		t.Fatal("撤下屏障未移除正文与可见区间")
	}
	// 2.8 恢复沿用原版本和片段，旧清理不能覆盖新写版本。
	if err := worker.Handle(f.ctx, restore); err != nil {
		t.Fatal(err)
	}
	f.state(t, restoreID, "completed", "", 3, 1, 3)
	if err := publisher.CleanWithdrawal(f.ctx, governance.WithdrawalCleanup{Scope: scope, Target: publisher.Destination(), Epoch: cleanupEpoch},
		[]governance.CleanupChunk{{ID: replacementChunk, Version: replacement}}); err == nil {
		t.Fatal("旧清理覆盖了已恢复投影")
	}
	expect(t, call(h, "GET", path, "", &f.owner, ""), 200, `"withdrawn":null`)
	res = call(h, "POST", f.space+"/search", searchBody(kb), &f.owner, origin)
	expect(t, res, 200, `"chunk_id":"`+replacementChunk+`"`)
	expect(t, res, 200, `"version_id":"`+replacement+`"`)

	// 3. 仅在随机测试索引上模拟误重建；旧身份不能向新物理索引写入。
	if status := request(f.ctx, "DELETE", "/"+name, ""); status != 200 {
		t.Fatalf("删除隔离索引失败：%d", status)
	}
	if err := b.CreateIndex(f.ctx); err != nil {
		t.Fatalf("重建隔离索引失败：%v", err)
	}
	v := governance.DocumentVersion{Scope: scope, ID: version, WriteEpoch: 1 << 48}
	if err := publisher.WritePublication(f.ctx, v, 1, []governance.PublicationChunk{{ID: uuid.NewString(), Ordinal: 1, Text: "reimbursement fixture"}}); err == nil {
		t.Fatal("旧发布器写入了同名新索引")
	}
	hits, err = b.Search(f.ctx, opensearch.Query{SpaceID: scope.Space, KBID: scope.KB, Seq: 1, Text: "reimbursement", Limit: 5})
	if err != nil || len(hits) != 0 {
		t.Fatalf("同名新索引被污染：%v %v", hits, err)
	}
	expect(t, call(h, "POST", f.space+"/search", searchBody(kb), &f.owner, origin), 503, "search_unavailable")
}
