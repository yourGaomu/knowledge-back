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
		!seen["api.request.denied"] || !seen["api.request.failed"] ||
		!seen["model.endpoint.create"] || !seen["model.endpoint.update"] || !seen["kb.embedding.call"] {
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

func TestAuditRequestIDIsValidatedAndCanBeAddedToExistingMetadata(t *testing.T) {
	requestID := "11111111-1111-4111-8111-111111111111"
	ctx := WithAuditRequestMetadata(context.Background(), "203.0.113.7", "client", requestID)
	ctx = WithAuditRequestID(ctx, "22222222-2222-4222-8222-222222222222")
	if got := AuditMetadataFromContext(ctx).RequestID; got != "22222222-2222-4222-8222-222222222222" {
		t.Fatalf("合法请求 ID 未覆盖旧关联标识：%s", got)
	}
	ctx = WithAuditRequestID(ctx, "not-an-id")
	if got := AuditMetadataFromContext(ctx).RequestID; got != "22222222-2222-4222-8222-222222222222" {
		t.Fatalf("无效请求 ID 覆盖了有效关联标识：%s", got)
	}
}

func TestAuditRequestScopeAcceptsOnlyUUIDs(t *testing.T) {
	ctx := WithAuditRequestScope(context.Background(), "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222")
	metadata := AuditMetadataFromContext(ctx)
	if metadata.SpaceID != "11111111-1111-4111-8111-111111111111" || metadata.KBID != "22222222-2222-4222-8222-222222222222" {
		t.Fatalf("有效审计资源范围丢失：%+v", metadata)
	}
	ctx = WithAuditRequestScope(ctx, "not-a-space", "not-a-kb")
	metadata = AuditMetadataFromContext(ctx)
	if metadata.SpaceID != "" || metadata.KBID != "" {
		t.Fatalf("无效路由资源不应沿用旧审计范围：%+v", metadata)
	}
}

func TestAuditMCPIdentityContainsOnlyTokenReference(t *testing.T) {
	ctx := WithAuditRequestID(context.Background(), "11111111-1111-4111-8111-111111111111")
	token := MCPToken{ID: "22222222-2222-4222-8222-222222222222", Name: "合成只读 Token", Status: Active,
		Owner: User{ID: "33333333-3333-4333-8333-333333333333"}}
	metadata := AuditMetadataFromContext(WithAuditMCPIdentity(ctx, token))
	if metadata.RequestID != "11111111-1111-4111-8111-111111111111" || metadata.ActorID != token.Owner.ID || metadata.ActorType != "mcp_token" ||
		metadata.ActorRef != token.ID || metadata.ActorName != token.Name {
		t.Fatalf("MCP Token 审计身份未与请求关联信息正确隔离：%+v", metadata)
	}
	if got := AuditMetadataFromContext(WithAuditMCPIdentity(ctx, MCPToken{ID: token.ID, Owner: token.Owner, Status: "revoked"})); got.ActorType != "" {
		t.Fatal("无效状态的 MCP Token 不得成为审计主体")
	}
}

func TestAuditIdentityKeepsVerifiedUserAndManagementTokenIdentity(t *testing.T) {
	userID := "33333333-3333-4333-8333-333333333333"
	tokenID := "22222222-2222-4222-8222-222222222222"
	ctx := WithAuditIdentity(context.Background(), Identity{User: User{ID: userID}, AuthMethod: AuthMethodSession})
	if got := AuditMetadataFromContext(ctx); got.ActorID != userID || got.ActorType != "" {
		t.Fatalf("浏览器用户身份未保存为已核验账号：%+v", got)
	}
	ctx = WithAuditIdentity(ctx, Identity{User: User{ID: userID}, AuthMethod: AuthMethodAPIToken, APITokenID: tokenID, APITokenName: "个人管理令牌"})
	if got := AuditMetadataFromContext(ctx); got.ActorID != userID || got.ActorType != "api_token" || got.ActorRef != tokenID || got.ActorName != "个人管理令牌" {
		t.Fatalf("管理 Token 审计主体未区分签发账号：%+v", got)
	}
}
