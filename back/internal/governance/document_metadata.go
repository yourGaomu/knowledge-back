package governance

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxMetadataAttributesPerDocument = 20 // 单文档非空自定义属性数量上限。
	MaxMetadataValueLength           = 64 // keyword 文本及内置短文本的 Unicode 字符上限。
)

// MetadataIndexAttribute 是固定 nested mapping 中的一个类型化文档筛选值。
type MetadataIndexAttribute struct {
	Key     string   `json:"key"`                     // Schema 或内置元数据中的稳定字段键。
	Type    string   `json:"type"`                    // keyword、number、date 或 boolean。
	Keyword *string  `json:"value_keyword,omitempty"` // keyword 类型的精确匹配值。
	Number  *float64 `json:"value_number,omitempty"`  // number 类型的有限精度数值。
	Date    *string  `json:"value_date,omitempty"`    // date 类型的 YYYY-MM-DD 日期。
	Boolean *bool    `json:"value_boolean,omitempty"` // boolean 类型的布尔值。
}

// BuildMetadataIndexAttributes 将内置值和已声明为 filterable 的自定义值转为有界索引字段。
func BuildMetadataIndexAttributes(schema MetadataSchema, builtin, custom map[string]any) ([]MetadataIndexAttribute, error) {
	attrs := make([]MetadataIndexAttribute, 0, len(builtin)+len(custom))
	for _, field := range builtinMetadataDefinitions {
		value, exists := builtin[field.Key]
		if !exists || value == nil {
			continue
		}
		attribute, err := typedMetadataIndexAttribute(field.Key, field.Type, value)
		if err != nil {
			return nil, err
		}
		attrs = append(attrs, attribute)
	}
	for _, field := range schema.Fields {
		if !field.Filterable {
			continue
		}
		value, exists := custom[field.Key]
		if !exists || value == nil {
			continue
		}
		attribute, err := typedMetadataIndexAttribute(field.Key, field.Type, value)
		if err != nil {
			return nil, err
		}
		attrs = append(attrs, attribute)
	}
	sort.Slice(attrs, func(i, j int) bool { return attrs[i].Key < attrs[j].Key })
	return attrs, nil
}

func typedMetadataIndexAttribute(key string, fieldType MetadataFieldType, value any) (MetadataIndexAttribute, error) {
	attribute := MetadataIndexAttribute{Key: key, Type: string(fieldType)}
	switch fieldType {
	case MetadataKeyword:
		text, ok := value.(string)
		if !ok || !utf8.ValidString(text) || strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > MaxMetadataValueLength {
			return MetadataIndexAttribute{}, ErrValidation
		}
		text = strings.TrimSpace(text)
		attribute.Keyword = &text
	case MetadataDate:
		text, ok := value.(string)
		if !ok || !utf8.ValidString(text) {
			return MetadataIndexAttribute{}, ErrValidation
		}
		if _, err := time.Parse("2006-01-02", text); err != nil {
			return MetadataIndexAttribute{}, ErrValidation
		}
		attribute.Date = &text
	case MetadataNumber:
		number, ok := metadataNumber(value)
		if !ok {
			return MetadataIndexAttribute{}, ErrValidation
		}
		attribute.Number = &number
	case MetadataBoolean:
		boolean, ok := value.(bool)
		if !ok {
			return MetadataIndexAttribute{}, ErrValidation
		}
		attribute.Boolean = &boolean
	default:
		return MetadataIndexAttribute{}, ErrValidation
	}
	return attribute, nil
}

