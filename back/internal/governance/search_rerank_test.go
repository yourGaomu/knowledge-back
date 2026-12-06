package governance

import (
	"encoding/json"
	"testing"
	"time"

	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/modelruntime"
)

func TestRerankAuditDetailsPersistOnlyReportedUsage(t *testing.T) {
	input, total, billed, units := int64(12), int64(12), int64(9), 1.5
	binding := modelruntime.Binding{EndpointID: "endpoint-fixture", Version: 3, Adapter: modelprovider.CohereRerank}
	changes := rerankAuditDetails(binding, 4, 1250*time.Millisecond, &modelprovider.RerankUsage{
		InputTokens: &input, TotalTokens: &total, BilledInputTokens: &billed, SearchUnits: &units,
	})
	body, err := json.Marshal(changes)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got["usage_reported"] != true || got["input_tokens"] != float64(12) || got["total_tokens"] != float64(12) ||
		got["billed_input_tokens"] != float64(9) || got["search_units"] != 1.5 || got["candidate_count"] != float64(4) ||
		got["latency_ms"] != float64(1250) || got["adapter"] != modelprovider.CohereRerank {
		t.Fatalf("审计未保留供应商已报告的用量字段：%s", body)
	}
	for _, forbidden := range []string{"query", "documents", "response", "api_key", "credential"} {
		if _, exists := got[forbidden]; exists {
			t.Fatalf("审计意外包含敏感字段 %q：%s", forbidden, body)
		}
	}
	unknown := rerankAuditDetails(binding, 1, time.Millisecond, nil)
	if unknown["usage_reported"] != false {
		t.Fatal("未报告用量应保持未知")
	}
	for _, key := range []string{"input_tokens", "output_tokens", "total_tokens", "billed_input_tokens", "billed_output_tokens", "search_units"} {
		if _, exists := unknown[key]; exists {
			t.Fatalf("未知用量被填入推算值 %q", key)
		}
	}
}
