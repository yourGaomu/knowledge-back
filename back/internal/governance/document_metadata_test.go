package governance

import (
	"errors"
	"math"
	"testing"
	"time"
)

func TestValidateDocumentMetadataEnforcesSchemaAndTypedLimits(t *testing.T) {
	// 1. 接受符合字段类型、枚举和必填约束的完整属性对象。
	schema := MetadataSchema{Fields: []MetadataField{
		{MetadataFieldInput: MetadataFieldInput{Key: "department", Type: MetadataKeyword, Required: true, EnumValues: []string{"财务", "研发"}}},
		{MetadataFieldInput: MetadataFieldInput{Key: "amount", Type: MetadataNumber}},
		{MetadataFieldInput: MetadataFieldInput{Key: "effective_date", Type: MetadataDate}},
		{MetadataFieldInput: MetadataFieldInput{Key: "active", Type: MetadataBoolean}},
	}}
	valid := map[string]any{"department": "财务", "amount": float64(12.5), "effective_date": "2026-12-05", "active": true}
	if err := validateDocumentMetadata(schema, cloneMetadataMap(valid)); err != nil {
		t.Fatalf("合法属性被拒绝：%v", err)
	}

	// 2. 缺少必填值、未知字段、类型不符、非法枚举及非有限数字均拒绝。
	tests := []struct {
		name   string
		values map[string]any
	}{
		{name: "缺少必填值", values: map[string]any{"amount": float64(1)}},
		{name: "未定义字段", values: map[string]any{"department": "财务", "other": "值"}},
		{name: "类型错误", values: map[string]any{"department": "财务", "amount": "12"}},
		{name: "枚举不匹配", values: map[string]any{"department": "销售"}},
		{name: "日期格式错误", values: map[string]any{"department": "研发", "effective_date": "2026/12/05"}},
		{name: "数字非有限", values: map[string]any{"department": "研发", "amount": math.Inf(1)}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := validateDocumentMetadata(schema, test.values); !errors.Is(err, ErrValidation) {
				t.Fatalf("无效属性未被拒绝：%v", err)
			}
		})
	}
	tooMany := make(map[string]any, MaxMetadataAttributesPerDocument+1)
	tooMany["department"] = "财务"
	for i := 0; i < MaxMetadataAttributesPerDocument; i++ {
		tooMany["unknown_"+string(rune('a'+i))] = "值"
	}
	if err := validateDocumentMetadata(schema, tooMany); !errors.Is(err, ErrValidation) {
		t.Fatalf("超出属性数量上限未被拒绝：%v", err)
	}
}

func TestNormalizeBuiltinMetadataKeepsDerivedFactsImmutable(t *testing.T) {
	// 1. 来源与创建日期始终从文档权威字段生成，用户只能设置文档类型和生效日期。
	document := Document{SourceType: "text", CreatedAt: time.Date(2026, 12, 5, 23, 0, 0, 0, time.FixedZone("本地", 8*60*60))}
	values, err := normalizeBuiltinMetadata(document, &map[string]any{"source": "text", "created_date": "2026-12-05", "doc_type": "制度", "effective_date": "2026-12-01"})
	if err != nil || values["source"] != "text" || values["created_date"] != "2026-12-05" {
		t.Fatalf("内置事实计算不正确：values=%v err=%v", values, err)
	}
	if _, err := normalizeBuiltinMetadata(document, &map[string]any{"source": "upload"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("允许篡改来源字段：%v", err)
	}
	if _, err := normalizeBuiltinMetadata(document, &map[string]any{"effective_date": "2026-13-40"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("允许非法生效日期：%v", err)
	}
}
