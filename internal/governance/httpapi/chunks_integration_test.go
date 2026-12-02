package httpapi_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
)

type chunkProjectionFixture struct {
	target string                                 // 受控索引身份。
	write  func(governance.ChunkProjection) error // 捕获投影或模拟失败。
}

func (i chunkProjectionFixture) Destination() string { return i.target }
func (i chunkProjectionFixture) WriteChunkProjection(_ context.Context, p governance.ChunkProjection) error {
	return i.write(p)
}

func TestPostgresChunkRevisionVisibilityAndReplacement(t *testing.T) {
	f := newPublicationFixture(t)
	kb := f.makeKB(t, "切片版本", false)
	other := f.makeKB(t, "其他受限库", false)
	const target = "bm25_chunk:fixture"
	pub := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{target: target, write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil }}}
	write := func(attempt string) {
		t.Helper()
		if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, attempt)); err != nil {
			t.Fatal(err)
		}
	}
	doc, version, attempt := f.prepare(t, kb, "人工修订验收", &f.owner, 3)
	write(attempt)
	var ids []string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_chunks WHERE version_id=? ORDER BY ordinal`, version).Scan(&ids).Error; err != nil || len(ids) != 3 {
		t.Fatalf("切片准备失败：%v", err)
	}
	path := kb + "/chunks/" + ids[1]
	docPath := kb + "/documents/" + doc
	viewer, viewerID := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "chunks-viewer@example.test", "viewer").URL, "viewer")
	expect(t, call(f.h, "GET", path, "", &viewer, ""), 404, "not_found")
	expect(t, call(f.h, "PUT", kb+"/access-grants/"+viewerID, `{"content_access":true,"download_original":false}`, &f.owner, origin), 200, "")
	expect(t, call(f.h, "GET", path, "", &viewer, ""), 200, `"revision":1`)
	expect(t, call(f.h, "GET", other+"/chunks/"+ids[1]+"/revisions", "", &f.owner, ""), 404, "not_found")
	const patch = `{"text":"revised searchable evidence","reason":"合成修订","expected_revision":1}`
	expect(t, call(f.h, "PATCH", path, patch, &viewer, origin), 403, "forbidden")
	// 1. 并发写入只接受一个修订；旧索引命中不能返回新的权威正文。
	type editResult struct {
		text string                     // 该请求尝试写入的正文。
		resp *httptest.ResponseRecorder // 正式 Gin 响应。
	}
	start := make(chan struct{})
	edits := make(chan editResult, 2)
	for _, text := range []string{"revised searchable evidence", "alternative searchable evidence"} {
		go func() {
			<-start
			body := fmt.Sprintf(`{"text":%q,"reason":"合成修订","expected_revision":1}`, text)
			edits <- editResult{text: text, resp: call(f.h, "PATCH", path, body, &f.owner, origin)}
		}()
	}
	close(start)
	var savedText string
	conflicts := 0
	for range 2 {
		r := <-edits
		if r.resp.Code == 200 {
			expect(t, r.resp, 200, `"revision":2`)
			savedText = r.text
		} else {
			expect(t, r.resp, 409, "stale_chunk_revision")
			conflicts++
		}
	}
	if savedText == "" || conflicts != 1 {
		t.Fatal("同一预期修订号需要恰好一次写入成功及一次冲突")
	}
	rev := 0
	h := f.searchRouter(t, testSearchIndex{target: target, recall: func(map[string]int64) ([]governance.SearchCandidate, error) {
		return []governance.SearchCandidate{{ID: ids[1], Score: 1, Revision: rev}}, nil
	}})
	search := func() string {
		t.Helper()
		w := call(h, "POST", f.space+"/search", searchBody(kb), &f.owner, origin)
		expect(t, w, 200, "")
		return w.Body.String()
	}
	if strings.Contains(search(), ids[1]) {
		t.Fatal("旧索引匹配返回了新修订正文")
	}
	var snapshots []governance.ChunkProjection
	projector := governance.ChunkProjectionWorker{Auth: f.svc, Logger: f.logger, Index: chunkProjectionFixture{target: target, write: func(p governance.ChunkProjection) error { snapshots = append(snapshots, p); return nil }}}
	pending := func() string {
		t.Helper()
		var id string
		if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT attempt_id FROM knowledge_chunk_projections WHERE chunk_id=?`, ids[1]).Row().Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	run := func(id string) {
		t.Helper()
		if err := projector.Handle(f.ctx, publicationTask(governance.ChunkProjectionTask, id)); err != nil {
			t.Fatal(err)
		}
	}
	run(pending())
	if len(snapshots) != 1 || snapshots[0].Chunk.Revision != 2 || snapshots[0].Chunk.Text != savedText {
		t.Fatal("投影未使用当前人工正文")
	}
	rev = 2
	if !strings.Contains(search(), savedText) {
		t.Fatal("同步后的修订不可搜索")
	}
	editedChunks := call(f.h, "GET", kb+"/versions/"+version+"/chunks?edited=true", "", &viewer, "")
	expect(t, editedChunks, 200, ids[1])
	if strings.Contains(editedChunks.Body.String(), ids[0]) {
		t.Fatal("仅看人工修订列表包含了未修订切片")
	}
	expect(t, call(f.h, "GET", kb+"/versions/"+version+"/ir", "", &viewer, ""), 200, "reimbursement fixture")
	expect(t, call(f.h, "GET", path+"/revisions", "", &viewer, ""), 200, `"kind":"original"`)
	// 2. 停用立即影响检索与邻接；被取代的同步任务不能重新开放旧代次。
	expect(t, call(f.h, "POST", path+"/disable", `{"reason_code":"duplicate","reason":"合成停用"}`, &f.owner, origin), 200, `"revision":3`)
	disabledChunks := call(f.h, "GET", kb+"/versions/"+version+"/chunks?status=disabled", "", &viewer, "")
	expect(t, disabledChunks, 200, ids[1])
	if strings.Contains(disabledChunks.Body.String(), ids[0]) {
		t.Fatal("停用筛选列表包含了未停用切片")
	}
	enabledChunks := call(f.h, "GET", kb+"/versions/"+version+"/chunks?status=enabled", "", &viewer, "")
	expect(t, enabledChunks, 200, ids[0])
	if strings.Contains(enabledChunks.Body.String(), ids[1]) {
		t.Fatal("启用筛选列表包含了已停用切片")
	}
	if strings.Contains(search(), ids[1]) {
		t.Fatal("停用切片仍可搜索")
	}
	expect(t, call(f.h, "GET", path+"/context", "", &viewer, ""), 422, "read_only_version")
	ctx := call(f.h, "GET", kb+"/chunks/"+ids[0]+"/context?after=1", "", &viewer, "")
	expect(t, ctx, 200, ids[2])
	if strings.Contains(ctx.Body.String(), ids[1]) {
		t.Fatal("邻接包含停用切片")
	}
	old := pending()
	expect(t, call(f.h, "POST", path+"/enable", "", &f.owner, origin), 200, `"revision":4`)
	run(old)
	run(pending())
	if len(snapshots) != 2 || snapshots[1].Chunk.Disabled || snapshots[1].Chunk.Revision != 4 || snapshots[1].Version.WriteEpoch <= snapshots[0].Version.WriteEpoch {
		t.Fatal("恢复未覆盖旧投影代次")
	}
	// 3. 单篇、换版和批量请求均在受理前复查人工修订。
	expect(t, call(f.h, "POST", docPath+"/reparse", `{"acknowledge_manual_changes":false}`, &f.owner, origin), 409, "manual_changes_unacknowledged")
	expect(t, uploadReplacement(t, f.h, docPath, &f.owner, "未确认的新原件"), 409, "manual_changes_unacknowledged")
	expect(t, keyedJSON(f.h, kb+"/batches", fmt.Sprintf(`{"type":"reparse","document_ids":[%q]}`, doc), uuid.NewString(), &f.owner), 409, doc)
	expect(t, call(f.h, "GET", docPath+"/manual-changes", "", &f.owner, ""), 200, `"kind":"edited"`)
	ack := call(f.h, "POST", docPath+"/reparse", `{"acknowledge_manual_changes":true}`, &f.owner, origin)
	expect(t, ack, 202, `"number":2`)
	newVersion := batchResult(t, ack)
	newAttempt := runBatchAttempt(t, f, newVersion, 1, true)
	write(newAttempt)
	write(newAttempt)
	expect(t, call(f.h, "GET", path, "", &f.owner, ""), 200, `"editable":false`)
	expect(t, call(f.h, "GET", kb+"/versions/"+newVersion+"/chunks", "", &viewer, ""), 200, `"edited":false`)
	expect(t, call(f.h, "PATCH", path, patch, &f.owner, origin), 422, "read_only_version")
	expect(t, call(f.h, "GET", docPath+"/manual-changes?version_id="+version, "", &f.owner, ""), 200, `"kind":"edited"`)
}
