package mcpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gorm.io/gorm"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/pgstore"
	"myai-knowledge/internal/logfactory"
	"myai-knowledge/internal/mcpserver"
	"myai-knowledge/internal/postgresdb"
)

const mcpLivePassword = "Synthetic#MCP-Test-2026"

type mcpBearerTransport struct {
	base  http.RoundTripper // 测试 HTTP 传输层；不会输出或记录 Bearer Token。
	token string            // 本次联调使用的隔离数据库合成 MCP Token。
}

func (t mcpBearerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	copy := request.Clone(request.Context())
	copy.Header = request.Header.Clone()
	copy.Header.Set("Authorization", "Bearer "+t.token)
	return t.base.RoundTrip(copy)
}

type mcpLiveFusion struct{}

func (mcpLiveFusion) Fuse(_ [][]governance.SearchMatch, _ int) []governance.SearchMatch {
	return nil
}

type mcpLiveSearchIndex struct{}

func (mcpLiveSearchIndex) Destination() string { return "bm25_mcp_integration:synthetic" }

func (mcpLiveSearchIndex) Recall(context.Context, string, map[string]int64, []string, string, int) ([]governance.SearchCandidate, error) {
	return []governance.SearchCandidate{}, nil
}

// TestMCPStreamableHTTPAuthorizationAuditAndRevocation 使用隔离 PostgreSQL 与真实 SDK 客户端验证正式 MCP 协议。
func TestMCPStreamableHTTPAuthorizationAuditAndRevocation(t *testing.T) {
	dsn := os.Getenv("KNOWLEDGE_GOVERNANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未配置隔离 PostgreSQL 测试连接")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	store := mcpIsolatedStore(t, ctx, dsn)
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("隔离治理 Schema 迁移失败：%v", err)
	}
	service, err := governance.NewService(store)
	if err != nil {
		t.Fatal("隔离治理服务初始化失败")
	}
	if err := service.Bootstrap(ctx, "mcp-platform@example.test", mcpLivePassword); err != nil {
		t.Fatalf("隔离平台账号初始化失败：%v", err)
	}
	platform, err := service.Login(ctx, "mcp-platform@example.test", mcpLivePassword)
	if err != nil {
		t.Fatalf("隔离平台账号登录失败：%v", err)
	}
	invite, err := service.CreateSpace(ctx, platform.Secret, uuid.NewString(), "MCP 隔离验收空间", "synthetic integration test", "mcp-owner@example.test")
	if err != nil {
		t.Fatalf("隔离 Owner 邀请签发失败：%v", err)
	}
	owner, err := service.Accept(ctx, invite.Secret, "", uuid.NewString(), "MCP 测试 Owner", mcpLivePassword)
	if err != nil {
		t.Fatalf("隔离 Owner 邀请接受失败：%v", err)
	}
	nameA, nameB := "授权检索库", "范围外检索库"
	kbA, err := service.CreateKB(ctx, owner.Secret, invite.Space.ID, uuid.NewString(), governance.KBMutation{Name: &nameA}, governance.KBChannels{BM25: true})
	if err != nil {
		t.Fatalf("授权知识库创建失败：%v", err)
	}
	kbB, err := service.CreateKB(ctx, owner.Secret, invite.Space.ID, uuid.NewString(), governance.KBMutation{Name: &nameB}, governance.KBChannels{BM25: true})
	if err != nil {
		t.Fatalf("范围外知识库创建失败：%v", err)
	}
	issued, err := service.MCPCreateToken(ctx, owner.Secret, invite.Space.ID, uuid.NewString(), governance.MCPTokenMutation{
		Name: "集成验收 Token", Scope: governance.MCPTokenScope{Mode: "selected", KBIDs: []string{kbA.ID}},
		Tools:              []string{governance.MCPToolListKnowledgeBases, governance.MCPToolSearchKnowledge},
		RateLimitPerMinute: 60, MaxResponseTokens: 4096,
	})
	if err != nil {
		t.Fatalf("隔离 MCP Token 创建失败：%v", err)
	}

	factory, err := logfactory.Open(t.TempDir())
	if err != nil {
		t.Fatal("MCP 集成测试日志初始化失败")
	}
	defer factory.Close()
	runtime, err := mcpserver.New(service, &governance.DocumentService{},
		&governance.SearchService{Auth: service, Index: mcpLiveSearchIndex{}, Fusion: mcpLiveFusion{}}, factory.Logger("mcp.live_test"))
	if err != nil {
		t.Fatal("正式 MCP 运行时初始化失败")
	}
	server := httptest.NewServer(runtime.Handler())
	t.Cleanup(server.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "mcp-live-integration-test", Version: "1.0.0"}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint: server.URL, DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: mcpBearerTransport{base: http.DefaultTransport, token: issued.Secret}},
	}
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("官方 MCP SDK 无法初始化 Streamable HTTP 会话：%v", err)
	}
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("正式 MCP 工具目录读取失败：%v", err)
	}
	if len(tools.Tools) != 2 || tools.Tools[0].Name != governance.MCPToolListKnowledgeBases || tools.Tools[1].Name != governance.MCPToolSearchKnowledge {
		t.Fatalf("MCP 工具目录没有遵循 Token 工具白名单：%+v", tools.Tools)
	}

	// 1. 工具调用应返回所选库但不泄露同空间内 Token 未选择的库，并落入权威调用审计。
	listed, err := session.CallTool(ctx, &mcp.CallToolParams{Name: governance.MCPToolListKnowledgeBases, Arguments: map[string]any{"page_size": 20}})
	if err != nil {
		t.Fatalf("正式只读 MCP 列库调用失败：%v", err)
	}
	encoded, err := json.Marshal(listed.StructuredContent)
	if err != nil || !strings.Contains(string(encoded), kbA.ID) || strings.Contains(string(encoded), kbB.ID) {
		t.Fatalf("MCP 知识库列表未按 Token 选库范围裁切：%s / %v", encoded, err)
	}
	searched, err := session.CallTool(ctx, &mcp.CallToolParams{Name: governance.MCPToolSearchKnowledge, Arguments: map[string]any{
		"kb_ids": []string{kbA.ID}, "query": "仅含合成值的未发布知识检索", "top_k": 5,
	}})
	if err != nil {
		t.Fatalf("当前 Token 可访问的 MCP 检索调用失败：%v", err)
	}
	encoded, err = json.Marshal(searched.StructuredContent)
	if err != nil || searched.IsError || !strings.Contains(string(encoded), `"hits":[]`) {
		t.Fatalf("空发布库的正式 MCP 搜索未返回成功的空证据集合：%s / %+v / %v", encoded, searched, err)
	}

	// 2. 直接请求作用域外的同空间知识库必须被拒绝，并记录 denied，而不能访问检索服务。
	denied, err := session.CallTool(ctx, &mcp.CallToolParams{Name: governance.MCPToolSearchKnowledge, Arguments: map[string]any{
		"kb_ids": []string{kbB.ID}, "query": "合成的越权探测", "top_k": 5,
	}})
	if err != nil {
		t.Fatalf("作用域拒绝应以 MCP 工具错误返回而非协议层崩溃：%v", err)
	}
	if !denied.IsError {
		t.Fatalf("作用域外 MCP 检索没有返回拒绝结果：%+v", denied)
	}
	assertMCPAuditCounts(t, ctx, store.DB, invite.Space.ID, issued.Token.ID, 2, 1)
	if err := session.Close(); err != nil {
		t.Fatalf("MCP SDK 会话关闭失败：%v", err)
	}

	// 3. 撤销 Token 后使用同一 Bearer 再建 MCP 会话必须立刻失败。
	if _, err := service.MCPRevokeToken(ctx, owner.Secret, invite.Space.ID, issued.Token.ID, uuid.NewString()); err != nil {
		t.Fatalf("撤销隔离 MCP Token 失败：%v", err)
	}
	_, err = client.Connect(ctx, transport, nil)
	if err == nil {
		t.Fatal("已撤销的 MCP Bearer Token 仍可建立新连接")
	}
}

