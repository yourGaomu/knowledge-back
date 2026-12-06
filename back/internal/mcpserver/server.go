package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/time/rate"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/ingest"
)

const (
	serverName                 = "myai-knowledge"
	serverVersion              = "1.0.0"
	maxResponseBytes           = 1 << 20
	maxToolInputBytes          = 32 << 10
	maxTrackedMCPTokenLimiters = 10000
	inactiveMCPTokenLimiterTTL = time.Minute
)

// Runtime 持有正式只读 MCP 工具所需的治理、检索、文档和限额服务。
type Runtime struct {
	auth      *governance.Service         // 每次请求复核活动 Token、签发人和空间成员关系。
	documents *governance.DocumentService // 提供权威 Chunk 与来源位置读取。
	search    *governance.SearchService   // 与管理端共用检索授权、索引候选及权威复核逻辑。
	logger    *slog.Logger                // 由日志工厂创建的 MCP 组件记录器。
	limiters  *tokenLimiters              // 单进程 Token 速率限制器。
}

// New 校验服务装配并返回正式只读 MCP 运行时；未装配检索或文档能力时失败关闭。
func New(authService *governance.Service, documents *governance.DocumentService, search *governance.SearchService, logger *slog.Logger) (*Runtime, error) {
	if authService == nil || documents == nil || search == nil || search.Fusion == nil || logger == nil {
		return nil, errors.New("MCP 运行所需的治理、文档、检索或日志服务未装配")
	}
	return &Runtime{auth: authService, documents: documents, search: search, logger: logger, limiters: newTokenLimiters()}, nil
}

// Handler 返回带 Bearer Token 验证和无状态 Streamable HTTP 传输的标准 HTTP Handler。
func (s *Runtime) Handler() http.Handler {
	stream := mcp.NewStreamableHTTPHandler(s.serverForRequest, &mcp.StreamableHTTPOptions{
		Stateless: true, MaxRequestBodyBytes: maxToolInputBytes, PropagateRequestCancellation: true,
		Logger: s.logger,
	})
	verify := auth.RequireBearerToken(func(ctx context.Context, raw string, _ *http.Request) (*auth.TokenInfo, error) {
		token, err := s.auth.ResolveMCPToken(ctx, raw)
		if err != nil {
			return nil, auth.ErrInvalidToken
		}
		info := &auth.TokenInfo{UserID: token.Owner.ID, Extra: map[string]any{"token": token}}
		if token.ExpiresAt != nil {
			info.Expiration = token.ExpiresAt.UTC()
		}
		return info, nil
	}, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})
	return verify(stream)
}

func (s *Runtime) serverForRequest(r *http.Request) *mcp.Server {
	// 1. SDK Bearer middleware has already resolved a fresh PostgreSQL Token snapshot.
	info := auth.TokenInfoFromContext(r.Context())
	if info == nil || info.Extra == nil {
		return nil
	}
	token, ok := info.Extra["token"].(governance.MCPToken)
	if !ok || token.ID == "" {
		return nil
	}
	secret := bearerSecret(r.Header.Get("Authorization"))
	if secret == "" {
		return nil
	}
	server := mcp.NewServer(&mcp.Implementation{Name: serverName, Title: "MyAI 知识服务", Version: serverVersion}, &mcp.ServerOptions{Logger: s.logger})
	openWorld := false
	if contains(token.Tools, governance.MCPToolListKnowledgeBases) {
		server.AddTool(&mcp.Tool{Name: governance.MCPToolListKnowledgeBases, Title: "列出知识库", Description: "列出当前 MCP Token 可访问的知识库；仅返回管理描述、标签和已配置的检索通道。", InputSchema: listSchema(), Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &openWorld}}, s.listTool(token, secret, requestMeta(r)))
	}
	if contains(token.Tools, governance.MCPToolSearchKnowledge) {
		server.AddTool(&mcp.Tool{Name: governance.MCPToolSearchKnowledge, Title: "检索知识", Description: "在 Token 授权的知识库中检索已发布切片；引用正文从 PostgreSQL 权威状态复核。", InputSchema: searchSchema(), Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &openWorld}}, s.searchTool(token, secret, requestMeta(r)))
	}
	if contains(token.Tools, governance.MCPToolReadSource) {
		server.AddTool(&mcp.Tool{Name: governance.MCPToolReadSource, Title: "读取来源切片", Description: "读取授权知识库中当前生效且启用的单个切片，不提供原件下载。", InputSchema: sourceSchema(), Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &openWorld}}, s.sourceTool(token, secret, requestMeta(r)))
	}
	if contains(token.Tools, governance.MCPToolReadChunkContext) {
		server.AddTool(&mcp.Tool{Name: governance.MCPToolReadChunkContext, Title: "读取切片上下文", Description: "读取当前生效切片及同一版本内有限的启用邻接切片。", InputSchema: contextSchema(), Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &openWorld}}, s.contextTool(token, secret, requestMeta(r)))
	}
	if s.search.Graph != nil && contains(token.Tools, governance.MCPToolQueryGraph) {
		server.AddTool(&mcp.Tool{Name: governance.MCPToolQueryGraph, Title: "查询图谱关系", Description: "在授权知识库内匹配实体并返回一跳关系和当前来源证据。", InputSchema: graphSchema(), Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &openWorld}}, s.graphTool(token, secret, requestMeta(r)))
	}
	return server
}

