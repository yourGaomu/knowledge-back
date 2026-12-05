package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRuntimeConfigExposesOnlyCredentialKeyringReadiness(t *testing.T) {
	// 1. 运行配置只公开密钥环是否加载，不序列化 KEK、版本列表或凭证明文。
	encoded, err := json.Marshal(RuntimeConfig{CredentialEncryptionConfigured: true})
	if err != nil {
		t.Fatal("运行配置序列化失败")
	}
	response := string(encoded)
	if !strings.Contains(response, `"credential_encryption_configured":true`) {
		t.Fatalf("运行配置缺少脱敏状态字段：%s", response)
	}
	for _, sensitive := range []string{"KEK", "api_key", "keyring", "ciphertext"} {
		if strings.Contains(strings.ToLower(response), strings.ToLower(sensitive)) {
			t.Fatalf("运行配置暴露了密钥材料字段 %q：%s", sensitive, response)
		}
	}
}