// mcpIsolatedStore 将真实 PostgreSQL 测试放入临时 Schema，避免触碰现有库或其他并发测试。
func mcpIsolatedStore(t *testing.T, ctx context.Context, dsn string) pgstore.Store {
	t.Helper()
	admin, pool, err := postgresdb.Open(ctx, dsn)
	if err != nil {
		t.Fatal("隔离 PostgreSQL 测试连接失败")
	}
	t.Cleanup(func() { _ = pool.Close() })
	schema := "mcp_live_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := admin.WithContext(ctx).Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatalf("MCP 临时 Schema 创建失败：%v", err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := admin.WithContext(cleanup).Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Errorf("MCP 临时 Schema 清理失败：%v", err)
		}
	})
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("MCP 集成测试需要 PostgreSQL URL 格式的隔离 DSN")
	}
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	db, schemaPool, err := postgresdb.Open(ctx, u.String())
	if err != nil {
		t.Fatal("MCP 隔离 Schema 连接失败")
	}
	t.Cleanup(func() { _ = schemaPool.Close() })
	return pgstore.Store{DB: db}
}

// assertMCPAuditCounts 检查实际持久化的 Token 调用结果，不读取或存储检索问题正文。
func assertMCPAuditCounts(t *testing.T, ctx context.Context, db *gorm.DB, space, token string, success, denied int) {
	t.Helper()
	var gotSuccess, gotDenied int
	err := db.WithContext(ctx).Raw(`SELECT count(*) FILTER (WHERE result='success'),count(*) FILTER (WHERE result='denied')
	    FROM knowledge_governance_audit WHERE space_id=? AND target_id=? AND action='mcp.tool_call'`, space, token).Row().Scan(&gotSuccess, &gotDenied)
	if err != nil {
		t.Fatal("MCP 调用审计查询失败")
	}
	if gotSuccess != success || gotDenied != denied {
		t.Fatalf("MCP 持久化审计计数为 success=%d denied=%d，期望 success=%d denied=%d", gotSuccess, gotDenied, success, denied)
	}
}
