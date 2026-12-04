# MyAI Knowledge 实施决策（V1）

> 工程基线更新于 2026-11-28。后端当前可运行能力见[仓库 README](../README.md)。

## 1. OpenSearch 索引与元数据

### 1.1 Profile 隔离

- OpenSearch 使用两类物理索引。BM25 池按 Analyzer Profile 管理，如 `bm25_chunks_<analyzer_ver>`，保存正文、过滤字段及可见区间。向量池按完整 Embedding Profile 管理，如 `vec_chunks_<vector_profile_hash>`，保存向量、过滤字段及可见区间。两边共享空间、知识库、版本和 Chunk 标识，Go 融合后从权威数据读取正文及引用。
- `EmbeddingSpaceProfile` 至少包含 Provider/端点身份、模型 ID/版本、输入预处理版本、向量维度、距离度量和归一化策略。即使维度相同，只要空间 Profile 不同也不得混检。
- `AnalyzerProfile` 包含语言/分词配置与字段权重版本。新 Profile 要创建对应的池或受控索引代次，不在活动 mapping 上任意动态增字段。
- 物理索引按兼容 Profile 池化，不按 Knowledge Base 一库一索引；知识库隔离始终用服务端过滤。`routing=kb_id` 是待压测选项，确认收益且没有分片热点后才启用。

