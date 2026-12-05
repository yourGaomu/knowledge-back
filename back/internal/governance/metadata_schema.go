package governance

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxMetadataFieldsPerKB = 20        // 单知识库自定义字段数上限；固定 nested 投影不得导致 mapping 无限增长。
const MaxMetadataEnumValuesPerField = 50 // 单个 keyword 字段允许的最大枚举项数，与管理端契约一致。

var metadataKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// MetadataFieldType 是 V1 类型化元数据允许的值类型集合。
type MetadataFieldType string

const (
	MetadataKeyword MetadataFieldType = "keyword" // 精确匹配文本，可选使用枚举值限制。
	MetadataNumber  MetadataFieldType = "number"  // 有限精度数值，供类型化范围过滤。
	MetadataDate    MetadataFieldType = "date"    // YYYY-MM-DD 日期，供日期范围过滤。
	MetadataBoolean MetadataFieldType = "boolean" // true/false 布尔值。
)

// MetadataFieldInput 是创建或替换自定义元数据字段时的请求字段定义。
type MetadataFieldInput struct {
	Key         string            `json:"key"`                   // 必填、唯一的小写键，格式为 [a-z][a-z0-9_]{0,39}。
	Label       string            `json:"label"`                 // 必填显示名称，最多 50 个 Unicode 字符。
	Type        MetadataFieldType `json:"type"`                  // 必填 keyword、number、date 或 boolean。
	Required    bool              `json:"required"`              // 文档写入时是否必须提供非空值。
	Filterable  bool              `json:"filterable"`            // 是否允许进入受限类型化检索过滤投影。
	Description string            `json:"description,omitempty"` // 可选说明，最多 200 个 Unicode 字符。
	EnumValues  []string          `json:"enum_values,omitempty"` // keyword 可选枚举，最多 50 项；其他类型必须省略或为空。
}

// MetadataField 是已持久化的自定义字段定义。
type MetadataField struct {
	MetadataFieldInput
	CreatedAt time.Time `json:"created_at"` // 该字段首次建立时间；编辑其他属性时保持不变。
}

// BuiltinMetadataDef 是服务端内置且不可由知识库管理员修改的元数据字段描述。
type BuiltinMetadataDef struct {
	Key   string            `json:"key"`   // 固定内置字段键。
	Label string            `json:"label"` // 简体中文展示名称。
	Type  MetadataFieldType `json:"type"`  // 与内置值格式一致的类型。
}

// MetadataSchema 是知识库的权威自定义元数据字段定义及乐观并发版本。
type MetadataSchema struct {
	SpaceID   string               `json:"-"`       // 所属空间 UUID，仅在服务端存储边界使用。
	KBID      string               `json:"-"`       // 所属知识库 UUID，仅在服务端存储边界使用。
	Version   int                  `json:"version"` // 初始版本为 1；每次成功修改递增 1。
	Fields    []MetadataField      `json:"fields"`  // 当前字段定义；无自定义字段时为空数组。
	Builtin   []BuiltinMetadataDef `json:"builtin"` // 固定内置字段，始终由服务端生成。
	UpdatedBy string               `json:"-"`       // 最近一次修改者账号 UUID，仅用于权威持久化。
	UpdatedAt time.Time            `json:"-"`       // 最近一次定义修改时间。
}

var builtinMetadataDefinitions = []BuiltinMetadataDef{
	{Key: "doc_type", Label: "文档类型", Type: MetadataKeyword},
	{Key: "source", Label: "来源", Type: MetadataKeyword},
	{Key: "created_date", Label: "创建日期", Type: MetadataDate},
	{Key: "effective_date", Label: "生效日期", Type: MetadataDate},
}

// BuiltinMetadataDefinitions 返回内置字段定义的独立副本。
func BuiltinMetadataDefinitions() []BuiltinMetadataDef {
	return slices.Clone(builtinMetadataDefinitions)
}

