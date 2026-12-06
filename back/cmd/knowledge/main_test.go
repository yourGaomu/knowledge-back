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

// TestOpenSearchConnectionLoadsMountedCA 验证 OpenSearch 使用独立只读 CA 文件，且缺失文件会安全失败。
func TestOpenSearchConnectionLoadsMountedCA(t *testing.T) {
	// 1. 未配置 CA 时连接适配器继续使用系统证书库。
	t.Setenv("KNOWLEDGE_OPENSEARCH_URL", "https://myai-opensearch:9200")
	t.Setenv("KNOWLEDGE_OPENSEARCH_USER", "knowledge_runtime")
	t.Setenv("KNOWLEDGE_OPENSEARCH_PASSWORD", "test-only-password")
	t.Setenv("KNOWLEDGE_OPENSEARCH_CA_FILE", "")
	config, err := opensearchConnection()
	if err != nil || config.Endpoint != "https://myai-opensearch:9200" || len(config.CACertPEM) != 0 {
		t.Fatalf("系统 CA 配置读取异常：endpoint=%q ca=%d err=%v", config.Endpoint, len(config.CACertPEM), err)
	}

	// 2. 证书内容由传输适配器校验；此处只验证 CA 文件读取和配置传递。
	caFile := filepath.Join(t.TempDir(), "root-ca.pem")
	if err := os.WriteFile(caFile, []byte("-----BEGIN CERTIFICATE-----\nZmFrZQ==\n-----END CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal("无法准备 CA 测试文件")
	}
	t.Setenv("KNOWLEDGE_OPENSEARCH_CA_FILE", caFile)
	config, err = opensearchConnection()
	if err != nil || len(config.CACertPEM) == 0 || config.Username != "knowledge_runtime" || config.Password != "test-only-password" {
		t.Fatalf("挂载 CA 配置读取异常：ca=%d err=%v", len(config.CACertPEM), err)
	}

	// 3. 文件不存在时明确失败，不能静默退回未校验证书的连接。
	t.Setenv("KNOWLEDGE_OPENSEARCH_CA_FILE", filepath.Join(t.TempDir(), "missing.pem"))
	if _, err := opensearchConnection(); err == nil || strings.Contains(err.Error(), "missing.pem") {
		t.Fatalf("缺失 CA 文件应脱敏失败：%v", err)
	}
}

// TestBM25ConnectionFromEnvIncludesConfiguredIndex 验证 BM25 连接配置包含指定物理索引名。
func TestBM25ConnectionFromEnvIncludesConfiguredIndex(t *testing.T) {
	// 1. 设置隔离的部署参数；该测试只构造配置，不访问真实 OpenSearch。
	t.Setenv("KNOWLEDGE_OPENSEARCH_URL", "https://search.example.test:9200")
	t.Setenv("KNOWLEDGE_OPENSEARCH_BM25_INDEX", "bm25_chunks_cjk_v1_g1")
	t.Setenv("KNOWLEDGE_OPENSEARCH_USER", "knowledge_runtime")
	t.Setenv("KNOWLEDGE_OPENSEARCH_PASSWORD", "test-only-password")
	t.Setenv("KNOWLEDGE_OPENSEARCH_CA_FILE", "")

	// 2. 调用生产使用的配置装配函数，验证索引名不会在工厂构造前丢失。
	config, err := bm25ConnectionFromEnv()
	if err != nil {
		t.Fatalf("读取 BM25 OpenSearch 配置失败: %v", err)
	}
	// 3. 核对索引、连接地址和认证账号均按部署配置保留。
	if config.Index != "bm25_chunks_cjk_v1_g1" || config.Endpoint != "https://search.example.test:9200" || config.Username != "knowledge_runtime" {
		t.Fatalf("BM25 OpenSearch 配置不完整: index=%q endpoint=%q user=%q", config.Index, config.Endpoint, config.Username)
	}
}

// TestNeo4jConfigFromEnvLoadsMountedCA 验证 Neo4j 读取配置传递内部 CA 且不泄露凭证。
func TestNeo4jConfigFromEnvLoadsMountedCA(t *testing.T) {
	// 1. 准备隔离的 HTTPS Neo4j 参数和临时证书文件，不访问真实数据库。
	t.Setenv("KNOWLEDGE_NEO4J_URL", "https://neo4j:7473")
	t.Setenv("KNOWLEDGE_NEO4J_DATABASE", "neo4j")
	t.Setenv("KNOWLEDGE_NEO4J_WRITE_USER", "graph_writer")
	t.Setenv("KNOWLEDGE_NEO4J_WRITE_PASSWORD", "test-only-password")
	t.Setenv("KNOWLEDGE_NEO4J_CA_FILE", "")

	// 2. 未设置 CA 文件时保留系统证书链默认行为。
	config, err := neo4jConfigFromEnv("KNOWLEDGE_NEO4J_WRITE_USER", "KNOWLEDGE_NEO4J_WRITE_PASSWORD")
	if err != nil || config.Endpoint != "https://neo4j:7473" || config.Username != "graph_writer" || len(config.CACertPEM) != 0 {
		t.Fatalf("Neo4j 系统 CA 配置读取异常: endpoint=%q user=%q ca=%d err=%v", config.Endpoint, config.Username, len(config.CACertPEM), err)
	}

	// 3. 配置只读挂载的内部 CA 文件后，连接配置应携带证书且保留用途账号。
	caFile := filepath.Join(t.TempDir(), "neo4j-root-ca.pem")
	caPEM := []byte("-----BEGIN CERTIFICATE-----\nZmFrZQ==\n-----END CERTIFICATE-----\n")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal("无法准备临时 Neo4j CA 文件")
	}
	t.Setenv("KNOWLEDGE_NEO4J_CA_FILE", caFile)
	config, err = neo4jConfigFromEnv("KNOWLEDGE_NEO4J_WRITE_USER", "KNOWLEDGE_NEO4J_WRITE_PASSWORD")
	if err != nil || !bytes.Equal(config.CACertPEM, caPEM) || config.Username != "graph_writer" || config.Password != "test-only-password" {
		t.Fatalf("Neo4j 内部 CA 未正确传递: ca=%d user=%q err=%v", len(config.CACertPEM), config.Username, err)
	}

	// 4. 缺失证书必须安全失败，错误信息不得回显本地路径。
	missing := filepath.Join(t.TempDir(), "missing.pem")
	t.Setenv("KNOWLEDGE_NEO4J_CA_FILE", missing)
	if _, err := neo4jConfigFromEnv("KNOWLEDGE_NEO4J_WRITE_USER", "KNOWLEDGE_NEO4J_WRITE_PASSWORD"); err == nil || strings.Contains(err.Error(), missing) {
		t.Fatalf("Neo4j 缺失 CA 文件应脱敏失败: %v", err)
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
