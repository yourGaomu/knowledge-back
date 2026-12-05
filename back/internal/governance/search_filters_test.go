package governance

import "testing"

func TestMatchesSearchFiltersUsesAllAuthorityConditions(t *testing.T) {
	// 1. 标签、文档类型和多个类型化字段全部满足时才允许返回。
	filters := SearchFilters{
		TagsAny:  []string{"财务"},
		DocTypes: []string{"制度"},
		Metadata: []SearchMetadataFilter{
			{Key: "department", Type: MetadataKeyword, Op: "in", Value: []any{"财务", "研发"}},
			{Key: "amount", Type: MetadataNumber, Op: "range", GTE: float64(100), LTE: float64(200)},
			{Key: "active", Type: MetadataBoolean, Op: "eq", Value: true},
		},
	}
	if !MatchesSearchFilters(filters, []string{"财务", "制度"}, map[string]any{"doc_type": "制度"}, map[string]any{"department": "财务", "amount": float64(125), "active": true}) {
		t.Fatal("满足全部过滤条件的文档被错误排除")
	}
	if MatchesSearchFilters(filters, []string{"技术"}, map[string]any{"doc_type": "制度"}, map[string]any{"department": "财务", "amount": float64(125), "active": true}) {
		t.Fatal("标签不匹配的文档未被排除")
	}
	if MatchesSearchFilters(filters, []string{"财务"}, map[string]any{"doc_type": "通知"}, map[string]any{"department": "财务", "amount": float64(125), "active": true}) {
		t.Fatal("文档类型不匹配的文档未被排除")
	}
	if MatchesSearchFilters(filters, []string{"财务"}, map[string]any{"doc_type": "制度"}, map[string]any{"department": "销售", "amount": float64(125), "active": true}) {
		t.Fatal("枚举值不匹配的文档未被排除")
	}
}

func TestValidateSearchMetadataFilterRejectsUnsupportedOperators(t *testing.T) {
	// 1. 类型化过滤只允许与字段类型匹配的操作和值，避免把任意 JSON 变成 OpenSearch DSL。
	for _, filter := range []SearchMetadataFilter{
		{Type: MetadataBoolean, Op: "range", GTE: true},
		{Type: MetadataKeyword, Op: "in", Value: []any{}},
		{Type: MetadataDate, Op: "eq", Value: "2026/12/05"},
		{Type: MetadataNumber, Op: "eq", Value: "100"},
		{Type: MetadataKeyword, Op: "unknown", Value: "x"},
	} {
		if validateSearchMetadataFilter(filter) {
			t.Fatalf("不支持的筛选条件被接受：%+v", filter)
		}
	}
}

func TestBuiltinMetadataFiltersUseServerDefinitions(t *testing.T) {
	// 1. 尚未持久化自定义字段时，四个内置字段仍必须从固定服务端目录解析。
	custom, builtins := searchMetadataDefinitions(MetadataSchema{Version: 1, Fields: []MetadataField{}})
	if len(custom) != 0 {
		t.Fatalf("初始 Schema 意外返回自定义字段：%v", custom)
	}
	for key, want := range map[string]MetadataFieldType{
		"doc_type": MetadataKeyword, "source": MetadataKeyword,
		"created_date": MetadataDate, "effective_date": MetadataDate,
	} {
		if got := builtins[key]; got != want {
			t.Fatalf("内置字段 %q 类型错误：got=%q want=%q", key, got, want)
		}
	}
	if !validateSearchMetadataFilter(SearchMetadataFilter{Key: "effective_date", Type: builtins["effective_date"], Op: "range", GTE: "2026-01-01"}) {
		t.Fatal("内置日期字段的合法范围条件被拒绝")
	}
	// 2. 自定义定义同步保留类型与 Filterable 标志，未公开的字段不应进入过滤目录。
	fields, _ := searchMetadataDefinitions(MetadataSchema{Fields: []MetadataField{
		{MetadataFieldInput: MetadataFieldInput{Key: "department", Type: MetadataKeyword, Filterable: true}},
		{MetadataFieldInput: MetadataFieldInput{Key: "private_note", Type: MetadataKeyword, Filterable: false}},
	}})
	if fields["department"].Type != MetadataKeyword || !fields["department"].Filterable || fields["private_note"].Filterable {
		t.Fatalf("自定义筛选目录未保留定义边界：%+v", fields)
	}
}
