package main

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"myai-knowledge/internal/credentialcrypt"
)

// TestNewRedisTLSConfigUsesAddressHost 验证未指定证书域名时使用 Redis 地址主机名校验证书。
func TestNewRedisTLSConfigUsesAddressHost(t *testing.T) {
	// 1. 使用托管 Redis 的域名地址构建 TLS 配置。
	config, err := newRedisTLSConfig("cache.example.com:6380", "")
	if err != nil {
		t.Fatalf("创建 TLS 配置失败: %v", err)
	}
	if config.ServerName != "cache.example.com" {
		t.Fatalf("证书校验域名错误: got %q", config.ServerName)
	}
	if config.MinVersion < tls.VersionTLS12 {
		t.Fatalf("TLS 最低版本低于 TLS 1.2: got %#x", config.MinVersion)
	}
}

// TestNewRedisTLSConfigAllowsExplicitServerName 验证地址使用 IP 时可显式指定证书域名。
func TestNewRedisTLSConfigAllowsExplicitServerName(t *testing.T) {
	// 1. 使用 IP 连接地址，并通过服务端证书域名覆盖校验名。
	config, err := newRedisTLSConfig("203.0.113.10:6380", "cache.example.com")
	if err != nil {
		t.Fatalf("创建 TLS 配置失败: %v", err)
	}
	if config.ServerName != "cache.example.com" {
		t.Fatalf("证书校验域名错误: got %q", config.ServerName)
	}
}

// TestNewRedisTLSConfigRejectsAddressWithoutPort 验证启用 TLS 时拒绝缺少端口的地址。
func TestNewRedisTLSConfigRejectsAddressWithoutPort(t *testing.T) {
	// 1. 缺少端口时不得生成会导致证书校验不明确的配置。
	if _, err := newRedisTLSConfig("cache.example.com", ""); err == nil {
		t.Fatal("缺少端口的 Redis 地址应被拒绝")
	}
}

func TestCredentialVaultFromEnvAllowsDisabledAndLoadsConfiguredKeyring(t *testing.T) {
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEK_CURRENT", "")
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEKS_JSON", "")
	vault, err := credentialVaultFromEnv()
	if err != nil || vault != nil {
		t.Fatalf("未配置密钥环应维持关闭：vault=%v error=%v", vault, err)
	}

	// 1. 完整配置时只按当前版本加载 32 字节 Base64 KEK。
	key := strings.Repeat("A", credentialcrypt.KeyBytes)
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEK_CURRENT", "kek-v1")
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEKS_JSON", `{"kek-v1":"`+base64.StdEncoding.EncodeToString([]byte(key))+`"}`)
	vault, err = credentialVaultFromEnv()
	if err != nil {
		t.Fatal("有效的密钥环配置应可加载")
	}
	if _, exists := os.LookupEnv("KNOWLEDGE_CREDENTIAL_KEKS_JSON"); exists {
		t.Fatal("KEK JSON 被解析后仍留在进程环境变量中")
	}
	if vault == nil || vault.CurrentVersion() != "kek-v1" {
		t.Fatal("密钥环当前版本没有正确加载")
	}
	vault.Close()
}

func TestCredentialVaultFromEnvRejectsPartialOrMalformedKeyring(t *testing.T) {
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEK_CURRENT", "kek-v1")
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEKS_JSON", "")
	if _, err := credentialVaultFromEnv(); err == nil || strings.Contains(err.Error(), "kek-v1") {
		t.Fatalf("不完整密钥环应脱敏拒绝：%v", err)
	}
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEKS_JSON", `{"kek-v1":"invalid"}`)
	if _, err := credentialVaultFromEnv(); err == nil || strings.Contains(err.Error(), "invalid") {
		t.Fatalf("格式错误密钥环应脱敏拒绝：%v", err)
	}
}

func TestCredentialVaultFromEnvLoadsMountedSecretFile(t *testing.T) {
	keyringFile := filepath.Join(t.TempDir(), "credential-keks.json")
	key := bytes.Repeat([]byte{0x4a}, credentialcrypt.KeyBytes)
	encoded := `{"kek-file-v1":"` + base64.StdEncoding.EncodeToString(key) + `"}`
	if err := os.WriteFile(keyringFile, []byte(encoded), 0o600); err != nil {
		t.Fatal("无法准备临时密钥环文件")
	}
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEK_CURRENT", "kek-file-v1")
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEKS_JSON", "")
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEKS_FILE", keyringFile)
	vault, err := credentialVaultFromEnv()
	if err != nil {
		t.Fatal("有效挂载密钥文件应可加载")
	}
	defer vault.Close()
	if vault.CurrentVersion() != "kek-file-v1" {
		t.Fatal("密钥文件中的当前版本未正确加载")
	}
}

func TestCredentialVaultFromEnvRejectsInlineAndFileTogether(t *testing.T) {
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEK_CURRENT", "kek-v1")
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEKS_JSON", `{"kek-v1":"ignored"}`)
	t.Setenv("KNOWLEDGE_CREDENTIAL_KEKS_FILE", "C:/secrets/keyring.json")
	if _, err := credentialVaultFromEnv(); err == nil || strings.Contains(err.Error(), "ignored") {
		t.Fatalf("同时配置 JSON 和文件必须脱敏拒绝：%v", err)
	}
}
