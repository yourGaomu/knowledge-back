package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"myai-knowledge/internal/governance"
)

// auditActor 将请求内已认证的 Token 身份映射到审计主体；普通会话仍记录账号 UUID。
func auditActor(metadata governance.AuditRequestMetadata, user string) (ref, actorType, actorName string) {
	if (metadata.ActorType == "api_token" || metadata.ActorType == "mcp_token") && metadata.ActorRef != "" {
		return metadata.ActorRef, metadata.ActorType, metadata.ActorName
	}
	return user, "user", ""
}

// AuditLogs 通过 PostgreSQL 权威审计表执行参数化筛选及稳定游标分页。
func (t txStore) AuditLogs(ctx context.Context, f governance.AuditFilter) ([]governance.AuditEvent, error) {
	// 1. 仅拼接固定查询片段；所有筛选值和数组均通过 GORM 参数绑定。
	query := `SELECT x.id,x.created_at,x.actor_type,NULLIF(x.actor_ref,''),
	    COALESCE(NULLIF(x.actor_name,''),NULLIF(mt.name,''),a.display_name,'系统'),
	    x.space_id,x.kb_id,x.action,x.resource_type,x.target_id,
	    COALESCE(rs.name,rk.name,rd.title,rcd.title,ri.email,rt.name),
	    x.result,x.ip::text,NULLIF(x.user_agent,''),COALESCE(x.changes,'{}'::jsonb)
	    FROM knowledge_governance_audit x
	    LEFT JOIN knowledge_accounts a ON a.id=x.actor_id
	    LEFT JOIN knowledge_mcp_tokens mt ON x.actor_type='mcp_token' AND mt.id::text=x.actor_ref
	    LEFT JOIN knowledge_spaces rs ON x.resource_type='space' AND rs.id=x.target_id
	    LEFT JOIN knowledge_bases rk ON x.resource_type='knowledge_base' AND (rk.space_id,rk.id)=(x.space_id,x.target_id)
	    LEFT JOIN knowledge_documents rd ON x.resource_type='document' AND (rd.space_id,rd.kb_id,rd.id)=(x.space_id,x.kb_id,x.target_id)
	    LEFT JOIN knowledge_document_chunks rc ON x.resource_type='chunk' AND rc.id=x.target_id
	    LEFT JOIN knowledge_document_versions rcv ON rcv.id=rc.version_id
	    LEFT JOIN knowledge_documents rcd ON rcd.id=rcv.document_id AND rcd.space_id=x.space_id AND rcd.kb_id=x.kb_id
	    LEFT JOIN knowledge_invitations ri ON x.resource_type='invitation' AND ri.id=x.target_id
	    LEFT JOIN knowledge_mcp_tokens rt ON x.resource_type='mcp_token' AND rt.id=x.target_id
	    WHERE true`
	args := make([]any, 0, 16)
	if f.SpaceID != "" {
		query += ` AND x.space_id=?`
		args = append(args, f.SpaceID)
	}
	if f.From != nil {
		query += ` AND x.created_at>=?`
		args = append(args, f.From.UTC())
	}
	if f.To != nil {
		query += ` AND x.created_at<?`
		args = append(args, f.To.UTC())
	}
	if f.ActorType != "" {
		query += ` AND x.actor_type=?`
		args = append(args, f.ActorType)
	}
	if f.ActorID != "" {
		query += ` AND x.actor_ref=?`
		args = append(args, f.ActorID)
	}
	if len(f.Actions) > 0 {
		query += ` AND x.action IN ?`
		args = append(args, f.Actions)
	}
	if len(f.Results) > 0 {
		query += ` AND x.result IN ?`
		args = append(args, f.Results)
	}
	if f.ResourceType != "" {
		query += ` AND x.resource_type=?`
		args = append(args, f.ResourceType)
	}
	if f.KBID != "" {
		query += ` AND (x.kb_id=? OR (x.action='kb.embedding.call' AND x.changes @> jsonb_build_object('kb_ids',jsonb_build_array(?::text))))`
		args = append(args, f.KBID, f.KBID)
	}
	if !f.AfterAt.IsZero() && f.AfterID > 0 {
		query += ` AND (x.created_at,x.id)<(?,?)`
		args = append(args, f.AfterAt.UTC(), f.AfterID)
	}
	query += ` ORDER BY x.created_at DESC,x.id DESC LIMIT ?`
	args = append(args, f.PageSize)
	rows, err := t.db.WithContext(ctx).Raw(query, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// 2. 数据库只返回授权查询范围内的元数据；空 details 统一转换为空对象。
	items := make([]governance.AuditEvent, 0, f.PageSize)
	for rows.Next() {
		var item governance.AuditEvent
		var actorID, spaceID, kbID, resourceID, resourceName, ip, userAgent sql.NullString
		var details []byte
		if err := rows.Scan(&item.ID, &item.At, &item.ActorType, &actorID, &item.ActorName,
			&spaceID, &kbID, &item.Action, &item.ResourceType, &resourceID, &resourceName,
			&item.Result, &ip, &userAgent, &details); err != nil {
			return nil, err
		}
		item.At = item.At.UTC()
		item.ActorID, item.SpaceID, item.KBID = nullableText(actorID), nullableText(spaceID), nullableText(kbID)
		item.ResourceID, item.ResourceName = nullableText(resourceID), nullableText(resourceName)
		item.IP, item.UserAgent = nullableText(ip), nullableText(userAgent)
		item.Details = map[string]any{}
		if len(details) > 0 {
			if err := json.Unmarshal(details, &item.Details); err != nil {
				return nil, err
			}
			if item.Details == nil {
				item.Details = map[string]any{}
			}
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// MCPCallStats 按 Token 目标 UUID 聚合调用记录，统计只依赖已提交审计行。
func (t txStore) MCPCallStats(ctx context.Context, space, tokenID string, from time.Time) (governance.MCPCallStats, error) {
	stats := governance.MCPCallStats{ByTool: map[string]int{}}
	if err := t.db.WithContext(ctx).Raw(`SELECT count(*),count(*) FILTER (WHERE result='failed'),count(*) FILTER (WHERE result='denied'),
	    count(*) FILTER (WHERE changes->>'error_code'='rate_limited')
	    FROM knowledge_governance_audit WHERE space_id=? AND action='mcp.tool_call' AND target_id=? AND created_at>=?`, space, tokenID, from.UTC()).Row().
		Scan(&stats.Calls, &stats.Errors, &stats.Denied, &stats.RateLimited); err != nil {
		return governance.MCPCallStats{}, err
	}
	rows, err := t.db.WithContext(ctx).Raw(`SELECT changes->>'tool',count(*) FROM knowledge_governance_audit
	    WHERE space_id=? AND action='mcp.tool_call' AND target_id=? AND created_at>=? GROUP BY changes->>'tool'`, space, tokenID, from.UTC()).Rows()
	if err != nil {
		return governance.MCPCallStats{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var tool string
		var count int
		if err := rows.Scan(&tool, &count); err != nil {
			return governance.MCPCallStats{}, err
		}
		if tool != "" {
			stats.ByTool[tool] = count
		}
	}
	return stats, rows.Err()
}

func nullableText(value sql.NullString) *string {
	if !value.Valid || value.String == "" {
		return nil
	}
	text := value.String
	return &text
}

var _ = time.Time{}
