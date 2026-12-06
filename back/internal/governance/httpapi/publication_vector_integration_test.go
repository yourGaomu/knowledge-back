package httpapi_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/modelprovider"
)

type vectorMaintenanceFixture struct {
	open func(string, embeddingprofile.Profile, modelprovider.EmbeddingProvider) (governance.VectorMaintenanceIndex, error) // 按物理目标和模型建立可观测写入端。
}

func (f vectorMaintenanceFixture) OpenVectorMaintenance(_ context.Context, target string, profile embeddingprofile.Profile, provider modelprovider.EmbeddingProvider) (governance.VectorMaintenanceIndex, error) {
	return f.open(target, profile, provider)
}

type publicationVectorFixture struct {
	chunk                             func(governance.ChunkProjection) error                                                        // 检查切片修订和停用。
	metadata                          func(governance.DocumentMetadataProjection) error                                             // 检查过滤字段投影。
	governance.VectorMaintenanceIndex                                                                                               // 测试未调用的投影方法均留空。
	target                            string                                                                                        // 物理索引名与 UUID。
	hash                              string                                                                                        // 完整 Profile 摘要。
	write                             func(context.Context, governance.DocumentVersion, int64, []governance.PublicationChunk) error // 接收发布批次并模拟故障或撤权。
	clean                             func(governance.WithdrawalCleanup, []governance.CleanupChunk) error                           // 检查撤下批次。
}

func (f publicationVectorFixture) Destination() string { return f.target }
func (f publicationVectorFixture) ProfileHash() string { return f.hash }
func (f publicationVectorFixture) WritePublication(ctx context.Context, v governance.DocumentVersion, seq int64, chunks []governance.PublicationChunk) error {
	return f.write(ctx, v, seq, chunks)
}
func (f publicationVectorFixture) CleanWithdrawal(_ context.Context, task governance.WithdrawalCleanup, chunks []governance.CleanupChunk) error {
	return f.clean(task, chunks)
}
func (f publicationVectorFixture) WriteChunkProjection(_ context.Context, task governance.ChunkProjection) error {
	return f.chunk(task)
}
func (f publicationVectorFixture) WriteDocumentMetadataProjection(_ context.Context, task governance.DocumentMetadataProjection) error {
	return f.metadata(task)
}

