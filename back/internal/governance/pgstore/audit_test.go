package pgstore

import (
	"testing"

	"myai-knowledge/internal/governance"
)

func TestAuditActorPreservesVerifiedTokenIdentityAndOwner(t *testing.T) {
	userID, tokenID := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	for _, tc := range []struct {
		name     string
		metadata governance.AuditRequestMetadata
		wantRef  string
		wantType string
		wantName string
	}{
		{name: "user", metadata: governance.AuditRequestMetadata{}, wantRef: userID, wantType: "user"},
		{name: "management_token", metadata: governance.AuditRequestMetadata{ActorType: "api_token", ActorRef: tokenID, ActorName: "管理 Token"}, wantRef: tokenID, wantType: "api_token", wantName: "管理 Token"},
		{name: "mcp_token", metadata: governance.AuditRequestMetadata{ActorType: "mcp_token", ActorRef: tokenID, ActorName: "MCP Token"}, wantRef: tokenID, wantType: "mcp_token", wantName: "MCP Token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref, actorType, actorName := auditActor(tc.metadata, userID)
			if ref != tc.wantRef || actorType != tc.wantType || actorName != tc.wantName {
				t.Fatalf("审计主体未保留实名账号及 Token 引用：%q / %q / %q", ref, actorType, actorName)
			}
		})
	}
}
