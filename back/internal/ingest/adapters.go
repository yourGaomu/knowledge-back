package ingest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	opensandbox "github.com/alibaba/OpenSandbox/sdks/sandbox/go"
	"github.com/minio/minio-go/v7"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	parserv1 "myai-knowledge/parser/v1"
)

type S3 struct {
	Client *minio.Client
	Bucket string
}

// Open 校验对象存在并返回读取流和长度；调用方关闭流。
func (s S3) Open(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	obj, err := s.Client.GetObject(ctx, s.Bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, err
	}
	info, err := obj.Stat()
	if err != nil {
		_ = obj.Close()
		return nil, 0, err
	}
	return obj, info.Size, nil
}

// Remove 删除指定键的未引用对象，返回存储服务错误。
func (s S3) Remove(ctx context.Context, key string) error {
	return s.Client.RemoveObject(ctx, s.Bucket, key, minio.RemoveObjectOptions{})
}

func (s S3) Put(ctx context.Context, key string, content []byte) error {
	_, err := s.Client.PutObject(ctx, s.Bucket, key, bytes.NewReader(content), int64(len(content)),
		minio.PutObjectOptions{ContentType: "application/octet-stream"})
	return err
}

func (s S3) Get(ctx context.Context, key string) ([]byte, error) {
	object, err := s.Client.GetObject(ctx, s.Bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer object.Close()
	content, err := io.ReadAll(io.LimitReader(object, MaxFileBytes+1))
	if len(content) > MaxFileBytes {
		return nil, errors.New("stored object exceeds limit")
	}
	return content, err
}

type GRPCParser struct {
	Client parserv1.ParserClient // 内部 gRPC 客户端。
	Token  string                // 私有解析服务令牌。
}

// ParserTimeout 是正式和开发 Worker 共用的单次解析期限。
const ParserTimeout = 65 * time.Second

// Status 只查询内部 Worker 的注册状态和计数，不发送原件或路径。
func (p GRPCParser) Status(ctx context.Context) (*parserv1.StatusResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+p.Token)
	return p.Client.Status(ctx, &parserv1.StatusRequest{}, grpc.MaxCallRecvMsgSize(32<<10))
}

// Check 读取 Python gRPC 服务脱敏状态，供管理员测试解析链路。
func (p GRPCParser) Check(ctx context.Context) error {
	status, err := p.Status(ctx)
	if err != nil {
		return err
	}
	if !status.GetReady() {
		return errors.New("解析服务未就绪")
	}
	return nil
}

// Parse 将原件交给 Python gRPC 解析器，返回有序 IR 及来源或调用错误。
func (p GRPCParser) Parse(ctx context.Context, name string, content []byte) ([]Block, error) {
	ctx, cancel := context.WithTimeout(ctx, ParserTimeout)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+p.Token)
	response, err := p.Client.Parse(ctx, &parserv1.ParseRequest{Filename: name, Content: content},
		grpc.MaxCallSendMsgSize(MaxFileBytes+4096), grpc.MaxCallRecvMsgSize(16<<20))
	if err != nil {
		return nil, err
	}
	return blocksFromProto(response), nil
}

// blocksFromProto 将协议类型映射成领域结构，避免 gRPC 和沙盒两条通道产生不同 IR。
func blocksFromProto(response *parserv1.ParseResponse) []Block {
	blocks := make([]Block, 0, len(response.GetBlocks()))
	// 1. 将协议类型映射成领域结构，Go 切片不依赖生成类型。
	kinds := map[parserv1.BlockKind]string{
		parserv1.BlockKind_BLOCK_KIND_HEADING: "heading", parserv1.BlockKind_BLOCK_KIND_PARAGRAPH: "paragraph",
		parserv1.BlockKind_BLOCK_KIND_TABLE_ROW: "table_row", parserv1.BlockKind_BLOCK_KIND_CODE: "code",
	}
	for _, block := range response.GetBlocks() {
		source := block.GetSource()
		blocks = append(blocks, Block{Text: block.GetText(), Source: Source{
			Page: source.GetPage(), Heading: source.GetHeading(), HeadingPath: source.GetHeadingPath(), Line: source.GetLine(),
			Sheet: source.GetSheet(), Row: source.GetRow(), Paragraph: source.GetParagraph(),
		}, Structure: BlockStructure{
			Kind: kinds[block.GetKind()], HeadingLevel: block.GetHeadingLevel(), TableID: block.GetTableId(),
			TableHeader: block.GetTableHeader(), ColumnCount: block.GetColumnCount(),
		}})
	}
	return blocks
}