type requestMetadata struct {
	RequestID string // Gin 最外层生成的请求关联 UUID。
	IP        string // 从直连 RemoteAddr 解析的客户端 IP，不直接信任转发头。
	UserAgent string // 清理控制字符并限制长度后的 User-Agent。
}

func requestMeta(r *http.Request) requestMetadata {
	var ip string
	if host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr)); err == nil && net.ParseIP(host) != nil {
		ip = host
	}
	return requestMetadata{RequestID: httpserver.RequestID(r.Context()), IP: ip, UserAgent: safeUserAgent(r.UserAgent())}
}

func safeUserAgent(value string) string {
	var b strings.Builder
	for _, r := range value {
		if r >= 0x20 && r != 0x7f {
			if b.Len()+utf8.RuneLen(r) > 512 {
				break
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

func bearerSecret(header string) string {
	fields := strings.Fields(header)
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return ""
	}
	return fields[1]
}

type listInput struct {
	Cursor   string `json:"cursor"`    // 当前页的服务端游标；首屏留空。
	PageSize int    `json:"page_size"` // 每页 1–100 个知识库；缺省为 20。
}

type searchInput struct {
	KBIDs []string `json:"kb_ids"` // 显式指定 1–20 个当前可读知识库 UUID。
	Query string   `json:"query"`  // 1–1000 字符检索文本，不写入审计或日志。
	TopK  int      `json:"top_k"`  // 返回 1–50 个候选；缺省为 10。
}

type sourceInput struct {
	KBID    string `json:"kb_id"`    // 当前 Token 可访问的知识库 UUID。
	ChunkID string `json:"chunk_id"` // 需要读取的当前生效切片 UUID。
}

type contextInput struct {
	KBID    string `json:"kb_id"`    // 当前 Token 可访问的知识库 UUID。
	ChunkID string `json:"chunk_id"` // 当前生效切片 UUID。
	Before  int    `json:"before"`   // 请求目标前方 1–5 个邻块；缺省为 2。
	After   int    `json:"after"`    // 请求目标后方 1–5 个邻块；缺省为 2。
}

type knowledgeBaseOutput struct {
	ID           string          `json:"id"`            // 知识库 UUID。
	Name         string          `json:"name"`          // 管理端显示名称。
	Description  string          `json:"description"`   // 管理端描述，不参与权限判断。
	Tags         []string        `json:"tags"`          // 展示标签，不参与权限判断。
	Channels     map[string]bool `json:"channels"`      // 已配置检索通道，不代表每条索引均可用。
	PublishedSeq int64           `json:"published_seq"` // 当前已发布序号。
}

type listOutput struct {
	Items      []knowledgeBaseOutput `json:"items"`       // 当前页且仍对该 Token 可读的知识库。
	NextCursor *string               `json:"next_cursor"` // 下一页游标；末页为空。
	Truncated  bool                  `json:"truncated"`   // 是否因 Token 响应预算缩短描述或省略知识库。
}

type locatorOutput struct {
	Source ingest.Source       `json:"source"` // 原始页码、标题、行号或工作表位置。
	Spans  []ingest.SourceSpan `json:"spans"`  // 版本内 IR 块序号及块内 Unicode 区间。
}

type searchHitOutput struct {
	ChunkID       string        `json:"chunk_id"`       // 权威切片 UUID。
	DocumentID    string        `json:"document_id"`    // 来源文档 UUID。
	VersionID     string        `json:"version_id"`     // 来源文档版本 UUID。
	KBID          string        `json:"kb_id"`          // 知识库 UUID。
	DocumentTitle string        `json:"document_title"` // 文档展示标题。
	VersionNumber int           `json:"version_number"` // 文档内版本号。
	Text          string        `json:"text"`           // 权威切片正文，可能按 Token 预算截断。
	HeadingPath   []string      `json:"heading_path"`   // 原始标题路径。
	Locator       locatorOutput `json:"locator"`        // 页面、行、工作表及完整 IR 区间。
	Score         float64       `json:"score"`          // 当前融合策略得分，不跨查询比较。
}

type searchOutput struct {
	Hits      []searchHitOutput `json:"hits"`      // 按统一检索策略排序并通过权威复核的命中。
	Truncated bool              `json:"truncated"` // 是否因服务或 Token 输出预算省略正文/命中。
	Retried   bool              `json:"retried"`   // 是否因发布快照切换重查。
}

type sourceOutput struct {
	ChunkID       string        `json:"chunk_id"`       // 权威切片 UUID。
	DocumentID    string        `json:"document_id"`    // 来源文档 UUID。
	VersionID     string        `json:"version_id"`     // 当前生效版本 UUID。
	KBID          string        `json:"kb_id"`          // 知识库 UUID。
	DocumentTitle string        `json:"document_title"` // 文档展示标题。
	VersionNumber int           `json:"version_number"` // 文档内版本号。
	Revision      int           `json:"revision"`       // 当前人工修订代次。
	Text          string        `json:"text"`           // 当前切片正文，可能按 Token 预算截断。
	Locator       locatorOutput `json:"locator"`        // 原始位置和来源区间。
	Truncated     bool          `json:"truncated"`      // 是否因 Token 响应预算截断正文。
}

type contextOutput struct {
	Target    sourceOutput   `json:"target"`    // 请求的当前生效切片。
	Before    []sourceOutput `json:"before"`    // 按文档顺序排列的前置邻块。
	After     []sourceOutput `json:"after"`     // 按文档顺序排列的后置邻块。
	Truncated bool           `json:"truncated"` // 服务或 Token 预算是否省略邻块/正文。
}

type toolWork func(context.Context, governance.MCPToken) (any, string, int, error)

func (s *Runtime) listTool(token governance.MCPToken, secret string, meta requestMetadata) mcp.ToolHandler {
	return func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input listInput
		result, err := s.invoke(ctx, token, secret, governance.MCPToolListKnowledgeBases, nil, meta, request.Params.Arguments, &input, func(ctx context.Context, current governance.MCPToken) (any, string, int, error) {
			pageSize := input.PageSize
			if pageSize == 0 {
				pageSize = 20
			}
			if pageSize < 1 || pageSize > 100 || len(input.Cursor) > 128 {
				return nil, "", 0, governance.ErrValidation
			}
			filtered := make([]governance.KnowledgeBase, 0, pageSize+1)
			var next *string
			if current.Scope.Mode == "selected" {
				// selected 范围必须先应用 Token 交集再分页，避免页间漏项。
				for _, id := range current.Scope.KBIDs {
					kb, err := s.auth.GetKB(ctx, secret, current.SpaceID, id, false)
					if err != nil {
						if hiddenKnowledgeBaseError(err) {
							continue
						}
						return nil, "", 0, err
					}
					filtered = append(filtered, kb)
				}
				sort.Slice(filtered, func(i, j int) bool {
					if strings.EqualFold(filtered[i].Name, filtered[j].Name) {
						return filtered[i].ID < filtered[j].ID
					}
					return strings.ToLower(filtered[i].Name) < strings.ToLower(filtered[j].Name)
				})
				start := 0
				if input.Cursor != "" {
					foundCursor := false
					for i, kb := range filtered {
						if kb.ID == input.Cursor {
							start = i + 1
							foundCursor = true
							break
						}
					}
					if !foundCursor {
						return nil, "", 0, governance.ErrValidation
					}
				}
				filtered = filtered[min(start, len(filtered)):]
				if len(filtered) > pageSize {
					cursor := filtered[pageSize-1].ID
					next = &cursor
					filtered = filtered[:pageSize]
				}
			} else {
				items, err := s.auth.ListKBs(ctx, secret, current.SpaceID, governance.KBFilter{Limit: pageSize, After: input.Cursor})
				if err != nil {
					return nil, "", 0, err
				}
				filtered = items
				if len(items) > pageSize {
					cursor := items[pageSize-1].ID
					next = &cursor
					filtered = filtered[:pageSize]
				}
			}
			result := listOutput{Items: make([]knowledgeBaseOutput, 0, len(filtered)), NextCursor: next}
			for _, kb := range filtered {
				result.Items = append(result.Items, kbOutput(kb))
			}
			return result, "", len(result.Items), nil
		})
		return result, err
	}
}

func (s *Runtime) searchTool(token governance.MCPToken, secret string, meta requestMetadata) mcp.ToolHandler {
	return func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input searchInput
		ids := readKBIDs(request.Params.Arguments)
		result, err := s.invoke(ctx, token, secret, governance.MCPToolSearchKnowledge, ids, meta, request.Params.Arguments, &input, func(ctx context.Context, current governance.MCPToken) (any, string, int, error) {
			if len(input.KBIDs) < 1 || len(input.KBIDs) > governance.SearchMaxKBs || strings.TrimSpace(input.Query) == "" || len([]rune(input.Query)) > governance.SearchMaxQuery {
				return nil, "", 0, governance.ErrValidation
			}
			top := input.TopK
			if top == 0 {
				top = 10
			}
			found, err := s.search.Search(ctx, secret, current.SpaceID, input.KBIDs, input.Query, top)
			if err != nil {
				return nil, "", 0, err
			}
			output := searchOutput{Hits: make([]searchHitOutput, 0, len(found.Matches)), Truncated: found.Truncated, Retried: found.Retried}
			for _, hit := range found.Matches {
				passage := hit.Passage
				output.Hits = append(output.Hits, searchHitOutput{ChunkID: passage.ID, DocumentID: passage.Document, VersionID: passage.Version, KBID: passage.KB,
					DocumentTitle: passage.Title, VersionNumber: passage.Number, Text: passage.Text, HeadingPath: passage.Source.HeadingPath,
					Locator: locatorOutput{Source: passage.Source, Spans: passage.Spans}, Score: hit.Score})
			}
			kb := ""
			if len(input.KBIDs) == 1 {
				kb = strings.ToLower(input.KBIDs[0])
			}
			return output, kb, len(output.Hits), nil
		})
		return result, err
	}
}

func (s *Runtime) sourceTool(token governance.MCPToken, secret string, meta requestMetadata) mcp.ToolHandler {
	return func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input sourceInput
		ids := readSingleKBID(request.Params.Arguments, "kb_id")
		result, err := s.invoke(ctx, token, secret, governance.MCPToolReadSource, ids, meta, request.Params.Arguments, &input, func(ctx context.Context, current governance.MCPToken) (any, string, int, error) {
			chunk, err := s.documents.ReadChunk(ctx, secret, governance.DocumentScope{Space: current.SpaceID, KB: strings.ToLower(input.KBID)}, strings.ToLower(input.ChunkID))
			if err != nil {
				return nil, "", 0, err
			}
			if !currentChunk(chunk) {
				return nil, "", 0, governance.ErrNotFound
			}
			document, err := s.documents.Get(ctx, secret, governance.DocumentScope{Space: current.SpaceID, KB: strings.ToLower(input.KBID)}, chunk.Version.DocumentID)
			if err != nil {
				return nil, "", 0, hiddenDocumentError(err)
			}
			if document.Current == nil || document.Current.ID != chunk.Version.ID {
				return nil, "", 0, governance.ErrNotFound
			}
			out := sourceFromChunk(chunk, document.Title)
			return out, strings.ToLower(input.KBID), 1, nil
		})
		return result, err
	}
}

