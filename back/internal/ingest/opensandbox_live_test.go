package ingest

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	opensandbox "github.com/alibaba/OpenSandbox/sdks/sandbox/go"
)

// TestOpenSandboxLiveDefaultDeny 在隔离控制面中确认默认拒绝策略阻断直连公网 IP。
func TestOpenSandboxLiveDefaultDeny(t *testing.T) {
	endpoint := os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_ENDPOINT")
	apiKey := os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_API_KEY")
	image := os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_IMAGE")
	if endpoint == "" || apiKey == "" || image == "" {
		t.Skip("未配置隔离 OpenSandbox 测试控制面、凭证和镜像")
	}
	protocol := os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_PROTOCOL")
	if protocol == "" {
		protocol = "http"
	}
	username, password := os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_IMAGE_USERNAME"), os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_IMAGE_PASSWORD")
	if (username == "") != (password == "") {
		t.Fatal("隔离测试私有镜像的用户名与读取凭证必须同时配置")
	}
	var imageAuth *opensandbox.ImageAuth
	if username != "" {
		imageAuth = &opensandbox.ImageAuth{Username: username, Password: password}
	}

	// 1. 创建具备同一拒绝策略的短时合成沙盒；测试只发起不携带数据的 TCP 探测。
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	sandbox, err := opensandbox.CreateSandbox(ctx, opensandbox.ConnectionConfig{
		Domain: endpoint, Protocol: protocol, APIKey: apiKey, RequestTimeout: 10 * time.Second,
	}, opensandbox.SandboxCreateOptions{
		Image: image, ImageAuth: imageAuth,
		ResourceLimits: opensandbox.ResourceLimits{"cpu": "1", "memory": "256Mi"},
		TimeoutSeconds: intPtr(60), NetworkPolicy: parserSandboxNetworkPolicy(),
		Metadata: map[string]string{"component": "myai-knowledge-egress-test"},
	})
	if err != nil {
		t.Fatalf("隔离 OpenSandbox 无法创建测试沙盒：%v", err)
	}
	defer sandbox.Close()
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := sandbox.Kill(cleanup); err != nil {
			t.Errorf("清理隔离测试沙盒失败：%v", err)
		}
	}()

	// 2. 直接尝试公共 IPv4 与 IPv6，不依赖 DNS；任一连接成功都说明沙盒仍可直连公网。
	const probe = `import socket,sys
probes = ((socket.AF_INET, ("1.1.1.1", 443)), (socket.AF_INET6, ("2606:4700:4700::1111", 443, 0, 0)))
for family, address in probes:
    try:
        with socket.socket(family, socket.SOCK_STREAM) as sock:
            sock.settimeout(3)
            sock.connect(address)
    except OSError:
        continue
    sys.exit(1)
sys.exit(0)`
	execution, err := sandbox.RunCommandWithOpts(ctx, opensandbox.RunCommandRequest{
		Argv: []string{"python", "-c", probe}, Cwd: "/", Timeout: 5 * time.Second.Milliseconds(),
	}, nil)
	if err != nil {
		t.Fatalf("隔离 OpenSandbox 网络策略探测失败：%v", err)
	}
	if execution.ExitCode == nil || *execution.ExitCode != 0 {
		t.Fatal("解析沙盒可通过 IPv4 或 IPv6 直连公网；默认拒绝出站策略未生效")
	}
}

// TestOpenSandboxLiveParserRoundTrip 验收隔离沙盒中的解析镜像、文件传输、Protobuf 回传及清理。
func TestOpenSandboxLiveParserRoundTrip(t *testing.T) {
	endpoint := os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_ENDPOINT")
	apiKey := os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_API_KEY")
	image := os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_IMAGE")
	if endpoint == "" || apiKey == "" || image == "" {
		t.Skip("未配置隔离 OpenSandbox 控制面、凭证和解析器镜像")
	}
	protocol := os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_PROTOCOL")
	if protocol == "" {
		protocol = "http"
	}
	task := os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_TASK")
	if task == "" {
		task = "/app/parser_worker/sandbox_task.py"
	}
	username, password := os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_IMAGE_USERNAME"), os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_IMAGE_PASSWORD")
	if (username == "") != (password == "") {
		t.Fatal("隔离测试私有镜像的用户名与读取凭证必须同时配置")
	}
	config := OpenSandboxConfig{
		Endpoint: endpoint, Protocol: protocol, APIKey: apiKey, Image: image,
		ImageUsername: username, ImagePassword: password, Task: task,
		Timeout: 60 * time.Second, MemoryMB: 512, CPUCount: 1,
	}
	parser, err := NewOpenSandboxParser(config)
	if err != nil {
		t.Fatalf("隔离 OpenSandbox 解析器配置无效：%v", err)
	}

	// 1. 在有界时间内执行合成 Markdown；解析请求使用与正式链路相同的默认拒绝出站策略。
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	const expected = "OpenSandbox 隔离解析往返测试内容。"
	blocks, err := parser.Parse(ctx, "opensandbox-smoke.md", []byte("# OpenSandbox 联调\n\n"+expected))
	if err != nil {
		t.Fatalf("隔离 OpenSandbox 解析往返失败：%v", err)
	}

	// 2. 校验沙盒回传了可用的 IR 正文及来源行号。
	found := false
	for _, block := range blocks {
		if strings.Contains(block.Text, expected) {
			if block.Source.Line == 0 {
				t.Fatal("解析往返结果缺少 Markdown 行来源")
			}
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("隔离 OpenSandbox 未回传预期解析正文，切片数：%d", len(blocks))
	}

	// 3. 使用新的隔离沙盒渲染 PDF 空白尾页，验收 PNG 及真实总页数的回传。
	pdf, err := os.ReadFile("testdata/two-page-preview.pdf")
	if err != nil {
		t.Fatal(err)
	}
	preview, err := parser.PreviewPDF(ctx, pdf, 2)
	if err != nil || preview.PageCount != 2 || len(preview.PNG) == 0 {
		t.Fatalf("隔离 OpenSandbox PDF 预览往返失败：%v", err)
	}
}
