package credentialcrypt

import (
	"bytes"
	"encoding/base64"
	"errors"
	"testing"
)

func TestVaultSealOpenBindsCredentialContext(t *testing.T) {
	oldKEK := bytes.Repeat([]byte{0x31}, KeyBytes)
	vault, err := New("kek-v1", map[string][]byte{"kek-v1": oldKEK})
	if err != nil {
		t.Fatal(err)
	}
	context := Binding{SpaceID: "space-a", EndpointID: "endpoint-a", CredentialID: "credential-a"}
	plain := []byte("synthetic-provider-key")
	envelope, err := vault.Seal(context, plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(envelope.Ciphertext, plain) || bytes.Contains(envelope.WrappedDEK, oldKEK) {
		t.Fatal("密文包包含了明文凭证或明文 KEK")
	}

	// 1. 原始绑定可解密；任一关联身份变化都应验证失败。
	opened, err := vault.Open(context, envelope)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(opened, plain) {
		t.Fatalf("解密结果不匹配：%q", opened)
	}
	Erase(opened)
	for _, changed := range []Binding{
		{SpaceID: "space-b", EndpointID: context.EndpointID, CredentialID: context.CredentialID},
		{SpaceID: context.SpaceID, EndpointID: "endpoint-b", CredentialID: context.CredentialID},
		{SpaceID: context.SpaceID, EndpointID: context.EndpointID, CredentialID: "credential-b"},
	} {
		if _, err := vault.Open(changed, envelope); !errors.Is(err, ErrEnvelope) {
			t.Fatalf("上下文变更未被拒绝：%+v，错误=%v", changed, err)
		}
	}
}

func TestVaultRejectsTamperingAndUnknownKeyVersion(t *testing.T) {
	vault, err := New("kek-v1", map[string][]byte{"kek-v1": bytes.Repeat([]byte{0x41}, KeyBytes)})
	if err != nil {
		t.Fatal(err)
	}
	context := Binding{SpaceID: "space-a", EndpointID: "endpoint-a", CredentialID: "credential-a"}
	envelope, err := vault.Seal(context, []byte("synthetic-provider-key"))
	if err != nil {
		t.Fatal(err)
	}

	// 1. 数据密文或密钥包装被修改时，不返回认证失败细节或部分明文。
	tamperedData := cloneEnvelope(envelope)
	tamperedData.Ciphertext[0] ^= 0x01
	if secret, err := vault.Open(context, tamperedData); !errors.Is(err, ErrEnvelope) || secret != nil {
		t.Fatalf("数据密文篡改未被拒绝：secret=%q error=%v", secret, err)
	}
	tamperedKey := cloneEnvelope(envelope)
	tamperedKey.WrappedDEK[0] ^= 0x01
	if secret, err := vault.Open(context, tamperedKey); !errors.Is(err, ErrEnvelope) || secret != nil {
		t.Fatalf("DEK 包装篡改未被拒绝：secret=%q error=%v", secret, err)
	}

	// 2. 缺少原 KEK 版本时必须失败关闭，不尝试其他版本密钥。
	rotatedOnly, err := New("kek-v2", map[string][]byte{"kek-v2": bytes.Repeat([]byte{0x42}, KeyBytes)})
	if err != nil {
		t.Fatal(err)
	}
	if secret, err := rotatedOnly.Open(context, envelope); !errors.Is(err, ErrEnvelope) || secret != nil {
		t.Fatalf("未知 KEK 版本未被拒绝：secret=%q error=%v", secret, err)
	}
}

func TestVaultRewrapRotatesKEKWithoutChangingCredentialCiphertext(t *testing.T) {
	oldKEK := bytes.Repeat([]byte{0x51}, KeyBytes)
	newKEK := bytes.Repeat([]byte{0x52}, KeyBytes)
	context := Binding{SpaceID: "space-a", EndpointID: "endpoint-a", CredentialID: "credential-a"}
	oldVault, err := New("kek-v1", map[string][]byte{"kek-v1": oldKEK})
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := oldVault.Seal(context, []byte("synthetic-provider-key"))
	if err != nil {
		t.Fatal(err)
	}
	rotationVault, err := New("kek-v2", map[string][]byte{"kek-v1": oldKEK, "kek-v2": newKEK})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 轮换只重包 DEK，避免读取或重加密凭证密文。
	rewrapped, err := rotationVault.Rewrap(context, envelope, "kek-v2")
	if err != nil {
		t.Fatal(err)
	}
	if rewrapped.KeyVersion != "kek-v2" || !bytes.Equal(rewrapped.Ciphertext, envelope.Ciphertext) ||
		!bytes.Equal(rewrapped.DataNonce, envelope.DataNonce) || bytes.Equal(rewrapped.WrappedDEK, envelope.WrappedDEK) {
		t.Fatal("KEK 轮换没有保持数据密文并更新包装")
	}
	opened, err := rotationVault.Open(context, rewrapped)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(opened, []byte("synthetic-provider-key")) {
		t.Fatalf("轮换后解密结果不匹配：%q", opened)
	}
	Erase(opened)
}

func TestNewRejectsInvalidKEKConfiguration(t *testing.T) {
	for _, test := range []struct {
		version string
		keys    map[string][]byte
	}{
		{version: "missing", keys: map[string][]byte{"other": bytes.Repeat([]byte{1}, KeyBytes)}},
		{version: "bad/version", keys: map[string][]byte{"bad/version": bytes.Repeat([]byte{1}, KeyBytes)}},
		{version: "short", keys: map[string][]byte{"short": []byte("not-a-32-byte-key")}},
	} {
		if _, err := New(test.version, test.keys); !errors.Is(err, ErrConfig) {
			t.Errorf("无效 KEK 配置未被拒绝：version=%q error=%v", test.version, err)
		}
	}
}

func TestParseKeyringReadsVersionedBase64KEKs(t *testing.T) {
	oldKEK, newKEK := bytes.Repeat([]byte{0x61}, KeyBytes), bytes.Repeat([]byte{0x62}, KeyBytes)
	encoded := `{"kek-v1":"` + base64.StdEncoding.EncodeToString(oldKEK) + `","kek-v2":"` + base64.StdEncoding.EncodeToString(newKEK) + `"}`
	vault, err := ParseKeyring("kek-v2", encoded)
	if err != nil {
		t.Fatal(err)
	}
	if vault.CurrentVersion() != "kek-v2" {
		t.Fatalf("当前密钥版本 = %q，期望 kek-v2", vault.CurrentVersion())
	}
	context := Binding{SpaceID: "space-a", EndpointID: "endpoint-a", CredentialID: "credential-a"}
	envelope, err := vault.Seal(context, []byte("synthetic-provider-key"))
	if err != nil {
		t.Fatal(err)
	}
	if envelope.KeyVersion != "kek-v2" {
		t.Fatalf("新凭证使用密钥版本 %q，期望 kek-v2", envelope.KeyVersion)
	}
}

func TestParseKeyringFailsClosedOnMalformedConfiguration(t *testing.T) {
	validKEK := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x71}, KeyBytes))
	for _, config := range []struct {
		version string
		json    string
	}{
		{version: "v1", json: `{"v1":"not-base64"}`},
		{version: "v1", json: `{"v1":"` + base64.StdEncoding.EncodeToString([]byte("short")) + `"}`},
		{version: "missing", json: `{"v1":"` + validKEK + `"}`},
		{version: "v1", json: `{"v1":"` + validKEK + `","v1":"` + validKEK + `"}`},
		{version: "v1", json: `{"v1":"` + validKEK + `"} trailing`},
	} {
		if _, err := ParseKeyring(config.version, config.json); !errors.Is(err, ErrConfig) {
			t.Errorf("错误密钥环配置未被拒绝：version=%q error=%v", config.version, err)
		}
	}
}

