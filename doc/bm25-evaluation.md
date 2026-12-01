# BM25 评测与联调记录

> 状态：BM25 首版与换版发布、管理端检索、人工修订投影、紧急撤下、撤下投影清理和受控恢复已接通。发布及检索默认关闭，仅在配置索引后对启用 BM25 且关闭向量的活动库生效。中文召回质量仍待验收。

## 1. 当前实现

- [OpenSearch BM25 适配器](../back/internal/opensearch/bm25.go) 单独管理关键词投影。评测索引以 `bm25_chunks_eval_cjk_v1_` 开头，显式使用 `cjk` 与 BM25，映射禁用动态新增字段。适配器不会自动接管已存在的同名索引或自动换分词器。单分片、零副本是评测设置，不是生产规格。
- 批量写入按切片 ID 覆盖同一条投影，等待刷新并核对每条回执的 ID、索引、状态及分片结果。部分失败不能被当作写入成功；投影写入本身不会推进 PostgreSQL 发布序号。
- 查询按调用方提供的空间、知识库和发布序号过滤，生效边界为 `[visible_from, visible_to)`；上界缺省时持续可见。序号为 0 时无候选。召回只返回候选 ID、分数和切片修订号，不返回 OpenSearch 中的检索文本；正式权限、修订号与内容应在 PostgreSQL 复核。
- [评测 CLI](../back/cmd/knowledge-eval/main.go) 使用固定的中文制度、PDF 来源和 Excel 表格等合成 IR，经过正式 Go 切片器后写入临时索引，再按切片 ID 回查内存中的样本正文及原始来源。6 项正例计算 Recall@5、引用命中、耗时 P95，4 项负例覆盖跨空间、跨库、未来版本、到期版本；任一隔离错误或期望引用未命中时命令失败。样本量仅适合冒烟，不用于判断生产召回质量或延迟。

## 2. 复跑方式

使用隔离的 OpenSearch 测试实例，需要包含 CJK 分析模块。账号只需有操作评测专用索引前缀的权限。地址不是回环时必须用 HTTPS，证书按系统信任链校验。新建及删除的都是本次 UUID 命名的临时索引，不读取生产文档或数据库。切片原文、查询、凭证不进入应用日志。

在 `back/` 下设置 `KNOWLEDGE_EVAL_OPENSEARCH_URL`；启用了 Basic Auth 时同时设置 `KNOWLEDGE_EVAL_OPENSEARCH_USER` 与 `KNOWLEDGE_EVAL_OPENSEARCH_PASSWORD`，再运行：

```powershell
go run ./cmd/knowledge-eval
```

只验证协议及范围过滤时，在 `back/` 设置 `KNOWLEDGE_TEST_OPENSEARCH_URL`（可选对应的 `KNOWLEDGE_TEST_OPENSEARCH_USER` / `KNOWLEDGE_TEST_OPENSEARCH_PASSWORD`）后运行：

```powershell
go test -count=1 -v ./internal/opensearch -run TestBM25LiveProjection
```

## 3. 实际验证与下一步

- `go test ./...` 与 `go vet ./...` 通过。回归测试覆盖部分 Bulk 成功、错误回执标识、分片失败、查询过滤条件和脱敏错误。
- 真实隔离 OpenSearch 2.19.3 精简测试包已通过 Bulk、立即可查、可见区间、跨空间/知识库的过滤和索引清理。协议测试仅使用标准分析器。精简包缺少 CJK 模块，真实 CJK 样本评测尚未完成，不报告召回指标。评测模式不会静默降级。

## 4. 版本发布与撤下链路

