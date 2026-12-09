# MyAI Knowledge 实施决策（V1）

> 工程基线更新于 2026-11-28。后端当前可运行能力见[仓库 README](../README.md)。

## 1. OpenSearch 索引与元数据

### 1.1 Profile 隔离

- OpenSearch 使用两类物理索引。BM25 池按 Analyzer Profile 管理，如 `bm25_chunks_<analyzer_ver>`，保存正文、过滤字段及可见区间。向量池按完整 Embedding Profile 管理，如 `vec_chunks_<vector_profile_hash>`，保存向量、过滤字段及可见区间。两边共享空间、知识库、版本和 Chunk 标识，Go 融合后从权威数据读取正文及引用。
- `EmbeddingSpaceProfile` 至少包含 Provider/端点身份、模型 ID/版本、输入预处理版本、向量维度、距离度量和归一化策略。即使维度相同，只要空间 Profile 不同也不得混检。
- `AnalyzerProfile` 包含语言/分词配置与字段权重版本。新 Profile 要创建对应的池或受控索引代次，不在活动 mapping 上任意动态增字段。
- 物理索引按兼容 Profile 池化，不按 Knowledge Base 一库一索引；知识库隔离始终用服务端过滤。`routing=kb_id` 是待压测选项，确认收益且没有分片热点后才启用。

