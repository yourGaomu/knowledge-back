# WeKnora 切片源码调研与 MyAI Knowledge 落地建议

> 调研日期：2026-11-28（Asia/Shanghai）。这是源码核查和实现建议，不是已实现功能或新定稿的 API 契约。
> 样本：用户提供的 Tencent/WeKnora 源码快照，HEAD `c3786353b79b0541ebd5c37b40b6fbd905053ef6`（2026-11-27）。区别于[总方案](WEKNORA_DEEP_STUDY_AND_RAG_PROJECT_PLAN.md)的早期快照。以下源码链接固定到该 commit 的公开仓库快照，不依赖本机目录。

## 1. 结论

**WeKnora 文件入库的最终切片由 Go 完成，普通切片不调用 LLM。** Python 内置解析器返回 Markdown、图片和来源区间。最值得借鉴的是：先按结构选边界、用有限重叠补上下文、保留可校验的来源、把检索文本和引用正文分开。

建议我方不移植整套 Markdown 切片器。先补齐 gRPC 的结构化 IR，再用 Go 实现一种结构感知策略：同节正文聚合、长段分级回退、表格逐行打包、来源随切片传递。保留可替换的算法接口，但先只装配一种策略。

## 2. 实际调用链

| 阶段 | 这个快照中的实现 |
| --- | --- |
| 解析 | Go `ProcessDocument` 计算有效配置并调用 DocReader。内置 Python 分支的 gRPC 响应返回 Markdown、图片引用和 `source_blocks`，协议没有最终 `chunks` 字段。[入口](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/application/service/knowledge_process.go#L4038) · [Python 服务](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/docreader/main.py#L256) · [Proto](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/docreader/proto/docreader.proto#L77) · [Go Adapter](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/infrastructure/docparser/grpc_parser.go#L243) |
| 标准化与定位 | 整理换行及 HTML 表格、处理图片引用。将解析时的来源区间重映射到最终 Markdown，再用 Chunk 的 `[Start, End)` 和来源区间求交，得到可回到原件的引用；不能可靠定位时不伪造位置。[处理流程](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/application/service/knowledge_process.go#L4417) · [来源重映射](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/application/service/knowledge_source_locators.go#L103) · [区间求交](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/sourceloc/assign.go#L42) |
| 最终切片 | 普通模式调用 `chunker.Split`，父子模式调用 `SplitParentChild`。Chunker 的输入是文本和配置，来源区间用于输出回查，不是直接约束切片边界。[切片入口](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/application/service/knowledge_process.go#L4513) |
| 持久化与索引 | `processChunks` 保存正文、标题上下文、来源和邻接关系。按启用通道批量提交索引，`EmbeddingContent()` 可将标题上下文拼入索引输入。父子模式下父块存库供后续取回，普通文本索引输入由子块构建。[持久化](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/application/service/knowledge_process.go#L731) · [索引输入](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/application/service/knowledge_process.go#L869) |
| 检索后组装 | 可按父块关系取当前上下文，并扩展相邻块。合并按来源位置及文本处理重叠，这是召回后的组装，不是再次切片。[检索组装](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/application/service/chat_pipeline/merge.go#L77) · [重叠合并](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/searchutil/chunkmerge.go#L124) |

[Python splitter](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/docreader/splitter/splitter.py) 不是这条链路的最终入口。[Excel 解析器](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/docreader/parser/excel_parser.py#L87) 确实在内部构造每行一个 Chunk，但 gRPC 传的是行文本和工作表、原始行号等来源，随后由 Go 重切，**不等于最终索引一行一片，更不保证不会跨工作表**。将首行当表头是可配项，启用时可输出 `列名: 值`。

## 3. WeKnora 怎么切

1. **配置与策略。**按知识库配置叠加上传覆盖项；Go 默认构造为 `512/80`（目标长度/重叠），仓库 YAML 示例是 `512/50`，不是所有文档固定用其中一套。单位是 Unicode code point（Go rune），不是 Token。空策略直接走原始分隔符逻辑，`recursive` 是兼容别名；`auto` 按文档特征加入符合条件的标题、启发式策略，最后用分隔符策略兜底。[配置合并](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/application/service/knowledge_process_config.go#L39) · [默认值](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/infrastructure/chunker/splitter.go#L105) · [策略解析](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/infrastructure/chunker/strategy.go#L297)
2. **结构优先。**标题策略按主层级 Markdown 标题拆节，超长章节内部再切，并保留标题路径。没有可靠 Markdown 标题时，启发式策略可利用分页符、编号和章节标记等，再按预算聚合；扫描时会排除其已识别的受保护区域。[标题策略](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/infrastructure/chunker/heading_splitter.go#L32) · [启发式策略](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/infrastructure/chunker/heuristic_splitter.go#L34) · [自动选取](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/infrastructure/chunker/profiler.go#L206)
3. **递归回退与重叠。**分隔符策略默认依次尝试段落、换行、中文句号，只对仍过长的片段尝试下一层。打包时可在预算内从上一片末尾保留段落、行或句界后的文本，找不到合适边界可以不重叠。部分代码、公式等有保护规则；Markdown 表格续片可补表头。补出的表头写进该片 `Content`，但不占原文区间。[递归分隔](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/infrastructure/chunker/splitter.go#L224) · [合并与表头](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/infrastructure/chunker/splitter.go#L414) · [重叠](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/infrastructure/chunker/splitter.go#L602)
4. **长度有例外。**校验会识别空结果、长文只有一片、小片过多或明显超长，但兜底策略仍可能返回未通过该检查的结果。未配置 `TokenLimit` 时，目标长度不是硬上限；配置后按语言估算字符预算，把标题和补充表头等也算进去，必要时硬拆。字符估算不能代替实际模型输入检查，也不能当成表格行完整性的保证。[校验](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/infrastructure/chunker/validator.go#L19) · [预算](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/infrastructure/chunker/budget.go#L74) · [超长兼容测试](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/internal/infrastructure/chunker/token_budget_test.go#L370)

## 4. 我们应该怎么落地

**调研时的差距。**改造前每个解析块独立按 800 rune 切，长块步进 720，切片继承整个块的单个 `Source`。MD/TXT 多为一行一块、Word 按段落/表行、Excel 按表行、普通 PDF 按页。结果是制度上下句可能变成两个过短的片段，表行 `3000 | 部门负责人` 看不出列含义，PDF 的一条规则可能在分页处断开。当前代码进度见 §6。

1. **先补 IR 和引用契约。**Python 返回有序块，区分标题层级、段落、表格实例、工作表、表头和数据行。内部来源建议是版本内 `block_id + [start_rune, end_rune)` 的列表，能回取多页、多段或多行。同名标题或列数相同不代表同一章节/表格。原件页、行号从 1 开始，块内偏移从 0 开始，结束位不含；偏移只指向固定的 IR 文本。PDF 没有可靠 bbox 就不补造。
2. **同节聚合，再拆超长正文。**Go 在同章同节内按预算打包连续正文，长段按段落、句界、词界回退，最后 Unicode 硬拆，不截丢正文。重叠只按可用边界保留，不跨不同章节实例。PDF 若能确认同段或同节延续，可以跨页并保存两页来源；如果只有页级文本且无法确认，先保留页边界。短章节不为凑字数强行和邻节合并。
3. **表格独立按行打包。**不同表或 Sheet 不混，续片继承当前表的表头，没有可靠表头则用列位置或通用列名，不吞掉首行。单行超限优先按列组拆，保留原始行和列位置及可用关键列；单格超限才切文本并标明续片。第一批如未实现这种拆分，要明确报超限，不能悄悄截断数据。
4. **分开正文、来源和索引输入。**`body` 保留原文，`source_spans` 用于回查，`index_text` 再按需加文档标题、标题路径、表头或 `列名: 值`。补充上下文计入模型输入长度，不算原文的来源。Embedding 前按 Provider 能力检查真实输入上限。BM25 和向量仍按已定的两类投影处理，引用从权威版本读取。
5. **接现有 Worker，按版本重切。**同一 IR、算法版本、有效配置产出一致结果，任务重试时使用同一配置快照；改设置不隐式改历史结果。后续沿用已确认的换版和发布机制，旧版人工修订不自动继承；只有实际向量化输入及完整 Embedding Profile 相同才复用向量，不按 Chunk 序号复用。`800/80` 可作为对照组，不是最终推荐值。[实施决策](implementation-decisions.md) · [V1 基线](v1-baseline.md)

沿用管理端现有切片/IR 页面及 `knowledge-front` 仓库 `docs/02-api-contract.md` 中的 `KbSettings.chunking` 契约。实现前再细化 `max_chars` 的目标/限制语义和多来源响应；本次不改前端及对外字段，也不视 Mock 已能驱动真实切片。

**暂缓：**不建 Python 第二套切片、不保留 `legacy` 模式、不加切片用 LLM，不照搬整套文本特征评分。父子块、自动邻接扩召回仍是 P1；V1 的显式 `read_chunk_context` 继续按同一授权 KB、当前版本、启用状态和输出预算执行。首批借鉴设计而非复制代码；以后若直接复用代码，先核对 [LICENSE](https://github.com/Tencent/WeKnora/blob/c3786353b79b0541ebd5c37b40b6fbd905053ef6/LICENSE) 与相应的第三方声明。

## 5. 验收样例与验证范围

| 样例 | 我方建议验收点 |
| --- | --- |
| 中文制度：同名小节、多段落、长条款、带 `#` 的代码 | 条件与结论尽量同片，标题路径正确，不跨节；代码内 `#` 不当标题。 |
| PDF：第 2 页末尾是审批条件，第 3 页开头是审批人 | 确认结构连续时可同片，引用覆盖两页；证据不足时不盲接。 |
| Excel/DOCX：两张同列数的表、有空行、无表头和超长行 | 不串表头，原始行号不漂移，保留无表头的首行，不丢超长行数据。 |
| 中英混排、Emoji、无标点长文、极长标题 | 来源区间覆盖正文，不产生空片或无限循环；带上下文检查输入上限。 |
| 制度只修改第 2 页并上传新版 | 全份重解析并按新版切片，引用指向正确版本，旧版修订保留；向量按实际输入和 Profile 决定是否复用。 |

先做来源覆盖、长度和确定性测试；索引接通后用相同语料、问题和检索参数对照旧切法，比较切片数、重复量、Recall@K、引用准确率和 P95，不能只看平均片长。

在本地 WeKnora 检出目录实际运行：

```powershell
go test -count=1 -ldflags '-extldflags=-lssp' ./internal/infrastructure/chunker ./internal/sourceloc ./internal/searchutil
```

三个包均通过。此机器直接运行会遇到 MinGW 链接缺少 `__stack_chk_*`，仅在本次命令显式链接 `libssp`。未启动 WeKnora 服务、未跑 Python Parser 到索引的端到端联调或真实语料对照。未修改两边的业务代码。

## 6. 首批实现

- [Python 解析器](../parser_worker/parsers.py) 和 [Go 切片器](../internal/ingest/chunker.go) 已接入正式 Worker。Markdown 保留 ATX 标题和围栏代码，Word 保留内置标题层级、正文段落和表格实例，Excel 隔离工作表及非重叠的原生 Table。无表头时保留首行，用列序补检索语义。Word 仅使用明确标记的首部表头，Excel 读取原生 Table 的首部表头声明，不猜测普通区域的列名。
- [005 迁移](../internal/governance/pgstore/migrations/005_document_structure.sql) 带来 `structure`、`source_spans` 和 `index_text`。区间以版本内 1 基 IR 序号和 0 基、结束不含的 rune 偏移表示。事务仍同时提交 IR、切片和任务状态；已有文档不重算、不补造来源。Go 和 Python 解析环境应协调更新。
- 本期保留本地 800 字符上限（包含检索前缀）及最多 80 字符的边界重叠；未接通 KB 可配切片参数或模型真实 Token 预算。无法完整容纳的表格行或表头会报 `chunk_limit`，暂不拆列或超长单元格。普通 PDF 按页；跨页语义判断、Markdown 表格语法、完整表格预览仍未接入。检索文本已存储，不代表已创建 OpenSearch 索引。
- 已在隔离 PostgreSQL 与 Python gRPC 服务中通过 `go test -count=1 -v ./...`，覆盖 004→005 升级保留已有产物、正式文档派生产物落库及预览范围、Go-Python 契约。`go vet ./...` 与 Python 解析测试通过。未测试生产环境或 OpenSearch 检索，管理端依据独立仓库的现有类型和页面接入。