仅更新中文分词时重建 BM25 投影。正文或 OCR 变化时，比较模型的实际输入及向量空间配置再决定是否重新向量化。向量池仍与词项池共用权限过滤和发布规则。参见 [OpenSearch 向量字段](https://docs.opensearch.org/latest/mappings/supported-field-types/knn-vector/)。

### 1.2 类型化 Metadata

- PostgreSQL 是 metadata schema 和取值权威库。OpenSearch 只建立检索所需投影。
- V1 的可过滤自定义属性用有上限的 `nested` 键/类型/值布局（`keyword/string`、`number`、`date`、`boolean`）；不允许租户字段变成无限动态顶层 mapping。
- API 校验每 KB 自定义字段数、允许类型、字段名、每文档属性数量与值长度。未声明为可检索的任意元数据留在 PostgreSQL，不能被偷偷映射/查询。
- 是否 routing、`nested` 的批量过滤性能、字段上限和索引大小用真实多 KB 语料压测。

参见 OpenSearch 对 [Mapping Explosion](https://docs.opensearch.org/latest/mappings/mapping-explosion/) 的说明及 [nested 类型](https://docs.opensearch.org/latest/mappings/supported-field-types/nested/)。

## 2. 发布、微批和索引清理

- 发布版本先向两个物理索引写入不可见的候选 Chunk，再分别校验启用通道的 Bulk 每项结果和刷新状态。BM25 和向量均启用时，两边都可搜索后才推进 PostgreSQL 发布序号。BM25 与 k-NN 召回使用同一发布序号及权限过滤，向量召回将过滤放在 `knn.filter` 中。参见 [OpenSearch 向量过滤](https://docs.opensearch.org/latest/vector-search/filter-search-knn/index/)。
- 同一 KB 中已就绪的版本可以按可调时间/数量聚成微批，只提交一次发布序号并协调一次刷新；具体窗口由端到端 P95、写入吞吐及召回质量决定，不写死为 1–3 秒。[Bulk/refresh](https://docs.opensearch.org/latest/api-reference/document-apis/bulk/)。
- 部分写入时仍使用旧发布序号。发布重试需持久化待写集合并幂等补齐；取消/恢复须考虑延迟 Worker 写入，并确认 OpenSearch 状态已刷新后才允许下一次 KB 发布。
- 更新旧 Chunk 的可见范围不是廉价的 SQL 式列更新。控制此类写入频率，评测微批的索引段和向量成本。
- 查询序号、待同步撤下文档及响应版本在 PostgreSQL 一致读取；必要时对过期候选重查。紧急撤下在请求检索、Rerank 前后均受服务端状态过滤。
- 过安全窗口后后台 Delete By Query 清理已失效搜索记录。删除记录不等于磁盘和 HNSW 图立即物理缩小；观察 Lucene 段合并与召回后决定清理节奏，不在热路径强制 merge。MinIO 原件和 PostgreSQL 历史版本保留策略独立。

## 3. Python Parser、Document IR 与预览

### 3.1 快慢隔离

- 轻解析和重解析使用不同 Asynq 队列及 Python Worker 资源池。重任务包括旧 Office 转换、扫描 PDF OCR、可选 VLM 和超大文件。
- LibreOffice 以每任务独立临时 profile/目录运行；设置子进程超时强杀、CPU/内存/临时盘配额和临时目录清理，防止损坏/恶意文件耗尽解析池。
- Go 仍是任务、资源授权和数据写入权威；Python 不访问业务数据库、OpenSearch 或 Neo4j。

### 3.2 Document IR v1

解析 gRPC 返回有序的结构块，不只给扁平字符串和页码：

- `Heading(level, path)`、`Paragraph`、`Table(headers, rows)`、`CodeBlock`、`ImageRef/OCRText`；
- 所有块有稳定顺序，可包含文本、结构化表格单元格及可选 `Locator`；
- Locator 至少表达 PDF 页码/可选 bbox、Excel 工作表/行范围、PPT 幻灯片、DOCX 标题路径/段落位置；未知位置缺省，不捏造页码。

Go Chunker 保持表格行完整，必要时在续表重复表头，并把 heading path 放入 Chunk 的检索上下文和引用元数据。Protobuf 契约版本化，随协议有 fixture 和 Go/Python 契约测试；协调发布，不建设无需求的历史兼容分支。

### 3.3 解析策略双通道

- V1 同时保留 `grpc_v1` 和 `opensandbox_v1` 两个 Strategy。`grpc_v1` 调用常驻 Python gRPC；`opensandbox_v1` 为每个 Attempt 创建一次性 OpenSandbox，上传单份原件，执行镜像内 `sandbox_task.py`，下载 IR Protobuf 后销毁沙盒。
- OpenSandbox 的 Endpoint、API Key、镜像和资源限制只来自 Go 服务环境变量。关键配置不完整时只注册 gRPC，管理端显示沙盒未配置；不得在沙盒不可用时静默回退。
- PostgreSQL 保存当前激活策略和单调递增配置版本。每个 `knowledge_document_attempts` 在登记事务内保存 `parser_strategy_id` 与 `parser_config_version`，Worker 只按 Attempt 快照解析，因此管理员切换不会影响已排队或执行中的任务。
- Python 沙盒不接收数据库、Redis、对象存储、OpenSearch、Neo4j 或用户模型凭证；解析后的 IR 仍由 Go 统一切片、权限复核、发布和审计。

### 3.4 来源查看

- PDF 预览按页提供派生页面，缺少派生页时展示对应 IR 和页码。Office V1 从解析 IR 渲染转义或净化后的 HTML、Markdown 或表格视图，并高亮来源块。原件由 Go 授权后流式下载。Viewer 的下载权按知识库另授。
- 不把 DOCX 原始段落伪装成精确页码。V1 不要求先把 Office 全部转成 PDF 来定位。

## 4. 图谱查询与费用边界

- 文档入库时按 KB 配置 GraphExtractor；抽取由独立任务和 Attempt 管理，图谱失败不阻断文本索引。
- Go 按授权 KB 懒加载当前活跃的实体名与别名，构建 Aho–Corasick 自动机。词典和问句使用同一规范化逻辑，在完整中文问句中匹配实体子串。对短词、泛词、重叠命中及歧义候选设上限，优先保留明确的长匹配。查询阶段默认采用词典匹配。
- 按 `(knowledge_base_id, entity_type, normalized_name)` 限定实体身份。缓存按空间、知识库和词典代次隔离，活跃实体或别名变动时失效。使用有界缓存，加载失败时降级到基础检索。在扩展关系前验证种子实体及证据仍有效。
- 对 Hub 节点设最大度数、候选和跳数；超限则跳过图扩展并在诊断中说明。访问 Neo4j 后仍将候选证据验证为当前已发布且启用的 Chunk。
- Graph Extractor 有按空间/KB 的 token/call 预算、速率限制、并发上限及用量诊断。超预算时排队/失败并允许重试，不绕过外发授权。

## 5. Retrieval 与 MCP 契约

- Go 应用层并行调度 BM25、向量及受限图谱查询，以 Go RRF 融合；Rerank 在融合和权限/版本过滤后可选执行。保存每路排名和降级原因，便于检索调试。
- 当前落地采用 OpenSearch 分离的 BM25/向量物理索引，向量 Profile 是部署级固定配置；完整 Profile 或映射校验不通过时不允许创建/发布向量知识库。初始 vector 声明为未配置的旧库由迁移关闭，不维护假兼容状态。切片发布、修订、撤下清理分别对所有启用索引确认 Bulk 单项成功并刷新后，才提交共同 PostgreSQL 发布序号。
- BM25 与向量可按请求独立或同时召回；双路使用固定 `rrf_v1` 按名次融合，单路保留该通道原始得分。所有候选均从 PostgreSQL 再查当前空间/库/版本、授权、撤下状态和修订号后才返回。
- V1 `read_chunk_context` 是显式 on-demand 操作，只返回请求 Chunk 的前后有限数量邻块；必须属于同一授权 KB、当前生效文档版本且未停用，并受字节/Token 预算约束。自动邻接扩召回、父子块和 MMR 仍列 P1。
- `list_knowledge_bases` 返回知识库描述、标签、检索通道和发布序号；类型化过滤字段定义待元数据 Schema 接通后再加入契约。搜索结果标记截断和发布快照重查，并提供权威来源位置。每枚 MCP Token 绑定单个 `space_id`。个人 Token 的权限取声明范围与签发人当前授权的交集。服务端在签发、修改作用域、列出工具和执行工具时校验空间归属、知识库访问与工具权限。详细规则见 [V1 用户、空间与权限](access-control.md)。
- 维护起步 30–50 条可版本控制的黄金问题集，记录预期文档/Chunk、Profile 和引用定位。M1 开始用 CLI 对比 Recall@K、引用命中和 P95；后续 P1 再建设完整评测 UI。

### 5.1 WeKnora 对照后的落地顺序

- **切片投影先保留检索前缀。** 每个 Chunk 的标题路径、工作表名、续片表头等上下文保存为独立 `index_prefix`。原始正文和人工修订正文只作为后缀参与索引；人工修改不能覆盖这些检索上下文，也不能改变 `source_spans`。旧数据由 `011_chunk_index_prefix.sql` 在能可靠判断时回填，无法判断时保持空前缀并允许后续重解析。
- **MCP 采用 Go 内置 Streamable HTTP。** 不新增 Python MCP 进程，不复制一套搜索或权限规则。正式 `/mcp` 使用个人 Token 的 PostgreSQL 持久化、轮换、撤销和当前成员权限交集校验；仅当 OpenSearch BM25 搜索服务实际装配后注册正式只读端点。
- **首批只读工具固定为** `list_knowledge_bases`、`search_knowledge`、`read_source`、`read_chunk_context`。`query_graph` 待图谱证据校验接通后再加入工具目录；不提供 `ask`、文档写入或原件下载工具。`tools/list` 和 `tools/call` 都执行工具白名单、空间/知识库范围、当前成员授权、速率与响应预算检查。
- 正式 `/mcp` 使用官方 Go SDK 无状态 Streamable HTTP。Bearer Token 每次请求从 PostgreSQL 实时核验，工具调用再次交集校验知识库授权与工具白名单；调用结果先写权威审计，审计存储失败时不返回知识正文。响应受 Token 配置预算约束，来源读取只允许当前有效版本及启用切片。真实 PostgreSQL、OpenSearch、Embedding Provider 与 OpenSandbox 联调仍须在 GA 隔离环境完成。
- V1 部署级 Embedding 配置不等于 BYOK：API Key 由运行环境注入，只能绑定固定 Embedding 协议与用途，并经 `modelegress` 的 DNS/IP/TLS/重定向策略；空间级端点管理、BYOK 密钥信封加密与轮换仍需独立实现后才可开启对应能力。
- 审计列表由 PostgreSQL `knowledge_governance_audit` 游标分页；动作字典是稳定编码的只读映射。查询事件只覆盖事务内已持久化的成功变更与已实现的 MCP 工具调用，不能把运行日志或未记录的失败请求表述为完整安全审计。
- **MCP 响应使用结构化证据。** 文本内容只做模型可读摘要，`structuredContent` 返回文档、版本、Chunk、修订号、来源定位和截断标记；索引只返回候选 ID，正文及引用必须从 PostgreSQL 权威状态回查。图谱/模型降级原因在对应通道接通后再扩展契约，不合成当前不存在的状态。

当前已有 [BM25 合成样本与协议验证](bm25-evaluation.md)，不等同于正式发布或完整黄金问题集。

## 6. BYOK/URL 安全与密钥

- 每个 Base URL 由平台登记端点控制能力、主机、端口、类别（外网/内网）和允许空间。URL 导入与 BYOK 请求关闭自动重定向，限制协议/端口及 DNS 答案。
- 通过自定义 `DialContext` 先解析并校验所有地址，再固定选择的 IP 建连，避免 HTTP Transport 二次解析造成 DNS rebinding；TLS 仍校验原主机名/SNI。`net.Dialer.Control` 可做额外 socket 控制，但不能单独代替“解析、校验、固定 IP”的应用逻辑。
- 外网拒绝 loopback、private、link-local、metadata 地址。企业私有模型例外只对白名单 host/IP/CIDR 放行。若必须经代理，代理必须实施等价目的地策略，并且客户端不能另行直连旁路。
- 用随机 DEK 加密模型 API Key，KEK 由运行环境密钥配置/KMS 托管。数据库存密文、nonce、key version、space/provider 加密上下文；审计和日志不记明文 Key、请求正文或模型响应。轮换可重包 DEK。
- 相关基础资料：[OWASP SSRF Prevention](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html)、[Go `net.Dialer`](https://pkg.go.dev/net#Dialer)、[AWS KMS Envelope Encryption](https://docs.aws.amazon.com/kms/latest/developerguide/concepts.html#enveloping)。

## 7. 队列载荷与状态权威

- PostgreSQL 保存 `attempt_id`、Profile 引用、权限相关关联及阶段状态。生产 Asynq message 只传不可变 `attempt_id`；Worker 领取任务后按 ID 回查并校验状态/授权/预算。
- Redis payload 只含任务标识。手动重试重新授权。用户任务受理及开始时校验操作者，外发和发布新版本前再次校验。已提交变更的索引投影、清理和全库重建由限域系统身份执行，原操作者留作审计。资源撤下、删除和外发策略变化约束执行时可用的阶段。见 [V1 用户、空间与权限](access-control.md#5-服务端执行边界)。
- 正式首版上传及重试已使用 `knowledge_document_attempts.id`，队列仅投递 `attempt_id`。Worker 领取时检查发起人当前权限，保存派生产物前检查租约与权限。`version_id + attempt` 仍仅属于隔离的 `/v1` 开发链路，不是正式契约。

## 8. Chunk 修改和文档版本

- Chunk 正文人工修订、启用/停用都绑定一个 `document_version_id`，保留修订审计。
- 上传新版和同原件重解析均以原件生成新版本。当前版本有人工修订或停用时，在管理端提交前提示，旧版保留修改清单和审计，新版从新解析结果开始。跨版本自动合并排入后续版本。
- 如果后续支持继承，管理员需明确选择，逐块校验来源、模型输入和切片 Profile 一致。继承结果作为新版自己的修订记录。

### 8.1 文档元数据变更

- 只改标签或自定义过滤字段时，PostgreSQL 在同一事务内保存元数据、递增 `metadata_version` 并记录投影任务。编辑接口返回权威值及同步状态。
- 投影任务按 `document_version_id` 和 `metadata_version` 批量更新两个索引的过滤字段。Worker 在写入前读取当前生效版本与最新元数据，与同一文档的换版发布共用写入顺序及过期任务校验。已撤下的条目禁止通过投影更新重建。换版发布读取最新元数据，待同步任务对新的生效版本继续收敛。
- 所有启用的索引均完成更新和刷新，且权威版本与 `metadata_version` 仍匹配时，确认同步完成。部分失败可重试。同步期间，刚满足过滤条件的文档可能暂未召回，已不满足条件的候选在发送给 Rerank 和返回前按 PostgreSQL 权威值剔除。纯过滤字段更新复用切片和向量，向量索引仍需写入过滤投影。

### 8.2 文件去重与重新提交

- 以 `(knowledge_base_id, sha256)` 查重，检查同库当前生效或处理中、待发布的版本。原子登记防止两个并发上传同时进入有效状态。跨库上传独立登记。历史归档版本的哈希允许重新上传。已失败版本重试按相同规则重新取得处理资格。
- 同文档普通重复提交复用已有生效或在途版本。同库命中另一条有效文档时提示重复。显式重解析可以沿用同一逻辑文档的原件哈希生成新版本，任务采用独立幂等键。
- 正式管理端文件上传使用 8 MiB 分片、单文件最多 3 片并行，续传会话按账号和知识库隔离，有效期 24 小时。文件上限和部署说明见[后端部署](../deploy/README.md#文件大小和断点续传)。
- 验收覆盖跨库同文件、重新上传历史版、并发重复上传、旧元数据任务晚到、双索引部分失败、换版与投影并发，中文长问句命中短实体，以及跨空间 MCP Token 被拒绝。

## 9. V1 内部交付顺序

内部 M1/M2/M3 不修改产品 V1 范围：

1. **M1 核心检索：**多空间资源授权骨架、PostgreSQL/MinIO/Redis、Document IR 与 Go/Python gRPC、轻解析队列、OpenSearch BM25+向量、Go-RRF、最小管理端/只读 MCP、黄金评测 CLI。
2. **M2 企业文档运维：**按任务性质执行阶段授权复核，全格式验收（包括旧 Office/OCR）、重任务隔离、公开单 URL、版本切换/撤下/微批、批量和失败重试、版本内 Chunk 编辑与停用、BYOK 出站/信封加密、Office 预览、元数据 Schema 和异步投影、MCP 输出预算。
3. **M3 图谱与 GA 加固：**Neo4j 基础抽取/证据/删除和有界一跳检索、实体查找和抽取预算、备份恢复、容量/检索回归、安全测试。M3 完成才可把首版标记为 V1 GA。

## 10. WeKnora 对照边界

采纳企业知识场景的队列隔离、结构化解析、可解释检索和工作流经验；不复制 Agent、Wiki、IM、复杂目录治理等全平台能力。目录树、数据源增量同步、自动邻接扩召回、FAQ 专用 UI、检索评测 UI、图谱画布、Chunk 拆并仍是 P1。MCP 中显式取少量邻接 Chunk 是 V1 工具能力，不等于默认对每次检索启用自动扩召回。
