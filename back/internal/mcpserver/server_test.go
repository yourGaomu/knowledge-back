package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/logfactory"
)

type invalidMCPTokenStore struct{ governance.Store }

func (invalidMCPTokenStore) MCPTokenByDigest(context.Context, []byte, time.Time) (governance.MCPToken, error) {
	return governance.MCPToken{}, governance.ErrUnauthenticated
}

type emptySearchFusion struct{}

func (emptySearchFusion) Fuse([][]governance.SearchMatch, int) []governance.SearchMatch { return nil }

func TestTokenLimiterUsesPerTokenBudgetAndRejectsInvalidLimits(t *testing.T) {
	// 1. 单 Token 的一请求/分钟预算不受其他 Token 调用影响。
	limiters := newTokenLimiters()
	if !limiters.Allow("token-a", 1) || limiters.Allow("token-a", 1) {
		t.Fatal("同一 Token 未执行独立速率限制")
	}
	if !limiters.Allow("token-b", 1) {
		t.Fatal("不同 Token 错误共享速率额度")
	}
	if limiters.Allow("token-invalid", 0) || limiters.Allow("", 60) || limiters.Allow("token-invalid", governance.MCPMaxRateLimit+1) {
		t.Fatal("速率限制接受无效 Token 或额度")
	}
}

func TestTokenLimiterReclaimsInactiveRotatedTokens(t *testing.T) {
	// 1. 令牌历史达到容量上限时，只回收完整速率窗口内未活跃的桶。
	limiters := newTokenLimiters()
	stale := time.Now().Add(-2 * inactiveMCPTokenLimiterTTL)
	for i := 0; i < maxTrackedMCPTokenLimiters; i++ {
		limiters.entries[strconv.Itoa(i)] = tokenLimiterEntry{lastSeen: stale}
	}
	if !limiters.Allow("fresh-token", 60) {
		t.Fatal("回收空闲令牌桶后，新令牌仍被容量上限永久拒绝")
	}
	if len(limiters.entries) != 1 || limiters.entries["fresh-token"].limiter == nil {
		t.Fatalf("空闲速率桶未受限回收：剩余 %d 项", len(limiters.entries))
	}
}

func TestStreamableHTTPRejectsInvalidBearerToken(t *testing.T) {
	// 1. 通过正式 Streamable HTTP Handler 验证无效 Bearer Token 在工具注册前被拒绝。
	service, err := governance.NewService(invalidMCPTokenStore{})
	if err != nil {
		t.Fatal(err)
	}
	factory, err := logfactory.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer factory.Close()
	runtime, err := New(service, &governance.DocumentService{}, &governance.SearchService{Fusion: emptySearchFusion{}}, factory.Logger("mcp.test"))
	if err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test-client","version":"1"}}}`
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer invalid-token")
	response := httptest.NewRecorder()
	runtime.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("无效 MCP Bearer Token 状态码=%d，期望 %d；响应=%s", response.Code, http.StatusUnauthorized, response.Body.String())
	}
}

func TestToolInputRejectsUnknownAndTrailingFields(t *testing.T) {
	// 1. 工具入参只允许公开 Schema 中定义的字段，拒绝未知字段和尾随 JSON。
	var input searchInput
	for _, raw := range []string{`{"kb_ids":[],"query":"test","unknown":true}`, `{} {}`} {
		if err := decodeToolInput(json.RawMessage(raw), &input); err == nil {
			t.Fatalf("接受了无效 MCP 入参：%s", raw)
		}
	}
	if err := decodeToolInput(json.RawMessage(`{"kb_ids":["a"],"query":"测试","top_k":5}`), &input); err != nil || input.Query != "测试" {
		t.Fatalf("拒绝了合法 MCP 入参：%v", err)
	}
}

func TestResponseBudgetShrinksTextWithoutDroppingSource(t *testing.T) {
	// 1. 响应预算收缩优先保留来源定位及版本标识，再截短正文并标记截断。
	output := sourceOutput{ChunkID: "chunk", DocumentID: "document", VersionID: "version", KBID: "kb", DocumentTitle: "手册",
		VersionNumber: 1, Revision: 1, Text: strings.Repeat("资料", 400), Locator: locatorOutput{}}
	bounded, truncated, err := fitResponse(output, 380)
	if err != nil || !truncated {
		t.Fatalf("未能在预算内截断响应：%v", err)
	}
	result := bounded.(sourceOutput)
	encoded, err := json.Marshal(result)
	if err != nil || len(encoded) > 380 || result.ChunkID != "chunk" || !result.Truncated || result.Text == "" {
		t.Fatalf("收缩响应破坏来源或超过预算：%s / %v", encoded, err)
	}
	if _, _, err := fitResponse(sourceOutput{ChunkID: "too-large"}, 32); err == nil || errors.Is(err, governance.ErrValidation) {
		t.Fatal("来源元数据无法满足预算时应 fail-closed")
	}
}

func TestMCPHiddenResourceErrorsPreserveInfrastructureFailures(t *testing.T) {
	// 1. 已撤权或不存在的库可以从 Token 列表中隐藏，但不得把认证/数据库故障伪装成成功空页。
	if !hiddenKnowledgeBaseError(governance.ErrForbidden) || !hiddenKnowledgeBaseError(governance.ErrNotFound) {
		t.Fatal("已撤权或不存在的知识库应从 Token 视图隐藏")
	}
	if hiddenKnowledgeBaseError(governance.ErrUnauthenticated) || hiddenKnowledgeBaseError(errors.New("database unavailable")) {
		t.Fatal("认证或基础设施故障不得被当作可忽略的知识库缺失")
	}

	// 2. 来源权限错误对外统一隐藏为不存在，数据库错误仍须进入失败审计和重试路径。
	if !errors.Is(hiddenDocumentError(governance.ErrForbidden), governance.ErrNotFound) ||
		!errors.Is(hiddenDocumentError(governance.ErrNotFound), governance.ErrNotFound) {
		t.Fatal("无权或不存在的来源应统一映射为安全的未找到结果")
	}
	storageErr := errors.New("database unavailable")
	if !errors.Is(hiddenDocumentError(storageErr), storageErr) {
		t.Fatal("来源查询的基础设施错误被错误转换成未找到")
	}
}
