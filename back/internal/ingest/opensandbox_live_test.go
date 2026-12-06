package ingest

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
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
		Domain: endpoint, Protocol: protocol, APIKey: apiKey, RequestTimeout: 60 * time.Second,
	}, opensandbox.SandboxCreateOptions{
		Image: image, ImageAuth: imageAuth,
		ResourceLimits: opensandbox.ResourceLimits{"cpu": "1", "memory": "256Mi"},
		TimeoutSeconds: intPtr(60), NetworkPolicy: parserSandboxNetworkPolicy(),
		Metadata: map[string]string{"component": "myai-knowledge-egress-test"},
	})
	if err != nil {
		t.Fatalf("隔离 OpenSandbox 无法创建测试沙盒：%v", err)
	}
	assertOpenSandboxPublishedPorts(t, sandbox)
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

// assertOpenSandboxPublishedPorts 在显式设置期望值时，核对 Docker 实际绑定地址而非仅检查配置文本。
func assertOpenSandboxPublishedPorts(t *testing.T, sandbox *opensandbox.Sandbox) {
	t.Helper()
	expected := os.Getenv("KNOWLEDGE_TEST_OPENSANDBOX_EXPECTED_PUBLISH_HOST")
	if expected == "" {
		return
	}
	// 1. 网络策略的动态端口绑定在 OpenSandbox egress sidecar 上，按沙盒 ID 标签找到实际容器。
	containerID, err := exec.CommandContext(t.Context(), "docker", "ps", "--quiet", "--filter", "label=opensandbox.io/egress-sidecar-for="+sandbox.ID()).Output()
	if err != nil {
		t.Fatalf("查询隔离沙盒的 egress sidecar 失败：%v", err)
	}
	containerIDs := strings.Fields(string(containerID))
	if len(containerIDs) != 1 {
		t.Fatalf("隔离沙盒 egress sidecar 数量异常：%d", len(containerIDs))
	}
	// 2. 使用 Docker Daemon 的实时容器映射核对每个临时端口，禁止公网地址或全网卡绑定。
	output, err := exec.CommandContext(t.Context(), "docker", "inspect", "--format", "{{json .NetworkSettings.Ports}}", containerIDs[0]).Output()
	if err != nil {
		t.Fatalf("读取隔离沙盒的 Docker 端口映射失败：%v", err)
	}
	var ports map[string][]struct {
		HostIP   string `json:"HostIp"`   // Docker 实际绑定的宿主机 IPv4/IPv6 地址。
		HostPort string `json:"HostPort"` // Docker 实际分配的宿主机动态端口。
	}
	if err := json.Unmarshal(output, &ports); err != nil {
		t.Fatalf("解析隔离沙盒的 Docker 端口映射失败：%v", err)
	}
	observed := false
	for containerPort, bindings := range ports {
		for _, binding := range bindings {
			observed = true
			if binding.HostPort == "" || binding.HostIP != expected {
				t.Fatalf("沙盒端口未限制到指定 Docker bridge 地址：容器端口 %s，宿主机绑定 %s:%s，期望 %s", containerPort, binding.HostIP, binding.HostPort, expected)
			}
		}
	}
	if !observed {
		t.Fatal("隔离沙盒没有实际发布可检查的动态端口")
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
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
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
