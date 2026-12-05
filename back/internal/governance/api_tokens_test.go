package governance

import (
	"testing"
)

func TestAPITokenSecretUsesDistinctPrefixAndDigest(t *testing.T) {
	// 1. API Token 使用独立可识别前缀；摘要仍由 256 位随机材料产生且绑定完整秘密。
	raw, err := newSecret()
	if err != nil {
		t.Fatal(err)
	}
	sessionDigest, ok := digestSecret(raw)
	if !ok {
		t.Fatal("浏览器会话秘密解析失败")
	}
	apiSecret := apiTokenSecretPrefix + raw
	apiDigest, ok := digestSecret(apiSecret)
	if !ok || !IsAPITokenSecret(apiSecret) {
		t.Fatal("有效 API Token 未被识别")
	}
	if string(sessionDigest) == string(apiDigest) {
		t.Fatal("会话与 API Token 的完整凭证摘要不应相同")
	}
	if IsAPITokenSecret(raw) {
		t.Fatal("浏览器会话秘密被误识别为 API Token")
	}
	if _, ok := digestSecret(apiTokenSecretPrefix + "short"); ok {
		t.Fatal("低熵 API Token 被接受")
	}
}
