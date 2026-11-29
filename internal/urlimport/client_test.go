package urlimport

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"myai-knowledge/internal/governance"
)

func TestFetchPinsConnectionAndConvertsWebpage(t *testing.T) {
	// 1. 用合成 DNS 答案代理本地测试站，确认拨号使用 IP 而 HTTP 保留主机和查询参数。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "docs.example.org" || r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" || r.Header.Get("Authorization") != "" {
			t.Error("主机错误或携带了非预期的请求头")
		}
		if r.URL.Path == "/start" {
			if r.URL.RawQuery != "fixture=demo" {
				t.Error("缺少查询参数")
			}
			w.Header().Set("Set-Cookie", "session=fixture")
			http.Redirect(w, r, "/body", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<title>入库说明</title><nav>不收录</nav><main><h1>第一章</h1><p>公开 <b>正文</b></p><script>不执行</script><div hidden>不显示</div></main>`)
	}))
	defer server.Close()
	client := routedClient(t, server, func(host string) []netip.Addr {
		if host != "docs.example.org." {
			t.Errorf("DNS 主机错误：%s", host)
		}
		return []netip.Addr{netip.MustParseAddr("8.8.4.4")}
	})
	// 2. 网页快照应仅保留正文结构，并从展示地址移除查询参数和片段。
	got, err := client.Fetch(t.Context(), "http://docs.example.org/start?fixture=demo#part")
	if err != nil || got.Filename != "webpage.md" || got.Title != "入库说明" || got.Source != "http://docs.example.org/start" || string(got.Data) != "# 第一章\n\n公开 正文\n" {
		t.Fatalf("网页适配结果错误：%+v, %v", got, err)
	}
}

func TestFetchVerifiesTLSHostname(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "合成正文")
	}))
	defer server.Close()
	// 1. TLS 测试只信任合成本地证书。连接固定为测试 IP，证书仍按提交的主机名验证。
	client := newClient(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.4.4")}, nil
	}, func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "8.8.4.4:443" {
			t.Errorf("HTTPS 未固定到公网 IP：%s", addr)
			return nil, governance.ErrURLBlocked
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	})
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	client.http.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: roots}
	host := server.Certificate().DNSNames[0]
	if got, err := client.Fetch(t.Context(), "https://"+host+"/fixture.txt"); err != nil || string(got.Data) != "合成正文" {
		t.Fatalf("已验证的 TLS 主机未能抓取文件：%v", err)
	}
	if _, err := client.Fetch(t.Context(), "https://wrong-host.example.org/fixture.txt"); !errors.Is(err, governance.ErrURLFetch) {
		t.Fatalf("错误的 TLS 主机名未被拒绝：%v", err)
	}
}

func TestFetchRejectsBlockedDestinations(t *testing.T) {
	// 1. 直接拒绝局部地址、受限协议、端口和认证信息。混合 DNS 答案不得拨号。
	client := newClient(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.4.4"), netip.MustParseAddr("::ffff:192.168.0.1")}, nil
	}, func(context.Context, string, string) (net.Conn, error) {
		t.Error("不应为受限目的地拨号")
		return nil, governance.ErrURLBlocked
	})
	for _, addr := range []string{
		"http://localhost/a", "https://127.0.0.1/a", "http://[::1]/a", "http://169.254.169.254/a",
		"http://168.63.129.16/a", "http://100.64.0.1/a", "http://[64:ff9b::c0a8:1]/a",
		"https://docs.example.org:8443/a", "ftp://docs.example.org/a", "https://user@docs.example.org/a",
		"http://docs.example.org/a", "http://docs.example.org\\a",
	} {
		if _, err := client.Fetch(t.Context(), addr); !errors.Is(err, governance.ErrURLBlocked) {
			t.Errorf("地址未按预期拒绝：%s, %v", addr, err)
		}
	}
	// 2. 公开站点跳往非公开目标时重新执行出站策略。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://nonpublic.example.org/only", http.StatusFound)
	}))
	defer server.Close()
	client = routedClient(t, server, func(host string) []netip.Addr {
		if host == "nonpublic.example.org." {
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}
		}
		return []netip.Addr{netip.MustParseAddr("8.8.4.4")}
	})
	if _, err := client.Fetch(t.Context(), "http://docs.example.org/a"); !errors.Is(err, governance.ErrURLBlocked) {
		t.Fatalf("重定向未被拒绝：%v", err)
	}
}

func TestFetchBoundsAndChecksContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/download":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename*=UTF-8''%E6%89%8B%E5%86%8C.pdf`)
			_, _ = io.WriteString(w, "%PDF-1.7\nfixture\n")
		case "/bad.pdf":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = io.WriteString(w, "not a PDF")
		case "/large":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Encoding", "gzip")
			zip := gzip.NewWriter(w)
			_, _ = io.WriteString(zip, strings.Repeat("a", maxHTMLBytes+1))
			_ = zip.Close()
		case "/empty":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<title>空页面</title><body><script>app()</script></body>`)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusTemporaryRedirect)
		case "/timeout":
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer server.Close()
	client := routedClient(t, server, func(string) []netip.Addr { return []netip.Addr{netip.MustParseAddr("8.8.4.4")} })
	base := "http://docs.example.org"
	// 1. 有效直链保留原始文件字节，错误格式或空内容不进入解析链路。
	file, err := client.Fetch(t.Context(), base+"/download")
	if err != nil || file.Filename != "手册.pdf" || string(file.Data) != "%PDF-1.7\nfixture\n" {
		t.Fatalf("PDF 直链结果错误：%+v, %v", file, err)
	}
	for endpoint, want := range map[string]error{
		"/bad.pdf": governance.ErrFileFormat, "/large": governance.ErrURLHTMLSize, "/empty": governance.ErrURLEmpty,
		"/loop": governance.ErrURLFetch, "/denied": governance.ErrURLFetch,
	} {
		if _, err := client.Fetch(t.Context(), base+endpoint); !errors.Is(err, want) {
			t.Errorf("%s: 得到 %v，期望 %v", endpoint, err, want)
		}
	}
	// 2. 尊重调用方期限并返回脱敏抓取错误。
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := client.Fetch(ctx, base+"/timeout"); !errors.Is(err, governance.ErrURLFetch) {
		t.Fatalf("未按预期超时：%v", err)
	}
}

// TestFetchConfiguredSizeLimits 验证网页与文件链路独立使用部署限额。
func TestFetchConfiguredSizeLimits(t *testing.T) {
	const page = "<html><body><p>政策正文</p></body></html>"
	const file = "%PDF-1.7\nfile fixture\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/intro" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, page)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = io.WriteString(w, file)
	}))
	defer server.Close()
	client := routedClient(t, server, func(string) []netip.Addr { return []netip.Addr{netip.MustParseAddr("8.8.4.4")} })
	client.maxFile, client.maxHTML = int64(len(file)-1), int64(len(page)-1)
	for path, want := range map[string]error{"/intro": governance.ErrURLHTMLSize, "/guide.pdf": governance.ErrFileSize} {
		if _, err := client.Fetch(t.Context(), "http://docs.example.org"+path); !errors.Is(err, want) {
			t.Fatalf("%s 没有应用独立限额：%v", path, err)
		}
	}
	client.maxHTML = int64(len(page))
	if _, err := client.Fetch(t.Context(), "http://docs.example.org/intro"); err != nil {
		t.Fatal(err)
	}
	client.maxFile = int64(len(file))
	if _, err := client.Fetch(t.Context(), "http://docs.example.org/guide.pdf"); err != nil {
		t.Fatal(err)
	}
}

func TestOfficePackageRequiresCorrectType(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, name := range []string{"[Content_Types].xml", "word/document.xml"} {
		if _, err := w.Create(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := fileContent(buf.Bytes(), "guide.docx", "docx", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := fileContent(buf.Bytes(), "guide.xlsx", "xlsx", ""); !errors.Is(err, governance.ErrFileFormat) {
		t.Fatal(err)
	}
}

func routedClient(t *testing.T, server *httptest.Server, resolve func(string) []netip.Addr) *Client {
	t.Helper()
	return newClient(func(_ context.Context, _, host string) ([]netip.Addr, error) {
		return resolve(host), nil
	}, func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "8.8.4.4:80" {
			t.Errorf("连接未固定到已校验的公网 IP：%s", addr)
			return nil, governance.ErrURLBlocked
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	})
}