func (s *Runtime) contextTool(token governance.MCPToken, secret string, meta requestMetadata) mcp.ToolHandler {
	return func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input contextInput
		ids := readSingleKBID(request.Params.Arguments, "kb_id")
		result, err := s.invoke(ctx, token, secret, governance.MCPToolReadChunkContext, ids, meta, request.Params.Arguments, &input, func(ctx context.Context, current governance.MCPToken) (any, string, int, error) {
			before, after := input.Before, input.After
			if before == 0 {
				before = 2
			}
			if after == 0 {
				after = 2
			}
			found, err := s.documents.ReadChunkContext(ctx, secret, governance.DocumentScope{Space: current.SpaceID, KB: strings.ToLower(input.KBID)}, strings.ToLower(input.ChunkID), before, after)
			if err != nil {
				return nil, "", 0, err
			}
			if !currentChunk(found.Target) {
				return nil, "", 0, governance.ErrNotFound
			}
			document, err := s.documents.Get(ctx, secret, governance.DocumentScope{Space: current.SpaceID, KB: strings.ToLower(input.KBID)}, found.Target.Version.DocumentID)
			if err != nil {
				return nil, "", 0, hiddenDocumentError(err)
			}
			if document.Current == nil || document.Current.ID != found.Target.Version.ID {
				return nil, "", 0, governance.ErrNotFound
			}
			out := contextOutput{Target: sourceFromChunk(found.Target, document.Title), Truncated: found.Truncated,
				Before: make([]sourceOutput, 0, len(found.Before)), After: make([]sourceOutput, 0, len(found.After))}
			for _, chunk := range found.Before {
				out.Before = append(out.Before, sourceFromChunk(chunk, document.Title))
			}
			for _, chunk := range found.After {
				out.After = append(out.After, sourceFromChunk(chunk, document.Title))
			}
			return out, strings.ToLower(input.KBID), 1 + len(out.Before) + len(out.After), nil
		})
		return result, err
	}
}

