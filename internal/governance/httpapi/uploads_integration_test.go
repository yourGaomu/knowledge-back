package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/ingest"
	"myai-knowledge/internal/multipartstore"
	parserv1 "myai-knowledge/parser/v1"
)

type resumedUpload struct {
	ID    string `json:"id"`    // 上传会话 UUID。
	Parts []int  `json:"parts"` // 已接收的分片序号。
}

// TestPostgresResumableUpload 验证正式 REST、数据库迁移和 S3 分片适配器联合行为。
func TestPostgresResumableUpload(t *testing.T) {
	endpoint := os.Getenv("KNOWLEDGE_UPLOAD_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("set KNOWLEDGE_UPLOAD_TEST_S3_ENDPOINT to an isolated S3 endpoint")
	}
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "大文件续传验收", false)
	viewer, _ := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "upload-viewer@example.test", "viewer").URL, "viewer")
	client, err := minio.New(endpoint, &minio.Options{Region: "us-east-1", Creds: credentials.NewStaticV4(
		os.Getenv("KNOWLEDGE_UPLOAD_TEST_S3_ACCESS_KEY"), os.Getenv("KNOWLEDGE_UPLOAD_TEST_S3_SECRET_KEY"), ""),
		BucketLookup: minio.BucketLookupPath})
	if err != nil {
		t.Fatal(err)
	}
	bucket := "upload-fixture-" + uuid.NewString()
	if err := client.MakeBucket(f.ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for obj := range client.ListObjects(ctx, bucket, minio.ListObjectsOptions{Recursive: true}) {
			if obj.Err != nil {
				t.Error(obj.Err)
				break
			}
			if err := client.RemoveObject(ctx, bucket, obj.Key, minio.RemoveObjectOptions{}); err != nil {
				t.Error(err)
			}
		}
		if err := client.RemoveBucket(ctx, bucket); err != nil {
			t.Error(err)
		}
	})
	objects := ingest.S3{Client: client, Bucket: bucket}
	f.docs.Objects, f.docs.Multipart = objects, multipartstore.S3{Client: client, Bucket: bucket}
	router := httpserver.New(f.logger)
	if err := httpapi.Register(router, f.svc, origin, f.logger, f.docs, nil); err != nil {
		t.Fatal(err)
	}
	path := kb + "/upload-sessions"

	// 1. 超过旧上限的合成文件，第一片上传后恢复会话，缺片时禁止登记。
	part := bytes.Repeat([]byte{' '}, governance.UploadPartBytes)
	tail := []byte("large upload fixture")
	digest := func(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
	manifest := governance.UploadManifest{Filename: "large.txt", Size: int64(2*len(part) + len(tail)), Hashes: []string{digest(part), digest(part), digest(tail)}}
	start := func(m governance.UploadManifest, actor *session) *httptest.ResponseRecorder {
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return call(router, http.MethodPost, path, string(data), actor, origin)
	}
	getSession := func(m governance.UploadManifest, actor *session) resumedUpload {
		t.Helper()
		w := start(m, actor)
		expect(t, w, 200, "")
		var out resumedUpload
		decodeResponse(t, w, &out)
		return out
	}
	send := func(id string, number int, data []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, fmt.Sprintf("%s/%s/parts/%d", path, id, number), bytes.NewReader(data))
		r.Header.Set("Origin", origin)
		r.Header.Set("X-CSRF-Token", f.owner.csrf)
		r.Header.Set("Content-Type", "application/octet-stream")
		r.AddCookie(f.owner.cookie)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	complete := func(id, body string) *httptest.ResponseRecorder {
		return call(router, http.MethodPost, path+"/"+id+"/complete", body, &f.owner, origin)
	}
	expect(t, start(manifest, &viewer), 404, "not_found")
	oversized := manifest
	oversized.Size = ingest.DefaultFileBytes + 1
	expect(t, start(oversized, &f.owner), 413, "file_too_large")
	first := getSession(manifest, &f.owner)
	expect(t, send(first.ID, 3, bytes.Repeat([]byte{'x'}, len(tail))), 422, "upload_part_invalid")
	expect(t, send(first.ID, 1, part), 204, "")
	restored := getSession(manifest, &f.owner)
	if restored.ID != first.ID || !slices.Equal(restored.Parts, []int{1}) {
		t.Fatalf("续传进度不符：%+v", restored)
	}
	expect(t, complete(first.ID, "{}"), 409, "upload_parts_missing")
	assertCount(t, f.ctx, f.store.DB, 0, "SELECT count(*) FROM knowledge_documents")

	// 2. 并行补片后只登记一个文档。重复确认返回原版本，后续重新选件记录已合并状态。
	completedParts := make(chan *httptest.ResponseRecorder, 2)
	go func() { completedParts <- send(first.ID, 2, part) }()
	go func() { completedParts <- send(first.ID, 3, tail) }()
	for range 2 {
		expect(t, <-completedParts, 204, "")
	}
	result := complete(first.ID, "{}")
	expect(t, result, 202, "queued")
	var ids struct {
		Document struct {
			ID string `json:"id"`
		} `json:"document"` // 对应的逻辑文档 UUID。
		Version struct {
			ID string `json:"id"`
		} `json:"version"` // 存储成功的版本 UUID。
	}
	decodeResponse(t, result, &ids)
	expect(t, complete(first.ID, "{}"), 202, ids.Version.ID)
	if out := getSession(manifest, &f.owner); out.ID != first.ID || len(out.Parts) != 3 {
		t.Fatalf("完成态恢复不符：%+v", out)
	}
	assertCount(t, f.ctx, f.store.DB, 1, "SELECT count(*) FROM knowledge_document_attempts")

	// 3. 配置了常驻解析器时，使用实际 Python gRPC 读取按分片存储的原件并完成切片。
	if addr := os.Getenv("KNOWLEDGE_PARSER_TEST_ADDR"); addr != "" {
		conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		var attempt string
		if err := f.store.DB.WithContext(f.ctx).Raw("SELECT id FROM knowledge_document_attempts WHERE version_id=?", ids.Version.ID).Row().Scan(&attempt); err != nil {
			t.Fatal(err)
		}
		worker := governance.DocumentWorker{Service: f.docs, Logger: f.logger, Chunker: ingest.StructuredChunker{},
			Parser: ingest.GRPCParser{Client: parserv1.NewParserClient(conn), Token: os.Getenv("KNOWLEDGE_PARSER_TEST_TOKEN")}}
		if err := worker.Handle(f.ctx, publicationTask(governance.DocumentTask, attempt)); err != nil {
			t.Fatal(err)
		}
		chunks := call(router, http.MethodGet, kb+"/versions/"+ids.Version.ID+"/chunks", "", &f.owner, "")
		expect(t, chunks, 200, "large upload fixture")
		publisher := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{
			target: "bm25_upload_fixture", write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil },
		}}
		if err := publisher.Handle(f.ctx, publicationTask(governance.PublicationTask, attempt)); err != nil {
			t.Fatal(err)
		}
		var chunkList struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"` // 实际解析出的切片 ID。
		}
		decodeResponse(t, chunks, &chunkList)
		expect(t, call(router, http.MethodPatch, kb+"/chunks/"+chunkList.Items[0].ID, `{"expected_revision":1,"text":"manual update"}`, &f.owner, origin), 200, "manual update")
		replacement := governance.UploadManifest{DocumentID: ids.Document.ID, Filename: "replacement.txt", Size: int64(len(tail)), Hashes: []string{digest(tail)}}
		expect(t, start(replacement, &f.owner), 409, "manual_changes_unacknowledged")
		replacement.Acknowledge = true
		next := getSession(replacement, &f.owner)
		expect(t, send(next.ID, 1, tail), 204, "")
		expect(t, complete(next.ID, "{}"), 202, `"number":2`)
	}

	// 4. 另一批次不能劫持会话。真实批次状态与文档在同一事务登记。
	b := keyedJSON(router, kb+"/batches", `{"type":"upload","total":2}`, uuid.NewString(), &f.owner)
	expect(t, b, 201, "")
	var batch struct {
		ID string `json:"id"`
	} // 测试上传批次 UUID。
	decodeResponse(t, b, &batch)
	batchBytes := []byte("batch upload fixture")
	small := governance.UploadManifest{Filename: "batch.txt", Size: int64(len(batchBytes)), Hashes: []string{digest(batchBytes)}, BatchID: batch.ID, BatchItem: 1}
	batchUpload := getSession(small, &f.owner)
	expect(t, complete(batchUpload.ID, `{"batch_id":"swapped"}`), 422, "validation_failed")
	expect(t, send(batchUpload.ID, 1, batchBytes), 204, "")
	// 5. 模拟存储已合并、业务事务尚未提交的时刻。重新开始返回原会话，确认以已合并对象恢复。
	var stored governance.DocumentVersion
	var multipartID string
	if err := f.store.DB.WithContext(f.ctx).Raw("SELECT space_id,kb_id,document_id,version_id,multipart_id FROM knowledge_upload_sessions WHERE id=?", batchUpload.ID).Row().Scan(
		&stored.Scope.Space, &stored.Scope.KB, &stored.DocumentID, &stored.ID, &multipartID); err != nil {
		t.Fatal(err)
	}
	key := stored.ObjectKey()
	parts, err := f.docs.Multipart.Parts(f.ctx, key, multipartID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.docs.Multipart.Complete(f.ctx, key, multipartID, parts); err != nil {
		t.Fatal(err)
	}
	if resumed := getSession(small, &f.owner); resumed.ID != batchUpload.ID || !slices.Equal(resumed.Parts, []int{1}) {
		t.Fatalf("已合并原件不能恢复：%+v", resumed)
	}
	expect(t, complete(batchUpload.ID, "{}"), 202, "queued")
	changed := small
	changed.Filename = "another.txt"
	expect(t, start(changed, &f.owner), 409, "idempotency_conflict")
	small.BatchItem = 2
	duplicate := getSession(small, &f.owner)
	if duplicate.ID == batchUpload.ID {
		t.Fatal("两个批次项合并成同一会话")
	}
	expect(t, send(duplicate.ID, 1, batchBytes), 204, "")
	expect(t, complete(duplicate.ID, "{}"), 409, "duplicate_document")
	expect(t, complete(duplicate.ID, "{}"), 409, "duplicate_document")
	assertCount(t, f.ctx, f.store.DB, 2, "SELECT count(*) FROM knowledge_document_batch_items")

	// 6. 过期会话拒绝写入，并以原清单重新打开独立会话。
	expiring := governance.UploadManifest{Filename: "expiry.txt", Size: int64(len(tail)), Hashes: []string{digest(tail)}}
	expired := getSession(expiring, &f.owner)
	f.exec(t, "UPDATE knowledge_upload_sessions SET expires_at=now()-interval '4 minutes' WHERE id=?", expired.ID)
	expect(t, send(expired.ID, 1, tail), 410, "upload_session_expired")
	if restarted := getSession(expiring, &f.owner); restarted.ID == expired.ID || len(restarted.Parts) != 0 {
		t.Fatalf("过期后未开启新会话：%+v", restarted)
	}
	for _, id := range []string{expired.ID, getSession(expiring, &f.owner).ID} {
		if err := f.store.DB.WithContext(f.ctx).Raw("SELECT space_id,kb_id,document_id,version_id,multipart_id FROM knowledge_upload_sessions WHERE id=?", id).Row().Scan(
			&stored.Scope.Space, &stored.Scope.KB, &stored.DocumentID, &stored.ID, &multipartID); err != nil {
			t.Fatal(err)
		}
		if err := f.docs.Multipart.Abort(f.ctx, stored.ObjectKey(), multipartID); err != nil {
			t.Fatal(err)
		}
	}
}