仅更新中文分词时重建 BM25 投影。正文或 OCR 变化时，比较模型的实际输入及向量空间配置再决定是否重新向量化。向量池仍与词项池共用权限过滤和发布规则。参见 [OpenSearch 向量字段](https://docs.opensearch.org/latest/mappings/supported-field-types/knn-vector/)。

### 1.1.1 每库 Embedding 与在线重建

当前版的索引建库命令、发布适配器和查询向量均使用同一 Profile 定义。已发布索引的摘要编码保持一致。空库没有发布序号时可以正常检索并返回空结果。BM25 请求只校验所选通道，向量检索仍核验已发布目标和模型摘要。

迁移 `032` 建立了每库生效指针、待重建绑定和请求记录的表结构。Go 管理用例支持版本化提交、替换和取消，并把待重建凭证纳入吊销保护。迁移 `033` 在源事务内记录需要重放的文档和元数据 Schema。同一来源只保留最新写入纪元。Worker 必须按所领取的纪元确认，避免删除任务执行期间产生的新变更。完整装配时 REST 开放 `GET/PUT …/embedding` 与 `POST …/embedding/cancel`，管理端根据 `embedding_rebuild` 展示入口。

迁移 `034` 保存基线扫描游标、已确认写入数、固定物理目标和短租约。基线 Worker 按版本 UUID 和切片序号续跑，每次最多读取 32 个同版本切片。影子索引名含完整 Profile 摘要及重建 UUID。远程写入刷新后才能推进游标，过期任务的迟到回执不能确认。模型出站前读取当前租约、批准端点、空间外发策略及该批权威来源。

迁移 `035` 将增量游标绑定到来源纪元。Worker 按当前权威状态更新曾发布的版本。旧版、撤下和逻辑删除的切片只写入无正文、无向量的屏障，恢复按新的发布序号开放。Schema 变更分批重新投影可见版本。变更清单为空并验证影子索引后进入 `ready`，新变更在源事务中把任务转回 `running`。生产入口已注册 Asynq 重建和切换处理器。切换先核验物理 UUID，再在短事务内复核待重放变更、在途发布、撤下清理和模型授权，原子更新活动绑定并以新纪元改派待同步投影。失败后旧索引继续服务，切换任务退避重试。

检索服务已按每库活动绑定打开向量物理索引。相同完整 Profile、物理索引 UUID 及授权模型凭证的多个库共享一次查询向量，其他组的候选按名次融合。候选只在所属授权库内回查。模型发送前重新核验每库权限、发布序号和活动绑定，并按当前空间外发策略解包密钥。检索回查和重排复核包含活动绑定，即使发布序号保持不变也能识别向量索引切换。

每库绑定和在线重建按以下步骤实现。

1. PostgreSQL 分别保存当前生效绑定与待重建绑定。保存前核验知识库管理权限、空间凭证、批准端点的版本和 `embedding` 外发策略。向量 Profile 摘要只描述向量空间。凭证引用由业务绑定单独保存，活跃及待执行绑定均计入凭证使用情况。配置与重建任务同事务写入，Redis 仅投递任务 UUID。
2. Worker 以租约领取任务，按批次处理当前可见切片并持久化检查点。写入使用由完整 Profile 决定的独立物理目标，必要时使用新的池代次。现有目标继续提供检索。Worker 在每次外发前重查当前资源、任务、模型配置及外发许可，使用索引刷新回执确认批次。
3. 重建期间记录会改变可见投影的提交，包括发布、换版、切片修订、元数据和 Schema 更新、撤下、恢复与删除。目标先消费初始快照，再追平这些变更。关闭旧目标的发布领用窗口后检查在途写入。在短事务内复核任务租约、源版本水位和索引身份，再切换 PostgreSQL 中的生效绑定。切换保留原有的 BM25 发布序号。任务失败或中断时原目标继续提供服务。
4. 查询、发布、切片及元数据同步、撤下和恢复按任务或请求持有的物理目标与 Profile 路由。任务结算必须匹配活动代次，旧任务不能确认新目标。检索快照同时记录发布序号与向量绑定。多库检索按完整 Profile 和可用模型授权分组，对各组召回结果按排名融合。
5. 验收覆盖中断续跑、给定批次部分失败、并发更新、旧 Worker 迟到、外发授权撤销及切换后正常发布。能力位和前端设置在切换链路验证通过后开放。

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

图谱投影适配器按 `(space_id, kb_id, document_version_id, chunk_id)` 替换单切片证据。迁移 `036` 在发布、换版、撤下、恢复、逻辑删除及切片修订的源事务中登记图谱任务。版本变更使用一条任务扫描该版本，单切片变更登记定点任务。独立 `knowledge-graph` 队列只传尝试 UUID。Worker 领取短租约，读取当前切片，确认 Neo4j 写入后推进 PostgreSQL 游标。换版、撤下和关闭图谱通过更高纪元写入空证据，旧任务不能恢复已清理来源。Neo4j 单事务串行化同一知识库的写入。同一事实可由多个切片分别支撑，最后一份证据撤下时清理无来源的事实和实体。

`GET/PUT {KB}/graph/settings` 由 `graph_projection` 能力位开放。Owner/Admin 须拥有目标库内容权限，使用独立设置版本绑定 `graph_extraction` 端点、空间凭证和模型。开启或换绑后追补已发布的有效来源，停用时解绑凭证并调度清理；同一 PostgreSQL 事务中将知识库 `graph` 检索通道与抽取开关同步，保证前端入口、搜索校验与异步投影读取一致。模型出站前和响应后复核来源及授权，首次出站校验原子预留空间与库的 UTC 日调用和输入正文 UTF-8 字节上限，并写入系统审计。当前用量按请求次数和源字节计，供应商 Token 用量仍待接通。抽取器以 `untyped` 标记实体，只把能在当前原文逐字定位的实体、关系、证据区间及设置版本投影到 Neo4j。部署需应用 [唯一约束](../deploy/neo4j-constraints.cypher)。

`graph_query` 控制三处读取入口：`POST {KB}/graph/query`、检索的 `channels.graph` 选项，以及 MCP `query_graph`。查询用途与投影用途分别配置，支持独立审计和轮换，但不能视为数据库权限隔离。当前生产实例采用 Neo4j Community，支持多个用户，但没有角色级权限分离，所有用户均具有管理员权限；查询凭证因此也可读写和管理图数据库。可用不同用户名区分用途，但这只是运维审计标记，不是最小权限控制。应用仍仅发送固定只读 Cypher，后端 MCP/REST 只开放受限读取能力，但不能把它们描述成 Neo4j 级只读保护。需要数据库级读写分权时必须升级至支持权限控制的版本。查询按 Neo4j 范围节点代次、PostgreSQL 抽取设置版本及当前发布序号复用有界实体词典；词典仅从当前可见证据读取规范名及证据绑定别名。别名必须和对应规范名同处于抽取原文区间，撤版、修订和来源清理时随证据一同失效；一词对应多个实体时不作问句召回。实体词典和问句在 Go 内匹配，不发送到 Neo4j 或模型。同一知识库、设置版本、发布序号及 Neo4j 代次的并发冷启动通过 singleflight 合并；缓存按数据库实例限制为最多 12 个库词典。Neo4j 只接收已授权的库快照和种子 UUID。Go 返回前再从 PostgreSQL 复核库权限、来源发布序号、切片修订、实体及别名原文。单实体管理列表最多返回 32 个已核验别名，服务端按查询词的 Unicode 规范化子串匹配。混合检索在图谱不可用时保留其他召回通道并返回脱敏诊断。

健康页运行统计必须来自 PostgreSQL 可验证记录，而非进程内累计或合成值。解析成功率统计最近 24 小时已结束的成功/失败尝试；取消项不计入分母，无终态样本时省略。检索 P95 仅统计最近 60 个完整 UTC 分钟内成功返回的服务端调用，每分钟按固定毫秒分桶聚合，数据库以 120 个轮转分钟槽保存摘要，不落用户查询、身份或逐请求指标；展示该 P95 所在桶的上界，缺样本或命中溢出桶时省略。MCP 调用数来自最近一小时已提交的 `mcp.tool_call` 审计；MCP 未装配时省略，已装配但无调用时返回真实零。检索耗时经固定容量的非阻塞队列批量写入，过载或数据库失败只会丢弃运行统计并产生限频脱敏日志，不影响检索结果；健康查询失败只省略指标并通过日志工厂记录脱敏失败类型。

`graph_browse` 控制分页浏览接口。实体按规范名筛选，每个候选用最多八条证据复核，至少一条可用才显示。证据按 UUID 扫描并在返回前复核；剔除失效候选后可能出现仍有下一页的空页。文档状态和库级抽取状态来自 PostgreSQL 任务账本，完成抽取但没有关系也属于已就绪。日用量展示已预留请求与输入字节，文档列表按最新版本状态筛选，文档图谱详情按当前生效版本展示。

图谱模型和图谱合成验证共用独立的部署时限 `KNOWLEDGE_GRAPH_MODEL_TIMEOUT_SECONDS`，默认 60 秒，允许 15–65 秒。Worker 按该时限计算处理窗口、队列截止时间和 PostgreSQL 租约。图谱凭证验证用中文合成原文检查实体、证据及 JSON 格式。抽取失败区分超时、输出截断、格式错误和无法定位的证据，日志及页面仅保留脱敏原因。

迁移 `041` 为每个当前切片记录自动失败次数，首次失败后等待 1 分钟，第二次等待 2 分钟，第三次失败后暂停。等待预算刷新、来源变化及图谱清理各自保持原有恢复行为。文档证据页可读取生效版本的 `graph_failure`。具备目标库文档编辑权限的成员可调用 `POST {KB}/versions/{version_id}/graph/retry`，在当前模型授权仍有效时重排，保留已确认的切片游标。更换模型绑定会重新登记生效文档。

PDF 文本中的折行可在抽取时按空白等价规则定位到唯一原文区间。Neo4j 投影与 PostgreSQL 读侧复核均允许实体名及别名的折行形态，证据仍按原始切片的字符位置返回。凭证的 `chat` 连接成功只验证普通文本调用。验证图谱模型时应选择 `graph_extraction`，用合成原文检查模型能否返回可核验的关系证据。

图谱实体词典的并发冷启动按“知识库 UUID + 抽取设置版本 + 当前发布序号 + Neo4j 写入代次”合并；查询通道实例的有界缓存最多保留 12 个知识库词典。这样避免同一新代次的并发问句同时扫描和构建多个自动机，同时发布序号变化仍会隔离旧的别名可见性快照。

图谱词典缓存淘汰使用最近最少使用顺序，不因达到 12 库上限而全量清空。过期并发加载结果不得覆盖缓存中更新的设置/Neo4j 代次/发布序号。隔离测试覆盖热点保留、冷条目淘汰和淘汰后按需重建。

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
- **首批只读工具为** `list_knowledge_bases`、`search_knowledge`、`read_source`、`read_chunk_context`。已装配图谱只读通道时可授权 `query_graph`，接收 `kb_id`、`entity`、可选 `max_hops: 1` 和 `top_k`，返回带权威出处的一跳关系。不提供 `ask`、文档写入或原件下载工具。`tools/list` 按当前 Token 工具白名单注册，`tools/call` 重新执行授权交集、速率与响应预算检查。
- 正式 `/mcp` 使用官方 Go SDK 无状态 Streamable HTTP。Bearer Token 每次请求从 PostgreSQL 实时核验，工具调用再次交集校验知识库授权与工具白名单；调用结果先写权威审计，审计存储失败时不返回知识正文。响应受 Token 配置预算约束，来源读取只允许当前有效版本及启用切片。真实 PostgreSQL、OpenSearch、Embedding Provider 与 OpenSandbox 联调仍须在 GA 隔离环境完成。
- 部署级 Embedding API Key 由运行环境注入，绑定固定协议与用途，并经过 `modelegress` 的 DNS/IP/TLS/重定向策略。空间 BYOK 管理使用平台端点目录、空间授权和独立加密凭证，合成连接验证已接通。知识库用量管控、Profile 绑定和实际文档调用审计单独验收。
- 审计列表由 PostgreSQL `knowledge_governance_audit` 游标分页；动作字典是稳定编码的只读映射。除事务内成功变更与 MCP 工具调用外，API 入口对已认证 REST 请求的拒绝/失败记录方法、路由模板、状态码和核验后的资源范围；不保存请求体、查询、邮箱或密钥。匿名无效凭证不伪造账号主体，因此此日志不等同匿名流量安全监控，也不能替代运行日志或供应商账单。
- **MCP 响应使用结构化证据。** 文本内容只做模型可读摘要，`structuredContent` 返回文档、版本、Chunk、修订号、来源定位和截断标记；索引只返回候选 ID，正文及引用必须从 PostgreSQL 权威状态回查。图谱/模型降级原因在对应通道接通后再扩展契约，不合成当前不存在的状态。

当前已有 [BM25 合成样本与协议验证](bm25-evaluation.md)，不等同于正式发布或完整黄金问题集。

## 6. BYOK/URL 安全与密钥

### 6.1 KEK 密钥环装载

- 后端可选从 `KNOWLEDGE_CREDENTIAL_KEK_CURRENT` 与 `KNOWLEDGE_CREDENTIAL_KEKS_JSON` 同时读取 KEK 密钥环；任一缺失或 JSON/版本/密钥长度非法时，完整性校验失败并拒绝启动。两项均空时仍可按未配置状态启动。
- 密钥环格式为 JSON 对象，键是 1–64 字节的版本标识，值是标准 Base64 编码的 32 字节随机 KEK；最多 16 个版本、环境配置不超过 16 KiB。当前版本必须存在。KEK 只保存在 Go 进程内存中，启动错误和日志不回显原值。
- `credentialcrypt.Vault` 使用随机 DEK 加密 API Key，再由版本化 KEK 包装 DEK；AES-256-GCM AAD 绑定凭证归属范围（具体 `space_id` 或固定 `platform`）、`endpoint_id` 和 `credential_id`，DEK 包装额外绑定 KEK 版本。KEK 轮换通过 `Rewrap` 只重包 DEK，不改写 API Key 密文。进程退出时清零 Vault 持有的 KEK 缓冲区。
- 平台管理员运行配置只显示密钥环是否已装载，不公开 KEK 版本列表或任何密钥。加载密钥环后启用空间 BYOK 与平台共享凭证管理。空间凭证和知识库模型绑定在发出 HTTPS 请求前重新核验当前端点、空间外发政策、凭证版本及 KEK 密文归属；平台共享凭证只对端点白名单中的空间可见，撤销前通过全局引用视图与绑定事务行锁防止并发穿透。平台管理员可通过固定合成样例测试共享凭证；Rerank 和 Embedding 已把供应商明确报告的用量字段写入调用审计，未知用量不推算。Embedding 用量审计覆盖检索、发布、重建和切片修订；真实供应商响应兼容及计费口径仍待隔离部署验收。
- 配置样例只可使用随机测试 KEK。生产 KEK 应从部署密钥管理设施注入 `.env` 或容器 secret；不得提交到仓库。密钥轮换须先让新旧 KEK 同时可解包、将当前版本切至新 KEK、完成数据库密文重包并验证无旧版本记录后，才可移除旧 KEK。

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

### 8.3 粘贴文本导入

- `POST {KB}/documents/text` 仅接收 `markdown` 或 `text`，正文上限为 200,000 个 Unicode 字符；HTTP JSON 字节上限按控制字符转义的最坏长度加固定字段余量限制。标题和正文必填，空白正文、NUL 字符及不支持格式拒绝入库。
- 首期只接收文档标题和知识库已支持的标签；内置元数据及自定义属性在 Schema/元数据投影完成前拒绝，不接受却静默丢弃。能力接口仅在文档服务已装配时开放 `text_import` 并返回实际字符上限。
- 正文作为 UTF-8 原件存入对象存储，来源类型独立记为 `text`，文件名后缀按格式使用 `.md` 或 `.txt`。Go 复用正式对象校验、同库内容去重、权限复核、版本/Attempt 登记和现有解析队列，不在 HTTP 请求中同步解析。
- 可选 `Idempotency-Key` 按空间、知识库、创建人隔离；指纹覆盖标题、格式、精确正文和规范化标签。同键同参返回最初登记的首版，同键异参返回 `idempotency_conflict`。数据库只保存键和指纹，不保存第二份正文副本。
- 文本导入使用独立审计动作 `doc.import_text`；审计只记录资源及版本/Attempt 标识，不记录正文。`source_type` 由 PostgreSQL 权威字段读取，列表筛选不再根据是否存在 URL 地址推断来源。

## 9. V1 内部交付顺序

内部 M1/M2/M3 不修改产品 V1 范围：

1. **M1 核心检索：**多空间资源授权骨架、PostgreSQL/MinIO/Redis、Document IR 与 Go/Python gRPC、轻解析队列、OpenSearch BM25+向量、Go-RRF、最小管理端/只读 MCP、黄金评测 CLI。
2. **M2 企业文档运维：**按任务性质执行阶段授权复核，全格式验收（包括旧 Office/OCR）、重任务隔离、公开单 URL、版本切换/撤下/微批、批量和失败重试、版本内 Chunk 编辑与停用、BYOK 出站/信封加密、Office 预览、元数据 Schema 和异步投影、MCP 输出预算。
3. **M3 图谱与 GA 加固：**Neo4j 基础抽取/证据/删除和有界一跳检索、实体查找和抽取预算、备份恢复、容量/检索回归、安全测试。M3 完成才可把首版标记为 V1 GA。

## 10. WeKnora 对照边界

采纳企业知识场景的队列隔离、结构化解析、可解释检索和工作流经验；不复制 Agent、Wiki、IM、复杂目录治理等全平台能力。目录树、数据源增量同步、自动邻接扩召回、FAQ 专用 UI、检索评测 UI、图谱画布、Chunk 拆并仍是 P1。MCP 中显式取少量邻接 Chunk 是 V1 工具能力，不等于默认对每次检索启用自动扩召回。