func (s *Runtime) invoke(ctx context.Context, snapshot governance.MCPToken, secret, tool string, initialKBs []string, meta requestMetadata, raw json.RawMessage, input any, work toolWork) (*mcp.CallToolResult, error) {
	started := time.Now()
	ctx = governance.WithAuditRequestID(ctx, meta.RequestID)
	// 1. 每次工具调用重新校验 Token、空间成员和白名单，不依赖初始化时的授权快照。
	readCtx, token, authErr := s.auth.AuthorizeMCPCall(ctx, secret, snapshot.ID, tool, initialKBs)
	if authErr != nil {
		return s.finish(ctx, snapshot, tool, meta, started, nil, 0, authErr)
	}
	// 2. 每 Token 使用独立进程内速率预算；达到预算后在任何知识读取前拒绝。
	if !s.limiters.Allow(token.ID, token.RateLimitPerMinute) {
		return s.finish(ctx, token, tool, meta, started, nil, 0, governance.ErrMCPRateLimited)
	}
	// 3. 严格解码本次工具参数；拒绝超限、未知字段或尾随 JSON。
	if len(raw) > maxToolInputBytes {
		return s.finish(ctx, token, tool, meta, started, nil, 0, governance.ErrValidation)
	}
	if err := decodeToolInput(raw, input); err != nil {
		return s.finish(ctx, token, tool, meta, started, nil, 0, governance.ErrValidation)
	}
	// 4. 解码知识库参数后再次做完整交集授权，再运行只读用例。
	kbIDs := toolKBIDs(tool, input)
	if len(kbIDs) > 0 {
		readCtx, token, authErr = s.auth.AuthorizeMCPCall(readCtx, secret, snapshot.ID, tool, kbIDs)
		if authErr != nil {
			return s.finish(ctx, snapshot, tool, meta, started, nil, 0, authErr)
		}
	}
	readCtx = governance.WithAuditMCPIdentity(readCtx, token)
	output, kb, count, err := work(readCtx, token)
	// 5. 返回内容前再次复核凭证范围及目标库授权，取消在调用期间已被撤销的读取。
	if err == nil {
		_, _, err = s.auth.AuthorizeMCPCall(readCtx, secret, snapshot.ID, tool, kbIDs)
	}
	return s.finish(ctx, token, tool, meta, started, output, count, err, kb)
}

