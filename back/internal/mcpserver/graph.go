package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"myai-knowledge/internal/governance"
)

type graphInput struct {
	KBID    string `json:"kb_id"`              // 当前 Token 可访问的单一知识库 UUID。
	Entity  string `json:"entity"`             // 实体名或包含实体名称的自然语言问句。
	MaxHops int    `json:"max_hops,omitempty"` // 可选；V1 固定为一跳。
	TopK    int    `json:"top_k,omitempty"`    // 返回的证据条数，默认 10，最多 50。
}

type graphEvidenceOutput struct {
	RelationID string       `json:"relation_id"` // 图谱关系 UUID。
	Subject    string       `json:"subject"`     // 起点实体名称。
	Relation   string       `json:"relation"`    // 有向关系名称。
	Object     string       `json:"object"`      // 终点实体名称。
	Evidence   sourceOutput `json:"evidence"`    // 权威来源标识、修订、摘录及定位。
	Span       [2]int       `json:"span"`        // 零基 Unicode 字符区间，结束坐标不包含。
}

type graphOutput struct {
	Relations []graphEvidenceOutput `json:"relations"` // 已核权的关系与证据。
	Truncated bool                  `json:"truncated"` // 触及扩展或 Token 响应预算。
}

func graphSchema() map[string]any {
	return objectSchema(map[string]any{
		"kb_id":    map[string]any{"type": "string", "format": "uuid"},
		"entity":   map[string]any{"type": "string", "minLength": 1, "maxLength": governance.SearchMaxQuery},
		"max_hops": map[string]any{"type": "integer", "minimum": 1, "maximum": 1},
		"top_k":    map[string]any{"type": "integer", "minimum": 1, "maximum": governance.SearchMaxHits},
	}, []string{"kb_id", "entity"})
}

// graphTool 接收单库、实体问句和条数上限，返回带来源的有向关系；调用沿用 Token 授权、预算及审计。
func (s *Runtime) graphTool(token governance.MCPToken, secret string, meta requestMetadata) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input graphInput
		args := req.Params.Arguments
		return s.invoke(ctx, token, secret, governance.MCPToolQueryGraph, readSingleKBID(args, "kb_id"), meta, args, &input,
			func(ctx context.Context, current governance.MCPToken) (any, string, int, error) {
				if input.MaxHops != 0 && input.MaxHops != 1 {
					return nil, "", 0, governance.ErrValidation
				}
				top := input.TopK
				if top == 0 {
					top = 10
				}
				// 1. 共享治理用例只返回已经核对当前发布和修订的关系证据。
				matches, err := s.search.QueryGraph(ctx, secret, governance.DocumentScope{Space: current.SpaceID, KB: input.KBID}, input.Entity, top)
				if err != nil {
					return nil, "", 0, err
				}
				output := graphOutput{Relations: make([]graphEvidenceOutput, 0, len(matches.Matches)), Truncated: matches.Truncated}
				for _, match := range matches.Matches {
					p := match.Passage
					output.Relations = append(output.Relations, graphEvidenceOutput{RelationID: match.Relation, Subject: match.Subject, Relation: match.RelationType, Object: match.Object,
						Evidence: sourceOutput{ChunkID: p.ID, DocumentID: p.Document, VersionID: p.Version, KBID: p.KB, DocumentTitle: p.Title, VersionNumber: p.Number, Revision: p.Revision,
							Text: p.Text, Locator: locatorOutput{Source: p.Source, Spans: p.Spans}}, Span: [2]int{match.Start, match.End}})
				}
				return output, input.KBID, len(output.Relations), nil
			})
	}
}
