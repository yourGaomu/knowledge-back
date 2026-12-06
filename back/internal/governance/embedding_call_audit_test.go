package governance

import (
	"errors"
	"testing"

	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/modelruntime"
)

func TestEmbeddingAuditDetailsKeepUsageCoverageWithoutContent(t *testing.T) {
	call := &embeddingUsageAudit{space: "space-fixture", kbIDs: []string{"kb-a", "kb-b"},
		binding:     modelruntime.Binding{EndpointID: "endpoint-fixture", Version: 3, Adapter: modelprovider.OpenAIEmbeddings, Model: "embed-fixture"},
		profileHash: "profile-fixture", flow: "search"}
	summary := modelprovider.EmbeddingUsageSnapshot{Calls: 3, ReportedCalls: 2, InputReportedCalls: 2,
		TotalReportedCalls: 1, FailedCalls: 1, InputTokens: 29, TotalTokens: 30}
	// 1. Provider 一次成功、一次返回已计费用量后响应校验失败、一次未知用量；后续索引故障不改写模型调用结果。
	outcome, details := embeddingAuditDetails(call, summary, ErrSearchUnavailable)
	if outcome != "failed" || details["embedding_calls"] != 3 || details["usage_reported_calls"] != 2 ||
		details["usage_unknown_calls"] != 1 || details["input_tokens_reported_calls"] != 2 || details["input_tokens"] != int64(29) ||
		details["failed_embedding_calls"] != 1 || details["operation_failed"] != true || details["kb_ids"].([]string)[1] != "kb-b" {
		t.Fatalf("Embedding 汇总审计字段不完整：%s / %+v", outcome, details)
	}
	for _, forbidden := range []string{"query", "text", "documents", "vector", "api_key", "credential"} {
		if _, exists := details[forbidden]; exists {
			t.Fatalf("Embedding 审计包含敏感内容字段 %q", forbidden)
		}
	}

	// 2. 调用虽成功但 OpenSearch 失败时，向量服务本身不应误记为模型失败。
	success := summary
	success.FailedCalls, success.DeniedCalls = 0, 0
	outcome, details = embeddingAuditDetails(call, success, ErrSearchUnavailable)
	if outcome != "success" || details["operation_failed"] != true {
		t.Fatalf("检索投影故障错误改变了模型调用结果：%s / %+v", outcome, details)
	}

	// 3. 出站 Gate 明确拒绝时，模型调用审计结果必须为拒绝。
	denied := modelprovider.EmbeddingUsageSnapshot{Calls: 1, FailedCalls: 1, DeniedCalls: 1}
	outcome, details = embeddingAuditDetails(call, denied, errors.New("受控拒绝"))
	if outcome != "denied" || details["usage_unknown_calls"] != 1 {
		t.Fatalf("拒绝或未知用量状态丢失：%s / %+v", outcome, details)
	}
}