func (s *Runtime) finish(ctx context.Context, token governance.MCPToken, tool string, meta requestMetadata, started time.Time, output any, count int, workErr error, kbID ...string) (*mcp.CallToolResult, error) {
	// 1. 先应用响应预算；预算失败也须以失败结果审计，且不得返回部分内容。
	result := "success"
	code := ""
	var bounded any
	if workErr != nil {
		result = "failed"
		code = "tool_failed"
		if errors.Is(workErr, governance.ErrForbidden) || errors.Is(workErr, governance.ErrNotFound) || errors.Is(workErr, governance.ErrUnauthenticated) || errors.Is(workErr, governance.ErrMCPToolForbidden) {
			result, code = "denied", "access_denied"
		}
		if errors.Is(workErr, governance.ErrMCPRateLimited) {
			result, code = "denied", "rate_limited"
		}
		if errors.Is(workErr, governance.ErrValidation) {
			code = "validation_failed"
		}
	} else {
		var err error
		bounded, _, err = fitResponse(output, responseBudget(token.MaxResponseTokens))
		if err != nil {
			workErr, result, code = governance.ErrMCPResponseBudget, "failed", "response_budget_exceeded"
		}
	}
	kb := ""
	if len(kbID) > 0 {
		kb = kbID[0]
	}
	auditErr := s.auth.RecordMCPCall(ctx, governance.MCPCallAudit{Token: token, RequestID: meta.RequestID, Tool: tool, Result: result,
		KBID: kb, IP: meta.IP, UserAgent: meta.UserAgent, LatencyMS: time.Since(started).Milliseconds(), ResultCount: count, ErrorCode: code})
	if auditErr != nil {
		s.logger.Error("MCP 工具审计写入失败", "event", "mcp.audit_write_failed", "request_id", meta.RequestID, "token_id", token.ID, "tool", tool, "cause_type", fmt.Sprintf("%T", auditErr))
		return toolError("审计记录暂时不可用，未返回知识内容"), nil
	}
	// 2. 内部错误只映射为稳定安全文本，不把查询、正文或依赖响应回显给调用方。
	if workErr != nil {
		return toolError(publicToolError(workErr)), nil
	}
	// 3. 序列化最终结构并再次核对字节上限，防止预算处理存在遗漏。
	encoded, err := json.Marshal(bounded)
	if err != nil || len(encoded) > responseBudget(token.MaxResponseTokens) {
		return toolError("响应超过当前凭证的输出预算"), nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("%s 已完成。", tool)}}, StructuredContent: bounded}, nil
}

