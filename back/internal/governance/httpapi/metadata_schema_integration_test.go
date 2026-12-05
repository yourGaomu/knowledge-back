package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/governance/pgstore"
	"myai-knowledge/internal/httpserver"
)

func TestPostgresMetadataSchemaReadUpdatePermissionsAndVersioning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	pool := isolatedDatabase(t, ctx)
	store := pgstore.Store{DB: pool}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	svc, err := governance.NewService(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Bootstrap(ctx, "metadata-schema-admin@example.test", testPassword); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	httpRouter := httpserver.New(logger)
	docs := &governance.DocumentService{Auth: svc, MetadataFilteringEnabled: true}
	if err := httpapi.Register(httpRouter, svc, origin, logger, docs, nil); err != nil {
		t.Fatal(err)
	}
	var h http.Handler = httpRouter
	platform := loginAs(t, h, "metadata-schema-admin@example.test")
	spacePath, owner, _ := provisionSpace(t, h, &platform, "metadata-schema-owner@example.test")
	viewer, _ := acceptNewMember(t, h, issueMember(t, h, spacePath, &owner, "metadata-schema-viewer@example.test", "viewer").URL, "viewer")
	kbResponse := call(h, "POST", spacePath+"/knowledge-bases", `{"name":"元数据测试库"}`, &owner, origin)
	expect(t, kbResponse, 201, "")
	var createdKB struct {
		ID string `json:"id"` // 知识库 UUID。
	}
	decodeResponse(t, kbResponse, &createdKB)
	path := spacePath + "/knowledge-bases/" + createdKB.ID + "/metadata-fields"

	// 1. 无自定义定义时返回版本 1、空字段列表和服务端固定内置字段。
	initial := call(h, "GET", path, "", &owner, "")
	expect(t, initial, 200, `"version":1`)
	expect(t, initial, 200, `"fields":[]`)
	expect(t, initial, 200, `"key":"effective_date"`)
	expect(t, call(h, "GET", path, "", &viewer, ""), 200, `"version":1`)

	// 2. Owner 可以登记受限类型字段；敏感定义正文不直接写入审计 changes。
	firstBody := `{"expected_schema_version":1,"fields":[{"key":"department","label":"适用部门","type":"keyword","required":true,"filterable":true,"enum_values":["财务","人力"]},{"key":"effective_amount","label":"生效金额","type":"number","required":false,"filterable":true}]}`
	first := call(h, "PUT", path, firstBody, &owner, origin)
	expect(t, first, 200, `"version":2`)
	expect(t, first, 200, `"created_at":`)
	var firstSchema struct {
		Version int `json:"version"` // 第一次写入后的 Schema 版本。
		Fields  []struct {
			Key       string    `json:"key"`        // 持久化字段键。
			Type      string    `json:"type"`       // 字段类型。
			CreatedAt time.Time `json:"created_at"` // 服务端生成的字段创建时间。
		} `json:"fields"` // 自定义字段列表。
	}
	decodeResponse(t, first, &firstSchema)
	if firstSchema.Version != 2 || len(firstSchema.Fields) != 2 || firstSchema.Fields[0].CreatedAt.IsZero() {
		t.Fatalf("首次 Schema 持久化结果不正确：%+v", firstSchema)
	}
	createdAt := firstSchema.Fields[0].CreatedAt

	// 3. Viewer 只能读不能写；过期版本、重复键、保留键和超额字段全部拒绝。
	expect(t, call(h, "PUT", path, `{"expected_schema_version":2,"fields":[]}`, &viewer, origin), 403, "forbidden")
	expect(t, call(h, "PUT", path, firstBody, &owner, origin), 409, "stale_schema_version")
	expect(t, call(h, "PUT", path, `{"expected_schema_version":2,"fields":[{"key":"a","label":"A","type":"keyword","required":false,"filterable":true},{"key":"a","label":"重复","type":"keyword","required":false,"filterable":true}]}`, &owner, origin), 422, "validation_failed")
	expect(t, call(h, "PUT", path, `{"expected_schema_version":2,"fields":[{"key":"source","label":"来源","type":"keyword","required":false,"filterable":true}]}`, &owner, origin), 422, "validation_failed")
	expect(t, call(h, "PUT", path, `{"expected_schema_version":2,"fields":[{"key":"missing_flags","label":"缺少选项","type":"keyword"}]}`, &owner, origin), 422, "validation_failed")
	expect(t, call(h, "PUT", path, `{"expected_schema_version":2}`, &owner, origin), 422, "validation_failed")

	// 4. 更新可变属性递增版本但保留 created_at；字段类型不可修改，且删除须显式提交完整字段数组。
	updateBody := `{"expected_schema_version":2,"fields":[{"key":"department","label":"所属部门","type":"keyword","required":false,"filterable":true,"enum_values":["财务","人力"]},{"key":"effective_amount","label":"生效金额","type":"number","required":false,"filterable":true}]}`
	updated := call(h, "PUT", path, updateBody, &owner, origin)
	expect(t, updated, 200, `"version":3`)
	var updatedSchema struct {
		Fields []struct {
			Key       string    `json:"key"`        // 自定义字段键。
			Type      string    `json:"type"`       // 不可变字段类型。
			CreatedAt time.Time `json:"created_at"` // 编辑后必须保持首次创建时间。
		} `json:"fields"` // 完整字段列表。
	}
	decodeResponse(t, updated, &updatedSchema)
	if len(updatedSchema.Fields) != 2 || !updatedSchema.Fields[0].CreatedAt.Equal(createdAt) {
		t.Fatalf("编辑后字段创建时间被覆盖：%+v", updatedSchema.Fields)
	}
	expect(t, call(h, "PUT", path, `{"expected_schema_version":3,"fields":[{"key":"department","label":"所属部门","type":"date","required":false,"filterable":true}]}`, &owner, origin), 422, "validation_failed")
	deleted := call(h, "PUT", path, `{"expected_schema_version":3,"fields":[]}`, &owner, origin)
	expect(t, deleted, 200, `"version":4`)
	expect(t, deleted, 200, `"fields":[]`)

	// 5. 每次实际修改均生成摘要审计；审计不保存枚举、标签或显示名称原文。
	assertCount(t, ctx, pool, 3, `SELECT count(*) FROM knowledge_governance_audit WHERE action='kb.metadata_schema.update' AND target_id=?`, createdKB.ID)
	assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE action='kb.metadata_schema.update' AND target_id=? AND changes::text LIKE '%财务%'`, createdKB.ID)
	assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE action='kb.metadata_schema.update' AND target_id=? AND changes::text LIKE '%所属部门%'`, createdKB.ID)
	assertCount(t, ctx, pool, 0, `SELECT count(*) FROM knowledge_governance_audit WHERE action='kb.metadata_schema.update' AND target_id=? AND changes::text LIKE '%适用部门%'`, createdKB.ID)
	var fieldsJSON []byte
	var version int
	if err := pool.WithContext(ctx).Raw(`SELECT version,fields FROM knowledge_kb_metadata_schemas WHERE space_id=? AND kb_id=?`, strings.TrimPrefix(spacePath, "/api/v1/spaces/"), createdKB.ID).Row().Scan(&version, &fieldsJSON); err != nil {
		t.Fatal(err)
	}
	var persisted []governance.MetadataField
	if err := json.Unmarshal(fieldsJSON, &persisted); err != nil || version != 4 || len(persisted) != 0 {
		t.Fatalf("字段删除未写入权威 Schema：version=%d fields=%s err=%v", version, fieldsJSON, err)
	}
}
