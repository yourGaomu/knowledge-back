package graphlex

import "testing"

// TestWhitespaceNormalizationOnlyFoldsWhitespace 验证空白折叠不会改写其他字符。
func TestWhitespaceNormalizationOnlyFoldsWhitespace(t *testing.T) {
	// 1. 将连续空格和换行按同一词法空白比较，但保留大小写、标点和全角字符差异。
	if got := NormalizeWhitespace("  Transmission\r\n\tControl Protocol  "); got != "Transmission Control Protocol" {
		t.Fatalf("空白规范化结果不正确：%q", got)
	}
	if !ContainsWhitespace("传输控制协议（Transmission\nControl Protocol，TCP）", "Transmission Control Protocol") {
		t.Fatal("折行后的实体没有匹配原文")
	}
	for _, fragment := range []string{"transmission control protocol", "Transmission-Control Protocol", "Transmission Control ProtocolX"} {
		if ContainsWhitespace("Transmission\nControl Protocol", fragment) {
			t.Fatalf("空白比较错误地忽略了非空白字符：%q", fragment)
		}
	}
}