func decodeToolInput(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("工具参数包含额外 JSON 数据")
	}
	return nil
}

func toolKBIDs(tool string, input any) []string {
	switch value := input.(type) {
	case *searchInput:
		return value.KBIDs
	case *sourceInput:
		return []string{value.KBID}
	case *contextInput:
		return []string{value.KBID}
	case *graphInput:
		return []string{value.KBID}
	default:
		return nil
	}
}

func readKBIDs(raw json.RawMessage) []string {
	var value struct {
		KBIDs []string `json:"kb_ids"` // 请求中显式指定的知识库 UUID。
	}
	_ = json.Unmarshal(raw, &value)
	return value.KBIDs
}

func readSingleKBID(raw json.RawMessage, field string) []string {
	var value map[string]string
	_ = json.Unmarshal(raw, &value)
	if value == nil || value[field] == "" {
		return nil
	}
	return []string{value[field]}
}

func currentChunk(chunk governance.Chunk) bool {
	return chunk.Version.Status == "completed" && chunk.Version.PublishedSeq > 0 && chunk.Version.SupersededSeq == 0 && !chunk.Version.Withdrawn && chunk.Disabled == nil
}

func sourceFromChunk(chunk governance.Chunk, title string) sourceOutput {
	return sourceOutput{ChunkID: chunk.ID, DocumentID: chunk.Version.DocumentID, VersionID: chunk.Version.ID, KBID: chunk.Version.Scope.KB,
		DocumentTitle: title, VersionNumber: chunk.Version.Number, Revision: chunk.Revision, Text: chunk.Text,
		Locator: locatorOutput{Source: chunk.Source, Spans: chunk.Spans}}
}

