package httpapi_test

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/google/uuid"
	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/retrieval"
)

type vectorSearchFactoryFixture struct {
	open func(string, embeddingprofile.Profile, modelprovider.EmbeddingProvider) governance.VectorSearchIndex // 检查每组模型和目标，返回可观测召回端。
}

func (f vectorSearchFactoryFixture) OpenVectorSearch(_ context.Context, target string, profile embeddingprofile.Profile, provider modelprovider.EmbeddingProvider) (governance.VectorSearchIndex, error) {
	return f.open(target, profile, provider), nil
}

type vectorSearchFixture struct {
	target string                                                                                // 召回端绑定的物理 UUID 及名称。
	hash   string                                                                                // 已绑定的完整 Profile 摘要。
	recall func(context.Context, map[string]int64, string) ([]governance.SearchCandidate, error) // 接收请求以验证权限、目的范围、排序或撤权行为。
}

func (f vectorSearchFixture) ProfileHash() string { return f.hash }
func (f vectorSearchFixture) Destination() string { return f.target }
func (f vectorSearchFixture) RecallText(ctx context.Context, _ string, sequence map[string]int64, _ []string, q string, _ int) ([]governance.SearchCandidate, error) {
	return f.recall(ctx, sequence, q)
}

func seedVectorBinding(t *testing.T, f publicationFixture, scope governance.DocumentScope, expected int64, input governance.KBEmbeddingInput, sharedTarget string) governance.KBEmbeddingRebuild {
	t.Helper()
	settings, err := f.svc.RequestKBEmbeddingRebuild(f.ctx, f.owner.cookie.Value, scope, uuid.NewString(), expected, input)
	if err != nil || settings.Pending == nil {
		t.Fatalf("准备向量设置失败：%v", err)
	}
	// 1. 用测试数据模拟已经完成的切换。此用例只验收活动绑定的正式检索入口。
	job := *settings.Pending
	job.ShadowTarget = sharedTarget
	if sharedTarget == "" {
		job.ShadowTarget = embeddingprofile.ShadowIndexName(job.ProfileHash, job.ID) + ":simulated-physical-index"
	}
	f.exec(t, `UPDATE knowledge_kb_embedding_rebuilds SET status='completed',finished_at=now(),shadow_target=?,base_done=true WHERE id=?`, job.ShadowTarget, job.ID)
	f.exec(t, `UPDATE knowledge_kb_embedding_settings SET active_rebuild_id=pending_rebuild_id,pending_rebuild_id=NULL,
	    settings_version=settings_version+1 WHERE space_id=? AND kb_id=?`, scope.Space, scope.KB)
	f.exec(t, `UPDATE knowledge_bases SET vector=true,vector_profile_hash=?,vector_publication_target=CASE WHEN published_seq>0 THEN ? END
	    WHERE space_id=? AND id=?`, job.ProfileHash, job.ShadowTarget, scope.Space, scope.KB)
	return job
}

