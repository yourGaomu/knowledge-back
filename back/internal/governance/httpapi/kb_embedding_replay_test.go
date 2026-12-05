package httpapi_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/modelprovider"
)

// TestPostgresEmbeddingReplay 验证 DB 变更通知、租约和 Worker 重放联动。写入端使用可观测的合成目标。
func TestPostgresEmbeddingReplay(t *testing.T) {
	f, kb, scope, input := embeddingFixture(t)
	doc, firstVersion := publishEmbeddingFixture(t, f, kb, "需要追平的文档", 34)
	path := kb + "/documents/" + doc
	approveEmbedding(t, f, input)
	settings, err := f.svc.RequestKBEmbeddingRebuild(f.ctx, f.owner.cookie.Value, scope, uuid.NewString(), 1, input)
	if err != nil || settings.Pending == nil {
		t.Fatalf("重建受理失败：%v", err)
	}
	job := settings.Pending.ID
	type projection struct {
		version string                      // 由本次写入确认的文档版本 UUID。
		seq     int64                       // 保留下来的原发布序号。
		chunk   governance.PublicationChunk // 当前可召回切片或停用屏障。
	}
	projections := map[string]projection{}
	var beforeWrite func(v governance.DocumentVersion, chunks []governance.PublicationChunk) error
	var duringCheck func()
	var latestWriteEpoch int64
	factory := shadowFactoryFixture{open: func(name, _, hash string, _ modelprovider.EmbeddingProvider) governance.ShadowVectorIndex {
		return shadowWriterFixture{target: name + ":synthetic-replay", hash: hash, check: duringCheck, write: func(_ context.Context, v governance.DocumentVersion, seq int64, chunks []governance.PublicationChunk) error {
			if v.Scope != scope || seq < 1 || v.WriteEpoch <= latestWriteEpoch || len(chunks) > governance.EmbeddingBackfillBatchSize {
				t.Fatal("增量批次未遵守源范围、原发布号或写入纪元")
			}
			latestWriteEpoch = v.WriteEpoch
			if beforeWrite != nil {
				if err := beforeWrite(v, chunks); err != nil {
					return err
				}
			}
			for _, chunk := range chunks {
				if chunk.Disabled && chunk.Text != "" {
					t.Fatal("已失效切片携带了源正文")
				}
				projections[chunk.ID] = projection{version: v.ID, seq: seq, chunk: chunk}
			}
			return nil
		}}
	}}
	run := func() {
		t.Helper()
		worker, err := governance.NewEmbeddingBackfillWorker(f.svc, factory, f.logger)
		if err != nil {
			t.Fatal(err)
		}
		if err := worker.Handle(f.ctx, publicationTask(governance.EmbeddingBackfillTask, job)); err != nil {
			t.Fatal(err)
		}
	}
	assertStatus := func(status string) {
		t.Helper()
		assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_rebuilds WHERE id=? AND status=?`, job, status)
	}
	assertProjections := func(version string, seq int64, disabled bool, count int) {
		t.Helper()
		matched := 0
		for _, row := range projections {
			if row.version == version {
				if row.seq != seq || row.chunk.Disabled != disabled {
					t.Fatalf("版本 %s 的可见状态和序号不符：%+v", version, row)
				}
				matched++
			}
		}
		if matched != count {
			t.Fatalf("版本 %s 应有 %d 个切片，实际 %d", version, count, matched)
		}
	}
	drain := func() {
		t.Helper()
		for range 12 {
			ids, err := f.store.PendingEmbeddingBackfills(f.ctx, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(ids) == 0 {
				assertStatus("ready")
				assertCount(t, f.ctx, f.store.DB, 0, `SELECT count(*) FROM knowledge_kb_embedding_changes WHERE rebuild_id=?`, job)
				return
			}
			if len(ids) != 1 || ids[0] != job {
				t.Fatalf("重放调度范围异常：%v", ids)
			}
			run()
		}
		t.Fatal("重放未按预期追平")
	}
	// 1. 追平后更新同一文档，在前一批刷新时再次编辑元数据，旧回执不能确认新纪元。
	drain()
	assertProjections(firstVersion, 1, false, 34)
	expect(t, call(f.h, "PATCH", path, `{"tags":["旧标签"],"expected_metadata_version":1}`, &f.owner, origin), 200, "")
	assertStatus("running")
	beforeWrite = func(_ governance.DocumentVersion, chunks []governance.PublicationChunk) error {
		if chunks[0].Ordinal != 1 || chunks[0].MetadataVersion != 2 {
			t.Fatal("领取的增量不是当前来源")
		}
		expect(t, call(f.h, "PATCH", path, `{"tags":["新标签"],"expected_metadata_version":2}`, &f.owner, origin), 200, "")
		return nil
	}
	run()
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_changes WHERE rebuild_id=? AND source_id=? AND replay_epoch IS NULL`, job, doc)
	// 2. 重试一批失败后从同一游标续跑，成功后每个切片都应用了最新元数据。
	beforeWrite = func(_ governance.DocumentVersion, chunks []governance.PublicationChunk) error {
		if chunks[0].Ordinal != 1 || chunks[0].MetadataVersion != 3 {
			t.Fatal("新纪元没有重新扫描此前的切片")
		}
		return errors.New("合成的增量写入失败")
	}
	run()
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_changes WHERE rebuild_id=? AND source_id=? AND replay_epoch IS NULL`, job, doc)
	f.exec(t, `UPDATE knowledge_kb_embedding_rebuilds SET next_at=now()-interval '1 second' WHERE id=?`, job)
	beforeWrite = nil
	run()
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_changes WHERE rebuild_id=? AND source_id=? AND replay_epoch=change_epoch AND replay_ordinal=32`, job, doc)
	run()
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_changes WHERE rebuild_id=? AND source_id=? AND replay_epoch=change_epoch AND replay_ordinal=34`, job, doc)
	// 2.1 完成同一来源的最后一批后，旧纪元的结束确认也不能删掉新的变更记录。
	duringCheck = func() {
		expect(t, call(f.h, "PATCH", path, `{"tags":["最后标签"],"expected_metadata_version":3}`, &f.owner, origin), 200, "")
	}
	run()
	duringCheck = nil
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_changes WHERE rebuild_id=? AND source_id=? AND replay_epoch<change_epoch`, job, doc)
	drain()
	for _, row := range projections {
		if row.chunk.MetadataVersion != 4 || len(row.chunk.Tags) != 1 || row.chunk.Tags[0] != "最后标签" {
			t.Fatal("影子索引保留了旧元数据")
		}
	}
	// 3. Schema 变化后按新定义重放现行版本。换版关闭旧切片并保持新版本的原发布号。
	expect(t, call(f.h, "PUT", kb+"/metadata-fields", `{"expected_schema_version":1,"fields":[{"key":"dept","label":"部门","type":"keyword","required":false,"filterable":true}]}`, &f.owner, origin), 200, "")
	drain()
	for _, row := range projections {
		if row.chunk.MetadataSchemaVersion != 2 {
			t.Fatal("Schema 更新后仍在使用旧版本过滤投影")
		}
	}
	const bm25 = "bm25_shadow_source:fixture"
	f.docs.RestoreTarget = bm25
	pub := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{target: bm25, write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil }}}
	publish := func(id string) {
		t.Helper()
		if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, id)); err != nil {
			t.Fatal(err)
		}
	}
	second, attempt := f.queueReplacement(t, path, "重建期间上传的新版")
	f.parseReplacement(t, attempt, "synthetic replay replacement")
	publish(attempt)
	publish(attempt)
	drain()
	assertProjections(firstVersion, 1, true, 34)
	assertProjections(second, 2, false, 1)
	// 4. 紧急撤下和逻辑删除写屏障，恢复则按再次发布的序号重开。源索引保持独立。
	expect(t, call(f.h, "POST", path+"/withdraw", `{"reason":"重放测试撤下"}`, &f.owner, origin), 200, "")
	drain()
	assertProjections(second, 2, true, 1)
	var cleanupID, restoreID string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT attempt_id FROM knowledge_withdrawal_cleanup WHERE document_id=?`, doc).Row().Scan(&cleanupID); err != nil {
		t.Fatal(err)
	}
	clean := governance.WithdrawalCleanupWorker{Auth: f.svc, Logger: f.logger, Index: testCleanupIndex{target: bm25}}
	if err := clean.Handle(f.ctx, publicationTask(governance.WithdrawalCleanupTask, cleanupID)); err != nil {
		t.Fatal(err)
	}
	expect(t, call(f.h, "POST", path+"/restore", "", &f.owner, origin), 202, `"restore_state":"pending"`)
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT restore_attempt_id FROM knowledge_documents WHERE id=?`, doc).Row().Scan(&restoreID); err != nil {
		t.Fatal(err)
	}
	publish(restoreID)
	drain()
	assertProjections(second, 3, false, 1)
	expect(t, call(f.h, "DELETE", path, "", &f.owner, origin), 202, "")
	drain()
	assertProjections(second, 3, true, 1)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_bases WHERE space_id=? AND id=? AND published_seq=3 AND publication_target=? AND NOT vector`, scope.Space, scope.KB, bm25)
}
