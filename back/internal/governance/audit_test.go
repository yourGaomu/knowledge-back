package governance

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestAuditActionDefinitionsAreStableAndUnique(t *testing.T) {
	// 1. 动作字典的编码保持唯一，且名称和分组均为可展示的简体中文。
	items := AuditActionDefinitions()
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if item.Action == "" || item.Label == "" || item.Group == "" || seen[item.Action] {
			t.Fatalf("动作字典项无效或重复：%+v", item)
		}
		seen[item.Action] = true
	}
	if !seen["mcp.tool_call"] || !seen["space.update"] || !seen["doc.upload"] || !seen["doc.import_text"] ||
		!seen["model.endpoint.create"] || !seen["model.endpoint.update"] {
		t.Fatal("字典缺少当前持久化动作")
	}
	// 2. 调用方修改返回切片不得污染进程内的稳定字典。
	items[0].Action = "overwritten"
	if slices.ContainsFunc(AuditActionDefinitions(), func(item AuditActionDef) bool { return item.Action == "overwritten" }) {
		t.Fatal("动作字典返回了可变全局切片")
	}
}

func TestAuditRequestMetadataIsValidatedAndBounded(t *testing.T) {
	// 1. 请求来源只接受合法 IP，User-Agent 会移除控制字符并受字节预算限制。
	ctx := WithAuditRequestMetadata(context.Background(), "203.0.113.7", "client\n"+strings.Repeat("界", 300))
	metadata := AuditMetadataFromContext(ctx)
	if metadata.IP != "203.0.113.7" || len(metadata.UserAgent) > 512 || strings.ContainsAny(metadata.UserAgent, "\r\n") {
		t.Fatalf("审计请求元数据未正确清理：%+v", metadata)
	}
	invalid := AuditMetadataFromContext(WithAuditRequestMetadata(context.Background(), "not-an-ip", "safe"))
	if invalid.IP != "" || invalid.UserAgent != "safe" {
		t.Fatalf("无效来源 IP 未清空：%+v", invalid)
	}
}
