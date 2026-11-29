package ingest

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSplitGroupsParagraphsButNotRepeatedHeading(t *testing.T) {
	source := Source{Heading: "差旅费", HeadingPath: []string{"财务制度", "差旅费"}}
	heading := Block{Text: "## 差旅费", Source: source, Structure: BlockStructure{Kind: "heading", HeadingLevel: 2}}
	blocks := []Block{heading, {Text: "费用超过三千元。", Source: source}, {Text: "由部门负责人审批。", Source: source}, heading, {Text: "另一节。", Source: source}}
	chunks, err := Split(blocks)
	if err != nil || len(chunks) != 2 {
		t.Fatalf("同名章节各生成一片: chunks=%v err=%v", chunks, err)
	}
	if !strings.Contains(chunks[0].Text, "超过三千元。\n由部门负责人审批") || chunks[0].IndexPrefix != "财务制度 > 差旅费\n" || !strings.HasPrefix(chunks[0].IndexText, chunks[0].IndexPrefix) {
		t.Fatalf("正文或标题上下文丢失: %#v", chunks[0])
	}
	if got := chunks[0].Spans; len(got) != 3 || got[2] != (SourceSpan{3, 0, 9}) || chunks[1].Spans[0].BlockOrdinal != 4 {
		t.Fatalf("来源范围不符: %#v / %#v", chunks[0].Spans, chunks[1].Spans)
	}
	again, err := Split(blocks)
	if err != nil || !reflect.DeepEqual(chunks, again) {
		t.Fatal("相同 IR 和配置没有产生相同结果")
	}
}

func TestSplitFindsSentenceBoundaryAndCoversAllSourceRunes(t *testing.T) {
	text := strings.Repeat("字", 715) + "。" + strings.Repeat("尾🙂", 35) + "。" + strings.Repeat("文", 160)
	chunks, err := Split([]Block{{Text: text}})
	if err != nil || len(chunks) != 2 {
		t.Fatalf("期待两个文本切片，实际 %d: %v", len(chunks), err)
	}
	runes := []rune(text)
	if chunks[0].Spans[0].EndRune != 787 || chunks[1].Spans[0].StartRune != 716 {
		t.Fatalf("句界和对齐重叠不符: %#v / %#v", chunks[0].Spans, chunks[1].Spans)
	}
	covered := 0
	for _, c := range chunks {
		span := c.Spans[0]
		if span.StartRune > covered || c.Text != string(runes[span.StartRune:span.EndRune]) || utf8.RuneCountInString(c.IndexText) > chunkRunes {
			t.Fatalf("来源丢失或字符超限: %#v", span)
		}
		covered = span.EndRune
	}
	if covered != len(runes) {
		t.Fatal("原文尾部未覆盖")
	}
}

func TestSplitIsolatesTablesAndKeepsRows(t *testing.T) {
	makeRow := func(table, row uint32, text string, isHeader bool) Block {
		return Block{Text: text, Source: Source{Row: row}, Structure: BlockStructure{Kind: "table_row", TableID: table, TableHeader: isHeader, ColumnCount: 2}}
	}
	blocks := []Block{
		makeRow(1, 1, "金额 | 审批人", true), makeRow(1, 2, strings.Repeat("甲", 500), false), makeRow(1, 4, strings.Repeat("乙", 500), false),
		makeRow(2, 1, "首行原件", false),
	}
	chunks, err := Split(blocks)
	if err != nil || len(chunks) != 3 {
		t.Fatalf("预期三个整行切片，实际 %d: %v", len(chunks), err)
	}
	if chunks[1].Text != blocks[2].Text || chunks[1].IndexPrefix != "金额 | 审批人\n" || chunks[1].IndexText != chunks[1].IndexPrefix+blocks[2].Text ||
		chunks[1].Source.Row != 4 || !reflect.DeepEqual(chunks[1].Spans, []SourceSpan{{3, 0, 500}}) {
		t.Fatal("补表头不能改变续片的正文和来源")
	}
	if chunks[2].Text != "首行原件" || chunks[2].IndexPrefix != "第1列 | 第2列\n" || chunks[2].IndexText != chunks[2].IndexPrefix+chunks[2].Text {
		t.Fatal("无表头的首行应保留且不能沿用上一张表的表头")
	}
	parallel := []Block{blocks[0], makeRow(2, 1, "部门 | 负责人", true), blocks[1], makeRow(2, 2, "财务 | 张三", false)}
	chunks, err = Split(parallel)
	if err != nil || len(chunks) != 4 || !strings.HasPrefix(chunks[2].IndexText, "金额 | 审批人\n") ||
		!strings.HasPrefix(chunks[3].IndexText, "部门 | 负责人\n") {
		t.Fatal("同行并列表格发生串表头")
	}
	blocks[3].Text = strings.Repeat("长", chunkRunes+1)
	if chunks, err := Split(blocks); !errors.Is(err, ErrChunkLimit) || chunks != nil {
		t.Fatal("超长表行不可静默截断或返回部分数据")
	}
}
