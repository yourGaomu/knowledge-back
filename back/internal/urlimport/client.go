// Package urlimport 提供限时、限量的单 URL 公网抓取和内容适配。
package urlimport

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/idna"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/ingest"
)

const (
	// FetchTimeoutSeconds 是单个公开 URL 抓取请求的总超时秒数。
	FetchTimeoutSeconds = 40
	// MaxRedirects 是公开 URL 导入允许的逐跳重定向次数。
	MaxRedirects = 3
	fetchTimeout = FetchTimeoutSeconds * time.Second
	maxRedirects = MaxRedirects
	maxHTMLBytes = 4 << 20
)

// 公网导入拒绝非公网单播及可能转接到其他网段的保留地址。
var blockedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

var ipv6Public = netip.MustParsePrefix("2000::/3")

type Client struct {
	maxFile int64                                                       // 文件直链的部署字节上限。
	maxHTML int64                                                       // 网页响应体的部署字节上限。
	http    *http.Client                                                // 不使用系统代理的专用 HTTP 客户端。
	lookup  func(context.Context, string, string) ([]netip.Addr, error) // 查询目标主机的 A/AAAA 记录。
	dial    func(context.Context, string, string) (net.Conn, error)     // 使用已验证的数字地址建立连接。
}

// New 使用系统 DNS 和直连拨号器创建抓取器，返回可并发复用的客户端，不发起网络请求。
func New(limits ...int64) *Client {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	c := newClient(net.DefaultResolver.LookupNetIP, dialer.DialContext)
	if len(limits) == 2 {
		c.maxFile, c.maxHTML = limits[0], limits[1]
	}
	return c
}

func newClient(lookup func(context.Context, string, string) ([]netip.Addr, error), dial func(context.Context, string, string) (net.Conn, error)) *Client {
	c := &Client{lookup: lookup, dial: dial, maxFile: ingest.DefaultFileBytes, maxHTML: maxHTMLBytes}
	c.http = &http.Client{
		Transport: &http.Transport{
			DialContext: c.dialPublic, DisableKeepAlives: true,
			TLSHandshakeTimeout: 2 * time.Second, ResponseHeaderTimeout: 4 * time.Second,
			MaxResponseHeaderBytes: 32 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c
}

// Fetch 抓取指定公开 HTTP/HTTPS 地址，返回可交给现有解析器的快照及脱敏来源。
// 输入 URL 含可选查询参数，无认证信息。失败返回稳定错误且不透传远端响应或地址。
func (c *Client) Fetch(ctx context.Context, rawURL string) (governance.URLFetchedContent, error) {
	var empty governance.URLFetchedContent
	// 1. 所有跳转共享同一个截止时间。查询参数可用于抓取，展示地址只保留协议、主机和路径。
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	u, err := validateURL(rawURL)
	if err != nil {
		return empty, err
	}
	source := *u
	source.RawQuery, source.ForceQuery = "", false
	if len(source.String()) > governance.MaxImportURLLength {
		return empty, governance.ErrURLBlocked
	}
	for hops := 0; ; hops++ {
		// 2. 每次请求重新解析并验证实际连接地址。不发送会话 Cookie、Referer 或授权头。
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return empty, governance.ErrURLBlocked
		}
		req.Header.Set("User-Agent", "MyAI-Knowledge-URL-Import/1.0")
		resp, err := c.http.Do(req)
		if err != nil {
			if errors.Is(err, governance.ErrURLBlocked) {
				return empty, governance.ErrURLBlocked
			}
			return empty, governance.ErrURLFetch
		}
		switch resp.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
			next, locationErr := resp.Location()
			_ = resp.Body.Close()
			if hops >= maxRedirects || locationErr != nil {
				return empty, governance.ErrURLFetch
			}
			if strings.Contains(resp.Header.Get("Location"), "\\") || (u.Scheme == "https" && next.Scheme != "https") {
				return empty, governance.ErrURLBlocked
			}
			u, err = validateURL(next.String())
			if err != nil {
				return empty, err
			}
			continue
		case http.StatusOK:
			defer resp.Body.Close()
			// 3. 在同一请求内验证格式和实际响应体大小，解析队列只接收快照。
			content, err := c.responseContent(resp, u)
			if err != nil {
				return empty, err
			}
			if ctx.Err() != nil {
				return empty, governance.ErrURLFetch
			}
			content.Source = source.String()
			return content, nil
		default:
			_ = resp.Body.Close()
			return empty, governance.ErrURLFetch
		}
	}
}

