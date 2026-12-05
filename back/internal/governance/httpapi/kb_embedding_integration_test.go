package httpapi_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"myai-knowledge/internal/credentialcrypt"
	"myai-knowledge/internal/governance"
)

func embeddingFixture(t *testing.T) (publicationFixture, string, governance.DocumentScope, governance.KBEmbeddingInput) {
	t.Helper()
	vault, err := credentialcrypt.New("fixture", map[string][]byte{"fixture": bytes.Repeat([]byte{6}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(vault.Close)
	f := newPublicationFixture(t, vault)
	kb := f.makeKB(t, "待重建的知识库", false)
	scope := governance.DocumentScope{Space: f.space[strings.LastIndex(f.space, "/")+1:], KB: kb[strings.LastIndex(kb, "/")+1:]}
	platform := loginAs(t, f.h, "publication@example.test")
	// 1. 通过正式平台和空间接口创建批准端点及合成凭证。
	endpoint := call(f.h, "POST", "/api/v1/admin/model-endpoints",
		`{"name":"隔离向量端点","adapter":"openai_embeddings","base_url":"https://embedding.example.test/v1","category":"external","capabilities":["embedding"],"status":"active","allowed_spaces":{"mode":"all","space_ids":[]},"internal_cidrs":[]}`,
		&platform, origin)
	expect(t, endpoint, 201, "")
	var binding governance.KBModelBinding
	var id struct {
		ID string `json:"id"` // 平台返回的合成端点或空间凭证 UUID。
	}
	decodeResponse(t, endpoint, &id)
	binding.EndpointID, binding.EndpointVersion, binding.ModelID = id.ID, 1, "synthetic-embedding"
	credential := call(f.h, "POST", f.space+"/credentials",
		fmt.Sprintf(`{"endpoint_id":%q,"name":"合成向量凭证","api_key":"fixture-embedding-for-tests","verify":false}`, binding.EndpointID), &f.owner, origin)
	expect(t, credential, 201, "")
	decodeResponse(t, credential, &id)
	binding.CredentialID = id.ID
	return f, kb, scope, governance.KBEmbeddingInput{Binding: binding, ModelVersion: "revision-1", Dimensions: 2, Distance: "cosinesimil", Normalization: "unit_l2"}
}

func approveEmbedding(t *testing.T, f publicationFixture, input governance.KBEmbeddingInput) {
	t.Helper()
	policy := fmt.Sprintf(`{"external_enabled":true,"grants":[{"endpoint_id":%q,"endpoint_version":1,"capabilities":["embedding"]}]}`, input.Binding.EndpointID)
	expect(t, call(f.h, "PUT", f.space+"/egress-policy", policy, &f.owner, origin), 200, "")
}

func TestPostgresKBEmbeddingRebuildRequests(t *testing.T) {
	f, _, scope, input := embeddingFixture(t)
	secret := f.owner.cookie.Value
	request := func(expected int64, cfg governance.KBEmbeddingInput) (governance.KBEmbeddingSettings, error) {
		return f.svc.RequestKBEmbeddingRebuild(f.ctx, secret, scope, uuid.NewString(), expected, cfg)
	}
	// 1. 默认版本、出站授权、凭证作用域和端点版本均在写入前核验。
	initial, err := f.svc.KBEmbeddingSettings(f.ctx, secret, scope)
	if err != nil || initial.Version != 1 || initial.Active != nil || initial.Pending != nil {
		t.Fatalf("未配置库默认状态异常：%+v %v", initial, err)
	}
	if _, err := request(1, input); !errors.Is(err, governance.ErrEgressNotAuthorized) {
		t.Fatalf("默认外发策略放行或错误不符：%v", err)
	}
	approveEmbedding(t, f, input)
	stale := input
	stale.Binding.EndpointVersion = 2
	if _, err := request(1, stale); !errors.Is(err, governance.ErrModelCredentialStale) {
		t.Fatalf("端点版本不符时仍然受理：%v", err)
	}
	platform := loginAs(t, f.h, "publication@example.test")
	otherSpace, otherOwner, _ := provisionSpace(t, f.h, &platform, "embedding-foreign-owner@example.test")
	foreign := call(f.h, "POST", otherSpace+"/credentials",
		fmt.Sprintf(`{"endpoint_id":%q,"name":"其他空间合成凭证","api_key":"foreign-fixture-key","verify":false}`, input.Binding.EndpointID), &otherOwner, origin)
	expect(t, foreign, 201, "")
	var foreignCredential struct {
		ID string `json:"id"` // 其他空间的合成凭证 UUID。
	}
	decodeResponse(t, foreign, &foreignCredential)
	foreignInput := input
	foreignInput.Binding.CredentialID = foreignCredential.ID
	if _, err := request(1, foreignInput); !errors.Is(err, governance.ErrCredentialInvalid) {
		t.Fatalf("跨空间凭证处理异常：%v", err)
	}
	admin, _ := acceptNewMember(t, f.h, issueMember(t, f.h, f.space, &f.owner, "embedding-admin@example.test", "admin").URL, "admin")
	if _, err := f.svc.RequestKBEmbeddingRebuild(f.ctx, admin.cookie.Value, scope, uuid.NewString(), 1, input); !errors.Is(err, governance.ErrNotFound) {
		t.Fatalf("无受限库内容权限的管理员可以提交：%v", err)
	}
	// 2. 持久化绑定可重新读取。当前部署使用的向量标记不受草稿影响。
	first, err := request(1, input)
	if err != nil || first.Version != 2 || first.Pending == nil || first.Pending.Status != "pending" || first.Active != nil {
		t.Fatalf("受理结果异常：%+v %v", first, err)
	}
	stored, err := f.svc.KBEmbeddingSettings(f.ctx, secret, scope)
	if err != nil || stored.Pending == nil || stored.Pending.ID != first.Pending.ID || stored.Pending.Profile != first.Pending.Profile {
		t.Fatalf("持久化绑定无法重读：%+v %v", stored, err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_bases WHERE space_id=? AND id=? AND NOT vector AND vector_profile_hash IS NULL AND vector_publication_target IS NULL`, scope.Space, scope.KB)
	credentialPath := f.space + "/credentials/" + input.Binding.CredentialID
	expect(t, call(f.h, "GET", f.space+"/credentials", "", &f.owner, origin), 200, `"bindings_count":1`)
	expect(t, call(f.h, "DELETE", credentialPath, "", &f.owner, origin), 409, "credential_in_use")
	replayed, err := request(2, input)
	if err != nil || replayed.Version != 2 || replayed.Pending.ID != first.Pending.ID {
		t.Fatalf("重复设置产生了额外的任务：%+v %v", replayed, err)
	}
	// 3. 并发修改只能受理一个版本，落败事务没有任务或审计副作用。
	results := make(chan error, 2)
	for _, version := range []string{"revision-2", "revision-3"} {
		go func() {
			cfg := input
			cfg.ModelVersion = version
			_, err := request(2, cfg)
			results <- err
		}()
	}
	one, two := <-results, <-results
	if !((one == nil && errors.Is(two, governance.ErrKBSettingsStale)) || (two == nil && errors.Is(one, governance.ErrKBSettingsStale))) {
		t.Fatalf("并发设置结果不符：%v / %v", one, two)
	}
	assertCount(t, f.ctx, f.store.DB, 2, `SELECT count(*) FROM knowledge_kb_embedding_rebuilds WHERE space_id=? AND kb_id=?`, scope.Space, scope.KB)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_rebuilds WHERE id=? AND status='cancelled'`, first.Pending.ID)
	assertCount(t, f.ctx, f.store.DB, 2, `SELECT count(*) FROM knowledge_governance_audit WHERE kb_id=? AND action='kb.embedding.rebuild.request'`, scope.KB)
	// 4. 即使库已归档、外发策略关闭，授权管理员仍可取消，释放凭证引用。
	expect(t, call(f.h, "PUT", f.space+"/egress-policy", `{"external_enabled":false,"grants":[]}`, &f.owner, origin), 200, "")
	f.exec(t, `UPDATE knowledge_bases SET status='archived' WHERE space_id=? AND id=?`, scope.Space, scope.KB)
	if _, err := request(3, input); !errors.Is(err, governance.ErrForbidden) {
		t.Fatalf("归档库仍可提交新重建：%v", err)
	}
	cancelled, err := f.svc.CancelKBEmbeddingRebuild(f.ctx, secret, scope, uuid.NewString(), 3)
	if err != nil || cancelled.Version != 4 || cancelled.Pending != nil {
		t.Fatalf("取消结果异常：%+v %v", cancelled, err)
	}
	expect(t, call(f.h, "GET", f.space+"/credentials", "", &f.owner, origin), 200, `"bindings_count":0`)
	expect(t, call(f.h, "DELETE", credentialPath, "", &f.owner, origin), 200, `"status":"revoked"`)
}

func TestPostgresKBEmbeddingRebuildCapturesSourceChanges(t *testing.T) {
	f, kb, scope, input := embeddingFixture(t)
	approveEmbedding(t, f, input)
	settings, err := f.svc.RequestKBEmbeddingRebuild(f.ctx, f.owner.cookie.Value, scope, uuid.NewString(), 1, input)
	if err != nil || settings.Pending == nil {
		t.Fatalf("重建受理失败：%v", err)
	}
	job := settings.Pending.ID
	const indexTarget = "bm25_embedding_rebuild:fixture"
	f.docs.RestoreTarget = indexTarget
	pub := governance.PublicationWorker{Auth: f.svc, Logger: f.logger,
		Index: testPublicationIndex{target: indexTarget, write: func(governance.DocumentVersion, int64, []governance.PublicationChunk) error { return nil }}}
	doc, version, attempt := f.prepare(t, kb, "变更记录样例", &f.owner, 1)
	// 1. 未发布的切片不进入重建变更清单。真实发布提交时产生文档级变更。
	assertCount(t, f.ctx, f.store.DB, 0, `SELECT count(*) FROM knowledge_kb_embedding_changes WHERE rebuild_id=?`, job)
	if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, attempt)); err != nil {
		t.Fatal(err)
	}
	lastEpoch := int64(0)
	assertChanged := func() {
		t.Helper()
		var epoch int64
		err := f.store.DB.WithContext(f.ctx).Raw(`SELECT change_epoch FROM knowledge_kb_embedding_changes WHERE rebuild_id=? AND source_kind='document' AND source_id=?`, job, doc).Row().Scan(&epoch)
		if err != nil || epoch <= lastEpoch {
			t.Fatalf("缺失更新后的文档变更纪元：前次 %d，当前 %d，%v", lastEpoch, epoch, err)
		}
		lastEpoch = epoch
	}
	assertChanged()
	// 2. 换版、标签和人工修订合并到同一条文档记录，Schema 单独标记。
	document := kb + "/documents/" + doc
	version, replacement := f.queueReplacement(t, document, "重建期间的新版")
	f.parseReplacement(t, replacement, "synthetic replacement evidence")
	for range 2 {
		if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, replacement)); err != nil {
			t.Fatal(err)
		}
	}
	assertChanged()
	expect(t, call(f.h, "PATCH", document, `{"tags":["验证"],"expected_metadata_version":1}`, &f.owner, origin), 200, "")
	assertChanged()
	var chunk string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT id FROM knowledge_document_chunks WHERE version_id=?`, version).Row().Scan(&chunk); err != nil {
		t.Fatal(err)
	}
	expect(t, call(f.h, "PATCH", kb+"/chunks/"+chunk, `{"text":"synthetic revised evidence","reason":"变更记录验证","expected_revision":1}`, &f.owner, origin), 200, "")
	assertChanged()
	expect(t, call(f.h, "PUT", kb+"/metadata-fields", `{"expected_schema_version":1,"fields":[{"key":"dept","label":"部门","type":"keyword","required":false,"filterable":true}]}`, &f.owner, origin), 200, "")
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_kb_embedding_changes WHERE rebuild_id=? AND source_kind='schema' AND source_id=?`, job, scope.KB)
	// 3. 先撤下再恢复，捕获恢复发布后的可见状态及后续逻辑删除。
	expect(t, call(f.h, "POST", document+"/withdraw", `{"reason":"合成撤下"}`, &f.owner, origin), 200, "")
	assertChanged()
	var cleanupID, restoreID string
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT attempt_id FROM knowledge_withdrawal_cleanup WHERE document_id=?`, doc).Row().Scan(&cleanupID); err != nil {
		t.Fatal(err)
	}
	clean := governance.WithdrawalCleanupWorker{Auth: f.svc, Logger: f.logger, Index: testCleanupIndex{target: indexTarget}}
	if err := clean.Handle(f.ctx, publicationTask(governance.WithdrawalCleanupTask, cleanupID)); err != nil {
		t.Fatal(err)
	}
	expect(t, call(f.h, "POST", document+"/restore", "", &f.owner, origin), 202, `"restore_state":"pending"`)
	if err := f.store.DB.WithContext(f.ctx).Raw(`SELECT restore_attempt_id FROM knowledge_documents WHERE id=?`, doc).Row().Scan(&restoreID); err != nil {
		t.Fatal(err)
	}
	if err := pub.Handle(f.ctx, publicationTask(governance.PublicationTask, restoreID)); err != nil {
		t.Fatal(err)
	}
	assertChanged()
	expect(t, call(f.h, "DELETE", document, "", &f.owner, origin), 202, "")
	assertChanged()
	assertCount(t, f.ctx, f.store.DB, 2, `SELECT count(*) FROM knowledge_kb_embedding_changes WHERE rebuild_id=?`, job)
	// 4. 取消任务同时移除该任务的重放进度。
	if _, err := f.svc.CancelKBEmbeddingRebuild(f.ctx, f.owner.cookie.Value, scope, uuid.NewString(), 2); err != nil {
		t.Fatal(err)
	}
	assertCount(t, f.ctx, f.store.DB, 0, `SELECT count(*) FROM knowledge_kb_embedding_changes WHERE rebuild_id=?`, job)
}