// OpenSandboxConfig 描述沙盒调用所需的非业务配置；API Key 只留在 Go 进程内。
type OpenSandboxConfig struct {
	Endpoint      string        // OpenSandbox 控制面地址，不返回前端。
	Protocol      string        // http 或 https。
	APIKey        string        // OpenSandbox API Key，不写日志。
	Image         string        // 解析镜像，必须内置 sandbox_task.py 契约。
	ImageUsername string        // 私有镜像仓库账号，只用于 OpenSandbox 拉取镜像。
	ImagePassword string        // 私有镜像仓库读取凭证，只用于 OpenSandbox 拉取镜像。
	Task          string        // 镜像内一次性解析入口路径。
	Timeout       time.Duration // 单次沙盒任务最长时间。
	MemoryMB      int           // 沙盒内存上限。
	CPUCount      int           // 沙盒 CPU 数量。
}

// OpenSandboxConfigFromEnv 从环境变量读取配置；关键项不完整时返回未配置而不阻断 gRPC 模式。
func OpenSandboxConfigFromEnv() (OpenSandboxConfig, bool, error) {
	cfg := OpenSandboxConfig{Endpoint: os.Getenv("KNOWLEDGE_OPENSANDBOX_ENDPOINT"), Protocol: os.Getenv("KNOWLEDGE_OPENSANDBOX_PROTOCOL"), APIKey: os.Getenv("KNOWLEDGE_OPENSANDBOX_API_KEY"), Image: os.Getenv("KNOWLEDGE_OPENSANDBOX_IMAGE"), ImageUsername: os.Getenv("KNOWLEDGE_OPENSANDBOX_IMAGE_USERNAME"), ImagePassword: os.Getenv("KNOWLEDGE_OPENSANDBOX_IMAGE_PASSWORD"), Task: os.Getenv("KNOWLEDGE_OPENSANDBOX_TASK")}
	if cfg.Endpoint == "" || cfg.APIKey == "" || cfg.Image == "" {
		return cfg, false, nil
	}
	if cfg.Protocol == "" {
		cfg.Protocol = "http"
	}
	if cfg.Protocol != "http" && cfg.Protocol != "https" {
		return OpenSandboxConfig{}, false, errors.New("KNOWLEDGE_OPENSANDBOX_PROTOCOL 只能是 http 或 https")
	}
	if (cfg.ImageUsername == "") != (cfg.ImagePassword == "") {
		return OpenSandboxConfig{}, false, errors.New("私有解析镜像的用户名和读取凭证必须同时配置")
	}
	if cfg.Task == "" {
		cfg.Task = "/app/parser_worker/sandbox_task.py"
	}
	timeout, err := parsePositiveEnv("KNOWLEDGE_OPENSANDBOX_TIMEOUT_SECONDS", 60)
	if err != nil {
		return OpenSandboxConfig{}, false, err
	}
	memory, err := parsePositiveEnv("KNOWLEDGE_OPENSANDBOX_MEMORY_MB", 512)
	if err != nil {
		return OpenSandboxConfig{}, false, err
	}
	cpu, err := parsePositiveEnv("KNOWLEDGE_OPENSANDBOX_CPU_COUNT", 1)
	if err != nil {
		return OpenSandboxConfig{}, false, err
	}
	cfg.Timeout, cfg.MemoryMB, cfg.CPUCount = time.Duration(timeout)*time.Second, memory, cpu
	return cfg, true, nil
}

func parsePositiveEnv(key string, fallback int) (int, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	result, err := strconv.Atoi(value)
	if err != nil || result < 1 {
		return 0, fmt.Errorf("%s 必须是正整数", key)
	}
	return result, nil
}

// OpenSandboxParser 使用一次性沙盒执行 Python 解析脚本，不把业务凭证传入沙盒。
type OpenSandboxParser struct {
	config OpenSandboxConfig
}

// NewOpenSandboxParser 按已校验配置创建沙盒策略。
func NewOpenSandboxParser(config OpenSandboxConfig) (*OpenSandboxParser, error) {
	if config.Endpoint == "" || config.APIKey == "" || config.Image == "" || config.Task == "" || config.Timeout <= 0 || config.MemoryMB <= 0 || config.CPUCount <= 0 {
		return nil, errors.New("OpenSandbox 配置不完整")
	}
	if (config.ImageUsername == "") != (config.ImagePassword == "") {
		return nil, errors.New("私有解析镜像的用户名和读取凭证必须同时配置")
	}
	return &OpenSandboxParser{config: config}, nil
}

