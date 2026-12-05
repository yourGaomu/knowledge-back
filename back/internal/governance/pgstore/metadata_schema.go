package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"myai-knowledge/internal/governance"
)

// MetadataSchema 读取权威字段定义；尚未配置自定义字段时返回固定初始版本和空数组。
func (t txStore) MetadataSchema(ctx context.Context, space, kb string) (governance.MetadataSchema, error) {
	// 1. 查询限定知识库的 Schema；未创建记录按版本 1、无自定义字段处理。
	var schema governance.MetadataSchema
	var fields []byte
	err := t.db.WithContext(ctx).Raw(`SELECT version,fields,updated_by::text,updated_at
	    FROM knowledge_kb_metadata_schemas WHERE space_id=? AND kb_id=?`, space, kb).Row().
		Scan(&schema.Version, &fields, &schema.UpdatedBy, &schema.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return governance.MetadataSchema{SpaceID: space, KBID: kb, Version: 1, Fields: []governance.MetadataField{}}, nil
	}
	if err != nil {
		return governance.MetadataSchema{}, err
	}
	if err := json.Unmarshal(fields, &schema.Fields); err != nil {
		return governance.MetadataSchema{}, err
	}
	if schema.Fields == nil {
		return governance.MetadataSchema{}, errors.New("知识库元数据字段 JSON 必须是数组")
	}
	schema.SpaceID, schema.KBID, schema.UpdatedAt = space, kb, schema.UpdatedAt.UTC()
	return schema, nil
}

// SaveMetadataSchema 在已授权治理事务内按 expectedVersion 原子替换完整字段数组。
func (t txStore) SaveMetadataSchema(ctx context.Context, schema governance.MetadataSchema, expectedVersion int, actor string, at time.Time) error {
	// 1. 编码经领域层验证的字段数组；服务端不接受任意 JSONB mapping。
	encoded, err := json.Marshal(schema.Fields)
	if err != nil {
		return err
	}
	// 2. 对无记录 Schema 以默认版本 1 为起点，对已有行使用版本条件防止并发覆盖。
	result := t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_kb_metadata_schemas(space_id,kb_id,version,fields,updated_by,updated_at)
	    VALUES(?,?,?,?::jsonb,?,?)
	    ON CONFLICT(space_id,kb_id) DO UPDATE SET version=excluded.version,fields=excluded.fields,updated_by=excluded.updated_by,updated_at=excluded.updated_at
	    WHERE knowledge_kb_metadata_schemas.version=?`, schema.SpaceID, schema.KBID, expectedVersion+1, string(encoded), actor, at.UTC(), expectedVersion)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return governance.ErrMetadataSchemaStale
	}
	return nil
}
