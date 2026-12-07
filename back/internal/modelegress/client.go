// Package modelegress 提供模型端点的受控 HTTP 出站实现。
package modelegress

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	requestDeadline = 15 * time.Second
	maxBody         = 8 << 20
)

var (
	ErrConfig             = errors.New("模型端点出站配置无效")
	ErrDenied             = errors.New("模型出站未授权")
	ErrRemote             = errors.New("模型端点请求或响应无效")
	ErrLimited            = errors.New("模型端点限流")
	ErrCredentialRejected = errors.New("模型端点拒绝凭证")
	pathPattern           = regexp.MustCompile(`^(?:/[a-zA-Z0-9_-]+)*/?$`)
	reserved              = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"),
		netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2002::/16"),
	}
	metadata    = netip.MustParseAddr("fd00:ec2::254")
	privateNets = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("fc00::/7")}
)

// Authorize 由治理服务提供。每次出站前复核同一空间、知识库、端点版本和能力，并返回当前有效 Key。
type Authorize func(context.Context) (key string, err error)

type Config struct {
	BaseURL      string         // 平台批准的 HTTPS Base URL，不接受请求提供的地址。
	Operation    string         // 绑定的唯一相对协议操作。
	InternalNets []netip.Prefix // 外部端点为空，内部端点为平台批准的内网网段。
	Authorize    Authorize      // 每次请求重读授权和凭证；错误时禁止 DNS 及网络请求。
	Timeout      time.Duration  // 受信部署指定的 HTTP 总时限；零值使用默认时限。
}

type Endpoint struct {
	timeout   time.Duration                                               // 本用途的 HTTP 总时限。
	roots     *x509.CertPool                                              // 为空时使用系统信任链；隔离测试注入本地 CA。
	url       url.URL                                                     // 绑定后的完整操作 URL，保留 TLS 原主机名。
	operation string                                                      // 此对象仅可发出的相对操作路径。
	port      string                                                      // 绑定时验证的目的端口。
	nets      []netip.Prefix                                              // 运维批准的内部地址范围。
	authorize Authorize                                                   // 业务权威授权读取边界。
	lookup    func(context.Context, string, string) ([]netip.Addr, error) // 系统 DNS 查询。
	dial      func(context.Context, string, string) (net.Conn, error)     // 直接拨指定 IP，不委托代理。
}

