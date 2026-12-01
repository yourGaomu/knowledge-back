# 扩展工厂：实现与验收

本记录对应 [总方案 §4.3](WEKNORA_DEEP_STUDY_AND_RAG_PROJECT_PLAN.md#43-推荐逻辑架构) 的 Provider、解析器和检索扩展要求。工厂的代码存在不等于能力已开放；生产开关只随完整调用链及权限验收开启。

| 扩展点 | 当前实现 | 接入状态 |
| --- | --- | --- |
| 运行日志 | `logfactory.Factory` | Go 正式服务共用结构化日志和单写入方；本轮未改变日志目录或轮转。 |
| Python `ParserEngine` | `.txt`、`.md`、`.docx`、`.xlsx`、文本型 `.pdf`；`EngineSpec` 声明 ID、IR 版本、后缀和构造函数 | 正式 gRPC 已按 Worker 启动时注册的引擎分派；新增需凭证的内部 `Status` RPC，不运行解析。 |
| Chunk 策略 | `ingest.Chunker`、`structured_v1` | 正式和开发 Worker 通过同一个注册表使用现有结构感知算法，校验 IR 块数和字符数据字节预算。没有新增旧算法、公开配置项或格式。 |
| 检索通道 | `retrieval.ChannelFactories` 注册 `opensearch_bm25`、`opensearch_vector`、`neo4j_evidence` | BM25 已接正式检索、发布、清理和修订投影。向量与图谱的召回工厂已用真实引擎验收，尚未接正式调度和发布。 |
| 排序策略 | `single_channel` 保留 BM25 分数与顺序；`rrf_v1` 按各通道名次融合（`k=60`）；重排注册 `rerank_off` 和 `rerank_bound_v1` | 当前正式入口使用单通道，重排保持关闭。RRF 与重排已单测；重排前后复核权限和版本，供应商超时或响应异常时保留融合顺序，授权失败不返回结果。 |
| 模型协议 | `openai_embeddings`、`openai_chat`、`openai_multimodal_chat`、`cohere_rerank`、`bailian_rerank` | 具体请求、响应及异常已有测试；仅构造不发请求。尚未接管理 API、数据库授权和生产 Worker。 |
| 图谱抽取 | 独立 `GraphExtractor` 工厂，首个实现用 `openai_chat` 协议 | 解析 JSON 并在原文验证证据和 Unicode 偏移；抽取用途与聊天用途单独授权。尚未接图谱子任务、证据投影或 Neo4j。 |
| 统一模型出站 | `modelruntime` 按能力构造 Provider，并用 `modelegress` 绑定唯一操作 | 每次请求重新走 `Gate`，禁止环境代理、限制全体 DNS 应答、固定连接 IP、验证原 TLS 主机名、不跟随重定向。当前只有测试实现提供 `Gate`，不存在生产放行实现。 |

## 注册与运行契约

- Go 的 `Registry.Describe()` 返回独立副本，包含 ID、契约版本、能力、配置字段名/类型/必需性/敏感标记、健康方式和预算，不返回配置值。实际输入仍由类型化构造器验证。`Reports()` 返回业务操作和探针各自的成功、无效、拒绝、超时、取消、限流、失败和累计耗时；模型报告统计的是**出站操作**，不代表模型业务结果或账单。未接入的工厂没有后台流量。
- 默认保护按**同一进程的同一个工厂注册项**共享，不等待、不换实现：BM25 与向量分别为并发 16、每秒 32 次、突发 32、单次 15 秒；Neo4j 是并发 8、每秒 16 次、突发 16、单次 6 秒；每种模型协议/用途是并发 8、每秒 16 次、突发 16、单次 15 秒。探针也消耗该工厂的预算；BM25 写入仍按队列并发和固定批次处理。这些是进程保护阈值，不是压测结论，也不替代空间级配额。
- BM25 和向量只读校验绑定的物理索引 UUID，Neo4j 执行固定常量查询，不读取知识内容。本地切片、融合和重排策略用构造校验和数据预算；绑定重排策略还使用配置的超时和模型限额。模型 `Preflight` 只校验当前绑定授权和目的 IP，不拨号，不等同于验 Key 或供应商可用性。
- Python gRPC 限制两路并发，Go 单次解析最长 65 秒，状态读取最长 3 秒。已选引擎按固定 ID 记录成功、无效输入、异常、取消和耗时。取消时停止继续消费并丢弃结果；不能强制中断第三方库中正在运行的同步计算。Go 每分钟将已接入的工厂计数写入 `log/log.txt`，只记录固定标识、状态及计数，不新增公开状态接口，也不改变业务开关。Go 与 Python 绑定应随版本一起发布。

## 实际扩展方法

1. **新解析器**：在可信 Worker 镜像内实现 `ParserEngine`，构造 `ParserRegistry` 后注入 `serve()`。相同 ID 或后缀冲突时拒绝启动。新文件类型还需同步 Go 上传允许列表，完成限额、格式签名和来源测试，不能仅注册后缀就宣称支持。
2. **新模型协议**：为所需能力实现对应端口，在 Go 工厂一处注册适配器 ID、用途、协议版本、构造器与固定相对操作；`modelruntime` 使用该声明绑定出站。适配器不读取 API Key、不选择 Base URL、不自行构造 HTTP 客户端。后续用户只选择被允许的端点并绑定自己的凭证。
3. **新检索通道**：提供独立适配器，不把授权逻辑沉入 SDK。调度层限定空间、知识库和发布快照；各通道返回标识、名次及候选修订代次。先从权威状态回查，再融合与可选重排，返回前再次复核权限及证据。索引故障不回退 Mock，也不跨端点外发。

## 验收与复跑

- `go test ./...`、`go vet ./...` 与 Python `unittest discover -s parser_worker -v` 的 12 条用例均通过。新增验证注册声明不可篡改、共享限额、超时结果丢弃、状态鉴权、取消及日志脱敏。模型协议使用合成响应，出站以隔离 TLS 端点测试授权、DNS 固定和禁止跳转；不使用真实模型账号。Windows `-race` 测试进程以 `0xc0000139` 退出，尚无竞态检测器验收结果。
- 隔离 PostgreSQL、Redis、OpenSearch 与 Python gRPC 的 Go 全量回归和 `vet` 通过；Chromium 串联模拟 S3，验证上传、发布、修订、停用、恢复、同原件重解析确认及 BM25 正文切换。
- `go test -count=1 -v ./internal/opensearch -run TestVectorLiveRecall`：设置 `KNOWLEDGE_TEST_KNN_URL`（可选配对 `KNOWLEDGE_TEST_KNN_USER` / `KNOWLEDGE_TEST_KNN_PASSWORD`），使用启用 k-NN 的隔离 OpenSearch。本次用 2.19.3 验证只读探针、索引绑定、Lucene 召回前过滤及修订号；只创建和清理随机命名的合成索引。
- `go test -count=1 -v ./internal/graphsearch -run TestNeo4jLiveEvidence`：设置 `KNOWLEDGE_TEST_NEO4J_URL`、`KNOWLEDGE_TEST_NEO4J_DATABASE`、`KNOWLEDGE_TEST_NEO4J_USER`、`KNOWLEDGE_TEST_NEO4J_PASSWORD`，只使用隔离库和测试写账号。Neo4j Query API 需启用内部 Bolt。本次用 5.26.0 验证只读探针、一跳证据、空间/库/版本过滤及 Hub 上限；生产召回账号应仅有查询权限。
- 向量索引接入生产前由运维按 `vec_chunks_<profile_hash>[_gN]` 建物理索引。映射 `_meta.profile_hash` 必须匹配完整 Profile，`vector` 字段采用 `knn_vector`、Lucene HNSW，数据库权威状态仍需核对索引 UUID 和切片修订号。图谱种子由调用方使用按库词典生成；`Dictionary` 共用名称与问句规范化，长词优先，跳过歧义和单字词。

## 工厂之外还未完成的生产接入

- 完成 PostgreSQL 模型端点、能力授予、空间凭证、KEK/DEK 信封加密及 Profile 持久化；对 `Gate` 接入实时授权、配额和审计。撤权、跨空间凭证及未批准端点必须用真实治理存储验收。
- 正式应用还需写入并维护向量与图谱投影、按授权库加载活跃词典和代次、生成查询向量及编排多通道。随后在 API 接通 RRF 及按库启用的 Rerank；重排失败回退当前融合次序，不切到其他供应商。
- 图谱抽取和 VLM 进入对应异步任务前，各自补齐预算和授权回查；数据源 Connector 为后续扩展，本轮不提供空实现。没有恢复任何弃用的协议或模式。