// UpdateMetadata 在一次授权事务内校验并保存文档资料、类型化元数据及索引投影任务。
// 入参为当前会话、目标空间/知识库/文档、请求关联 UUID 和带 expected_metadata_version 的 PATCH；出参为更新后的权威文档详情。
func (s *DocumentService) UpdateMetadata(ctx context.Context, secret string, scope DocumentScope, id, requestID string, mutation DocumentMetadataMutation) (Document, error) {
	var result Document
	if !s.MetadataFilteringEnabled {
		return result, ErrSearchUnavailable
	}
	if !kbUUID(scope.Space) || !kbUUID(scope.KB) || !kbUUID(id) || mutation.ExpectedVersion < 1 ||
		(mutation.Title == nil && mutation.Tags == nil && mutation.Builtin == nil && mutation.Metadata == nil) {
		return result, ErrValidation
	}
	err := s.write(ctx, secret, scope, false, func(tx Tx, actor User) error {
		// 1. 在同一写事务中复核文档写权限、知识库状态、Schema 与当前元数据版本。
		current, err := tx.Document(ctx, scope, id)
		if err != nil {
			return err
		}
		if current.MetadataVersion == 0 {
			current.MetadataVersion = 1
		}
		if current.MetadataVersion != mutation.ExpectedVersion {
			return ErrDocumentMetadataStale
		}
		member, err := tx.Member(ctx, scope.Space, actor.ID)
		if err != nil {
			return err
		}
		kb, err := scopedKB(ctx, tx, scope.Space, scope.KB, actor.ID, member.Role, false)
		if err != nil {
			return err
		}
		schema, err := tx.MetadataSchema(ctx, scope.Space, scope.KB)
		if err != nil {
			return err
		}

		// 2. 合并未提交字段；标签仍复用知识库既有规范化和数量限制。
		title := current.Title
		if mutation.Title != nil {
			title = strings.TrimSpace(*mutation.Title)
			if !kbText(title, 255) || !utf8.ValidString(title) {
				return ErrValidation
			}
		}
		tags := append([]string(nil), current.Tags...)
		if mutation.Tags != nil {
			meta := KnowledgeBase{Tags: append([]string(nil), current.Tags...)}
			if err := applyKBMutation(&meta, KBMutation{Tags: mutation.Tags}); err != nil {
				return err
			}
			tags = meta.Tags
		}
		builtin, err := normalizeBuiltinMetadata(current, mutation.Builtin)
		if err != nil {
			return err
		}
		custom := cloneMetadataMap(current.Metadata)
		if mutation.Metadata != nil {
			custom = cloneMetadataMap(*mutation.Metadata)
		}
		if err := validateDocumentMetadata(schema, custom); err != nil {
			return err
		}
		titleChanged := title != current.Title
		tagsChanged := !reflect.DeepEqual(tags, current.Tags)
		if title == current.Title && reflect.DeepEqual(tags, current.Tags) &&
			metadataValuesEqual(builtin, current.BuiltinMetadata) && metadataValuesEqual(custom, current.Metadata) {
			result = current
			return nil
		}

		// 3. 使用完整规范值执行一次乐观并发更新；数据库冲突不会覆盖他人提交。
		at := now()
		if err := tx.SaveDocumentMetadata(ctx, scope, id, mutation.ExpectedVersion, title, tags, builtin, custom, at); err != nil {
			return err
		}
		current.Title, current.Tags = title, tags
		current.BuiltinMetadata, current.Metadata = builtin, custom
		current.MetadataVersion = mutation.ExpectedVersion + 1
		current.UpdatedAt = at
		// 3.1 已发布文档建立可恢复投影任务；新文档的后续发布会直接读取最新权威元数据。
		if err := tx.ScheduleDocumentMetadataProjection(ctx, current, kb, requestID, at); err != nil {
			return err
		}
		// 4. 审计只记录变更字段名、计数和版本，不保存任何字段值或标签正文。
		changes := map[string]any{
			"metadata_version_before": mutation.ExpectedVersion,
			"metadata_version_after":  mutation.ExpectedVersion + 1,
			"metadata_keys":           sortedMapKeys(custom),
			"builtin_keys":            sortedMapKeys(builtin),
			"tag_count":               len(tags),
			"title_changed":           titleChanged,
			"tags_changed":            tagsChanged,
		}
		if err := tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, requestID, "doc.metadata.update", id, changes); err != nil {
			return err
		}
		result, err = tx.Document(ctx, scope, id)
		return err
	})
	return result, err
}

