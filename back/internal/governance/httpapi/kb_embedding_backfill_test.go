package httpapi_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/modelprovider"
)

type shadowFactoryFixture struct {
	open func(name, expected, hash string, provider modelprovider.EmbeddingProvider) governance.ShadowVectorIndex // 注入刷新结果和并发变更。
}

func (f shadowFactoryFixture) OpenShadow(_ context.Context, name, expected string, profile embeddingprofile.Profile, provider modelprovider.EmbeddingProvider) (governance.ShadowVectorIndex, error) {
	hash, err := profile.Hash()
	if err != nil {
		return nil, err
	}
	return f.open(name, expected, hash, provider), nil
}

type shadowWriterFixture struct {
	target string                                                                                        // 模拟已验证的物理索引名与 UUID。
	hash   string                                                                                        // 模拟已验证的向量空间摘要。
	write  func(context.Context, governance.DocumentVersion, int64, []governance.PublicationChunk) error // 捕获实际写入批次。
	check  func()                                                                                        // 注入物理索引验证期间的并发变化。
}

func (s shadowWriterFixture) Destination() string { return s.target }
func (s shadowWriterFixture) ProfileHash() string { return s.hash }
func (s shadowWriterFixture) Check(context.Context) error {
	if s.check != nil {
		s.check()
	}
	return nil
}
func (s shadowWriterFixture) WritePublication(ctx context.Context, v governance.DocumentVersion, seq int64, chunks []governance.PublicationChunk) error {
	return s.write(ctx, v, seq, chunks)
}

func publishEmbeddingFixture(t *testing.T, f publicationFixture, kb, name string, count int) (doc, version string) {
	t.Helper()
	doc, version, attempt := f.prepare(t, kb, name, &f.owner, count)
	pub := governance.PublicationWorker{Auth: f.svc, Logger: f.logger,
		Index: testPublicationIndex{target: "bm25_shadow_source:fixture", write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil }}}
	if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, attempt)); err != nil {
		t.Fatal(err)
	}
	return doc, version
}