// MetadataSchemaReader 提供同一 PostgreSQL 授权快照中的知识库 Schema 读取。
type MetadataSchemaReader interface {
	// MetadataSchema 根据空间及知识库 UUID 返回字段定义；无持久化自定义定义时返回版本 1 与空字段数组。
	MetadataSchema(context.Context, string, string) (MetadataSchema, error)
}

// MetadataSchemaWriter 在已授权治理事务中替换知识库的全部自定义字段定义。
type MetadataSchemaWriter interface {
	// SaveMetadataSchema 使用 expectedVersion 条件更新；版本不匹配返回 ErrMetadataSchemaStale。
	SaveMetadataSchema(context.Context, MetadataSchema, int, string, time.Time) error
}

// GetMetadataSchema 返回当前会话可读取知识库的内置与自定义元数据 Schema。
// 入参为会话凭证、space UUID、knowledge base UUID；出参未创建时为版本 1 空自定义字段定义。
func (s *Service) GetMetadataSchema(ctx context.Context, secret, space, kb string) (MetadataSchema, error) {
	var schema MetadataSchema
	err := s.kbRead(ctx, secret, space, func(reader KBReader, actor User, member Membership) error {
		// 1. 先从同一授权快照校验知识库当前内容读取权限，不泄漏受限库字段定义。
		if _, err := scopedKB(ctx, reader, space, kb, actor.ID, member.Role, false); err != nil {
			return err
		}
		// 2. 读取权威版本，并在领域边界补充不可修改的系统字段目录。
		stored, err := reader.MetadataSchema(ctx, space, kb)
		if err != nil {
			return err
		}
		schema = stored
		schema.Builtin = BuiltinMetadataDefinitions()
		return nil
	})
	return schema, err
}

// UpdateMetadataSchema 在知识库 Owner/Admin 授权事务中整体替换字段定义。
// 入参 expectedVersion 必须与当前版本一致，fields 以完整列表表达新增、编辑和删除；出参返回新版本 Schema。
func (s *Service) UpdateMetadataSchema(ctx context.Context, secret, space, kb, requestID string, expectedVersion int, inputs []MetadataFieldInput) (MetadataSchema, error) {
	var result MetadataSchema
	if !kbUUID(space) || !kbUUID(kb) || expectedVersion < 1 {
		return result, ErrValidation
	}
	// 1. 在写事务中重新确认当前活动会话和知识库管理角色，避免并发撤权后修改定义。
	digest, valid := digestSecret(secret)
	if !valid {
		return result, ErrUnauthenticated
	}
	err := s.store.InWrite(ctx, func(tx Tx) error {
		identity, err := tx.Session(ctx, digest, now())
		if err != nil {
			return err
		}
		member, err := membershipFor(identity, space)
		if err != nil {
			return err
		}
		if _, err := scopedKB(ctx, tx, space, kb, identity.User.ID, member.Role, true); err != nil {
			return err
		}
		current, err := tx.MetadataSchema(ctx, space, kb)
		if err != nil {
			return err
		}
		if current.Version != expectedVersion {
			return ErrMetadataSchemaStale
		}
		if err := validateMetadataSchemaInputs(inputs); err != nil {
			return err
		}
		// 1.1 字段键及类型创建后不可变；删除字段仍通过完整列表显式表达。
		fields, err := buildMetadataFields(current.Fields, inputs, now())
		if err != nil {
			return err
		}
		// 2. 保存新定义与版本后，仅把字段数和定义摘要写入知识库审计，不写字段标签或枚举原文。
		if err := tx.SaveMetadataSchema(ctx, MetadataSchema{SpaceID: space, KBID: kb, Version: expectedVersion + 1, Fields: fields}, expectedVersion, identity.User.ID, now()); err != nil {
			return err
		}
		// 2.1 新 Schema 可能改变可过滤字段集合；对当前所有生效文档安排可恢复的索引收敛。
		if err := tx.ScheduleMetadataSchemaProjection(ctx, space, kb, expectedVersion+1, requestID, now()); err != nil {
			return err
		}
		fingerprint := metadataSchemaFingerprint(fields)
		if err := tx.AuditKB(ctx, identity.User.ID, space, kb, requestID, "kb.metadata_schema.update", kb,
			map[string]any{"version_before": expectedVersion, "version_after": expectedVersion + 1, "field_count": len(fields), "schema_hash": fingerprint}); err != nil {
			return err
		}
		result = MetadataSchema{SpaceID: space, KBID: kb, Version: expectedVersion + 1, Fields: fields,
			Builtin: BuiltinMetadataDefinitions(), UpdatedBy: identity.User.ID, UpdatedAt: now()}
		return nil
	})
	return result, err
}

