// Package graphlex 统一图谱词典、抽取证据与问句使用的词法规范。
package graphlex

import (
	"strings"
	"unicode"
)

// Normalize 将入参折叠为小写、半角及单空格，返回用于比对的文本。
func Normalize(text string) string {
	var out strings.Builder
	blank := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			blank = out.Len() != 0
			continue
		}
		if blank {
			out.WriteByte(' ')
			blank = false
		}
		if r >= '\uff01' && r <= '\uff5e' {
			r -= 0xfee0
		}
		out.WriteRune(unicode.ToLower(r))
	}
	return out.String()
}

// NormalizeWhitespace 将连续 Unicode 空白折叠为一个 ASCII 空格，不修改其他字符。
func NormalizeWhitespace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// ContainsWhitespace 等价比较仅忽略空白的数量和类型，不忽略字符、标点或大小写。
func ContainsWhitespace(text, fragment string) bool {
	fragment = NormalizeWhitespace(fragment)
	if fragment == "" {
		return false
	}
	return strings.Contains(NormalizeWhitespace(text), fragment) ||
		strings.Contains(RemoveWhitespace(text), RemoveWhitespace(fragment))
}

// RemoveWhitespace 删除 Unicode 空白，用于处理 PDF 在中文字符之间插入的换行。
func RemoveWhitespace(text string) string {
	var out strings.Builder
	for _, r := range text {
		if !unicode.IsSpace(r) {
			out.WriteRune(r)
		}
	}
	return out.String()
}