func TestPostgresVectorSearchUsesActiveBindingAndRechecksScope(t *testing.T) {
	f, firstPath, firstScope, firstInput := embeddingFixture(t)
	secondPath := f.makeKB(t, "另一向量空间", false)
	secondScope := governance.DocumentScope{Space: firstScope.Space, KB: secondPath[strings.LastIndex(secondPath, "/")+1:]}
	emptyPath := f.makeKB(t, "空向量库", false)
	emptyScope := governance.DocumentScope{Space: firstScope.Space, KB: emptyPath[strings.LastIndex(emptyPath, "/")+1:]}
	_, firstVersion := publishEmbeddingFixture(t, f, firstPath, "第一个库的合成来源", 2)
	_, secondVersion := publishEmbeddingFixture(t, f, secondPath, "第二个库的合成来源", 2)
	chunkIDs := func(version string) []string {
		t.Helper()
		var ids []string
		if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_chunks WHERE version_id=? ORDER BY ordinal`, version).Scan(&ids).Error; err != nil || len(ids) != 2 {
			t.Fatalf("准备合成候选失败：%v", err)
		}
		return ids
	}
	first, second := chunkIDs(firstVersion), chunkIDs(secondVersion)
	approveEmbedding(t, f, firstInput)
	secondInput := firstInput
	secondInput.ModelVersion = "revision-other"
	firstJob := seedVectorBinding(t, f, firstScope, 1, firstInput, "")
	secondJob := seedVectorBinding(t, f, secondScope, 1, secondInput, "")
	seedVectorBinding(t, f, emptyScope, 1, firstInput, "")

	var opened []string
	var replacement governance.KBEmbeddingRebuild
	phase := "groups"
	factory := vectorSearchFactoryFixture{open: func(target string, profile embeddingprofile.Profile, provider modelprovider.EmbeddingProvider) governance.VectorSearchIndex {
		if provider == nil {
			t.Fatal("每库绑定缺少模型授权端口")
		}
		opened = append(opened, target)
		hash, err := profile.Hash()
		if err != nil {
			t.Fatal(err)
		}
		return vectorSearchFixture{target: target, hash: hash, recall: func(ctx context.Context, scopes map[string]int64, query string) ([]governance.SearchCandidate, error) {
			switch phase {
			case "shared":
				if target != firstJob.ShadowTarget || !maps.Equal(scopes, map[string]int64{firstScope.KB: 1, secondScope.KB: 1}) {
					t.Fatalf("同组检索未使用共同目标与两库范围：%s %v", target, scopes)
				}
				return []governance.SearchCandidate{{ID: first[0], Score: 1}, {ID: second[0], Score: 0.5}}, nil
			case "switch":
				if target == firstJob.ShadowTarget {
					input := firstInput
					input.ModelVersion = "revision-switched"
					replacement = seedVectorBinding(t, f, firstScope, 3, input, "")
					return []governance.SearchCandidate{{ID: first[1], Score: 1}}, nil
				}
				if target != replacement.ShadowTarget {
					t.Fatal("切换后没有打开最新活动目标")
				}
				return []governance.SearchCandidate{{ID: first[0], Score: 1}}, nil
			case "revoke":
				expect(t, call(f.h, "PUT", f.space+"/egress-policy", `{"external_enabled":false,"grants":[]}`, &f.owner, origin), 200, "")
				_, err := modelprovider.GenerateEmbeddings(ctx, provider, []string{query})
				if !errors.Is(err, modelprovider.ErrDenied) {
					t.Fatalf("实际出站前未拒绝已撤销策略的查询：%v", err)
				}
				return nil, err
			}
			if target == firstJob.ShadowTarget && maps.Equal(scopes, map[string]int64{firstScope.KB: 1}) {
				return []governance.SearchCandidate{{ID: first[0], Score: 1000}, {ID: first[1], Score: 900}, {ID: second[1], Score: 800}}, nil
			}
			if target == secondJob.ShadowTarget && maps.Equal(scopes, map[string]int64{secondScope.KB: 1}) {
				return []governance.SearchCandidate{{ID: second[0], Score: 0.1}}, nil
			}
			t.Fatalf("向量召回使用了不同 Profile 的目标或范围：%s %v", target, scopes)
			return nil, nil
		}}
	}}
	strategies, err := retrieval.NewFusionRegistry()
	if err != nil {
		t.Fatal(err)
	}
	fusion, err := strategies.Build(f.ctx, retrieval.RRFV1, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	h := httpserver.New(f.logger)
	if err := httpapi.Register(h, f.svc, origin, f.logger, f.docs, &governance.SearchService{Auth: f.svc, VectorFactory: factory, Fusion: fusion}); err != nil {
		t.Fatal(err)
	}
	vectorRequest := func(paths ...string) string {
		return strings.Replace(searchBody(paths...), `"bm25":true,"vector":false`, `"bm25":false,"vector":true`, 1)
	}
	path := f.space + "/search"
	// 2. 不同向量空间按名次融合，空库不触发出站，越组候选不能出现在响应和诊断。
	response := call(h, "POST", path, vectorRequest(firstPath, secondPath, emptyPath), &f.owner, origin)
	expect(t, response, 200, `"returned":3`)
	var out struct {
		Hits []struct {
			ChunkID string `json:"chunk_id"` // 查询返回的已授权切片 UUID。
		} `json:"hits"` // 合并后的顺序。
	}
	decodeResponse(t, response, &out)
	if len(opened) != 2 || len(out.Hits) != 3 || out.Hits[2].ChunkID != first[1] || strings.Contains(response.Body.String(), second[1]) {
		t.Fatalf("向量分组排名、空库或范围复核异常：%s", response.Body)
	}
	// 2.1 同一授权模型、完整 Profile 和同一物理目标只触发一次向量调用。
	phase, opened = "shared", nil
	seedVectorBinding(t, f, secondScope, 3, firstInput, firstJob.ShadowTarget)
	response = call(h, "POST", path, vectorRequest(firstPath, secondPath), &f.owner, origin)
	expect(t, response, 200, `"returned":2`)
	if len(opened) != 1 {
		t.Fatal("同组向量库重复触发召回")
	}
	// 3. 发布序号不变但活动 Profile 切换也会重查，旧候选不返回。
	phase = "switch"
	opened = nil
	response = call(h, "POST", path, vectorRequest(firstPath), &f.owner, origin)
	expect(t, response, 200, `"retried_due_to_publish_switch":true`)
	if len(opened) != 2 || !strings.Contains(response.Body.String(), first[0]) || strings.Contains(response.Body.String(), first[1]) {
		t.Fatalf("索引切换期间返回了旧诊断或没有重查：%s", response.Body)
	}
	// 4. 出站前关闭空间策略，已构造的模型端口也不能发送查询。
	phase = "revoke"
	expect(t, call(h, "POST", path, vectorRequest(firstPath), &f.owner, origin), 503, "search_unavailable")
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit
	    WHERE action='kb.embedding.call' AND result='denied' AND space_id=? AND changes->>'flow'='search'
	      AND changes->>'denied_embedding_calls'='1' AND changes->'kb_ids' @> jsonb_build_array(?::text)`, firstScope.Space, firstScope.KB)
}