func kbOutput(kb governance.KnowledgeBase) knowledgeBaseOutput {
	return knowledgeBaseOutput{ID: kb.ID, Name: kb.Name, Description: kb.Description, Tags: kb.Tags,
		Channels: map[string]bool{"bm25": kb.Channels.BM25, "vector": kb.Channels.Vector, "graph": kb.Channels.Graph}, PublishedSeq: kb.PublishedSeq}
}

func listSchema() map[string]any {
	return objectSchema(map[string]any{"cursor": map[string]any{"type": "string", "maxLength": 128, "description": "上一页响应中的 next_cursor；第一页留空。"},
		"page_size": map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 20, "description": "每页知识库数量。"}}, nil)
}

func searchSchema() map[string]any {
	return objectSchema(map[string]any{"kb_ids": map[string]any{"type": "array", "minItems": 1, "maxItems": governance.SearchMaxKBs, "items": map[string]any{"type": "string", "format": "uuid"}, "description": "当前 Token 可读的知识库 UUID 列表。"},
		"query": map[string]any{"type": "string", "minLength": 1, "maxLength": governance.SearchMaxQuery, "description": "检索文本。"},
		"top_k": map[string]any{"type": "integer", "minimum": 1, "maximum": governance.SearchMaxHits, "default": 10, "description": "最多返回的切片数。"}}, []string{"kb_ids", "query"})
}

func sourceSchema() map[string]any {
	return objectSchema(map[string]any{"kb_id": map[string]any{"type": "string", "format": "uuid", "description": "切片所属知识库 UUID。"},
		"chunk_id": map[string]any{"type": "string", "format": "uuid", "description": "当前生效切片 UUID。"}}, []string{"kb_id", "chunk_id"})
}

func contextSchema() map[string]any {
	return objectSchema(map[string]any{"kb_id": map[string]any{"type": "string", "format": "uuid", "description": "切片所属知识库 UUID。"},
		"chunk_id": map[string]any{"type": "string", "format": "uuid", "description": "当前生效目标切片 UUID。"},
		"before":   map[string]any{"type": "integer", "minimum": 1, "maximum": 5, "default": 2, "description": "读取目标之前的邻块数量。"},
		"after":    map[string]any{"type": "integer", "minimum": 1, "maximum": 5, "default": 2, "description": "读取目标之后的邻块数量。"}}, []string{"kb_id", "chunk_id"})
}

func objectSchema(properties map[string]any, required []string) map[string]any {
	schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func responseBudget(tokens int) int {
	return min(max(tokens*4, 1024), maxResponseBytes)
}

func fitResponse(value any, budget int) (any, bool, error) {
	// 1. 首轮编码在限定响应 DTO 后运行；不读取或记录正文到日志。
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, false, err
	}
	if len(encoded) <= budget {
		return value, false, nil
	}
	// 2. 超预算时优先保留来源元数据，先收缩文本，再丢弃最末尾的结果。
	truncated := true
	for len(encoded) > budget {
		switch output := value.(type) {
		case listOutput:
			if len(output.Items) == 0 {
				return nil, true, errors.New("知识库元数据超出响应预算")
			}
			last := len(output.Items) - 1
			if len(output.Items[last].Description) > 64 {
				output.Items[last].Description = shrinkUTF8(output.Items[last].Description)
			} else {
				output.Items = output.Items[:last]
			}
			output.Truncated = true
			value = output
		case searchOutput:
			if len(output.Hits) == 0 {
				return nil, true, errors.New("检索元数据超出响应预算")
			}
			last := len(output.Hits) - 1
			if len(output.Hits[last].Text) > 64 {
				output.Hits[last].Text = shrinkUTF8(output.Hits[last].Text)
			} else {
				output.Hits = output.Hits[:last]
			}
			output.Truncated = true
			value = output
		case graphOutput:
			if len(output.Relations) == 0 {
				return nil, true, errors.New("图谱响应超出预算")
			}
			output.Relations = output.Relations[:len(output.Relations)-1]
			output.Truncated = true
			value = output
		case sourceOutput:
			if len(output.Text) <= 64 {
				return nil, true, errors.New("来源定位元数据超出响应预算")
			}
			output.Text = shrinkUTF8(output.Text)
			output.Truncated = true
			value = output
		case contextOutput:
			output.Truncated = true
			if len(output.After) > 0 {
				output.After = output.After[:len(output.After)-1]
			} else if len(output.Before) > 0 {
				output.Before = output.Before[1:]
			} else if len(output.Target.Text) > 64 {
				output.Target.Text = shrinkUTF8(output.Target.Text)
				output.Target.Truncated = true
			} else {
				return nil, true, errors.New("来源定位元数据超出响应预算")
			}
			value = output
		default:
			return nil, true, errors.New("响应类型没有预算收缩策略")
		}
		encoded, err = json.Marshal(value)
		if err != nil {
			return nil, true, err
		}
	}
	return value, truncated, nil
}

