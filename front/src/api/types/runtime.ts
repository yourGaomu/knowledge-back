/** 平台管理员可查看的脱敏实例运行配置。 */
export interface RuntimeConfig {
  /** 文件上传和断点续传限制。 */
  upload: {
    /** 正式分片上传允许的单文件字节上限。 */
    max_file_bytes: number;
    /** 旧单请求入口允许的单文件字节上限。 */
    legacy_max_file_bytes: number;
    /** 是否启用对象存储分片和断点续传。 */
    resumable: boolean;
    /** 单个上传分片的固定字节数。 */
    part_bytes: number;
    /** 单文件允许同时上传的分片数。 */
    parallel_parts: number;
    /** 未完成上传会话的有效小时数。 */
    session_ttl_hours: number;
    /** 单批最多登记的文件数。 */
    max_files_per_batch: number;
    /** Go HTTP 层同时处理的上传数。 */
    max_concurrent_uploads: number;
  };
  /** URL 导入抓取和 SSRF 安全限制。 */
  url_import: {
    /** 是否注册 URL 导入接口。 */
    enabled: boolean;
    /** 文件直链响应体的字节上限。 */
    max_file_bytes: number;
    /** HTML 页面响应体的字节上限。 */
    max_html_bytes: number;
    /** 提交地址的 UTF-8 字节数上限。 */
    max_url_length: number;
    /** 单次 URL 抓取的总超时秒数。 */
    fetch_timeout_seconds: number;
    /** 允许的逐跳重定向次数。 */
    max_redirects: number;
    /** 允许访问的标准公网端口。 */
    allowed_ports: number[];
    /** 是否启用公网地址和 DNS 结果校验。 */
    ssrf_protection: boolean;
  };
  /** Go 到 Python/OpenSandbox 的解析资源摘要。 */
  parser: {
    /** 是否装配常驻 Python gRPC 解析策略。 */
    grpc_enabled: boolean;
    /** 是否完整配置 OpenSandbox 沙盒策略。 */
    opensandbox_configured: boolean;
    /** OpenSandbox 控制面协议。 */
    opensandbox_protocol?: string;
    /** 沙盒使用的解析镜像标识。 */
    opensandbox_image?: string;
    /** 沙盒内解析入口路径。 */
    opensandbox_task?: string;
    /** 单个沙盒任务超时秒数。 */
    opensandbox_timeout_seconds?: number;
    /** 单个沙盒任务内存上限。 */
    opensandbox_memory_mb?: number;
    /** 单个沙盒任务 CPU 数量。 */
    opensandbox_cpu_count?: number;
  };
  /** 当前 Go 服务实际装配的检索投影摘要。 */
  search: {
    /** 是否已装配并启用 BM25 发布与检索。 */
    bm25_enabled: boolean;
    /** 已校验的 BM25 物理索引名。 */
    bm25_index?: string;
    /** 是否已装配向量检索通道。 */
    vector_enabled: boolean;
    /** 是否已装配知识图谱检索通道。 */
    graph_enabled: boolean;
  };
  /** 对象存储的非敏感连接摘要。 */
  object_storage: {
    /** 是否已完成对象存储客户端装配。 */
    configured: boolean;
    /** 客户端是否使用 TLS。 */
    tls: boolean;
    /** 当前业务使用的 bucket 名称。 */
    bucket?: string;
    /** 当前对象存储签名区域。 */
    region?: string;
  };
  /** Asynq 队列并发和名称。 */
  queue: {
    /** Worker 总并发数。 */
    concurrency: number;
    /** 当前注册的队列名称列表。 */
    names: string[];
  };
}
