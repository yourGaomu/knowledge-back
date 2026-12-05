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