// New 绑定一个经平台批准的模型端点和操作，不执行网络请求。
func New(cfg Config) (*Endpoint, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" ||
		u.ForceQuery || strings.ContainsAny(cfg.BaseURL, "#%\\") || !pathPattern.MatchString(u.Path) ||
		cfg.Operation == "" || strings.HasPrefix(cfg.Operation, "/") || strings.HasSuffix(cfg.Operation, "/") ||
		!pathPattern.MatchString("/"+cfg.Operation) || cfg.Authorize == nil {
		return nil, ErrConfig
	}
	if cfg.Timeout < 0 {
		return nil, ErrConfig
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = requestDeadline
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	num, err := strconv.Atoi(port)
	if err != nil || num < 1 || num > 65535 || (len(cfg.InternalNets) == 0 && port != "443") || len(cfg.InternalNets) > 32 {
		return nil, ErrConfig
	}
	for _, p := range cfg.InternalNets {
		if !p.IsValid() || p != p.Masked() || !slices.ContainsFunc(privateNets, func(n netip.Prefix) bool {
			return p.Bits() >= n.Bits() && n.Contains(p.Addr())
		}) {
			return nil, ErrConfig
		}
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/" + cfg.Operation
	d := &net.Dialer{Timeout: 4 * time.Second}
	return &Endpoint{url: *u, operation: cfg.Operation, port: port, nets: slices.Clone(cfg.InternalNets), authorize: cfg.Authorize, timeout: cfg.Timeout,
		lookup: net.DefaultResolver.LookupNetIP, dial: d.DialContext}, nil
}

// PostJSON 先复核授权及目的地，再固定到校验后的 IP 建连。输出仅接受单个有界 JSON 响应。
func (e *Endpoint) PostJSON(ctx context.Context, operation string, input, output any) error {
	if operation != e.operation {
		return ErrDenied
	}
	bounded, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	// 1. 先准备有界请求；紧接着读取当前授权，失败不访问端点。
	body, err := json.Marshal(input)
	if err != nil || len(body) > maxBody {
		return ErrRemote
	}
	key, addresses, err := e.verify(bounded)
	if err != nil {
		return err
	}
	host := e.url.Hostname()

	// 2. 不重用连接、不执行系统代理或重定向；原域名仍用于 HTTPS 证书校验。
	transport := &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10,
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			// 2.1 在 TLS 握手后且发送请求前再次复核权威授权，缩短解析与握手期间的撤权窗口。
			calledHost, port, err := net.SplitHostPort(addr)
			if err != nil || !strings.EqualFold(calledHost, host) || port != e.port {
				return nil, ErrDenied
			}
			socket, err := e.dial(ctx, network, net.JoinHostPort(addresses[0].Unmap().String(), port))
			if err != nil {
				return nil, err
			}
			conn := tls.Client(socket, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: e.roots})
			handshake, cancelHandshake := context.WithTimeout(ctx, 5*time.Second)
			defer cancelHandshake()
			if err := conn.HandshakeContext(handshake); err != nil {
				_ = conn.Close()
				return nil, err
			}
			currentKey, err := e.authorize(ctx)
			if err != nil || subtle.ConstantTimeCompare([]byte(currentKey), []byte(key)) != 1 {
				_ = conn.Close()
				return nil, ErrDenied
			}
			return conn, nil
		}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(bounded, http.MethodPost, e.url.String(), bytes.NewReader(body))
	if err != nil {
		return ErrConfig
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrDenied) {
			return sanitized(bounded, ErrDenied)
		}
		return sanitized(bounded, ErrRemote)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests {
		return ErrLimited
	}
	if res.StatusCode == http.StatusUnauthorized {
		return ErrCredentialRejected
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return ErrRemote
	}
	result, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil || len(result) > maxBody || json.Unmarshal(result, output) != nil {
		return sanitized(bounded, ErrRemote)
	}
	return nil
}

// Preflight 仅复核当前授权和目的地址，不拨号、不验证供应商可用性也不消耗模型额度。
func (e *Endpoint) Preflight(ctx context.Context) error {
	bounded, cancel := context.WithTimeout(ctx, requestDeadline)
	defer cancel()
	_, _, err := e.verify(bounded)
	return err
}

func (e *Endpoint) verify(ctx context.Context) (string, []netip.Addr, error) {
	// 1. 先执行当前授权；拒绝后不做 DNS 查询。
	key, err := e.authorize(ctx)
	if err != nil || !validKey(key) {
		return "", nil, sanitized(ctx, ErrDenied)
	}
	// 2. 审核整个地址集合，实际调用仅能拨验证后的地址。
	host := e.url.Hostname()
	var addresses []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		addresses = []netip.Addr{ip}
	} else {
		addresses, err = e.lookup(ctx, "ip", host)
		if err != nil {
			return "", nil, sanitized(ctx, ErrRemote)
		}
	}
	if len(addresses) < 1 || len(addresses) > 32 {
		return "", nil, ErrDenied
	}
	for _, ip := range addresses {
		if !e.allowed(ip.Unmap()) {
			return "", nil, ErrDenied
		}
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	return key, addresses, nil
}

func (e *Endpoint) allowed(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip == metadata {
		return false
	}
	for _, deny := range reserved {
		if deny.Contains(ip) {
			return false
		}
	}
	if len(e.nets) == 0 {
		return !ip.IsPrivate()
	}
	return ip.IsPrivate() && slices.ContainsFunc(e.nets, func(p netip.Prefix) bool { return p.Contains(ip) })
}

func validKey(key string) bool {
	if len(key) < 1 || len(key) > 4096 {
		return false
	}
	for _, c := range key {
		if c < 33 || c > 126 {
			return false
		}
	}
	return true
}

func sanitized(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