func TestPostgresPerKBVectorPublishesAndRestoresWithFixedTarget(t *testing.T) {
	f, kb, scope, input := embeddingFixture(t)
	approveEmbedding(t, f, input)
	job := seedVectorBinding(t, f, scope, 1, input, "")
	const bm25 = "bm25_vector_maintenance:fixture"
	doc, version, attempt := f.prepare(t, kb, "首次向量发布", &f.owner, 2)
	// 1. 空库的首发尚未在知识库行绑定物理向量目标，调度从当前活动配置得到目标。
	ids, err := f.store.PendingPublications(f.ctx, bm25, "", "", true, 10)
	if err != nil || !slices.Equal(ids, []string{attempt}) {
		t.Fatalf("每库首发未被调度：%v %v", ids, err)
	}
	ids, err = f.store.PendingPublications(f.ctx, bm25, "", "", false, 10)
	if err != nil || len(ids) != 0 {
		t.Fatalf("未装配每库路由的实例领取了任务：%v %v", ids, err)
	}
	var writes, cleanWrites, chunkWrites, metadataWrites int
	var latestVersion string
	var loweredPolicy bool
	var replaceBindingDuringWrite bool
	var lastTarget string
	factory := vectorMaintenanceFixture{open: func(target string, profile embeddingprofile.Profile, provider modelprovider.EmbeddingProvider) (governance.VectorMaintenanceIndex, error) {
		hash, err := profile.Hash()
		if err != nil || hash != job.ProfileHash || target != job.ShadowTarget {
			t.Fatalf("发布或清理打开了错误的物理索引：%v", err)
		}
		return publicationVectorFixture{target: target, hash: hash, write: func(ctx context.Context, v governance.DocumentVersion, seq int64, chunks []governance.PublicationChunk) error {
			writes++
			if provider == nil || v.Scope != scope || v.WriteEpoch < 1 || seq < 1 || len(chunks) == 0 {
				t.Fatal("向量发布缺少模型、归属或权威写版本")
			}
			lastTarget, latestVersion = target, v.ID
			if !loweredPolicy {
				expect(t, call(f.h, "PUT", f.space+"/egress-policy", `{"external_enabled":false,"grants":[]}`, &f.owner, origin), 200, "")
				loweredPolicy = true
				_, err := modelprovider.GenerateEmbeddings(ctx, provider, []string{chunks[0].Text})
				if !errors.Is(err, modelprovider.ErrDenied) {
					t.Fatalf("撤销外发后仍可使用领取前创建的模型端口：%v", err)
				}
				return err
			}
			if replaceBindingDuringWrite {
				other := input
				other.ModelVersion = "superseding-profile"
				seedVectorBinding(t, f, scope, 3, other, "")
			}
			return nil
		}, clean: func(task governance.WithdrawalCleanup, chunks []governance.CleanupChunk) error {
			cleanWrites++
			if provider != nil || task.VectorTarget != target || task.Scope != scope || task.Document != doc || len(chunks) < 1 {
				t.Fatal("撤下清理必须使用当前索引、正确文档及无模型维护端口")
			}
			return nil
		}, chunk: func(p governance.ChunkProjection) error {
			chunkWrites++
			if p.VectorTarget != target || p.Version.Scope != scope || p.Chunk.Disabled != (provider == nil) {
				t.Fatal("切片修订或停用未使用当前向量索引及对应模型配置")
			}
			return nil
		}, metadata: func(p governance.DocumentMetadataProjection) error {
			metadataWrites++
			if provider != nil || p.VectorTarget != target || p.Scope != scope || p.DocumentID != doc || len(p.Chunks) != 1 {
				t.Fatal("元数据投影未使用当前物理目标或尝试了模型外发")
			}
			return nil
		}}, nil
	}}
	pub := governance.PublicationWorker{Auth: f.svc, Logger: f.logger, VectorFactory: factory,
		Index: testPublicationIndex{target: bm25, write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil }}}
	run := func(id string) {
		t.Helper()
		if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, id)); err != nil {
			t.Fatal(err)
		}
	}
	// 2. 撤权时不推进正式发布序号，重试时仍持有原目标和批次。
	run(attempt)
	f.state(t, attempt, "pending", "index_unconfirmed", 1, 0, 0)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit
	    WHERE action='kb.embedding.call' AND result='denied' AND space_id=? AND kb_id IS NULL
	      AND changes->>'flow'='publication' AND changes->>'denied_embedding_calls'='1'`, scope.Space)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_publications WHERE attempt_id=? AND vector_target=? AND vector_profile_hash=?`, attempt, job.ShadowTarget, job.ProfileHash)
	approveEmbedding(t, f, input)
	f.exec(t, `UPDATE knowledge_publications SET next_at=now()-interval '1 second' WHERE attempt_id=?`, attempt)
	run(attempt)
	f.state(t, attempt, "completed", "", 1, 2, 1)
	if writes != 2 || lastTarget != job.ShadowTarget || latestVersion != version {
		t.Fatal("重试没有使用固定目标及原版本")
	}
	// 3. 换版必须刷新新版及旧版区间，撤下按当前活动目标清理，恢复复用同一配置。
	path := kb + "/documents/" + doc
	replacement, replacementAttempt := f.queueReplacement(t, path, "每库向量向前发布")
	f.parseReplacement(t, replacementAttempt, "synthetic replacement")
	run(replacementAttempt)
	run(replacementAttempt)
	f.state(t, replacementAttempt, "completed", "", 2, 1, 2)
	f.docs.RestoreTarget, f.docs.VectorFactory = bm25, factory
	expect(t, call(f.h, "POST", path+"/withdraw", `{"reason":"验证当前向量索引"}`, &f.owner, origin), 200, "")
	cleanIDs, err := f.store.PendingWithdrawalCleanups(f.ctx, bm25, "", "", true, 10)
	if err != nil || len(cleanIDs) != 1 {
		t.Fatalf("当前向量索引的撤下任务未可领取：%v %v", cleanIDs, err)
	}
	clean := governance.WithdrawalCleanupWorker{Auth: f.svc, Logger: f.logger, Index: testCleanupIndex{target: bm25}, VectorFactory: factory}
	if err := clean.Handle(f.ctx, publicationTask(governance.WithdrawalCleanupTask, cleanIDs[0])); err != nil {
		t.Fatal(err)
	}
	if cleanWrites != 1 {
		t.Fatalf("活动向量索引的清理批次数不符：%d", cleanWrites)
	}
	expect(t, call(f.h, "POST", path+"/restore", "", &f.owner, origin), 202, `"restore_state":"pending"`)
	ids, err = f.store.PendingPublications(f.ctx, bm25, "", "", true, 10)
	if err != nil || len(ids) != 1 {
		t.Fatalf("恢复任务未通过当前目标的清理门槛：%v %v", ids, err)
	}
	run(ids[0])
	f.state(t, ids[0], "completed", "", 3, 1, 3)
	if latestVersion != replacement || lastTarget != job.ShadowTarget {
		t.Fatal("恢复未复用最后生效版本及当前向量索引")
	}
	// 4. 切片修订使用活动模型；关闭外发后仍可投影停用和元数据更新。
	var chunk string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_chunks WHERE version_id=?`, replacement).Row().Scan(&chunk); err != nil {
		t.Fatal(err)
	}
	chunkPath := kb + "/chunks/" + chunk
	chunkWorker := governance.ChunkProjectionWorker{Auth: f.svc, Logger: f.logger, VectorFactory: factory,
		Index: chunkProjectionFixture{target: bm25, write: func(governance.ChunkProjection) error { return nil }}}
	runChunk := func() {
		t.Helper()
		ids, err := f.store.PendingChunkProjections(f.ctx, bm25, "", "", true, 10)
		if err != nil || len(ids) != 1 {
			t.Fatalf("切片修订未被调度：%v %v", ids, err)
		}
		if err := chunkWorker.Handle(f.ctx, publicationTask(governance.ChunkProjectionTask, ids[0])); err != nil {
			t.Fatal(err)
		}
		assertCount(t, f.ctx, f.store.DB, 0, `SELECT count(*) FROM knowledge_chunk_projections WHERE attempt_id=?`, ids[0])
	}
	expect(t, call(f.h, "PATCH", chunkPath, `{"text":"synthetic revised vector text","reason":"验证修订向量路由","expected_revision":1}`, &f.owner, origin), 200, `"revision":2`)
	runChunk()
	expect(t, call(f.h, "PUT", f.space+"/egress-policy", `{"external_enabled":false,"grants":[]}`, &f.owner, origin), 200, "")
	expect(t, call(f.h, "POST", chunkPath+"/disable", `{"reason_code":"duplicate","reason":"验证停用无须模型"}`, &f.owner, origin), 200, `"revision":3`)
	runChunk()
	expect(t, call(f.h, "PATCH", path, `{"tags":["向量字段"],"expected_metadata_version":1}`, &f.owner, origin), 200, "")
	metadataIDs, err := f.store.PendingDocumentMetadataProjections(f.ctx, bm25, "", "", true, 10)
	if err != nil || len(metadataIDs) != 1 {
		t.Fatalf("每库元数据投影未被调度：%v %v", metadataIDs, err)
	}
	metadataWorker := governance.DocumentMetadataProjectionWorker{Auth: f.svc, Logger: f.logger, VectorFactory: factory,
		Index: testMetadataProjectionIndex{target: bm25, write: func(governance.DocumentMetadataProjection) error { return nil }}}
	if err := metadataWorker.Handle(f.ctx, publicationTask(governance.DocumentMetadataProjectionTask, metadataIDs[0])); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_documents WHERE id=? AND metadata_version=2 AND metadata_sync='synced'`, doc)
	if chunkWrites != 2 || metadataWrites != 1 {
		t.Fatalf("每库投影次数不符：切片 %d，元数据 %d", chunkWrites, metadataWrites)
	}
	approveEmbedding(t, f, input)
	// 5. 测试模拟已有绑定被替换，迟到的旧确认不得推动新目标的发布序号。
	_, _, late := f.prepare(t, kb, "旧目标在途发布", &f.owner, 1)
	replaceBindingDuringWrite = true
	run(late)
	f.state(t, late, "pending", "target_or_sequence_changed", 4, 0, 3)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_publications WHERE attempt_id=? AND vector_target=?`, late, job.ShadowTarget)
}
