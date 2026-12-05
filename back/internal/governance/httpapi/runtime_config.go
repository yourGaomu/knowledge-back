package httpapi

import (
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/ingest"
)

// RuntimeConfig 是平台管理员可查看的脱敏运行配置快照。
// 该结构只允许放入限额、开关和资源摘要，禁止放入密码、Token、API Key 或完整内部连接串。
type RuntimeConfig struct {
	CredentialEncryptionConfigured bool                       `json:"credential_encryption_configured"` // 是否已加载 KEK 密钥环；不表示 BYOK 接口已启用。
	Upload                         RuntimeUploadConfig        `json:"upload"`                           // 文件上传和断点续传限制。
	URLImport                      RuntimeURLImportConfig     `json:"url_import"`                       // URL 导入的抓取和安全限制。
	Parser                         RuntimeParserConfig        `json:"parser"`                           // Go 到 Python/OpenSandbox 的解析摘要。
	Search                         RuntimeSearchConfig        `json:"search"`                           // 当前已装配的检索投影摘要。
	MCP                            RuntimeMCPConfig           `json:"mcp"`                              // 正式只读 MCP 端点及工具能力摘要。
	ObjectStorage                  RuntimeObjectStorageConfig `json:"object_storage"`                   // 对象存储的非敏感连接摘要。
	Queue                          RuntimeQueueConfig         `json:"queue"`                            // Asynq 队列并发和队列名称。
}

// RuntimeMCPConfig 描述正式 Streamable HTTP MCP 能力，不包含任何凭证或内部连接地址。
type RuntimeMCPConfig struct {
	Configured            bool     `json:"configured"`                // 是否装配并注册正式 MCP 运行时。
	EndpointURL           string   `json:"endpoint_url,omitempty"`    // 对外 MCP 路径，不包含 Token。
	Tools                 []string `json:"tools"`                     // 当前可注册的只读工具名。
	MaxRateLimitPerMinute int      `json:"max_rate_limit_per_minute"` // 单 Token 每分钟最大调用数。
	MaxResponseTokens     int      `json:"max_response_tokens"`       // 单次响应 Token 预算上限。
}

// RuntimeUploadConfig 描述网页上传端实际使用的限制。
type RuntimeUploadConfig struct {
	MaxFileBytes         int64 `json:"max_file_bytes"`         // 正式分片上传允许的单文件字节上限。
	LegacyMaxFileBytes   int64 `json:"legacy_max_file_bytes"`  // 旧单请求入口允许的单文件字节上限。
	Resumable            bool  `json:"resumable"`              // 是否启用对象存储分片和断点续传。
	PartBytes            int   `json:"part_bytes"`             // 单个上传分片的固定字节数。
	ParallelParts        int   `json:"parallel_parts"`         // 单文件允许同时上传的分片数。
	SessionTTLHours      int   `json:"session_ttl_hours"`      // 未完成上传会话的有效小时数。
	MaxFilesPerBatch     int   `json:"max_files_per_batch"`    // 单批最多登记的文件数。
	MaxConcurrentUploads int   `json:"max_concurrent_uploads"` // Go HTTP 层同时处理的上传数。
}

// RuntimeURLImportConfig 描述公开 URL 抓取的大小、时间和 SSRF 安全边界。
type RuntimeURLImportConfig struct {
	Enabled             bool  `json:"enabled"`               // 是否注册 URL 导入接口。
	MaxFileBytes        int64 `json:"max_file_bytes"`        // 文件直链响应体的字节上限。
	MaxHTMLBytes        int64 `json:"max_html_bytes"`        // HTML 页面响应体的字节上限。
	MaxURLLength        int   `json:"max_url_length"`        // 提交地址的 UTF-8 字节数上限。
	FetchTimeoutSeconds int   `json:"fetch_timeout_seconds"` // 单次 URL 抓取的总超时秒数。
	MaxRedirects        int   `json:"max_redirects"`         // 允许的逐跳重定向次数。
	AllowedPorts        []int `json:"allowed_ports"`         // 允许访问的标准公网端口。
	SSRFProtection      bool  `json:"ssrf_protection"`       // 是否启用公网地址和 DNS 结果校验。
}

// RuntimeParserConfig 描述解析策略和资源预算，不返回解析服务地址及凭证。
type RuntimeParserConfig struct {
	GRPCEnabled               bool   `json:"grpc_enabled"`                          // 是否装配常驻 Python gRPC 解析策略。
	OpenSandboxConfigured     bool   `json:"opensandbox_configured"`                // 是否完整配置 OpenSandbox 沙盒策略。
	OpenSandboxProtocol       string `json:"opensandbox_protocol,omitempty"`        // OpenSandbox 控制面协议，仅为 http 或 https。
	OpenSandboxImage          string `json:"opensandbox_image,omitempty"`           // 沙盒使用的解析镜像标识，不含拉取凭证。
	OpenSandboxTask           string `json:"opensandbox_task,omitempty"`            // 沙盒内解析入口路径。
	OpenSandboxTimeoutSeconds int    `json:"opensandbox_timeout_seconds,omitempty"` // 单个沙盒任务超时秒数。
	OpenSandboxMemoryMB       int    `json:"opensandbox_memory_mb,omitempty"`       // 单个沙盒任务内存上限。
	OpenSandboxCPUCount       int    `json:"opensandbox_cpu_count,omitempty"`       // 单个沙盒任务 CPU 数量。
}

