package modelegress

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestEndpointReauthorizesPinsAddressAndDoesNotFollowRedirects(t *testing.T) {
	var requestCount, redirectCount atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other" {
			redirectCount.Add(1)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/v1/rerank" || r.Header.Get("Authorization") != "Bearer synthetic-key" || r.TLS == nil {
			t.Error("出站未保留已授权操作、凭证或 TLS")
		}
		if requestCount.Add(1) == 2 {
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer s.Close()
	base, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	// 1. TLS 仍验证原始证书主机名；仅测试拨号器把获准内网 IP 映射到本地服务。
	allowed, checks, revokeOnCheck := true, 0, 0
	e, err := New(Config{BaseURL: s.URL + "/v1", Operation: "rerank", InternalNets: []netip.Prefix{netip.MustParsePrefix("10.9.0.0/24")},
		Authorize: func(context.Context) (string, error) {
			checks++
			if !allowed || checks == revokeOnCheck {
				return "", errors.New("数据已撤权")
			}
			return "synthetic-key", nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.PostJSON(t.Context(), "rerank", struct{}{}, &map[string]any{}); !errors.Is(err, ErrDenied) {
		t.Fatalf("直连回环地址未被拒绝：%v", err)
	}
	cert := s.Certificate()
	if len(cert.DNSNames) < 1 {
		t.Fatal("隔离测试证书缺少 DNS 名称")
	}
	e.url.Host = net.JoinHostPort(cert.DNSNames[0], e.port)
	e.roots = x509.NewCertPool()
	e.roots.AddCert(cert)
	checks = 0
	badDNS, lookups := false, 0
	e.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		lookups++
		ips := []netip.Addr{netip.MustParseAddr("10.9.0.8")}
		if badDNS {
			ips = append(ips, netip.MustParseAddr("169.254.169.254"))
		}
		return ips, nil
	}
	var dials atomic.Int32
	e.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials.Add(1)
		if addr != net.JoinHostPort("10.9.0.8", e.port) {
			t.Errorf("拨号未固定到已验证的 IP：%q", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, base.Host)
	}
	// 2. 先查授权，再解析并校验全部 DNS 答案，随后只连接指定 IP。
	var out map[string]bool
	if err := e.PostJSON(t.Context(), "other", struct{}{}, &out); !errors.Is(err, ErrDenied) || checks != 0 {
		t.Fatalf("跨操作调用没有拒绝：%v / %d", err, checks)
	}
	allowed = false
	if err := e.PostJSON(t.Context(), "rerank", struct{}{}, &out); !errors.Is(err, ErrDenied) || lookups != 0 || dials.Load() != 0 {
		t.Fatalf("失权时仍发出 DNS 或建连：%v", err)
	}
	allowed, badDNS = true, true
	if err := e.PostJSON(t.Context(), "rerank", struct{}{}, &out); !errors.Is(err, ErrDenied) || dials.Load() != 0 {
		t.Fatalf("混入禁止地址的 DNS 答案仍建连：%v", err)
	}
	badDNS = false
	if err := e.PostJSON(t.Context(), "rerank", struct{}{}, &out); err != nil || !out["ok"] {
		t.Fatalf("合法端点无法取得 JSON：%v / %v", out, err)
	}
	if err := e.PostJSON(t.Context(), "rerank", struct{}{}, &out); !errors.Is(err, ErrRemote) || redirectCount.Load() != 0 || dials.Load() != 2 || checks != 6 {
		t.Fatalf("发生了跟随跳转、缓存授权或额外拨号：%v", err)
	}
	// 3. 等待 TLS 握手期间撤权时，远端不得收到 HTTP 请求或凭证头。
	revokeOnCheck = 8
	if err := e.PostJSON(t.Context(), "rerank", struct{}{}, &out); !errors.Is(err, ErrDenied) ||
		dials.Load() != 3 || requestCount.Load() != 2 {
		t.Fatalf("模型请求未在 TLS 握手结束后复核授权：%v", err)
	}
}

func TestPreflightChecksPolicyWithoutDialing(t *testing.T) {
	allowed := true
	e, err := New(Config{BaseURL: "https://model.example/v1", Operation: "rerank", Authorize: func(context.Context) (string, error) {
		if allowed {
			return "fixture-key", nil
		}
		return "", errors.New("原始授权原因")
	}})
	if err != nil {
		t.Fatal(err)
	}
	lookups := 0
	ip := netip.MustParseAddr("203.0.113.10")
	e.lookup = func(context.Context, string, string) ([]netip.Addr, error) { lookups++; return []netip.Addr{ip}, nil }
	e.dial = func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("策略预检不应拨号")
		return nil, nil
	}
	if err := e.Preflight(t.Context()); err != nil || lookups != 1 {
		t.Fatalf("合法预检未通过：%v", err)
	}
	ip = netip.MustParseAddr("127.0.0.1")
	if err := e.Preflight(t.Context()); !errors.Is(err, ErrDenied) || lookups != 2 {
		t.Fatalf("非法地址未拒绝：%v", err)
	}
	allowed = false
	if err := e.Preflight(t.Context()); !errors.Is(err, ErrDenied) || lookups != 2 {
		t.Fatalf("撤权后继续查询 DNS：%v", err)
	}
}

func TestEndpointRejectsUnapprovedDestinations(t *testing.T) {
	auth := func(context.Context) (string, error) { return "synthetic-key", nil }
	for _, base := range []string{"http://model.example/v1", "https://a:b@model.example/v1", "https://model.example:444/v1", "https://model.example/v1?", "https://model.example/v1/../other"} {
		if _, err := New(Config{BaseURL: base, Operation: "rerank", Authorize: auth}); !errors.Is(err, ErrConfig) {
			t.Fatalf("接受了禁止的地址形状：%q / %v", base, err)
		}
	}
	e, err := New(Config{BaseURL: "https://model.example/v1", Operation: "rerank", Authorize: auth})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"127.0.0.1", "::1", "169.254.169.254", "10.1.0.1", "100.64.0.1", "fd00:ec2::254", "64:ff9b::a00:1"} {
		if e.allowed(netip.MustParseAddr(raw)) {
			t.Fatalf("外部端点放行禁止地址：%s", raw)
		}
	}
}
