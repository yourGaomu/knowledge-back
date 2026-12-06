package httpapi_test

import (
	"testing"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
)

func TestPostgresEmbeddingUsageAuditStoresOnlyReportedUsage(t *testing.T) {
	f, _, scope, _ := embeddingFixture(t)
	identity, err := f.svc.Identity(f.ctx, f.owner.cookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	requestID := uuid.NewString()
	ctx := governance.WithAuditRequestMetadata(f.ctx, "203.0.113.21", "synthetic embedding test", requestID)
	details := map[string]any{"call_id": uuid.NewString(), "flow": "search", "embedding_calls": 1,
		"usage_reported_calls": 1, "usage_unknown_calls": 0, "input_tokens": int64(17), "input_tokens_reported_calls": 1}
	if err := f.store.InWrite(ctx, func(tx governance.Tx) error {
		return tx.AuditEmbeddingCall(ctx, identity.User.ID, scope.Space, requestID, "success", []string{scope.KB}, details)
	}); err != nil {
		t.Fatalf("Embedding 用量审计插入失败：%v", err)
	}
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit
	    WHERE action='kb.embedding.call' AND result='success' AND actor_id=? AND space_id=? AND kb_id IS NULL AND request_id=?
	      AND changes->>'input_tokens'='17' AND changes->>'flow'='search'
	      AND changes->>'kb_ids'=? AND ip='203.0.113.21'`, identity.User.ID, scope.Space, requestID, `["`+scope.KB+`"]`)
	assertCount(t, f.ctx, f.store.DB, 1, `SELECT count(*) FROM knowledge_governance_audit
	    WHERE action='kb.embedding.call' AND request_id=? AND strpos(changes::text,'api_key')=0 AND strpos(changes::text,'query')=0`, requestID)
	page, err := f.svc.ListSpaceAuditLogs(f.ctx, f.owner.cookie.Value, scope.Space, governance.AuditFilter{KBID: scope.KB, PageSize: 20})
	if err != nil {
		t.Fatalf("按库筛选聚合 Embedding 审计失败：%v", err)
	}
	found := false
	for _, event := range page.Items {
		if event.Action == "kb.embedding.call" && event.ID > 0 {
			found = true
		}
	}
	if !found {
		t.Fatal("按知识库筛选时未返回包含该库的聚合 Embedding 审计")
	}
}