func normalizeBuiltinMetadata(document Document, input *map[string]any) (map[string]any, error) {
	values := cloneMetadataMap(document.BuiltinMetadata)
	if values == nil {
		values = map[string]any{}
	}
	if input != nil {
		for key := range *input {
			switch key {
			case "doc_type", "source", "created_date", "effective_date":
			default:
				return nil, ErrValidation
			}
		}
		for key, value := range *input {
			values[key] = value
		}
	}

	source := document.SourceType
	if source == "" {
		source = "upload"
	}
	createdDate := document.CreatedAt.UTC().Format("2006-01-02")
	if value, exists := values["source"]; exists && value != source {
		return nil, ErrValidation
	}
	if value, exists := values["created_date"]; exists && value != createdDate {
		return nil, ErrValidation
	}
	values["source"], values["created_date"] = source, createdDate
	for _, key := range []string{"doc_type", "effective_date"} {
		value, exists := values[key]
		if !exists || value == nil {
			delete(values, key)
			continue
		}
		text, ok := value.(string)
		if !ok || !utf8.ValidString(text) || utf8.RuneCountInString(text) > MaxMetadataValueLength || strings.TrimSpace(text) == "" {
			return nil, ErrValidation
		}
		if key == "effective_date" {
			if _, err := time.Parse("2006-01-02", text); err != nil {
				return nil, ErrValidation
			}
		}
		values[key] = strings.TrimSpace(text)
	}
	return values, nil
}

func validateDocumentMetadata(schema MetadataSchema, values map[string]any) error {
	if len(values) > MaxMetadataAttributesPerDocument {
		return ErrValidation
	}
	fields := make(map[string]MetadataField, len(schema.Fields))
	for _, field := range schema.Fields {
		fields[field.Key] = field
	}
	for key := range values {
		if _, exists := fields[key]; !exists {
			return ErrValidation
		}
	}
	for _, field := range schema.Fields {
		value, exists := values[field.Key]
		if !exists || value == nil {
			if field.Required {
				return ErrValidation
			}
			delete(values, field.Key)
			continue
		}
		switch field.Type {
		case MetadataKeyword:
			text, ok := value.(string)
			if !ok || !utf8.ValidString(text) || strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > MaxMetadataValueLength {
				return ErrValidation
			}
			text = strings.TrimSpace(text)
			if len(field.EnumValues) > 0 && !slicesContains(field.EnumValues, text) {
				return ErrValidation
			}
			values[field.Key] = text
		case MetadataNumber:
			number, ok := metadataNumber(value)
			if !ok {
				return ErrValidation
			}
			values[field.Key] = number
		case MetadataDate:
			text, ok := value.(string)
			if !ok || !utf8.ValidString(text) {
				return ErrValidation
			}
			if _, err := time.Parse("2006-01-02", text); err != nil {
				return ErrValidation
			}
		case MetadataBoolean:
			if _, ok := value.(bool); !ok {
				return ErrValidation
			}
		default:
			return ErrValidation
		}
	}
	return nil
}

func metadataNumber(value any) (float64, bool) {
	var number float64
	switch typed := value.(type) {
	case float64:
		number = typed
	case float32:
		number = float64(typed)
	case int:
		number = float64(typed)
	case int64:
		number = float64(typed)
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0, false
		}
		number = parsed
	default:
		return 0, false
	}
	return number, !math.IsNaN(number) && !math.IsInf(number, 0)
}

func cloneMetadataMap(values map[string]any) map[string]any {
	if values == nil {
		return map[string]any{}
	}
	copy := make(map[string]any, len(values))
	for key, value := range values {
		copy[key] = value
	}
	return copy
}

func sortedMapKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func metadataValuesEqual(left, right map[string]any) bool {
	return reflect.DeepEqual(left, right)
}

func slicesContains(values []string, target string) bool { return slices.Contains(values, target) }