func TestPostgresEmbeddingBackfillResumesFromVerifiedCheckpoint(t *testing.T) {
	f, kb, scope, input := embeddingFixture(t)
	_, version := publishEmbeddingFixture(t, f, kb, "分批重建文档", 35)
	removed, _ := publishEmbeddingFixture(t, f, kb, "撤下的来源", 1)
	expect(t, call(f.h, "POST", kb+"/documents/"+removed+"/withdraw", `{"reason":"测试撤下"}`, &f.owner, origin), 200, "")
	f.prepare(t, kb, "未发布的来源", &f.owner, 1)
	approveEmbedding(t, f, input)
	settings, err := f.svc.RequestKBEmbeddingRebuild(f.ctx, f.owner.cookie.Value, scope, uuid.NewString(), 1, input)
	if err != nil || settings.Pending == nil {
		t.Fatalf("创建重建记录失败：%v", err)
	}
	job := settings.Pending.ID
	ids, err := f.store.PendingEmbeddingBackfills(f.ctx, 10)
	if err != nil || len(ids) != 1 || ids[0] != job {
		t.Fatalf("可领重建任务不符：%v %v", ids, err)
	}
	var target string
	var run func()
	writeCount := 0
	var lastEpoch int64
	factory := shadowFactoryFixture{open: func(name, expected, hash string, provider modelprovider.EmbeddingProvider) governance.ShadowVectorIndex {
		if provider == nil || hash != settings.Pending.ProfileHash || name != embeddingprofile.ShadowIndexName(hash, job) {
			t.Fatal("影子索引缺少目标 Profile、代次或模型")
		}
		if target == "" {
			target = name + ":synthetic-shadow-uuid"
		} else if expected != target || !strings.HasPrefix(target, name+":") {
			t.Fatal("重试未复用固定物理索引身份")
		}
		return shadowWriterFixture{target: target, hash: hash, write: func(_ context.Context, v governance.DocumentVersion, seq int64, chunks []governance.PublicationChunk) error {
			writeCount++
			if v.ID != version || v.Scope != scope || v.PublishedSeq != 0 || seq != 1 || v.WriteEpoch <= lastEpoch {
				t.Fatal("基线扫描写入了未生效来源、非目标知识库或无效纪元")
			}
			lastEpoch = v.WriteEpoch
			if writeCount == 1 {
				if len(chunks) != 32 || chunks[0].Ordinal != 1 || chunks[31].Ordinal != 32 {
					t.Fatal("首批未按上限连续读取")
				}
				run()
				return nil
			}
			if len(chunks) != 3 || chunks[0].Ordinal != 33 || chunks[2].Ordinal != 35 {
				t.Fatal("失败重试没有从上次检查点续跑")
			}
			if writeCount == 2 {
				return errors.New("合成批次写入失败")
			}
			if writeCount == 3 {
				f.exec(t, `UPDATE knowledge_kb_embedding_rebuilds SET lease_until=now()-interval '1 second' WHERE id=?`, job)
			}
			return nil
		}}
	}}
	run = func() {
		t.Helper()
		worker, err := governance.NewEmbeddingBackfillWorker(f.svc, factory, f.logger)
		if err != nil {
			t.Fatal(err)
		}
		if err := worker.Handle(f.ctx, publicationTask(governance.EmbeddingBackfillTask, job)); err != nil {
			t.Fatal(err)
		}
	}
	// 1. 第一次刷新成功后保存固定目标和进度，重复投递不会领取在途任务。
	run()
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_rebuilds WHERE id=? AND shadow_target=? AND base_ordinal=32 AND base_written=32 AND NOT base_done`, job, target)
	// 2. 远程失败和租约过期都不推进检查点，重新构造 Worker 后仍可用账本续跑。
	run()
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_rebuilds WHERE id=? AND base_ordinal=32 AND failure_code='shadow_write_unconfirmed' AND next_at>now()`, job)
	run()
	if writeCount != 2 {
		t.Fatal("退避期间仍继续写入")
	}
	f.exec(t, `UPDATE knowledge_kb_embedding_rebuilds SET next_at=now()-interval '1 second' WHERE id=?`, job)
	run()
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_rebuilds WHERE id=? AND base_ordinal=32 AND base_written=32`, job)
	run()
	run()
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_rebuilds WHERE id=? AND base_ordinal=35 AND base_written=35 AND base_done AND status='running' AND lease_id IS NULL`, job)
	updated, err := f.svc.KBEmbeddingSettings(f.ctx, f.owner.cookie.Value, scope)
	if err != nil || updated.Pending == nil || updated.Pending.BaseWritten != 35 || updated.Pending.FailureCode != "" {
		t.Fatalf("管理配置未反映已确认进度：%+v %v", updated, err)
	}
	// 3. 基线完成后等待增量处理，原发布序号和向量通道状态仍可用。
	run()
	if writeCount != 4 {
		t.Fatalf("预期 4 批写入，实际 %d 批", writeCount)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_bases WHERE space_id=? AND id=? AND published_seq=2 AND NOT vector AND vector_publication_target IS NULL`, scope.Space, scope.KB)
}

func TestPostgresEmbeddingBackfillRechecksEgressAndSourceBeforeModel(t *testing.T) {
	f, kb, scope, input := embeddingFixture(t)
	doc, _ := publishEmbeddingFixture(t, f, kb, "模型调用前撤下的来源", 1)
	approveEmbedding(t, f, input)
	settings, err := f.svc.RequestKBEmbeddingRebuild(f.ctx, f.owner.cookie.Value, scope, uuid.NewString(), 1, input)
	if err != nil || settings.Pending == nil {
		t.Fatalf("创建重建记录失败：%v", err)
	}
	job := settings.Pending.ID
	first := true
	factory := shadowFactoryFixture{open: func(name, _, hash string, provider modelprovider.EmbeddingProvider) governance.ShadowVectorIndex {
		return shadowWriterFixture{target: name + ":synthetic-target", hash: hash, write: func(ctx context.Context, _ governance.DocumentVersion, _ int64, chunks []governance.PublicationChunk) error {
			// 1. 使用真实模型运行时，分别让空间外发政策和文档状态在实际出站前发生变化。
			if first {
				expect(t, call(f.h, "PUT", f.space+"/egress-policy", `{"external_enabled":false,"grants":[]}`, &f.owner, origin), 200, "")
				first = false
			} else {
				expect(t, call(f.h, "POST", kb+"/documents/"+doc+"/withdraw", `{"reason":"模型调用前撤下"}`, &f.owner, origin), 200, "")
			}
			_, err := modelprovider.GenerateEmbeddings(ctx, provider, []string{chunks[0].Text})
			if !errors.Is(err, modelprovider.ErrDenied) {
				t.Fatalf("实际模型调用未被出站 Gate 阻断：%v", err)
			}
			return err
		}}
	}}
	worker, err := governance.NewEmbeddingBackfillWorker(f.svc, factory, f.logger)
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Handle(f.ctx, publicationTask(governance.EmbeddingBackfillTask, job)); err != nil {
		t.Fatal(err)
	}
	approveEmbedding(t, f, input)
	f.exec(t, `UPDATE knowledge_kb_embedding_rebuilds SET next_at=now()-interval '1 second' WHERE id=?`, job)
	if err := worker.Handle(f.ctx, publicationTask(governance.EmbeddingBackfillTask, job)); err != nil {
		t.Fatal(err)
	}
	// 2. 两次拒绝都保留原进度，撤下状态进入待重放清单。
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_rebuilds WHERE id=? AND base_written=0 AND failure_code='shadow_write_unconfirmed'`, job)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_changes WHERE rebuild_id=? AND source_kind='document' AND source_id=?`, job, doc)
	assertCount(t, f.ctx, f.store.DB, 2, `SELECT count(*) FROM knowledge_governance_audit
	    WHERE action='kb.embedding.call' AND result='denied' AND space_id=? AND kb_id IS NULL
	      AND changes->>'flow'='embedding_rebuild' AND changes->>'denied_embedding_calls'='1'`, scope.Space)
}