- 正式版本解析成功时，同事务保存 IR、切片、处理终态与发布账本。Redis/Asynq 只传 `attempt_id`；Go 从 PostgreSQL 领取任务并复核发起人权限、文档版本及通道开关。功能默认关闭消费，只有 `bm25=true, vector=false` 的活动知识库会发布；图谱是否就绪不影响此次切换。
- 单库一次只预留一个未收敛序号。换版先写入新版切片，再给旧版 `visible_to` 写上该序号，分批确认刷新；旧版在此期间仍可搜。单调外部写版本阻止迟到的旧写覆盖关闭区间。批次未确认时等待 30 秒后可领取，复用索引身份、发布序号和切片 ID。新旧两侧完整确认后才在一个事务内推进 `published_seq`、切换当前版本及完成账本。
- 紧急撤下提交时写入权威状态及审计，并释放该文档未完成的发布预留。已发出的索引写入仍可能完成，但迟到结果不能提交发布，且该文档潜在可见版本在召回前被排除。同库其他文档可继续发布。撤权等其他阻断仍保留预留，避免越过残留投影。
- **启用条件：**提前创建带代次的 OpenSearch BM25 具体索引，按 [BM25 mapping](../back/internal/opensearch/bm25.go) 配置字段和 CJK analyzer。通过 `KNOWLEDGE_OPENSEARCH_URL`、`KNOWLEDGE_OPENSEARCH_BM25_INDEX` 配置目标，按需成对配置用户和密码，正式服务凭证只授予目标索引的必要权限。禁止对发布索引自动创建（例如专用集群设置 `action.auto_create_index=false`），也不要授予运行账号创建或删除索引的能力。
- **索引运维：**发布器启动时绑定物理索引名与 UUID，拒绝别名和评测索引，每次 Bulk 前后检查 UUID。Bulk 按名称寻址，这些检查不能把身份校验与写入变成原子操作。运行期间不得删除、同名重建或把名称改作别名，也不要在共用同一数据库的各节点上配置不同目标。绑定目标丢失、迁移或误重建需要停写和受控恢复，不能通过改配置或手改发布序号强行接管。
- **边界：**旧解析版本没有自动补录；物理清除防迟到写入记录及普通发布任务的通用阻断恢复未接通。`published` 只表示索引发布成功；检索能力与绑定目标单独判定。向量、RRF、MCP 仍未接入。

### 4.1 撤下清理与恢复

- 撤下事务取消未完成的解析与发布并登记清理。清理 Worker 以系统身份按切片 UUID 分批覆盖投影，去掉正文及可见区间，确认刷新后才结束。实时召回仅对**还没清理完**的撤下版本附加排除列表（最多 2,000 个版本）；权威回查始终检查撤下状态。
- 清理保留无正文的最小索引标记。PostgreSQL 分配单调索引写版本，与可见序号分离；即使刚释放的可见序号被复用，旧发布也不能复活正文，旧清理也不能覆盖已恢复投影。不在服务热路径删除标记、强制合并段或承诺磁盘回收时间。
- 具备内容权限的 Owner/Admin 可请求恢复。入队时重新取得原件哈希的去重资格，若同库已有有效重复则返回 `409 duplicate_document`。恢复等待当前撤下的清理结束，使用最后生效的版本、原件及切片重新投影，不走 Python 解析，也不恢复未发布新版。批次全部刷新后在一个事务内清除撤下标记并推进可见序号。重复受理返回原活跃任务状态；恢复中再次撤下或操作者失权会中止恢复、释放库预留，并登记新代次清理部分写入的投影。

## 5. 版本发布联调

在隔离 PostgreSQL、Redis 和 OpenSearch 上分别设置 `KNOWLEDGE_GOVERNANCE_TEST_DATABASE_URL`、`KNOWLEDGE_TEST_REDIS_ADDR`、`KNOWLEDGE_TEST_OPENSEARCH_URL`，在 `back/` 下运行：

```powershell
go test -count=1 -v ./internal/governance/httpapi -run 'TestPostgresPublication|TestPublicationLive|TestPostgresDocument(Structure|Lifecycle|Replacement)|TestPostgresRestore|TestPostgresBM25AuthorizationAndSnapshot'
```