func TestVaultCloseErasesKeysAndRejectsFurtherUse(t *testing.T) {
	key := bytes.Repeat([]byte{0x73}, KeyBytes)
	vault, err := New("kek-v1", map[string][]byte{"kek-v1": key})
	if err != nil {
		t.Fatal(err)
	}
	context := Binding{SpaceID: "space-a", EndpointID: "endpoint-a", CredentialID: "credential-a"}
	envelope, err := vault.Seal(context, []byte("synthetic-provider-key"))
	if err != nil {
		t.Fatal(err)
	}
	vault.Close()
	if vault.CurrentVersion() != "" {
		t.Fatal("关闭后的 Vault 仍暴露当前密钥版本")
	}
	if _, err := vault.Open(context, envelope); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("关闭后仍能解密凭证：%v", err)
	}
	if _, err := vault.Seal(context, []byte("synthetic-provider-key")); !errors.Is(err, ErrConfig) {
		t.Fatalf("关闭后仍能加密凭证：%v", err)
	}
	for i, value := range key {
		if value != 0x73 {
			t.Fatalf("New 应复制调用方密钥切片，原切片在下标 %d 被改写", i)
		}
	}
}

func cloneEnvelope(envelope Envelope) Envelope {
	return Envelope{KeyVersion: envelope.KeyVersion, WrappedDEKNonce: bytes.Clone(envelope.WrappedDEKNonce),
		WrappedDEK: bytes.Clone(envelope.WrappedDEK), DataNonce: bytes.Clone(envelope.DataNonce), Ciphertext: bytes.Clone(envelope.Ciphertext)}
}