// RuntimeSearchConfig 描述当前 Go 服务实际装配的检索通道。
type RuntimeSearchConfig struct {
	BM25Enabled       bool   `json:"bm25_enabled"`                  // 是否已装配并启用 BM25 发布与检索。
	BM25Index         string `json:"bm25_index,omitempty"`          // 已校验的 BM25 物理索引名，不包含账号密码。
	VectorEnabled     bool   `json:"vector_enabled"`                // 是否已装配向量检索通道。
	VectorIndex       string `json:"vector_index,omitempty"`        // 已校验向量物理索引名，不包含账号密码。
	VectorProfileHash string `json:"vector_profile_hash,omitempty"` // 完整 Embedding Profile 的不可逆 SHA-256 身份。
	GraphEnabled      bool   `json:"graph_enabled"`                 // 是否已装配知识图谱检索通道。
}

// RuntimeObjectStorageConfig 描述对象存储的非敏感摘要。
type RuntimeObjectStorageConfig struct {
	Configured bool   `json:"configured"`       // 是否已完成对象存储客户端装配。
	TLS        bool   `json:"tls"`              // 客户端是否使用 TLS 连接对象存储。
	Bucket     string `json:"bucket,omitempty"` // 当前业务使用的 bucket 名称。
	Region     string `json:"region,omitempty"` // 当前对象存储签名区域。
}

// RuntimeQueueConfig 描述后台任务队列的有效并发和名称。
type RuntimeQueueConfig struct {
	Concurrency int      `json:"concurrency"` // Asynq Worker 的总并发数。
	Names       []string `json:"names"`       // 当前注册的队列名称列表。
}

// runtimeConfigDefaults 根据已装配的正式能力补齐测试和局部启动场景的安全默认值。
// 1. 正式入口由启动器传入完整快照；2. 测试路由没有启动器快照时，仍然返回结构稳定的只读结果。
func runtimeConfigDefaults(cfg RuntimeConfig, docs *governance.DocumentService, search *governance.SearchService, parsers []*ingest.ParserController) RuntimeConfig {
	if docs != nil {
		if cfg.Upload.MaxFileBytes == 0 {
			cfg.Upload.MaxFileBytes = docs.FileLimit()
		}
		if cfg.Upload.LegacyMaxFileBytes == 0 {
			cfg.Upload.LegacyMaxFileBytes = ingest.LegacyMaxFileBytes
		}
		if cfg.Upload.PartBytes == 0 {
			cfg.Upload.PartBytes = governance.UploadPartBytes
		}
		if cfg.Upload.ParallelParts == 0 {
			cfg.Upload.ParallelParts = governance.UploadParallel
		}
		if cfg.Upload.SessionTTLHours == 0 {
			cfg.Upload.SessionTTLHours = int(governance.UploadSessionTTL.Hours())
		}
		if cfg.Upload.MaxFilesPerBatch == 0 {
			cfg.Upload.MaxFilesPerBatch = governance.BatchLimit
		}
		if cfg.Upload.MaxConcurrentUploads == 0 {
			cfg.Upload.MaxConcurrentUploads = 2
		}
		if cfg.URLImport.MaxFileBytes == 0 {
			cfg.URLImport.MaxFileBytes = docs.FileLimit()
		}
		if cfg.URLImport.MaxHTMLBytes == 0 {
			cfg.URLImport.MaxHTMLBytes = docs.URLHTMLBytes
		}
		if !cfg.URLImport.Enabled {
			cfg.URLImport.Enabled = docs.URLFetcher != nil
		}
	}
	if cfg.URLImport.MaxURLLength == 0 {
		cfg.URLImport.MaxURLLength = governance.MaxImportURLLength
	}
	if len(cfg.URLImport.AllowedPorts) == 0 {
		cfg.URLImport.AllowedPorts = []int{80, 443}
	}
	if cfg.URLImport.FetchTimeoutSeconds == 0 {
		cfg.URLImport.FetchTimeoutSeconds = 40
	}
	if cfg.URLImport.MaxRedirects == 0 {
		cfg.URLImport.MaxRedirects = 3
	}
	if docs != nil && docs.URLFetcher != nil {
		cfg.URLImport.SSRFProtection = true
	}
	if search != nil {
		cfg.Search.BM25Enabled = true
	}
	if len(parsers) > 0 {
		cfg.Parser.GRPCEnabled = true
	}
	return cfg
}