func validateMetadataSchemaInputs(fields []MetadataFieldInput) error {
	// 1. 限制字段总量、键冲突、类型、Unicode 长度和有界枚举，防止动态 mapping 膨胀。
	if len(fields) > MaxMetadataFieldsPerKB {
		return ErrValidation
	}
	reserved := make(map[string]struct{}, len(builtinMetadataDefinitions))
	for _, builtin := range builtinMetadataDefinitions {
		reserved[builtin.Key] = struct{}{}
	}
	seen := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		key, label, description := strings.TrimSpace(field.Key), strings.TrimSpace(field.Label), strings.TrimSpace(field.Description)
		if !metadataKeyPattern.MatchString(key) || utf8.RuneCountInString(label) < 1 || utf8.RuneCountInString(label) > 50 ||
			utf8.RuneCountInString(description) > 200 || !utf8.ValidString(key) || !utf8.ValidString(label) || !utf8.ValidString(description) {
			return ErrValidation
		}
		if _, exists := reserved[key]; exists {
			return ErrValidation
		}
		if _, exists := seen[key]; exists {
			return ErrValidation
		}
		seen[key] = struct{}{}
		switch field.Type {
		case MetadataKeyword:
			if len(field.EnumValues) > MaxMetadataEnumValuesPerField {
				return ErrValidation
			}
			values := make(map[string]struct{}, len(field.EnumValues))
			for _, value := range field.EnumValues {
				value = strings.TrimSpace(value)
				if value == "" || utf8.RuneCountInString(value) > 64 || !utf8.ValidString(value) {
					return ErrValidation
				}
				if _, exists := values[value]; exists {
					return ErrValidation
				}
				values[value] = struct{}{}
			}
		case MetadataNumber, MetadataDate, MetadataBoolean:
			if len(field.EnumValues) != 0 {
				return ErrValidation
			}
		default:
			return ErrValidation
		}
	}
	return nil
}

func buildMetadataFields(previous []MetadataField, inputs []MetadataFieldInput, at time.Time) ([]MetadataField, error) {
	// 1. 保留既有字段创建时间，并拒绝编辑接口绕过“键和类型创建后不可修改”的约束。
	byKey := make(map[string]MetadataField, len(previous))
	for _, field := range previous {
		byKey[field.Key] = field
	}
	fields := make([]MetadataField, 0, len(inputs))
	for _, input := range inputs {
		input.Key, input.Label, input.Description = strings.TrimSpace(input.Key), strings.TrimSpace(input.Label), strings.TrimSpace(input.Description)
		input.EnumValues = normalizeMetadataEnum(input.EnumValues)
		createdAt := at
		if old, exists := byKey[input.Key]; exists {
			if old.Type != input.Type {
				return nil, ErrValidation
			}
			createdAt = old.CreatedAt
		}
		fields = append(fields, MetadataField{MetadataFieldInput: input, CreatedAt: createdAt.UTC()})
	}
	return fields, nil
}

func normalizeMetadataEnum(values []string) []string {
	if values == nil {
		return []string{}
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, strings.TrimSpace(value))
	}
	return result
}

func metadataSchemaFingerprint(fields []MetadataField) string {
	encoded, _ := json.Marshal(fields)
	return batchFingerprint(string(encoded))
}
