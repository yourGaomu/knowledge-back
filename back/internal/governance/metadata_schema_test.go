package governance

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestValidateMetadataSchemaInputsEnforcesBoundedTypedDefinitions(t *testing.T) {
	// 1. 接受有限合法字段，并拒绝保留键、重复键、未知类型及不匹配的枚举。
	valid := []MetadataFieldInput{{Key: "department", Label: "适用部门", Type: MetadataKeyword,
		Required: true, Filterable: true, EnumValues: []string{"财务", "人力"}},
		{Key: "effective_amount", Label: "生效金额", Type: MetadataNumber, Filterable: true}}
	if err := validateMetadataSchemaInputs(valid); err != nil {
		t.Fatalf("合法字段被拒绝：%v", err)
	}
	// 2. 枚举数量边界与前端契约一致：50 项可保存，51 项必须拒绝。
	enumValues := make([]string, 0, MaxMetadataEnumValuesPerField+1)
	for i := 0; i <= MaxMetadataEnumValuesPerField; i++ {
		enumValues = append(enumValues, fmt.Sprintf("value-%02d", i))
	}
	if err := validateMetadataSchemaInputs([]MetadataFieldInput{{Key: "category", Label: "类别", Type: MetadataKeyword,
		EnumValues: enumValues[:MaxMetadataEnumValuesPerField]}}); err != nil {
		t.Fatalf("边界内枚举项被拒绝：%v", err)
	}
	if err := validateMetadataSchemaInputs([]MetadataFieldInput{{Key: "category", Label: "类别", Type: MetadataKeyword,
		EnumValues: enumValues}}); !errors.Is(err, ErrValidation) {
		t.Fatalf("超出契约的枚举项数未被拒绝：%v", err)
	}
	tests := []struct {
		name   string
		fields []MetadataFieldInput
	}{
		{name: "内置字段键", fields: []MetadataFieldInput{{Key: "source", Label: "来源覆盖", Type: MetadataKeyword}}},
		{name: "重复字段键", fields: []MetadataFieldInput{{Key: "team", Label: "团队", Type: MetadataKeyword}, {Key: "team", Label: "团队二", Type: MetadataDate}}},
		{name: "未知字段类型", fields: []MetadataFieldInput{{Key: "owner", Label: "负责人", Type: "text"}}},
		{name: "数字类型不能设置枚举", fields: []MetadataFieldInput{{Key: "score", Label: "分值", Type: MetadataNumber, EnumValues: []string{"1"}}}},
		{name: "非法字段键", fields: []MetadataFieldInput{{Key: "Upper", Label: "非法键", Type: MetadataKeyword}}},
		{name: "过长枚举值", fields: []MetadataFieldInput{{Key: "team", Label: "团队", Type: MetadataKeyword, EnumValues: []string{string(make([]byte, 65))}}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := validateMetadataSchemaInputs(test.fields); !errors.Is(err, ErrValidation) {
				t.Fatalf("无效字段未被拒绝：%v", err)
			}
		})
	}
	tooMany := make([]MetadataFieldInput, 0, MaxMetadataFieldsPerKB+1)
	for i := 0; i <= MaxMetadataFieldsPerKB; i++ {
		tooMany = append(tooMany, MetadataFieldInput{Key: "field_" + string(rune('a'+i)), Label: "字段", Type: MetadataKeyword})
	}
	if err := validateMetadataSchemaInputs(tooMany); !errors.Is(err, ErrValidation) {
		t.Fatalf("超限字段数未被拒绝：%v", err)
	}
}

func TestBuildMetadataFieldsPreservesCreationTimeAndLocksType(t *testing.T) {
	// 1. 更新字段显示属性保留创建时间，变更既有字段类型则返回参数错误。
	createdAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	previous := []MetadataField{{MetadataFieldInput: MetadataFieldInput{Key: "department", Label: "部门", Type: MetadataKeyword,
		EnumValues: []string{"财务"}}, CreatedAt: createdAt}}
	fields, err := buildMetadataFields(previous, []MetadataFieldInput{{Key: "department", Label: "适用部门", Type: MetadataKeyword,
		EnumValues: []string{"财务", "人力"}}}, createdAt.Add(time.Hour))
	if err != nil || len(fields) != 1 || !fields[0].CreatedAt.Equal(createdAt) {
		t.Fatalf("编辑覆盖字段创建时间：fields=%+v err=%v", fields, err)
	}
	if _, err := buildMetadataFields(previous, []MetadataFieldInput{{Key: "department", Label: "部门", Type: MetadataDate}}, now()); !errors.Is(err, ErrValidation) {
		t.Fatalf("既有字段类型可被修改：%v", err)
	}
}