// Parse 创建、上传、执行、下载并销毁一次性沙盒；执行期间不会自动切换到 gRPC。
func (p *OpenSandboxParser) Parse(ctx context.Context, name string, content []byte) ([]Block, error) {
	// 1. 执行沙盒内的文本解析并验证 IR。
	payload, err := p.runTask(ctx, name, content, 12<<20)
	if err != nil {
		return nil, err
	}
	response := &parserv1.ParseResponse{}
	if err := proto.Unmarshal(payload, response); err != nil {
		return nil, errors.New("沙盒解析结果格式无效")
	}
	if len(response.GetBlocks()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "未提取到可切分的文本")
	}
	return blocksFromProto(response), nil
}

func (p *OpenSandboxParser) runTask(ctx context.Context, name string, content []byte, maxResult int64, options ...string) ([]byte, error) {
	// 1. 限定原件大小并创建默认禁止出站的一次性沙盒；控制面需等待解析镜像和策略容器就绪，单次请求超时最多 60 秒。
	if len(content) == 0 || len(content) > MaxFileBytes {
		return nil, status.Error(codes.InvalidArgument, "文件为空或超出大小限制")
	}
	requestTimeout := p.config.Timeout
	if requestTimeout > 60*time.Second {
		requestTimeout = 60 * time.Second
	}
	var imageAuth *opensandbox.ImageAuth
	if p.config.ImageUsername != "" {
		imageAuth = &opensandbox.ImageAuth{Username: p.config.ImageUsername, Password: p.config.ImagePassword}
	}
	sandbox, err := opensandbox.CreateSandbox(ctx, opensandbox.ConnectionConfig{Domain: p.config.Endpoint, Protocol: p.config.Protocol, APIKey: p.config.APIKey, RequestTimeout: requestTimeout}, opensandbox.SandboxCreateOptions{
		Image: p.config.Image, ImageAuth: imageAuth, ResourceLimits: opensandbox.ResourceLimits{"cpu": strconv.Itoa(p.config.CPUCount), "memory": fmt.Sprintf("%dMi", p.config.MemoryMB)}, Metadata: map[string]string{"component": "myai-knowledge-parser"}, TimeoutSeconds: intPtr(int(p.config.Timeout.Seconds()) + 15),
		NetworkPolicy: parserSandboxNetworkPolicy(),
	})
	if err != nil {
		return nil, err
	}
	defer sandbox.Close()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = sandbox.Kill(cleanup)
	}()

	const workDir = "/tmp/myai-knowledge"
	const inputPath = workDir + "/input.bin"
	const outputPath = workDir + "/result.pb"
	if err := sandbox.CreateDirectory(ctx, workDir, 700); err != nil {
		return nil, err
	}
	if err := sandbox.UploadFile(ctx, bytes.NewReader(content), opensandbox.UploadFileOptions{FileName: "input.bin", Metadata: opensandbox.FileMetadata{Path: inputPath}}); err != nil {
		return nil, err
	}
	// 2. 参数通过 argv 传递；脚本只读取当前临时目录的原件。
	args := append([]string{"python", p.config.Task, "--input", inputPath, "--filename", name, "--output", outputPath}, options...)
	execution, err := sandbox.RunCommandWithOpts(ctx, opensandbox.RunCommandRequest{Argv: args, Cwd: "/", Timeout: p.config.Timeout.Milliseconds()}, nil)
	if err != nil {
		return nil, err
	}
	if execution.ExitCode == nil || *execution.ExitCode != 0 {
		if execution.ExitCode != nil && *execution.ExitCode == 2 {
			return nil, status.Error(codes.InvalidArgument, "原件格式、内容或解析预算不符合要求")
		}
		return nil, errors.New("沙盒解析任务失败")
	}
	// 3. 只下载有大小限制的 Protobuf 派生产物，按调用类型交由上层解码。
	reader, err := sandbox.DownloadFile(ctx, outputPath, "")
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	payload, err := io.ReadAll(io.LimitReader(reader, maxResult+1))
	if err != nil {
		return nil, err
	}
	if int64(len(payload)) > maxResult {
		return nil, errors.New("沙盒解析结果超出大小限制")
	}
	return payload, nil
}

// Check 使用最小合成文档验证 OpenSandbox、镜像入口及结果回传链路。
func (p *OpenSandboxParser) Check(ctx context.Context) error {
	_, err := p.Parse(ctx, "health.md", []byte("# health\nready"))
	return err
}

func intPtr(value int) *int { return &value }

// parserSandboxNetworkPolicy 创建默认拒绝外连的解析沙盒策略；解析器只需本地文件，不应访问互联网或业务网络。
func parserSandboxNetworkPolicy() *opensandbox.NetworkPolicy {
	return &opensandbox.NetworkPolicy{DefaultAction: "deny", Egress: []opensandbox.NetworkRule{}}
}
