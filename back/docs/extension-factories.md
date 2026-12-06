# 扩展工厂：实现与验收

本记录对应 [总方案 §4.3](WEKNORA_DEEP_STUDY_AND_RAG_PROJECT_PLAN.md#43-推荐逻辑架构) 的 Provider、解析器和检索扩展要求。工厂的代码存在不等于能力已开放；生产开关只随完整调用链及权限验收开启。

| 扩展点 | 当前实现 | 接入状态 |
| --- | --- | --- |
| 运行日志 | `logfactory.Factory` | Go 正式服务共用结构化日志和单写入方；本轮未改变日志目录或轮转。 |
| Python `ParserEngine` | `.txt`、`.md`、`.docx`、`.xlsx`、文本型 `.pdf` 与按需 PDF 页图；`EngineSpec` 声明 ID、IR 版本、后缀和构造函数 | 正式 gRPC 按注册引擎分派；Go 可在常驻 gRPC 与 OpenSandbox 沙盒间切换。真实 OpenSandbox 控制面、正式镜像及公网执行端口隔离仍待部署验收。 |
| Chunk 策略 | `ingest.Chunker`、`structured_v1` | 正式和开发 Worker 通过同一个注册表使用现有结构感知算法，校验 IR 块数和字符数据字节预算。没有新增旧算法、公开配置项或格式。 |
| 检索通道 | `retrieval.ChannelFactories` 注册 `opensearch_bm25`、`opensearch_vector`、`neo4j_evidence` | BM25、向量及 Neo4j 图谱证据通道均接入正式检索、权限/版本复核和 RRF；BM25/向量发布、修订、撤下及图谱投影均使用持久任务。真实依赖与隔离 PostgreSQL 的覆盖情况见[上线清单](release-readiness.md)。 |
| 排序策略 | `single_channel` 保留单通道顺序；`rrf_v1` 按各通道名次融合（`k=60`）；重排注册 `rerank_off` 和 `rerank_bound_v1` | 知识库可按配置调用唯一获批 Rerank Provider；失败回退到融合顺序，外发前后复核授权与版本。Cohere/百炼响应支持可选用量字段，调用写入 `kb.rerank.call`；缺少真实供应商联调。 |
| 模型协议 | `openai_embeddings`、`openai_chat`、`openai_multimodal_chat`、`cohere_rerank`、`bailian_rerank` | Embedding、图谱抽取和 Rerank 均接入调用链。模型可使用受控部署绑定或空间 BYOK/平台共享凭证；Provider 可选扩展保持基础接口兼容。Embedding 检索、发布、重建和修订投影写入 `kb.embedding.call`，只记录供应商明确报告的用量及覆盖数。真实供应商联通性和计费口径待验收。 |
| 图谱抽取 | 独立 `GraphExtractor` 工厂，首批采用 `openai_chat` 协议 | 异步单切片抽取；Go 验证原文证据、别名和 Unicode 偏移。空间/知识库双层日预算、租约幂等结算、供应商可选 Token 统计、Neo4j 证据投影、中文实体匹配和有界图谱检索均已接通；真实模型用量与生产负载仍待验收。 |
| 统一模型出站 | `modelruntime` 按能力构造 Provider，并用 `modelegress` 绑定唯一操作 | 每次请求按当前端点、空间外发策略、凭证版本及目标地址复核；禁止环境代理、限制 DNS 应答、固定连接 IP、验证 TLS 主机名且不跟随重定向。平台端点、BYOK、共享凭证和密钥信封加密已接通；真实供应商和目标部署网络策略须另行验收。 |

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

- 后端 Go 全量测试和 `go vet`、Python `unittest discover -s parser_worker -v`（15 项）均通过。模型协议单测使用合成响应，出站边界由隔离 TLS 端点覆盖授权、DNS 固定及禁止跳转；不使用真实模型账号。当前工作环境未配置 `KNOWLEDGE_GOVERNANCE_TEST_DATABASE_URL`，本轮新增的 Embedding 审计 PostgreSQL 集成用例已编写但本地跳过，需在隔离 PostgreSQL/CI 中实际执行。
- 项目曾在隔离 PostgreSQL、Redis、OpenSearch 与 Python gRPC 环境运行发布、修订、停用、恢复、MCP 范围/审计/撤权等集成测试；新供应商用量审计和本轮前端审计详情类型修改仍需在正式工作流及隔离数据库中验证。
- `go test -count=1 -v ./internal/opensearch -run 'TestVectorLiveProvisioningAndProfileBinding|TestVectorLiveRecall'`：设置 `KNOWLEDGE_TEST_KNN_URL`（可选配对 `KNOWLEDGE_TEST_KNN_USER` / `KNOWLEDGE_TEST_KNN_PASSWORD`），使用启用 k-NN 的隔离 OpenSearch 2.19.3，验证正式向量 mapping 创建、Profile/UUID 绑定、Lucene 召回前过滤及修订号；只创建和清理合成索引。
- `go test -count=1 -v ./internal/opensearch -run TestBM25LiveCJKAnalyzer`：设置 `KNOWLEDGE_TEST_OPENSEARCH_URL`（可选配对 Basic Auth），真实验证内置 CJK 分词对中文问句召回合成制度证据。
- `go test -count=1 -v ./internal/ingest -run TestOpenSandboxLiveDefaultDeny`：仅在显式提供隔离 OpenSandbox 测试控制面、测试凭证和合成镜像时创建临时沙盒，验证直连公共 IPv4 被默认拒绝并清理沙盒；本轮因无 Docker/隔离控制面而跳过。
- `go test -count=1 -v ./internal/graphsearch -run TestNeo4jLiveEvidence`：设置 `KNOWLEDGE_TEST_NEO4J_URL`、`KNOWLEDGE_TEST_NEO4J_DATABASE`、`KNOWLEDGE_TEST_NEO4J_USER`、`KNOWLEDGE_TEST_NEO4J_PASSWORD`，只使用隔离库和测试账号。Neo4j Query API 需启用 HTTPS 或使用仅限回环的 HTTP。本次用 5.26.0 验证固定只读探针、一跳证据、空间/库/版本过滤及 Hub 上限；Community 虽可创建多个用户，但每个用户均有管理员权限，不能把应用查询通道视为数据库只读权限。
- 向量索引接入生产前由运维按 `vec_chunks_<profile_hash>[_gN]` 建物理索引。映射 `_meta.profile_hash` 必须匹配完整 Profile，`vector` 字段采用 `knn_vector`、Lucene HNSW，数据库权威状态仍需核对索引 UUID 和切片修订号。图谱种子由调用方使用按库词典生成；`Dictionary` 共用名称与问句规范化，长词优先，跳过歧义和单字词。

## 尚待生产环境验收的边界

- 通过真实 Cohere/百炼、Embedding 及企业端点验证供应商字段兼容、成功/失败路径和账单口径；缺少供应商用量时必须保持未知，不能估算成账单。
- 在目标 OpenSandbox 控制面验证解析镜像、后台探针、清理、默认拒绝出站及动态执行端口公网隔离；真实生产 OpenSearch 完成 TLS/账号、双索引局部失败恢复、并发发布和企业 CJK 语料质量验收。
- 真实 PostgreSQL/Redis/OpenSearch/Neo4j 环境下运行全套权限、撤权、MCP、Embedding 用量审计和恢复测试；容量、备份恢复、安全测试与检索评测按[上线清单](release-readiness.md)执行。Neo4j Community 账号无数据库级最小权限隔离，须通过只开放 Docker 内网、TLS、独立强密码及固定查询实现纵深防护。
- 数据源 Connector 属于后续扩展；V1 不提供空实现或隐式回退，也没有恢复弃用的索引模式。
