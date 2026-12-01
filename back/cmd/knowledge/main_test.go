package main

import (
	"crypto/tls"
	"testing"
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