隔离联调已通过：真实 PostgreSQL 验证空库和 006→007 数据保留、旧版关闭失败不切换、撤下拒绝迟到提交、同库继续发布和历史原件仍可读取。真实 Redis/Asynq 与 OpenSearch 2.19.3 验证仅投递尝试 UUID、刷新后立即可查、换版前后候选隔离、低写版本被拒绝、未清理的撤下版本不占候选，以及拒绝别名及同名重建目标。OpenSearch 使用标准分析器进行协议测试；CJK 召回质量尚未验收。

## 6. 管理端 BM25 检索

- `POST /api/v1/spaces/{space}/search` 复用会话、同源和 CSRF 校验。配置成功后经 `features.search` 和成员权限开放现有页面。可选同一空间的 1–20 个活动 BM25 库，任一库不可读则整次拒绝；零发布序号的库不访问索引。
- PostgreSQL 先提供授权库、发布序号及尚未清理的撤下版本，再在事务外向单一物理 OpenSearch 索引召回。索引只返回候选 ID、分数和修订号。Go 用新 PostgreSQL 快照复核身份、授权、目标、库状态、撤下集合和当前版本，再批量取回正文与来源；不返回停用或修订号过期的匹配。发布序号或撤下集合变化重查一次；再次变化返回冲突。超过 2,000 个需排除的撤下版本时安全返回 503，不静默放开。越界或未生效的 ID 不进入结果或诊断，索引故障不回退 Mock。
- 单通道分数直接使用 BM25；最多返回 50 条，每条正文最多 1200 字符，携带来源页、标题或 IR 块范围。当前不做高亮、Rerank、邻接、标签和元数据过滤。搜索不调用模型，查询历史只存在当前检索页内存。
- 联调验证了发布后的正式 REST 命中、正文与来源回查、召回期间撤权、发布序号变化重查、多库序号独立过滤及同名索引换代拒绝。前端通过 lint、类型检查、单测及真实模式构建。独立 Chromium 冒烟使用真实 PostgreSQL、Redis、OpenSearch、Python gRPC 和模拟 S3，验证上传到浏览器检索全过程；这不等于仓库已配置全量 E2E 套件。
- 文档生命周期联调新增验证：召回进行中提交撤下会重查且不返回旧候选；真实管理端从首版上传到新版检索，再从列表撤下且查询不命中。撤下后历史原件仍可按授权下载。

## 7. 人工修订投影与索引升级

- 客户端保存成功表示权威数据、历史、审计及待同步任务已经提交，不表示搜索已刷新。停用的切片立即从权威回查和邻接排除；后台将其索引记录改成无正文、无可见范围的标记。修订和恢复启用后，只有索引返回与 PostgreSQL 一致的修订号才可命中，因此同步窗口内该切片可能暂时搜不到。写入失败保留 `pending`，后台延迟重试；可通过 `log/log.txt` 中的尝试与请求 ID 排查。
- **升级顺序：先补映射，再上线应用及迁移 `010`。** 新建索引使用 `chunk_revision` 类型 `integer`。对已存在且缺少此字段的严格物理索引，运维用独立凭证执行下列更新（替换目标物理索引名，勿对通配符操作），并确保该字段能从 `_source` 读取。无需专门重写未修改的历史投影；缺省修订号只匹配权威修订号为 `1` 的切片。运行账号不需要也不会尝试自动改映射。

  ```http
  PUT /bm25_chunks_your_physical_index/_mapping
  Content-Type: application/json

  {"properties":{"chunk_revision":{"type":"integer"}}}
  ```

- **已验证**：隔离 PostgreSQL、Redis、OpenSearch 2.19.3 和 Python gRPC 下 Go 全量测试及 `go vet` 通过。标准分析器的严格映射回归覆盖修订号读取、新词命中、旧词不再命中及旧写版本被拒。Chromium 使用同样的严格映射测试编辑、停用、启用和同原件重解析确认，对象存储使用模拟 S3。此测试不替代生产 S3 或 CJK 检索质量验收。
