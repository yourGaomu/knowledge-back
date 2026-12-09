package governance

import (
	"testing"
	"unicode/utf8"
)

// TestVerifiedGraphPassageAcceptsPDFLineBreaks 验证折行实体可查询，且只返回坐标内的原文。
func TestVerifiedGraphPassageAcceptsPDFLineBreaks(t *testing.T) {
	// 1. 图谱保存规范名，来源仍保留切片中的 PDF 折行。
	const prefix = "正文："
	const evidence = "财务\n部审批差旅费。"
	scopes := map[string]GraphSearchScope{"库": {Sequence: 5, Settings: 2}}
	passages := map[string]SearchPassage{"切片": {KB: "库", Version: "版本", Revision: 1, PublishedSeq: 5,
		Text: prefix + evidence + "人事部存档。"}}
	candidate := GraphEvidenceCandidate{Relation: "0b9e22f7-f4bb-4f41-9f2e-d8236934435e", Subject: "财务部", Object: "差旅费",
		RelationType: "审批", KB: "库", Version: "版本", Chunk: "切片", Revision: 1, Sequence: 5, Settings: 2,
		SeedMatches: 1, Start: utf8.RuneCountInString(prefix), End: utf8.RuneCountInString(prefix + evidence)}
	passage, ok := verifiedGraphPassage(scopes, passages, candidate)
	if !ok || graphMatch(candidate, passage).Passage.Text != evidence {
		t.Fatal("折行实体未通过读侧核验，或证据未保留精确原文")
	}
	// 2. 同一切片内、但位于证据坐标之外的实体不能作为关系证据。
	candidate.Subject = "人事部"
	if _, ok := verifiedGraphPassage(scopes, passages, candidate); ok {
		t.Fatal("接受了位于证据坐标之外的实体")
	}
}
