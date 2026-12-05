package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"myai-knowledge/internal/governance"
)

const modelEndpointColumns = `e.id,e.name,e.adapter,e.base_url,e.host,e.category,e.capabilities,e.status,e.allowed_spaces_mode,e.allowed_space_ids,e.internal_cidrs,
	e.version,e.created_by,e.created_at,e.updated_at,EXISTS(SELECT 1 FROM knowledge_platform_model_credentials c WHERE c.endpoint_id=e.id AND c.status<>'revoked')`

// ModelEndpoints 读取平台审核的模型端点列表，按 UUID 排序且不包含任何凭证。
func (s Store) ModelEndpoints(ctx context.Context) ([]governance.ModelEndpoint, error) {
	return (txStore{s.DB}).ModelEndpoints(ctx)
}

// ModelEndpoints 在当前存储快照读取端点目录，供事务接口和只读目录共用。
func (t txStore) ModelEndpoints(ctx context.Context) ([]governance.ModelEndpoint, error) {
	rows, err := t.db.WithContext(ctx).Raw(`SELECT ` + modelEndpointColumns + ` FROM knowledge_model_endpoints e ORDER BY e.id`).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]governance.ModelEndpoint, 0)
	for rows.Next() {
		endpoint, err := scanModelEndpoint(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, endpoint)
	}
	return items, rows.Err()
}

// ModelEndpoint 按 UUID 读取单个已登记端点；不存在时返回 governance.ErrNotFound。
func (s Store) ModelEndpoint(ctx context.Context, id string) (governance.ModelEndpoint, error) {
	return (txStore{s.DB}).ModelEndpoint(ctx, id)
}

// ModelEndpoint 在写事务中按 UUID 读取端点配置，供平台管理员变更用例复核当前版本。
func (t txStore) ModelEndpoint(ctx context.Context, id string) (governance.ModelEndpoint, error) {
	row := t.db.WithContext(ctx).Raw(`SELECT `+modelEndpointColumns+` FROM knowledge_model_endpoints e WHERE e.id=?`, id).Row()
	endpoint, err := scanModelEndpoint(row)
	if errors.Is(err, sql.ErrNoRows) {
		return governance.ModelEndpoint{}, governance.ErrNotFound
	}
	return endpoint, err
}

// scanModelEndpoint 解码受信 JSONB 数组；损坏记录视为存储错误而非返回伪造默认值。
func scanModelEndpoint(row scanner) (governance.ModelEndpoint, error) {
	var endpoint governance.ModelEndpoint
	var capabilities, spaces, cidrs []byte
	err := row.Scan(&endpoint.ID, &endpoint.Name, &endpoint.Adapter, &endpoint.BaseURL, &endpoint.Host,
		&endpoint.Category, &capabilities, &endpoint.Status, &endpoint.AllowedSpaces.Mode, &spaces, &cidrs,
		&endpoint.Version, &endpoint.CreatedBy.ID, &endpoint.CreatedAt, &endpoint.UpdatedAt, &endpoint.SharedCredentialAvailable)
	if err != nil {
		return governance.ModelEndpoint{}, err
	}
	if err := json.Unmarshal(capabilities, &endpoint.Capabilities); err != nil {
		return governance.ModelEndpoint{}, err
	}
	if err := json.Unmarshal(spaces, &endpoint.AllowedSpaces.SpaceIDs); err != nil {
		return governance.ModelEndpoint{}, err
	}
	if err := json.Unmarshal(cidrs, &endpoint.InternalCIDRs); err != nil {
		return governance.ModelEndpoint{}, err
	}
	if endpoint.Capabilities == nil || endpoint.AllowedSpaces.SpaceIDs == nil || endpoint.InternalCIDRs == nil {
		return governance.ModelEndpoint{}, errors.New("模型端点数组字段为空值")
	}
	return endpoint, nil
}

// SaveModelEndpoint 在治理事务内创建或更新规范化端点配置；唯一名称冲突映射为公开业务错误。
func (t txStore) SaveModelEndpoint(ctx context.Context, endpoint governance.ModelEndpoint, create bool) error {
	capabilities, err := json.Marshal(endpoint.Capabilities)
	if err != nil {
		return err
	}
	spaceIDs, err := json.Marshal(endpoint.AllowedSpaces.SpaceIDs)
	if err != nil {
		return err
	}
	cidrs, err := json.Marshal(endpoint.InternalCIDRs)
	if err != nil {
		return err
	}
	var result *gorm.DB
	if create {
		result = t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_model_endpoints
		    (id,name,adapter,base_url,host,category,capabilities,status,allowed_spaces_mode,allowed_space_ids,internal_cidrs,version,created_by,created_at,updated_at)
		    VALUES(?,?,?,?,?,?,?::jsonb,?,?,?::jsonb,?::jsonb,?,?,?,?)`, endpoint.ID, endpoint.Name, endpoint.Adapter, endpoint.BaseURL, endpoint.Host,
			endpoint.Category, string(capabilities), endpoint.Status, endpoint.AllowedSpaces.Mode, string(spaceIDs), string(cidrs), endpoint.Version,
			endpoint.CreatedBy.ID, endpoint.CreatedAt, endpoint.UpdatedAt)
	} else {
		result = t.db.WithContext(ctx).Exec(`UPDATE knowledge_model_endpoints SET name=?,adapter=?,base_url=?,host=?,category=?,capabilities=?::jsonb,
		    status=?,allowed_spaces_mode=?,allowed_space_ids=?::jsonb,internal_cidrs=?::jsonb,version=?,updated_at=? WHERE id=?`,
			endpoint.Name, endpoint.Adapter, endpoint.BaseURL, endpoint.Host, endpoint.Category, string(capabilities), endpoint.Status,
			endpoint.AllowedSpaces.Mode, string(spaceIDs), string(cidrs), endpoint.Version, endpoint.UpdatedAt, endpoint.ID)
	}
	if result.Error != nil {
		var pgErr *pgconn.PgError
		if errors.As(result.Error, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "knowledge_model_endpoints_name" {
			return governance.ErrModelEndpointName
		}
		return result.Error
	}
	if !create && result.RowsAffected != 1 {
		return governance.ErrNotFound
	}
	return nil
}

// AuditModelEndpoint 在平台审计中记录端点配置变化摘要，不记录 Base URL、CIDR 或 Key 原文。
func (t txStore) AuditModelEndpoint(ctx context.Context, actor, endpoint, requestID, action string, changes map[string]any) error {
	encoded, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	metadata := governance.AuditMetadataFromContext(ctx)
	ref, actorType, actorName := auditActor(metadata, actor)
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_governance_audit
	    (actor_id,actor_ref,actor_type,actor_name,space_id,action,request_id,target_id,resource_type,ip,user_agent,changes)
	    VALUES(?,?,?,NULLIF(?,''),NULL,?,?,?,'model_endpoint',NULLIF(?,'')::inet,NULLIF(?,''),?::jsonb)`,
		actor, ref, actorType, actorName, action, requestID, endpoint, metadata.IP, metadata.UserAgent, string(encoded)).Error
}
