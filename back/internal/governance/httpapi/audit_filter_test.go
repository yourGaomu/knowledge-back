package httpapi

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestAuditFilterFromRequestBindsRepeatedFiltersAndUTCWindow(t *testing.T) {
	// 1. 接收重复动作/结果筛选，并把带时区时间统一转换为 UTC。
	r := httptest.NewRequest("GET", "/api/v1/admin/audit-logs?space_id=11111111-1111-4111-8111-111111111111&from=2026-12-03T08:00:00%2B08:00&to=2026-12-04T00:00:00Z&page_size=50&actor_type=mcp_token&actor_id=22222222-2222-4222-8222-222222222222&action=mcp.tool_call&action=doc.upload&result=success&result=failed&resource_type=chunk&kb_id=33333333-3333-4333-8333-333333333333&cursor=opaque", nil)
	filter, ok := auditFilterFromRequest(r, true)
	if !ok {
		t.Fatal("合法平台审计筛选被拒绝")
	}
	wantFrom := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	wantTo := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	if filter.PageSize != 50 || filter.ActorType != "mcp_token" || len(filter.Actions) != 2 || len(filter.Results) != 2 ||
		filter.SpaceID != "11111111-1111-4111-8111-111111111111" || filter.KBID != "33333333-3333-4333-8333-333333333333" ||
		filter.From == nil || !filter.From.Equal(wantFrom) || filter.To == nil || !filter.To.Equal(wantTo) || filter.Cursor != "opaque" {
		t.Fatalf("审计筛选字段丢失或时区转换错误：%+v", filter)
	}
}

func TestAuditFilterFromRequestRejectsCrossScopeAndMalformedValues(t *testing.T) {
	// 1. 空间接口不得接受平台级空间筛选，平台空间标识和 UUID 查询条件必须合法。
	invalid := []struct {
		query string
		admin bool
	}{
		{"?space_id=11111111-1111-4111-8111-111111111111", false},
		{"?space_id=bad", true},
		{"?actor_id=bad", true},
		{"?kb_id=bad", false},
		{"?from=not-a-time", true},
		{"?page_size=not-a-number", true},
	}
	for _, test := range invalid {
		r := httptest.NewRequest("GET", "/api/v1/audit-logs"+test.query, nil)
		if _, ok := auditFilterFromRequest(r, test.admin); ok {
			t.Errorf("接受了无效审计筛选：admin=%t query=%s", test.admin, test.query)
		}
	}
}