func trimUTF8(value string, maxBytes int) string {
	if maxBytes < 1 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	cut := maxBytes
	for cut > 0 && !utf8.ValidString(value[:cut]) {
		cut--
	}
	return value[:cut]
}

func shrinkUTF8(value string) string {
	if len(value) <= 64 {
		return ""
	}
	return trimUTF8(value, len(value)/2)
}

func toolError(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: message}}, IsError: true}
}

func publicToolError(err error) string {
	switch {
	case errors.Is(err, governance.ErrValidation):
		return "工具参数不符合要求，请检查知识库范围和字段格式。"
	case errors.Is(err, governance.ErrMCPRateLimited):
		return "该 MCP Token 已达到调用速率限制，请稍后重试。"
	case errors.Is(err, governance.ErrMCPResponseBudget):
		return "结果超过该 MCP Token 的响应预算，请缩小检索范围或提高凭证预算。"
	case errors.Is(err, governance.ErrMCPToolForbidden):
		return "该 MCP Token 未获准使用此只读工具。"
	case errors.Is(err, governance.ErrForbidden), errors.Is(err, governance.ErrNotFound), errors.Is(err, governance.ErrUnauthenticated):
		return "请求的知识库或内容不可访问。"
	case errors.Is(err, governance.ErrSearchUnavailable):
		return "检索服务暂时不可用，请稍后重试。"
	case errors.Is(err, governance.ErrSearchChanged):
		return "知识库发布状态刚刚变化，请重新检索。"
	default:
		return "只读工具执行失败，请稍后重试。"
	}
}

func contains(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

// hiddenKnowledgeBaseError 仅把已撤权或不存在的库当作 Token 范围内的隐藏项目；认证和存储故障必须中止整页。
func hiddenKnowledgeBaseError(err error) bool {
	return errors.Is(err, governance.ErrForbidden) || errors.Is(err, governance.ErrNotFound)
}

// hiddenDocumentError 对外隐藏不存在或无权读取的文档，但保留基础设施错误供审计分类和安全重试。
func hiddenDocumentError(err error) error {
	if errors.Is(err, governance.ErrForbidden) || errors.Is(err, governance.ErrNotFound) {
		return governance.ErrNotFound
	}
	return err
}

type tokenLimiters struct {
	mu      sync.Mutex
	entries map[string]tokenLimiterEntry
}

type tokenLimiterEntry struct {
	limiter  *rate.Limiter // 当前 Token 的进程内速率桶。
	lastSeen time.Time     // 最近一次调用时刻；空闲超出一个速率窗口后允许回收。
}

func newTokenLimiters() *tokenLimiters {
	return &tokenLimiters{entries: make(map[string]tokenLimiterEntry)}
}

func (l *tokenLimiters) Allow(id string, perMinute int) bool {
	if id == "" || perMinute < 1 || perMinute > governance.MCPMaxRateLimit {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	entry, exists := l.entries[id]
	if !exists {
		// 1. 限制凭证轮换累计的缓存量；仅清除至少一个完整速率窗口未活跃的桶。
		if len(l.entries) >= maxTrackedMCPTokenLimiters {
			for key, candidate := range l.entries {
				if now.Sub(candidate.lastSeen) >= inactiveMCPTokenLimiterTTL {
					delete(l.entries, key)
				}
			}
			if len(l.entries) >= maxTrackedMCPTokenLimiters {
				return false
			}
		}
		entry.limiter = rate.NewLimiter(rate.Limit(float64(perMinute)/60), perMinute)
	}
	entry.lastSeen = now
	entry.limiter.SetLimit(rate.Limit(float64(perMinute) / 60))
	entry.limiter.SetBurst(perMinute)
	l.entries[id] = entry
	return entry.limiter.Allow()
}
