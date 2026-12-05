package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/modelprovider"
)

func TestPostgresEmbeddingActivationPreservesPublicationAndReschedulesProjections(t *testing.T) {
	f, kb, scope, input := embeddingFixture(t)
	doc, version := publishEmbeddingFixture(t, f, kb, "切换向量索引的来源", 1)
	approveEmbedding(t, f, input)
	// 1. 正式管理路由只在重建能力装配时开放，并按当前权限及版本受理任务。
	f.docs.EmbeddingRebuildEnabled = true
	h := httpserver.New(f.logger)
	if err := httpapi.Register(h, f.svc, origin, f.logger, f.docs, &governance.SearchService{VectorFactory: vectorSearchFactoryFixture{}}); err != nil {
		t.Fatal(err)
	}
	apiPath := kb + "/embedding"
	expect(t, call(h, "GET", "/api/v1/system/capabilities", "", nil, ""), 200, `"embedding_rebuild":true`)
	expect(t, call(h, "GET", apiPath, "", &f.owner, ""), 200, `"version":1`)
	body := fmt.Sprintf(`{"expected_settings_version":1,"binding":{"endpoint_id":%q,"endpoint_version":1,"credential_id":%q,"model_id":%q},"model_version":%q,"dimensions":2,"distance":"cosinesimil","normalization":"unit_l2"}`,
		input.Binding.EndpointID, input.Binding.CredentialID, input.Binding.ModelID, input.ModelVersion)
	expect(t, call(h, "PUT", apiPath, body, &f.owner, origin), 202, `"status":"pending"`)
	expect(t, call(h, "PUT", apiPath, body, &f.owner, origin), 409, "stale_settings_version")
	settings, err := f.svc.KBEmbeddingSettings(f.ctx, f.owner.cookie.Value, scope)
	if err != nil || settings.Pending == nil {
		t.Fatalf("请求没有持久化重建任务：%v", err)
	}
	job := settings.Pending
	var onCheck func()
	var target string
	var missing bool
	factory := shadowFactoryFixture{open: func(name, expected, hash string, _ modelprovider.EmbeddingProvider) governance.ShadowVectorIndex {
		target = name + ":activation-fixture"
		physical := target
		if missing {
			physical = name + ":changed-identity"
		}
		if expected != "" && expected != target {
			t.Fatal("切换时固定目标有误")
		}
		return shadowWriterFixture{target: physical, hash: hash, check: onCheck,
			write: func(context.Context, governance.DocumentVersion, int64, []governance.PublicationChunk) error {
				return nil
			}}
	}}
	worker, err := governance.NewEmbeddingBackfillWorker(f.svc, factory, f.logger)
	if err != nil {
		t.Fatal(err)
	}
	activate := func() error {
		return worker.Activate(f.ctx, publicationTask(governance.EmbeddingActivationTask, job.ID))
	}
	drain := func() {
		t.Helper()
		for range 10 {
			ids, err := f.store.PendingEmbeddingBackfills(f.ctx, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(ids) == 0 {
				assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_rebuilds WHERE id=? AND status='ready'`, job.ID)
				return
			}
			if err := worker.Handle(f.ctx, publicationTask(governance.EmbeddingBackfillTask, ids[0])); err != nil {
				t.Fatal(err)
			}
		}
		t.Fatal("影子索引未追平")
	}
	checkPrevious := func() {
		t.Helper()
		assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_bases WHERE space_id=? AND id=? AND published_seq=1 AND NOT vector AND vector_publication_target IS NULL`, scope.Space, scope.KB)
	}
	// 2. 影子 UUID 不符时，数据库仍使用原路由。
	drain()
	missing = true
	if err := activate(); err == nil {
		t.Fatal("物理身份变化时仍然切换")
	}
	missing = false
	checkPrevious()
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_rebuilds WHERE id=? AND failure_code='shadow_unavailable' AND next_at>now()`, job.ID)
	f.exec(t, `UPDATE knowledge_kb_embedding_rebuilds SET next_at=now()-interval '1 second' WHERE id=?`, job.ID)
	// 3. 在物理校验期间修改来源，旧快照必须等待重放。元数据与切片的 BM25 同步尚未执行。
	var chunk, oldMeta, oldChunk string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_chunks WHERE version_id=?`, version).Row().Scan(&chunk); err != nil {
		t.Fatal(err)
	}
	onCheck = func() {
		expect(t, call(f.h, "PATCH", kb+"/documents/"+doc, `{"tags":["切换标签"],"expected_metadata_version":1}`, &f.owner, origin), 200, "")
		expect(t, call(f.h, "PATCH", kb+"/chunks/"+chunk, `{"text":"synthetic edit before activation","reason":"验证并发确认","expected_revision":1}`, &f.owner, origin), 200, "")
	}
	if err := activate(); err != nil {
		t.Fatal(err)
	}
	onCheck = nil
	checkPrevious()
	drain()
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT attempt_id FROM knowledge_document_metadata_projections WHERE document_id=?`, doc).Row().Scan(&oldMeta); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT attempt_id FROM knowledge_chunk_projections WHERE chunk_id=?`, chunk).Row().Scan(&oldChunk); err != nil {
		t.Fatal(err)
	}
	// 4. 真实发布 Worker 预留序号后，切换等待旧发布收敛，再重放新版本并改派旧投影任务。
	const bm25 = "bm25_shadow_source:fixture"
	_, _, pending := f.prepare(t, kb, "切换期间在途发布", &f.owner, 1)
	fail := true
	pub := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, Index: testPublicationIndex{target: bm25, write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error {
		if fail {
			return errors.New("模拟发布延迟")
		}
		return nil
	}}}
	run := func(id string) {
		t.Helper()
		if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, id)); err != nil {
			t.Fatal(err)
		}
	}
	run(pending)
	if err := activate(); err != nil {
		t.Fatal(err)
	}
	checkPrevious()
	fail = false
	f.exec(t, `UPDATE knowledge_publications SET next_at=now()-interval '1 second' WHERE attempt_id=?`, pending)
	run(pending)
	drain()
	if err := activate(); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_bases WHERE space_id=? AND id=? AND published_seq=2 AND publication_target=? AND vector_publication_target=?`, scope.Space, scope.KB, bm25, target)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_document_metadata_projections WHERE document_id=? AND vector_target=? AND attempt_id<>?`, doc, target, oldMeta)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_chunk_projections WHERE chunk_id=? AND vector_target=? AND attempt_id<>?`, chunk, target, oldChunk)
	if err := activate(); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit WHERE kb_id=? AND action='kb.embedding.rebuild.activate'`, scope.KB)
	current, err := f.svc.KBEmbeddingSettings(f.ctx, f.owner.cookie.Value, scope)
	if err != nil || current.Version != 3 || current.Pending != nil || current.Active == nil || current.Active.ID != job.ID || current.Active.Status != "completed" {
		t.Fatalf("活动指针、版本或任务状态不符：%+v %v", current, err)
	}
	expect(t, call(h, "GET", apiPath, "", &f.owner, ""), 200, `"pending":null`)
	expect(t, call(h, "POST", apiPath+"/cancel", `{"expected_settings_version":3}`, &f.owner, origin), 200, `"version":3`)
}