func validateURL(raw string) (*url.URL, error) {
	// 1. 仅接受标准公网 Web 端口，拒绝认证信息、歧义主机及局部 DNS 名称。
	if len(raw) > governance.MaxImportURLLength || strings.ContainsRune(raw, '\\') {
		return nil, governance.ErrURLBlocked
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") ||
		(u.Scheme != "http" && u.Scheme != "https") {
		return nil, governance.ErrURLBlocked
	}
	port := u.Port()
	if port != "" && !((u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443")) {
		return nil, governance.ErrURLBlocked
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if !publicIP(ip) {
			return nil, governance.ErrURLBlocked
		}
		if ip.Is6() {
			u.Host = "[" + ip.String() + "]"
		} else {
			u.Host = ip.String()
		}
	} else {
		host, err = idna.Lookup.ToASCII(host)
		host = strings.TrimSuffix(strings.ToLower(host), ".")
		if err != nil || strings.HasPrefix(u.Host, "[") || !publicName(host) {
			return nil, governance.ErrURLBlocked
		}
		u.Host = host
	}
	u.Fragment, u.RawFragment = "", ""
	return u, nil
}

func publicName(host string) bool {
	labels := strings.Split(host, ".")
	if len(labels) < 2 || len(host) > 253 {
		return false
	}
	switch labels[len(labels)-1] {
	case "internal", "localhost", "local", "lan", "onion", "home", "arpa", "test", "invalid", "example":
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z') && !(ch >= '0' && ch <= '9') && ch != '-' {
				return false
			}
		}
	}
	// 禁止把非标准数字地址当作 DNS 名称解释。
	return strings.ContainsAny(labels[len(labels)-1], "abcdefghijklmnopqrstuvwxyz")
}

func publicIP(ip netip.Addr) bool {
	if ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && (!ip.Is6() || ipv6Public.Contains(ip)) &&
		!slices.ContainsFunc(blockedNetworks, func(subnet netip.Prefix) bool { return subnet.Contains(ip) })
}

func (c *Client) dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || (port != "80" && port != "443") {
		return nil, governance.ErrURLBlocked
	}
	// 1. 检查完整 DNS 结果。混合公网/内网答案整组拒绝，且不允许本地 DNS 搜索后缀。
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		if !publicName(host) {
			return nil, governance.ErrURLBlocked
		}
		ips, err = c.lookup(ctx, "ip", host+".")
		if err != nil {
			return nil, governance.ErrURLFetch
		}
	}
	if len(ips) == 0 {
		return nil, governance.ErrURLFetch
	}
	if len(ips) > 32 {
		return nil, governance.ErrURLBlocked
	}
	for _, ip := range ips {
		if !publicIP(ip) {
			return nil, governance.ErrURLBlocked
		}
	}
	// 2. 直接拨数字地址，避免校验后第二次解析。HTTP Host 和 TLS 验证仍使用原主机名。
	for _, ip := range ips {
		conn, err := c.dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, governance.ErrURLFetch
}

func (c *Client) responseContent(resp *http.Response, u *url.URL) (governance.URLFetchedContent, error) {
	var empty governance.URLFetchedContent
	contentType, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	filename, ext := fileInfo(resp.Header.Get("Content-Disposition"), contentType, u.Path)
	limit, sizeError := c.maxFile, governance.ErrFileSize
	isHTML := contentType == "text/html" || contentType == "application/xhtml+xml"
	if isHTML {
		if ext == "pdf" || ext == "docx" || ext == "xlsx" {
			return empty, governance.ErrFileFormat
		}
		limit, sizeError = c.maxHTML, governance.ErrURLHTMLSize
	} else if ext == "" {
		return empty, governance.ErrFileFormat
	}
	if resp.ContentLength > limit {
		return empty, sizeError
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return empty, governance.ErrURLFetch
	}
	if int64(len(body)) > limit {
		return empty, sizeError
	}
	if len(body) == 0 {
		return empty, governance.ErrURLEmpty
	}
	if isHTML {
		return htmlContent(body, resp.Header.Get("Content-Type"), u.Hostname())
	}
	content, err := fileContent(body, filename, ext, params["charset"])
	if int64(len(content.Data)) > c.maxFile {
		return empty, governance.ErrFileSize
	}
	return content, err
}
