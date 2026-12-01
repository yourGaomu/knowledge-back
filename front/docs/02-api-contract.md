# 02 接口契约（前端视角）

> 本文定义前端依赖的全部 REST 接口与数据类型。
> - §2 是**已实现**的 Go 开发接口（hybrid 模式使用），以 `back/internal/ingest/http.go` 为准。
> - §3–§4 是**目标契约**，部分接口已在 `real` 模式接通，范围见 §8。V1 权限规则见 [用户、空间与权限](../../doc/access-control.md)。
> - 类型代码块可直接复制到 `src/api/types/*.ts`（按注释中的文件名拆分）。

## 1. 通用约定

| 项 | 约定 |
|---|---|
| Base URL | 目标契约：`/api/v1`；现有开发接口：`/v1`（不同前缀，便于 hybrid 共存） |
| 简写 | `{S}` = `/api/v1/spaces/{space_id}`；`{KB}` = `{S}/knowledge-bases/{kb_id}` |
| 认证 | 浏览器：HttpOnly 会话 Cookie；写请求带 `X-CSRF-Token`。机器（MCP/管理 Token）：`Authorization: Bearer`，管理端不使用 |
| 内容类型 | JSON：`application/json; charset=utf-8`；上传：`multipart/form-data`，文件字段名 `file`，一次一个文件 |
| ID | UUID 字符串（空间/KB 在开发环境可能是 `dev-space` 这类 slug，前端一律当不透明字符串） |
| 时间 | RFC 3339 UTC，如 `2026-11-28T02:00:00Z`；元数据 date 类型为 `YYYY-MM-DD` |
| 分页 | 游标：请求 `?cursor=&page_size=`（默认 20，最大 100）；响应 `Page<T> = { items, next_cursor, total? }`；`next_cursor=null` 表示末页 |
| 排序 | `?sort=updated_at:desc`（字段:方向），各列表支持字段见接口表 |
| 幂等 | 创建批次、文本导入、URL 导入、上传可带 `Idempotency-Key`（UUID，前端生成；重试同一操作时复用） |
| 乐观并发 | 元数据：`expected_metadata_version`；Chunk：`expected_revision`；Schema：`expected_schema_version`；KB 设置：`expected_settings_version`。冲突返回 409 |
| 异步操作 | 返回 `202 Accepted` + 资源当前状态；前端轮询资源 |
| 错误体 | `{ "error": { "code": ErrorCode, "message": "中文可展示", "field_errors"?: {字段: 消息}, "details"?: {...}, "request_id"?: "..." } }` |
| 请求 ID | 响应头 `X-Request-Id`；错误提示中可复制 |

## 2. 现有后端开发接口（hybrid 模式）

### 2.1 接口清单（已实现）

后端特点：空间与知识库由环境变量固定（`KNOWLEDGE_SPACE_ID`、`KNOWLEDGE_BASE_ID`），路径中不含空间/KB；`/v1/**` 需 `Authorization: Bearer <KNOWLEDGE_TEST_TOKEN>`（由 Vite 代理注入，见 01 §4.3）；单请求超时 25s；POST 全局并发上传槽 4 个，满时 429。

| 方法 & 路径 | 请求 | 成功响应 | 主要错误 |
|---|---|---|---|
| `GET /healthz` | – | `200 {"status":"ok"}` | – |
| `POST /v1/documents` | multipart，字段 `file`（仅一个） | `202 LegacyVersion`，`Location: /v1/versions/{id}` | 400 非 multipart/字段名错/空文件/多文件；413 >16 MiB；415 扩展名不在 `md/txt/docx/xlsx/pdf`；429 上传槽满；401 |
| `POST /v1/documents/{document_id}/versions` | 同上 | `202 LegacyVersion`（同一文档新版本，`version` 自增） | 404 文档不存在；其余同上 |
| `GET /v1/versions?offset=N` | offset ≥0 | `200 LegacyVersion[]`（固定每页 50，按 `created_at desc, id`） | 400 分页参数 |
| `GET /v1/versions/{version_id}?after=ORDINAL` | after ≥0 | `200 { version: LegacyVersion, chunks: LegacyChunk[] }`；仅 `status=prepared` 时返回切片，每页 ≤50，按 ordinal 升序 | 404 |
| `POST /v1/versions/{version_id}/retry` | – | `202 {"status":"queued"}` | 409 非 failed 状态；404 |

错误体为 `{"error": "中文消息"}`（无 code）。

### 2.2 原样类型（`src/api/legacy/legacyTypes.ts`）

```ts
export type LegacyStatus = 'queued' | 'processing' | 'prepared' | 'failed';

export interface LegacyVersion {
  id: string;            // UUID
  document_id: string;   // UUID
  space_id: string;
  version: number;       // 版本号，从 1 开始
  filename: string;
  sha256: string;        // hex
  status: LegacyStatus;
  attempt: number;       // 从 1 开始，每次 retry +1
  error?: string;        // 失败原因（中文/英文原文）
  created_at: string;
}

export interface LegacySource {
  page?: number;     // PDF 页码
  heading?: string;  // 标题（DOCX/MD）
  line?: number;     // 行号（TXT/MD）
  sheet?: string;    // 工作表名（XLSX）
  row?: number;      // 行号（XLSX）
}

export interface LegacyChunk { ordinal: number; text: string; source: LegacySource }
```

### 2.3 映射规则（`legacyMappers.ts`，必须单测）

| 目标字段 | 来源 / 规则 |
|---|---|
| `VersionSummary.id/document_id/number/filename/sha256/attempt/created_at` | 同名或 `version → number` |
| `processing_status` | `queued→queued`，`processing→processing`，`prepared→completed`，`failed→failed` |
| `publish_state` | 一律 `pending`（现阶段未接 OpenSearch，未发布）。UI 文案对 `completed + pending` 显示“已切片，待接入检索” |
| `graph_status` | `disabled` |
| `error` | `error` 字符串 → `{ code: 'processing_failed', message: error }` |
| `size_bytes` / `chunk_count` / `created_by` | 不可得：`size_bytes: null`，`chunk_count: null`，`created_by: null` |
| `DocumentSummary` | 对版本列表按 `document_id` 分组：`latest_version` = 该组最新版本；`current_version` = null（无发布概念）；`title` = 最新版本 `filename`；`source_type='upload'`；`searchable=false`；`tags=[]` |
| `Chunk.id` | 合成 `${version_id}:${ordinal}` |
| `Chunk.locator` | `page→{kind:'pdf',page}`；`sheet→{kind:'sheet',sheet,row_start:row}`；`line→{kind:'text',line_start:line}`；`heading→heading_path:[heading]`；都没有→`{kind:'unknown'}`。`kind` 优先级：page > sheet > line > heading-only(`docx`) |
| `Chunk.status/revision/edited/index_sync` | `enabled` / `1` / `false` / 全部 `'n/a'` |
| 分页 | 文档列表：`offset` 每页 50 版本，`next_cursor = items.length===50 ? String(offset+50) : null`。切片：`next_cursor = chunks.length===50 ? String(lastOrdinal) : null` |
| 文档详情 | 无单文档接口：逐页拉 `/v1/versions`（最多 10 页）收集该 `document_id` 的全部版本；超过上限在页面提示“hybrid 模式下版本历史可能不完整” |

hybrid 能力（`hybridSystemApi.capabilities()` 返回）：

```ts
{
  upload: { max_file_bytes: 16 * 1024 * 1024, allowed_extensions: ['md','txt','docx','xlsx','pdf'], max_files_per_batch: 100, max_concurrent_uploads: 3 },
  text_import: { max_chars: 0 }, url_import: { enabled: false, max_bytes: 0 },
  metadata: { max_fields_per_kb: 0, max_attrs_per_doc: 0, max_value_length: 0, max_tags_per_doc: 0 },
  features: { /* true: */ upload: true, versions: true, retry: true,
              /* 其余全部 false：*/ text_import: false, url_import: false, reparse: false, withdraw: false, cancel: false,
              chunk_edit: false, chunk_toggle: false, ir_preview: false, pdf_preview: false, batches: false,
              metadata_schema: false, search: false, rerank: false, graph: false, /* 账号/空间类由 mock 提供：*/
              auth: true, spaces: true, members: true, kb_crud: true, mcp_tokens: true, byok: true, audit: true,
              platform_admin: true, password_reset: true, invite_email: false },
  mcp: { tools: MCP_TOOL_DEFS },
}
```

> hybrid 中账号/空间/成员/MCP/模型等由 MSW 模拟（数据不落后端），页面顶部显示一次性提示条：“Hybrid 模式：仅文档入库链路连接真实后端，其余数据为本地模拟。”

## 3. 目标接口清单

> 列中“FF”为需要的功能开关（`capabilities.features`），为 false 时前端隐藏/禁用入口。

### 3.1 认证与个人

| 方法 | 路径 | 请求 | 响应 | 说明 |
|---|---|---|---|---|
| POST | `/api/v1/auth/login` | `{ email, password }` | `200 Me` + Set-Cookie | 401 `invalid_credentials`；429 `rate_limited`（含 Retry-After） |
| POST | `/api/v1/auth/logout` | – | 204 | |
| GET | `/api/v1/auth/me` | – | `200 Me` | 401 未登录 |
| GET | `/api/v1/invitations/{token}` | – | `200 InvitationPublic` | 404/410 `invitation_invalid`，或 410 `invitation_reissue_required` |
| POST | `/api/v1/invitations/{token}/accept` | `{ display_name?, password? }`（新账号必填并验证受邀邮箱。已有账号需带匹配的已验证邮箱会话。） | `200 Me` | 409 `invitation_email_mismatch`。邀请失效沿用 GET 错误码。 |
| POST | `/api/v1/auth/password/forgot` | `{ email }` | 202（无论邮箱是否存在） | FF `password_reset` |
| POST | `/api/v1/auth/password/reset` | `{ token, password }` | 204 | 410 token 失效；422 密码策略 |
| PATCH | `/api/v1/me` | `{ display_name }` | `200 User` | |
| POST | `/api/v1/me/password` | `{ current_password, new_password }` | 204 | 403 `invalid_credentials` |
| GET | `/api/v1/me/api-tokens` | – | `ApiToken[]` | 个人管理 API Token |
| POST | `/api/v1/me/api-tokens` | `{ name, expires_in_days: number\|null }` | `201 ApiTokenSecret` | secret 仅此一次 |
| DELETE | `/api/v1/me/api-tokens/{id}` | – | 204 | 吊销 |

### 3.2 系统

| 方法 | 路径 | 响应 | 说明 |
|---|---|---|---|
| GET | `/api/v1/system/capabilities` | `Capabilities` | 登录及邀请页可读取公开能力；不返回实例内部配置 |

### 3.3 空间、成员、邀请

| 方法 | 路径 | 请求 | 响应 |
|---|---|---|---|
| GET | `{S}` | – | `Space` |
| PATCH | `{S}` | `{ name?, description? }` | `Space` |
| GET | `{S}/overview` | – | `SpaceOverview` |
| GET / PUT | `{S}/settings` | `SpaceSettings`（PUT 带 `expected_version`） | `SpaceSettings` |
| GET | `{S}/members?cursor=&q=&role=` | – | `Page<Member>` |
| PATCH | `{S}/members/{user_id}` | `{ role: MemberRole }` | `Member`（Owner 相关变更返回 409 `owner_transfer_required`） |
| DELETE | `{S}/members/{user_id}` | – | 204（移除 Owner 返回 409 `owner_transfer_required`） |
| POST | `{S}/ownership-transfer` | `{ target_user_id }` | `200 { owner: Member, previous_owner: Member }` |
| GET | `{S}/invitations?status=` | – | `Invitation[]` |
| POST | `{S}/invitations` | `{ emails: string[], role: MemberRole }` | `201 { results: InvitationCreateResult[] }` |
| POST | `{S}/invitations/{id}/resend` | – | `200 InvitationCreateResult`（待接受或过期） |
| DELETE | `{S}/invitations/{id}` | – | 204（吊销） |

普通成员管理入口按操作者、目标当前角色和拟授予角色共同授权。Owner 管理 Admin、Editor、Viewer。Admin 只管理 Editor、Viewer。转让仅由当前 Owner 发起，目标须为同空间有效成员。事务将原 Owner 转为 Admin，随后提升目标成员。待首位 Owner 接受时，空间业务接口返回 409 `space_pending_owner`。邀请重发重新校验操作者与目标角色，签发新邀请并使旧链接失效。

普通邀请每批 1–50 个邮箱。列表始终不含签发秘密，Admin 不读取 Admin 邀请。批量响应逐邮箱返回 `already_member`、`invitation_pending` 等错误码，不借邀请改变现有成员角色。重发生成新 ID，旧记录保留并显示为 `revoked`；已因签发人失权撤销的邀请，现任管理员应创建新邀请，而不是恢复旧记录。

### 3.4 知识库

| 方法 | 路径 | 请求 | 响应 | 说明 |
|---|---|---|---|---|
| GET | `{S}/knowledge-bases?q=&status=&cursor=&sort=` | – | `Page<KnowledgeBase>` | 只列出当前可访问的库。sort: `name`、`updated_at`、`documents` |
| GET | `{S}/knowledge-bases?view=management&q=&status=&cursor=&sort=` | – | `Page<KbManagementSummary>` | Owner/Admin 使用。返回管理字段与针对当前用户的有效权限；sort 仅支持 `name`、`updated_at`。 |
| POST | `{S}/knowledge-bases` | `KbCreateRequest` | `201 KnowledgeBase` | 409 `name_taken` |
| GET | `{KB}` | – | `KnowledgeBase` | 无内容访问权时返回 404。 |
| GET | `{KB}?view=management` | – | `KbManagementSummary` | Owner/Admin 使用，仅提供授权页所需的管理信息。 |
| PATCH | `{KB}` | `{ name?, description?, tags?, visibility? }` | `KbManagementSummary` | Owner/Admin 管理基础信息和可见性 |
| GET | `{KB}/access-grants` | – | `KbAccessGrant[]` | Owner/Admin 查询访问及独立下载名单 |
| PUT | `{KB}/access-grants/{user_id}` | `{ content_access, download_original, confirm_self_grant? }`（布尔值） | `KbAccessGrant` | 目标须为同空间有效成员。前两个字段必填，均为 false 时撤销该成员的两项显式授权。 |
| POST | `{KB}/archive`、`{KB}/unarchive` | – | `KnowledgeBase` | 需目标库内容访问权和 `kb.archive`。归档后只读且不参与 MCP。 |
| DELETE | `{KB}` | `{ confirm_name }`（body） | `202 KnowledgeBase(status=deleting)` | 需目标库内容访问权和 `kb.delete` |
| GET | `{KB}/settings` | – | `KbSettings` | |
| PUT | `{KB}/settings` | `KbSettings & { expected_settings_version }` | `KbSettingsUpdateResult` | 改 Embedding Profile 会触发 reindex |
| GET | `{KB}/reindex-jobs/{job_id}` | – | `ReindexJob` | |
| GET | `{KB}/metadata-fields` | – | `MetadataSchema` | |
| PUT | `{KB}/metadata-fields` | `{ fields: MetadataFieldInput[], expected_schema_version }` | `MetadataSchema` | 422 超限 |
| GET | `{KB}/tags?q=` | – | `{ tags: Array<{ name, count }> }` | 标签自动补全 |

默认可见性为 `space_members`。创建 `restricted` 库时同事务授予创建者内容访问权；更新可见性不隐式授予权限。显式自授须提交 `confirm_self_grant: true`，否则 409 `self_grant_confirmation_required`，成功记录 `kb.access.self_grant`。`content_access` 在受限库生效，`download_original` 仅为有内容访问权的 Viewer 增加下载权限。名单只返回已授予成员记录，不包含未授予成员；授权页通过 `{S}/members` 分页选择。普通库详情与内容接口始终验证内容访问权。管理视图与名单不包含文档统计、检索通道、发布序号或索引就绪状态。空间总览、跨库批次与审计响应也须过滤或脱敏引用的内容，如文档标题、文件名和失败详情。

### 3.5 文档、版本、切片、预览

> 已接通的 `real` 链路：单文件初版上传（`meta` 仅 `title`、`tags`）、同文档上传新版、同原件重解析、批量任务、紧急撤下及受控恢复、列表、文档详情、版本及尝试查询、失败或权限取消后的解析重试、切片详情、单切片修订/停用/恢复、历史与邻接、IR 与附件下载。IR `from` 取上页返回的 `next_from`，切片 `cursor` 是上一页最后序号。`completed` 仅表示解析切片完成。删除和 PDF 派生图片尚未接通。

> `real` 版本发布仅对已配置 OpenSearch 且启用 BM25、关闭向量的活动库执行。`latest_version` 是最新提交版本；`current_version` 是最后一次成功发布的版本，新版未发布时不变。旧版区间关闭、新版刷新并提交发布序号后，新版成为 `published` 并返回 `published_at`，旧版归为 `superseded`。撤下保留 `current_version` 指向最后生效版本供追溯，其 `publish_state` 变为 `withdrawn`，`searchable=false`。列表支持 `publish_state`、`withdrawn=true` 筛选；库与空间的已发布计数排除撤下文档。`searchable` 不是依赖健康探针。`hybrid` 开发契约不变。

> 真实换版一次只允许一个在途版本，撤下后不得换版、重解析或重试，状态冲突返回 `409 version_state_conflict`。上传新版使用新的原件；同原件重解析以当前生效版为来源，共享原件对象并生成独立版本及解析产物。当前版（无生效版时为最新版本）有人工正文或仍停用的切片时，未确认提交返回 `409 manual_changes_unacknowledged`，`error.details.documents` 为 `{ id, title, manual_changes: { edited_chunks, disabled_chunks } }[]`。确认后在分片清单传 `acknowledge: true`；重解析传 `acknowledge_manual_changes: true`（旧 multipart 入口为字符串 `"true"`），旧版修改保留，不继承到新版本。

> 新处理的正式文档可返回 IR `heading`、`code` 和 `paragraph`，表格暂按带定位的行文本预览。切片 `locator.block_range` 为覆盖的 IR 块序号闭区间，块内字符偏移保留在服务端；已有派生产物不补造此范围。Word 原件段落可通过现有 `locator.paragraph` 返回。单行或表头超限返回处理失败码 `chunk_limit`。

| 方法 | 路径 | 请求 | 响应 | FF / 说明 |
|---|---|---|---|---|
| GET | `{KB}/documents` | `DocumentListParams`（见类型） | `Page<DocumentSummary>` | sort: `updated_at`、`title`、`size_bytes` |
| POST | `{KB}/documents` | multipart：`file` + 可选 `meta`（JSON 字符串 `DocumentCreateMeta`）+ 可选 `batch_id` | `202 { document: DocumentSummary, version: VersionSummary }` | `upload`；409 `duplicate_document`（`details.existing_document_id`） |
| POST | `{KB}/upload-sessions` | `{filename, size_bytes, part_sha256, document_id?, acknowledge?, title?, tags?, batch_id?, batch_item?}` | `200 {id, parts, expires_at}` | 创建或恢复会话；`parts` 只含已确认的分片序号。 |
| PUT | `{KB}/upload-sessions/{id}/parts/{part}` | 二进制分片（`application/octet-stream`）；序号从 1 开始 | `204` | SHA-256 和大小都匹配后才保存。 |
| POST | `{KB}/upload-sessions/{id}/complete` | `{}` | `202 { document, version }` | 合并并流式校验原件后登记及入队；批次不可改写。 |
| POST | `{KB}/documents/text` | `{ title, format: 'markdown'\|'text', content, meta? }` | `202 { document, version }` | `text_import` |
| POST | `{KB}/documents/url` | `{ url, title?, meta?: { title?, tags? } }`，可选 `Idempotency-Key` UUID | `202 { document, version }` | 已接通正式后端，由具备知识库写权限的成员提交。 |
| GET | `{KB}/documents/{doc_id}` | – | `DocumentDetail` | |
| PATCH | `{KB}/documents/{doc_id}` | `DocumentPatch` | `DocumentDetail` | 409 `stale_metadata_version` |
| DELETE | `{KB}/documents/{doc_id}` | – | `202 DocumentSummary` | 逻辑删除，后台清理 |
| GET | `{KB}/documents/{doc_id}/versions` | – | `VersionSummary[]`（新→旧） | |
| POST | `{KB}/documents/{doc_id}/versions` | multipart：`file`、`acknowledge_manual_changes`（`"true"`） | `202 VersionSummary` | `versions`；当前版本有人工修改而未确认 → 409 `manual_changes_unacknowledged` |
| POST | `{KB}/documents/{doc_id}/reparse` | `{ acknowledge_manual_changes: boolean }`；可选 `Idempotency-Key` UUID | `202 VersionSummary` | `reparse`；同文档同键返回原登记版本；无生效版、已撤下或新版在途时 409 |
| POST | `{KB}/documents/{doc_id}/withdraw` | `{ reason }`（API：去首尾空白后 1–500 字） | `200 DocumentDetail` | `withdraw`；需具备该库内容权限的 Owner/Admin，且已有发布版本；重复请求返回原撤下记录 |
| POST | `{KB}/documents/{doc_id}/restore` | – | `202 DocumentDetail` | `restore`；有内容权限的 Owner/Admin 在 BM25 单通道活动库中提交；响应仍不可检索，`restore_state=pending`。成功沿用原版本；失权后为 `blocked`，同库相同哈希冲突返回 409 `duplicate_document` |
| GET | `{KB}/documents/{doc_id}/manual-changes?version_id=` | 可选版本 UUID，缺省先选生效版、否则最新版本 | `ManualChangeList` | 同文档清单按切片序号返回最多 200 项，超出置 `truncated=true` |
| GET | `{KB}/versions/{version_id}` | – | `VersionSummary` | |
| GET | `{KB}/versions/{version_id}/attempts` | – | `Attempt[]`（新→旧） | 处理时间线 |
| POST | `{KB}/versions/{version_id}/retry` | – | `202 VersionSummary` | `retry`；409 `version_state_conflict` |
| POST | `{KB}/versions/{version_id}/cancel` | – | `202 VersionSummary` | `cancel` |
| POST | `{KB}/versions/{version_id}/graph/retry` | – | `202 VersionSummary` | `graph` |
| GET | `{KB}/versions/{version_id}/chunks` | `?cursor=&page_size=&q=&status=enabled\|disabled&edited=true` | `Page<Chunk>` | |
| GET | `{KB}/versions/{version_id}/ir` | `?from=0&limit=200` | `IrPage` | `ir_preview` + `doc.view`。检查目标版本及 KB。 |
| GET | `{KB}/versions/{version_id}/preview/pdf` | – | `PdfPreview` | `pdf_preview` + `doc.view`。缺少派生产物时回退 IR。 |
| GET | `{KB}/versions/{version_id}/preview/pdf/pages/{page}` | `page` 从 1 起 | 派生页图片流 | `pdf_preview` + `doc.view`。按请求授权。 |
| GET | `{KB}/versions/{version_id}/original` | – | Go 流式返回原件，`Content-Disposition: attachment` | `doc.download` + 当前内容访问权。每次请求校验。 |
| GET | `{KB}/chunks/{chunk_id}` | – | `Chunk` | |
| PATCH | `{KB}/chunks/{chunk_id}` | `{ text, reason?, expected_revision }` | `Chunk` | `chunk_edit`；409 `stale_chunk_revision`；422 只读版本 |
| POST | `{KB}/chunks/{chunk_id}/disable` | `{ reason_code, reason? }` | `Chunk` | `chunk_toggle` |
| POST | `{KB}/chunks/{chunk_id}/enable` | – | `Chunk` | |
| GET | `{KB}/chunks/{chunk_id}/revisions` | – | `ChunkRevision[]` | 最近 200 条人工操作和原始正文，按修订号降序 |
| GET | `{KB}/chunks/{chunk_id}/context?before=2&after=2` | before/after 1–5 | `ChunkContext` | 同一生效版本的启用切片；目标不可用返回 `422 read_only_version` |

`PATCH` 正文不得为空，最多 4,000 个 Unicode 字符；备注最多 500 字符。`expected_revision` 要与当前值相同，冲突不覆盖已保存的修改。真实写操作要求目标库内容写权限和 `editable=true`；历史版本、已撤下版本和发布中被冻结的切片只读。原件、IR 和来源定位不因人工操作改变。停用写入后立即排除检索和邻接；已发布切片的 BM25 更新异步等待刷新，期间不以旧匹配返回新正文。`index_sync.bm25` 可为 `pending`、`synced` 或 `n/a`；向量、图谱为 `n/a`。

**正式 URL 导入。** Go 在请求内完成抓取和快照保存，成功后返回 `202` 及首版。后续解析使用尝试创建时选定的 gRPC 或 OpenSandbox 策略。静态网页正文存为 Markdown 快照，PDF、DOCX、XLSX、Markdown 和 TXT 直链接入现有文件解析。重新解析使用已存快照。

- 允许公开 HTTP/HTTPS 标准端口，地址最多 2048 字节。抓取预算 40 秒，最多 3 次逐跳校验的重定向，只读取单一页面或文件。`url_import.max_html_bytes` 默认 4 MiB，可配 1–16 MiB；`url_import.max_bytes` 指文件直链上限，默认 64 MiB，可配 1–128 MiB。
- `source_type` 返回 `url`，`source_url` 保存提交地址的协议、主机和路径。查询参数只用在本次抓取中，保留到文档中的来源链接可能需要单独打开原地址。
- 相同知识库、创建人和操作键再次提交相同参数，返回已登记文档与原首版。使用相同键提交不同参数返回 409 `idempotency_conflict`。相同内容再次创建时沿用知识库内原件哈希去重，返回 409 `duplicate_document`。

#### 本地文件分片上传

- 正式管理端按 `upload.resumable`、`upload.part_bytes` 和 `upload.parallel_parts` 使用分片。默认原件限额 64 MiB（服务端配置 `KNOWLEDGE_MAX_FILE_MIB`，允许 1–128），分片 8 MiB，每文件最多 3 片并行；不需要让反向代理接收整份大文件。原单请求表单路由仍限 16 MiB 或更低的部署限额。
- 会话按发起账号、空间、知识库、文件清单及登记参数隔离，有效期 24 小时。重选同一文件并使用相同登记参数可恢复；同会话重复完成返回同一登记结果，不另建文档或 Attempt。每次请求重新校验写权限，上传完成前不会创建文档。
- 缺片返回 `409 upload_parts_missing`，分片不匹配返回 `422 upload_part_invalid`，过期返回 `410 upload_session_expired`，并发繁忙返回 `429 rate_limited`。原件超过范围返回 `413 file_too_large`。解析仍有独立的时间、页数、解包大小与 IR 预算。

### 3.6 批次

| 方法 | 路径 | 请求 | 响应 |
|---|---|---|---|
| POST | `{KB}/batches` | `BatchCreateRequest` | `201 Batch` |
| GET | `{KB}/batches?status=&type=&cursor=` | – | `Page<Batch>` |
| GET | `{KB}/batches/{batch_id}` | – | `Batch` |
| GET | `{KB}/batches/{batch_id}/items?status=&cursor=` | – | `Page<BatchItem>` |
| POST | `{KB}/batches/{batch_id}/retry-failed` | – | `202 Batch`（新批次，`parent_batch_id` 指向原批次） |
| POST | `{KB}/batches/{batch_id}/close` | – | `Batch`（上传批次全部文件提交完毕后调用） |

上传批次流程：`POST batches {type:'upload', total, meta?}` → 每份文件以 `batch_id` 及从 1 起的 `batch_item` 开启或恢复会话 → 文件全部受理或主动结束后 `POST batches/{id}/close`。同库重复文件返回 409 并登记 `skipped_duplicate`。单批最多 20 项；已满或关闭后不接收新文件。失败时保留原批次可续传；同一标签页刷新后应重新选择原批全量文件并沿用原标签。主动关闭不等解析，也不为未受理的文件创建解析任务；`counts.unsubmitted` 汇总差额。

批次、明细及文档都按当前空间和知识库授权；有内容读权限可查看，活动库内 Owner/Admin/Editor 才能创建和重试，只有上传批次创建者可上传到该批次或关闭它。真实入口支持标题、标签，不接受未实现的自定义字段。创建批次、批次内上传可带 UUID 幂等键；参数变更后复用同一键返回 `409 idempotency_conflict`。批量重解析和指定版本重试整批受理或整批回滚。

`type='reparse'` 未提交 `acknowledge_manual_changes: true` 且有文档需要确认时，返回 §3.5 的 `409` 和整批受影响文档摘要，不创建批次或入队；确认后重新提交。

`retry-failed` 只接受已关闭且处理完毕的批次；新批次绑定仍可重试的失败项，不包含已单独重试、被替换、源文档已撤下或重复跳过的项。无符合条件的项返回 `409 no_retryable_items`；并发或重复提交返回同一直接子批次。失败的子批次可以继续创建下一层重试。批次“解析成功”独立于索引发布；切换生效版本仍由发布状态决定。

### 3.7 检索调试

| 方法 | 路径 | 请求 | 响应 |
|---|---|---|---|
| POST | `{S}/search` | `SearchRequest` | `SearchResponse` |

FF `search`。下面是当前 `real` 已实现范围；多通道、Rerank 和过滤仍是目标契约。

- 同源、会话 Cookie、CSRF。显式选 1–20 个当前空间的可读活动库。`channels` 只接受 `bm25=true`，向量与图谱必须关闭，`rerank` 只接受 `off`；`filters` 可省略或为空对象。不支持的参数返回 `422 validation_failed`。
- `query` 首尾去空后最多 1000 字符，`top_k` 为 1–50，每个命中最多 1200 字符并标记 `truncated`。`highlights` 暂为空数组；`score.fused` 为 BM25 原始分。仅 `debug=true` 返回诊断；诊断排名只包含已复核的候选。请求服务端总期限 10 秒。
- 无权或跨空间的库返回 `404 not_found`；可读但不支持 BM25 检索的库返回 `409 search_scope_unavailable`；发布序号或撤下版本集合变化自动重查一次，再冲突返回 `409 search_snapshot_changed`；依赖异常、目标不匹配或待排除撤下版本超过 2,000 条返回 `503 search_unavailable`，并发上限返回 `429 rate_limited`。

### 3.8 图谱

| 方法 | 路径 | 请求 | 响应 |
|---|---|---|---|
| GET | `{KB}/graph/stats` | – | `GraphStats` |
| GET | `{KB}/graph/entities?q=&type=&hub=&cursor=&sort=degree:desc` | – | `Page<Entity>` |
| GET | `{KB}/graph/entities/{entity_id}` | – | `EntityDetail` |
| GET | `{KB}/graph/entities/{entity_id}/relations?cursor=` | – | `Page<Relation>` |
| GET | `{KB}/graph/relations?q=&type=&cursor=` | – | `Page<Relation>` |
| GET | `{KB}/graph/relations/{relation_id}` | – | `RelationDetail` |
| GET | `{KB}/documents/{doc_id}/graph` | – | `DocumentGraph` |
| GET | `{KB}/graph/entity-types` | – | `{ types: Array<{ name, count }> }` |

### 3.9 MCP Token

| 方法 | 路径 | 请求 | 响应 |
|---|---|---|---|
| GET | `{S}/mcp-tokens` | – | `McpToken[]` |
| POST | `{S}/mcp-tokens` | `McpTokenCreateRequest` | `201 McpTokenSecret` |
| PATCH | `{S}/mcp-tokens/{id}` | `McpTokenUpdateRequest` | `McpToken`（422 KB 不属于本空间） |
| POST | `{S}/mcp-tokens/{id}/rotate` | – | `McpTokenSecret`（旧 secret 立即失效） |
| POST | `{S}/mcp-tokens/{id}/revoke` | – | `McpToken` |
| GET | `{S}/mcp-tokens/{id}/usage?window=24h\|7d` | – | `McpUsage` |

这些是会话管理接口。普通成员有可读库时可签发，只查看和管理自己的 Token。Owner/Admin 可查看本空间其他 Token 的管理信息并撤销，编辑和轮换由凭证本人执行。`selected` 是默认模式，显式选库须为当前可读的同空间库。`all` 指签发人当次调用时可读的本空间库。签发、改范围、轮换和调用均复查授权。MCP `read_source` 返回只读溯源内容。完整原件走独立下载接口。

### 3.10 模型与凭证（空间级 BYOK）

| 方法 | 路径 | 请求 | 响应 |
|---|---|---|---|
| GET | `{S}/model-endpoints` | – | `SpaceEndpointView[]`（平台批准给本空间的端点） |
| GET | `{S}/egress-policy` | – | `EgressPolicy` |
| PUT | `{S}/egress-policy` | `EgressPolicyUpdate` | `EgressPolicy` |
| GET | `{S}/credentials` | – | `Credential[]`（含本空间 + 已授权共享凭证） |
| POST | `{S}/credentials` | `{ endpoint_id, name, api_key, verify: boolean }` | `201 Credential` |
| POST | `{S}/credentials/{id}/verify` | – | `CredentialVerifyResult` |
| POST | `{S}/credentials/{id}/rotate` | `{ api_key, verify: boolean }` | `Credential` |
| DELETE | `{S}/credentials/{id}` | – | `Credential(status=revoked)`；409 `credential_in_use`（`details.bindings`） |

### 3.11 审计

| 方法 | 路径 | 请求 | 响应 |
|---|---|---|---|
| GET | `{S}/audit-logs` | `AuditQuery` | `Page<AuditLog>` |
| GET | `/api/v1/admin/audit-logs` | `AuditQuery & { space_id? }` | `Page<AuditLog>` |
| GET | `/api/v1/audit-actions` | – | `AuditActionDef[]`（动作字典，用于筛选和中文展示） |

### 3.12 平台管理（需 platform_admin）

| 方法 | 路径 | 请求 | 响应 |
|---|---|---|---|
| GET | `/api/v1/admin/spaces?q=&cursor=` | – | `Page<AdminSpace>` |
| POST | `/api/v1/admin/spaces` | `{ name, description?, owner_email }` | `201 { space: AdminSpace, owner_invitation: InvitationCreateResult }`（`pending_owner`） |
| PATCH | `/api/v1/admin/spaces/{id}` | `{ name?, description?, status?: 'active'\|'archived' }` | `AdminSpace`（手动激活仅用于恢复归档空间，恢复须有有效 Owner） |
| POST | `/api/v1/admin/spaces/{id}/owner-invitation` | `{ owner_email }` | `201 InvitationCreateResult`（仅 `pending_owner`，撤销旧邀请） |
| GET | `/api/v1/admin/users?q=&status=&cursor=` | – | `Page<AdminUser>` |
| PATCH | `/api/v1/admin/users/{id}` | `{ status?: 'active'\|'disabled', platform_role?: PlatformRole }` | `AdminUser`（409 `last_platform_admin` 或 `owner_transfer_required`，后者含 `details.spaces: Array<{ space_id, space_name }>`） |
| GET | `/api/v1/admin/model-endpoints` | – | `ModelEndpoint[]` |
| POST | `/api/v1/admin/model-endpoints` | `ModelEndpointInput` | `201 ModelEndpoint` |
| PATCH | `/api/v1/admin/model-endpoints/{id}` | `Partial<ModelEndpointInput>`（改 `base_url` → 生成新 version） | `ModelEndpoint` |
| POST | `/api/v1/admin/model-endpoints/{id}/test` | `{ credential_id? }` | `CredentialVerifyResult` |
| GET | `/api/v1/admin/health` | – | `HealthReport` |
| GET | `/api/v1/admin/runtime-config` | – | `RuntimeConfig`（仅返回限额、开关和资源摘要，不返回任何凭证） |
| GET | `/api/v1/admin/parser` | – | `ParserSettings`（只返回当前模式、配置版本和脱敏可用状态） |
| PUT | `/api/v1/admin/parser` | `{ strategy_id, expected_version }` | `ParserSettings`；版本过期返回 409 |
| POST | `/api/v1/admin/parser/test` | `{ strategy_id }` | `{ ok, strategy_id }`，使用合成文档检查解析链路 |

## 4. TypeScript 类型

```ts
// ===== src/api/types/common.ts =====
export type ID = string;
export type ISODateTime = string;   // RFC 3339
export type ISODate = string;       // YYYY-MM-DD

export interface Page<T> { items: T[]; next_cursor: string | null; total?: number }
export interface CursorParams { cursor?: string; page_size?: number; sort?: string }
export interface UserRef { id: ID; display_name: string; email?: string }

export interface ApiErrorBody {
  error: {
    code: ErrorCode;
    message: string;
    field_errors?: Record<string, string>;
    details?: Record<string, unknown>;
    request_id?: string;
  };
}

export type ErrorCode =
  // 通用
  | 'unauthenticated' | 'forbidden' | 'not_found' | 'validation_failed' | 'conflict' | 'rate_limited'
  | 'payload_too_large' | 'unsupported_media_type' | 'feature_unavailable' | 'internal'
  // 认证
  | 'invalid_credentials' | 'invitation_invalid' | 'invitation_reissue_required' | 'invitation_email_mismatch' | 'password_policy'
  // 成员
  | 'owner_transfer_required' | 'space_pending_owner' | 'last_platform_admin'
  // 知识库/文档
  | 'name_taken' | 'duplicate_document' | 'version_state_conflict' | 'stale_metadata_version'
  | 'batch_state_conflict' | 'no_retryable_items' | 'idempotency_conflict'
  | 'stale_chunk_revision' | 'stale_schema_version' | 'stale_settings_version' | 'manual_changes_unacknowledged'
  | 'read_only_version' | 'kb_archived' | 'upload_slots_busy' | 'url_blocked' | 'url_fetch_failed' | 'url_empty_content' | 'url_html_too_large' | 'processing_failed'
  | 'metadata_limit_exceeded'
  // 模型/外发
  | 'egress_not_authorized' | 'endpoint_not_approved' | 'credential_invalid' | 'credential_in_use' | 'budget_exceeded'
  // 客户端自生成
  | 'network_error' | 'timeout' | 'aborted';

// ===== src/api/types/auth.ts =====
export type PlatformRole = 'platform_admin' | 'none';
export type SpaceRole = 'owner' | 'admin' | 'editor' | 'viewer';
export type MemberRole = Exclude<SpaceRole, 'owner'>;
export type Permission = /* 见 01 §10.1 完整列表 */
  | 'space.view' | 'space.update' | 'space.transfer_ownership' | 'member.view' | 'member.manage'
  | 'kb.view' | 'kb.create' | 'kb.update_settings' | 'kb.archive' | 'kb.delete' | 'kb.access.manage' | 'schema.manage'
  | 'doc.view' | 'doc.download' | 'doc.create' | 'doc.new_version' | 'doc.reparse' | 'doc.retry' | 'doc.cancel'
  | 'doc.edit_metadata' | 'doc.withdraw' | 'doc.restore' | 'doc.delete'
  | 'chunk.edit' | 'chunk.toggle' | 'batch.view' | 'batch.manage' | 'search.debug' | 'graph.view' | 'graph.retry'
  | 'mcp.view' | 'mcp.issue' | 'mcp.manage' | 'model.view' | 'model.manage' | 'audit.view';

export interface User {
  id: ID; email: string; display_name: string;
  status: 'active' | 'disabled' | 'invited';
  platform_role: PlatformRole;
  created_at: ISODateTime; last_login_at?: ISODateTime | null;
}
export interface SpaceSummary { id: ID; name: string; description?: string; status: 'pending_owner' | 'active' | 'archived' }
export interface Membership { space: SpaceSummary; role: SpaceRole; permissions: Permission[] }
export interface Me { user: User; memberships: Membership[]; csrf_token?: string }

export interface InvitationPublic {
  email: string; space_name: string; role: SpaceRole; inviter_name: string;
  expires_at: ISODateTime; account_exists: boolean;
}

export interface ApiToken { id: ID; name: string; prefix: string; created_at: ISODateTime; expires_at: ISODateTime | null; last_used_at?: ISODateTime | null; status: 'active' | 'revoked' | 'expired' }
export interface ApiTokenSecret { token: ApiToken; secret: string }

// ===== src/api/types/system.ts =====
export type FeatureFlag =
  | 'auth' | 'spaces' | 'members' | 'kb_crud' | 'upload' | 'text_import' | 'url_import' | 'versions' | 'reparse'
  | 'withdraw' | 'restore' | 'retry' | 'cancel' | 'chunk_edit' | 'chunk_toggle' | 'ir_preview' | 'pdf_preview' | 'batches'
  | 'metadata_schema' | 'search' | 'rerank' | 'graph' | 'mcp_tokens' | 'byok' | 'audit' | 'platform_admin'
  | 'password_reset' | 'invite_email';

export interface McpToolDef { name: McpTool; title: string; description: string; requires_graph?: boolean }

export interface Capabilities {
  upload: { max_file_bytes: number; allowed_extensions: string[]; max_files_per_batch: number; max_concurrent_uploads: number };
  text_import: { max_chars: number };
  url_import: { enabled: boolean; max_bytes: number; max_url_length?: number };
  metadata: { max_fields_per_kb: number; max_attrs_per_doc: number; max_value_length: number; max_tags_per_doc: number };
  invitation: { expires_in_hours: number };
  password_policy: { min_length: number; require_classes: number };   // require_classes: 需包含的字符类别数(大写/小写/数字/符号)
  features: Record<FeatureFlag, boolean>;
  mcp: { tools: McpToolDef[]; endpoint_url: string; max_rate_limit_per_minute: number; max_response_tokens: number };
}

// ===== src/api/types/space.ts =====
export interface Space extends SpaceSummary { created_at: ISODateTime; updated_at: ISODateTime }
export interface SpaceOverview {
  kb_count: number; document_count: number; published_document_count: number;
  processing_count: number; failed_count: number; withdrawn_count: number;
  chunk_count: number; storage_bytes: number;
  recent_batches: Batch[];                                  // 最多 5
  recent_failures: Array<{ kb_id: ID; kb_name: string; document_id: ID; title: string; version_id: ID; error: { code: string; message: string }; at: ISODateTime }>; // 最多 10
  mcp: { active_tokens: number; calls_24h: number; denied_24h: number };
  egress: { external_enabled: boolean };
}
export interface SpaceSettings {
  version: number;
  graph_budget: { tokens_per_day: number; calls_per_minute: number; concurrency: number };
}

// ===== src/api/types/member.ts =====
export interface Member { user: UserRef & { email: string }; role: SpaceRole; joined_at: ISODateTime; last_active_at?: ISODateTime | null }
export interface Invitation {
  id: ID; email: string; role: SpaceRole;
  status: 'pending' | 'accepted' | 'revoked' | 'expired';
  invited_by: UserRef; created_at: ISODateTime; expires_at: ISODateTime;
}
export interface InvitationCreateResult {
  email: string; ok: boolean;
  invitation?: Invitation;
  invite_url?: string;          // 仅当未配置邮件(invite_email=false)时返回，展示一次
  error?: { code: ErrorCode; message: string };
}

// ===== src/api/types/kb.ts =====
export interface KbChannels { bm25: boolean; vector: boolean; graph: boolean }
export interface KbStats {
  documents: number; published_documents: number; processing: number; failed: number; withdrawn: number;
  chunks: number; storage_bytes: number; graph_entities?: number; graph_relations?: number;
}
export type KbVisibility = 'space_members' | 'restricted';
export interface KbManagementSummary {
  id: ID; space_id: ID; name: string; description: string; tags: string[];
  status: 'active' | 'archived' | 'deleting'; visibility: KbVisibility;
  access: { can_read_content: boolean; can_download: boolean; can_manage: boolean; granted_explicitly: boolean };
  created_by: UserRef;
  created_at: ISODateTime; updated_at: ISODateTime;
}
export interface KbAccessGrant {
  user: UserRef; role: SpaceRole;
  content_access: boolean; download_original: boolean;
  granted_by?: UserRef | null; granted_at?: ISODateTime | null;
}
export interface KnowledgeBase extends KbManagementSummary {
  channels: KbChannels;
  readiness: { embedding_profile_configured: boolean; graph_extractor_configured: boolean; reindexing: boolean };
  stats: KbStats;
  published_seq: number;
}
export interface KbCreateRequest { name: string; description?: string; tags?: string[]; visibility?: KbVisibility; channels?: Partial<KbChannels> }

export type DistanceMetric = 'cosine' | 'l2' | 'inner_product';
export interface EmbeddingProfileBinding {
  endpoint_id: ID; endpoint_version: number; credential_id: ID;
  model_id: string; model_version?: string;
  dimension: number; distance: DistanceMetric; normalize: boolean;
  preprocess_version: string;      // 只读，后端给出
  fingerprint?: string;            // 只读：完整向量空间 Profile 摘要
}
export interface KbSettings {
  version: number;
  channels: KbChannels;
  parsing: { ocr_enabled: boolean; ocr_languages: string[]; vlm_enabled: boolean; vlm?: ModelBinding | null };
  chunking: { max_chars: number; overlap_chars: number; prepend_heading_path: boolean; keep_table_rows: true };
  embedding: EmbeddingProfileBinding | null;
  rerank: { enabled: boolean; binding: ModelBinding | null; candidate_limit: number; max_chars_per_candidate: number; timeout_ms: number };
  graph: { enabled: boolean; extractor: 'llm' | 'rule'; binding: ModelBinding | null; entity_types: string[] };
  retrieval_defaults: { top_k: number; bm25_candidates: number; vector_candidates: number; rrf_k: number; graph_max_seeds: number; graph_max_degree: number };
  analyzer_profile: { id: string; label: string };   // 只读
}
export interface ModelBinding { endpoint_id: ID; endpoint_version: number; credential_id: ID; model_id: string }
export interface KbSettingsUpdateResult { settings: KbSettings; reindex_job?: ReindexJob | null; warnings: string[] }
export interface ReindexJob {
  id: ID; kb_id: ID; status: 'running' | 'completed' | 'failed' | 'cancelled';
  reason: 'embedding_profile_changed' | 'analyzer_changed';
  progress: { total_chunks: number; done_chunks: number };
  started_at: ISODateTime; finished_at?: ISODateTime | null; error?: { code: string; message: string } | null;
}

// ===== src/api/types/metadata.ts =====
export type MetadataFieldType = 'keyword' | 'number' | 'date' | 'boolean';
export interface MetadataField {
  key: string;            // ^[a-z][a-z0-9_]{0,39}$，创建后不可改
  label: string;          // ≤ 50
  type: MetadataFieldType;
  required: boolean;
  filterable: boolean;    // 是否投影到检索索引用于过滤
  description?: string;
  enum_values?: string[]; // 仅 keyword，可选；≤ 50 个
  created_at: ISODateTime;
}
export type MetadataFieldInput = Omit<MetadataField, 'created_at'>;
export interface MetadataSchema { version: number; fields: MetadataField[]; builtin: BuiltinMetadataDef[] }
export interface BuiltinMetadataDef { key: 'doc_type' | 'source' | 'created_date' | 'effective_date'; label: string; type: MetadataFieldType }
export type MetadataValue = string | number | boolean | null;
export interface MetadataFilter {
  key: string;
  op: 'eq' | 'in' | 'range' | 'exists';
  value?: MetadataValue | MetadataValue[];
  gte?: number | ISODate; lte?: number | ISODate;
}

// ===== src/api/types/document.ts =====
export type SourceType = 'upload' | 'text' | 'url';
export type ProcessingStatus = 'queued' | 'processing' | 'indexing' | 'completed' | 'failed' | 'cancelled';
export type PublishState = 'pending' | 'publishing' | 'published' | 'superseded' | 'withdrawn' | 'discarded';
export type GraphStatus = 'disabled' | 'pending' | 'running' | 'ready' | 'failed' | 'budget_exceeded';
export type SyncState = 'synced' | 'pending' | 'failed';
export type FileFormat = 'pdf' | 'doc' | 'docx' | 'xls' | 'xlsx' | 'ppt' | 'pptx' | 'md' | 'txt' | 'html';

export interface ErrorInfo { code: string; message: string }

export interface VersionSummary {
  id: ID; document_id: ID; number: number;
  filename: string; format: FileFormat | null; sha256: string; size_bytes: number | null;
  processing_status: ProcessingStatus;
  publish_state: PublishState;
  graph_status: GraphStatus;
  attempt: number;
  current_stage?: StageName | null;       // 处理中时的当前阶段
  progress?: { done: number; total: number } | null;
  error?: ErrorInfo | null;
  chunk_count: number | null;
  manual_changes?: { edited_chunks: number; disabled_chunks: number } | null;
  created_by: UserRef | null;
  created_at: ISODateTime;
  published_at?: ISODateTime | null;
}

export interface DocumentSummary {
  id: ID; kb_id: ID; title: string;
  source_type: SourceType; source_url?: string | null;
  tags: string[];
  current_version: VersionSummary | null;   // 最后生效版本，撤下时仍保留
  latest_version: VersionSummary;           // 最新提交版本（可能仍在处理/待发布）
  searchable: boolean;
  withdrawn: { at: ISODateTime; by: UserRef; reason: string } | null;
  restore_state?: 'pending' | 'blocked';    // 已撤下文档的恢复任务，完成后省略并清除 withdrawn
  metadata_sync: SyncState;
  created_by: UserRef | null; created_at: ISODateTime; updated_at: ISODateTime;
}

export interface DocumentDetail extends DocumentSummary {
  builtin: { doc_type?: string | null; source?: string | null; created_date?: ISODate | null; effective_date?: ISODate | null };
  metadata: Record<string, MetadataValue>;
  metadata_version: number;
  duplicate_of?: ID | null;
}

export interface DocumentListParams extends CursorParams {
  q?: string;                         // 标题/文件名
  processing_status?: ProcessingStatus[];
  publish_state?: PublishState[];
  graph_status?: GraphStatus[];
  source_type?: SourceType[];
  format?: FileFormat[];
  tags?: string[];                    // 任一匹配
  metadata?: string;                  // JSON.stringify(MetadataFilter[])，URL 编码
  updated_from?: ISODateTime; updated_to?: ISODateTime;
  withdrawn?: boolean;
}

export interface DocumentCreateMeta {
  title?: string; tags?: string[];
  builtin?: DocumentDetail['builtin'];
  metadata?: Record<string, MetadataValue>;
}
export interface DocumentPatch {
  title?: string; tags?: string[];
  builtin?: DocumentDetail['builtin'];
  metadata?: Record<string, MetadataValue>;
  expected_metadata_version: number;
}

export interface ManualChangeList {
  version_id: ID; version_number: number;
  items: Array<{
    chunk_id: ID; ordinal: number; kind: 'edited' | 'disabled';
    heading_path: string[]; excerpt: string;          // 当前文本前 120 字
    revision?: number; reason?: string; by: UserRef; at: ISODateTime;
  }>;
}

export type StageName = 'fetch' | 'store' | 'parse' | 'ocr' | 'chunk' | 'embed' | 'index_bm25' | 'index_vector' | 'publish' | 'graph_extract';
export type StageStatus = 'pending' | 'running' | 'succeeded' | 'failed' | 'skipped' | 'cancelled';
export interface Stage {
  name: StageName; status: StageStatus;
  started_at?: ISODateTime | null; finished_at?: ISODateTime | null;
  counts?: Partial<Record<'pages' | 'blocks' | 'chunks' | 'embedded' | 'reused_vectors' | 'indexed' | 'entities' | 'relations' | 'bytes', number>>;
  error?: ErrorInfo | null;
}
export interface Attempt {
  id: ID; version_id: ID; number: number;
  status: ProcessingStatus;
  trigger: 'upload' | 'retry' | 'restore' | 'reparse' | 'new_version' | 'batch' | 'reindex';
  queue: 'light' | 'heavy';
  triggered_by: UserRef | null;
  started_at?: ISODateTime | null; finished_at?: ISODateTime | null;
  stages: Stage[];
  stale: boolean;     // 已被更新的 Attempt 取代（其结果不会生效）
}

// ===== src/api/types/chunk.ts =====
export interface Locator {
  kind: 'pdf' | 'sheet' | 'slide' | 'docx' | 'text' | 'html' | 'unknown';
  page?: number;                                   // pdf，1 起
  bbox?: [number, number, number, number];         // pdf，可选，PDF 坐标(x0,y0,x1,y1)，原点左下
  sheet?: string; row_start?: number; row_end?: number;   // sheet
  slide?: number;                                  // slide
  heading_path?: string[];                         // docx/html/md/text
  paragraph?: number;                              // docx 段落序号
  line_start?: number; line_end?: number;          // text/md
  block_range?: [number, number];                  // 对应 IR 块 ordinal 闭区间，用于预览高亮
}
export type IndexSync = SyncState | 'n/a';
export interface Chunk {
  id: ID; version_id: ID; document_id: ID; ordinal: number;
  text: string; char_count: number;
  heading_path: string[];
  locator: Locator;
  status: 'enabled' | 'disabled';
  disabled?: { reason_code: DisableReason; reason?: string; by: UserRef; at: ISODateTime } | null;
  revision: number;              // 原始解析为 1
  edited: boolean;
  index_sync: { bm25: IndexSync; vector: IndexSync; graph: IndexSync };
  editable: boolean;             // 后端判断：仅当前生效版本或最新待发布版本可编辑
  updated_at: ISODateTime; updated_by?: UserRef | null;
}
export type DisableReason = 'header_footer' | 'disclaimer' | 'ocr_noise' | 'duplicate' | 'other';
export interface ChunkRevision {
  revision: number; kind: 'original' | 'edit' | 'disable' | 'enable';
  text?: string;                 // original/edit 时有
  reason?: string; by: UserRef | null; at: ISODateTime;
}
export interface ChunkContext { target: Chunk; before: Chunk[]; after: Chunk[]; truncated: boolean }

// ===== src/api/types/preview.ts =====
export interface PdfPreview { version_id: ID; page_count: number }
export type IrBlock =
  | { ordinal: number; type: 'heading'; level: number; text: string; path: string[]; locator?: Locator }
  | { ordinal: number; type: 'paragraph'; text: string; locator?: Locator }
  | { ordinal: number; type: 'table'; headers: string[]; rows: string[][]; caption?: string; locator?: Locator }
  | { ordinal: number; type: 'code'; language?: string; text: string; locator?: Locator }
  | { ordinal: number; type: 'image'; alt?: string; ocr_text?: string; image_url?: string; locator?: Locator };
export interface IrPage {
  version_id: ID; format: FileFormat;
  location_precision: 'page' | 'sheet_row' | 'slide' | 'heading' | 'line' | 'none';
  blocks: IrBlock[]; next_from: number | null;
  sheets?: string[];      // xlsx：全部工作表名
}

// ===== src/api/types/batch.ts =====
export type BatchType = 'upload' | 'reparse' | 'retry_failed';
export type BatchStatus = 'open' | 'running' | 'completed' | 'completed_with_errors' | 'cancelled';
export interface Batch {
  id: ID; kb_id: ID; type: BatchType; status: BatchStatus;
  parent_batch_id?: ID | null;
  counts: { total: number; pending: number; running: number; succeeded: number; failed: number; skipped: number;
    unsubmitted?: number; retryable?: number };
  created_by: UserRef; created_at: ISODateTime; finished_at?: ISODateTime | null;
}
export type BatchItemStatus = 'pending' | 'queued' | 'processing' | 'succeeded' | 'failed' | 'skipped_duplicate' | 'cancelled';
export interface BatchItem {
  id: ID; batch_id: ID; filename: string;
  document_id?: ID | null; version_id?: ID | null;
  status: BatchItemStatus; error?: ErrorInfo | null; updated_at: ISODateTime;
}
export type BatchCreateRequest =
  | { type: 'upload'; total: number; meta?: DocumentCreateMeta }
  | { type: 'reparse'; document_ids: ID[]; acknowledge_manual_changes: boolean }
  | { type: 'retry_failed'; version_ids: ID[] };

// ===== src/api/types/search.ts =====
export type SearchChannel = 'bm25' | 'vector' | 'graph';
export interface SearchRequest {
  kb_ids: ID[];                         // 必须属于本空间；1–20 个
  query: string;                        // 1–1000 字符
  top_k: number;                        // 1–50
  channels: Record<SearchChannel, boolean>;
  rerank: 'auto' | 'off';               // auto = 按 KB 配置启用
  filters?: { tags_any?: string[]; doc_types?: string[]; metadata?: MetadataFilter[] };
  debug: boolean;
}
export interface SearchHit {
  rank: number;
  chunk_id: ID; document_id: ID; version_id: ID; kb_id: ID;
  document_title: string; version_number: number;
  text: string;                          // 切片正文（可能被截断）
  highlights: Array<[number, number]>;   // text 中命中区间 [start, end)，按 UTF-16 下标
  heading_path: string[]; locator: Locator;
  score: { fused: number; rerank?: number | null };
  channels: {
    bm25?: { rank: number; score: number } | null;
    vector?: { rank: number; score: number } | null;
    graph?: { rank: number; via_entities: string[] } | null;
  };
}
export interface DegradedReason { channel: SearchChannel | 'rerank' | 'embed_query'; code: string; message: string }
export interface SearchDiagnostics {
  published_seq: Record<ID, number>;
  degraded: DegradedReason[];
  truncated: boolean;
  retried_due_to_publish_switch: boolean;
  timings_ms: { total: number; embed_query?: number; bm25?: number; vector?: number; graph?: number; fusion?: number; rerank?: number; hydrate?: number };
  candidates: { bm25?: number; vector?: number; graph?: number; after_fusion: number; after_filter: number; returned: number };
  graph?: {
    matched_entities: Array<{ id: ID; name: string; type: string; matched_text: string }>;
    skipped_hubs: Array<{ id: ID; name: string; degree: number }>;
    expanded_relations: number;
  } | null;
  rerank?: { status: 'applied' | 'skipped' | 'failed' | 'disabled' | 'not_configured'; model_id?: string; endpoint_host?: string } | null;
  channel_results?: Partial<Record<SearchChannel, Array<{ chunk_id: ID; rank: number; score?: number }>>>;  // 各通道原始排名（debug）
}
export interface SearchResponse { hits: SearchHit[]; diagnostics?: SearchDiagnostics; request_id: string }

// ===== src/api/types/graph.ts =====
export interface EntityRef { id: ID; name: string; type: string }
export interface Entity extends EntityRef {
  kb_id: ID; normalized_name: string; aliases: string[];
  degree: number; evidence_count: number; is_hub: boolean; updated_at: ISODateTime;
}
export interface Relation { id: ID; source: EntityRef; target: EntityRef; type: string; evidence_count: number; confidence?: number | null }
export interface Evidence {
  chunk_id: ID; document_id: ID; version_id: ID; document_title: string;
  text: string; span?: [number, number] | null; locator: Locator;
  extractor: { kind: 'llm' | 'rule'; model_id?: string; prompt_version?: string };
  valid: boolean;   // false = 证据所在 Chunk 已停用/版本已失效（默认不显示）
}
export interface EntityDetail extends Entity { evidence: Evidence[]; top_relations: Relation[] }
export interface RelationDetail extends Relation { evidence: Evidence[] }
export interface GraphStats {
  entities: number; relations: number;
  documents: { ready: number; pending: number; running: number; failed: number; budget_exceeded: number; disabled: number };
  budget: { used_tokens_today: number; tokens_per_day: number; status: 'ok' | 'throttled' | 'exceeded' };
  dictionary: { generation: number; loaded_at?: ISODateTime | null };
}
export interface DocumentGraph {
  version_id: ID | null; graph_status: GraphStatus;
  entities: Array<Entity & { evidence_in_document: number }>;
  relations_count: number;
}

// ===== src/api/types/mcp.ts =====
export type McpTool = 'list_knowledge_bases' | 'search_knowledge' | 'read_source' | 'read_chunk_context' | 'query_graph';
export interface McpToken {
  id: ID; space_id: ID; name: string; prefix: string;
  // selected 为默认范围，all 指当前签发人有权读的库
  kb_scope: { mode: 'all' | 'selected'; kb_ids: ID[] };
  tools: McpTool[];
  rate_limit_per_minute: number;
  max_response_tokens: number;
  status: 'active' | 'revoked' | 'expired';
  expires_at: ISODateTime | null;
  last_used_at?: ISODateTime | null;
  created_by: UserRef; created_at: ISODateTime;
}
export interface McpTokenCreateRequest {
  name: string; expires_in_days: number | null;
  kb_scope: McpToken['kb_scope']; tools: McpTool[];
  rate_limit_per_minute: number; max_response_tokens: number;
}
export type McpTokenUpdateRequest = Partial<Omit<McpTokenCreateRequest, 'expires_in_days'>>;
export interface McpTokenSecret { token: McpToken; secret: string; endpoint_url: string }
export interface McpUsage {
  window: '24h' | '7d';
  calls: number; errors: number; denied: number; rate_limited: number;
  by_tool: Partial<Record<McpTool, number>>;
  recent: AuditLog[];   // 最近 20 次
}

// ===== src/api/types/model.ts =====
export type ModelCapability = 'embedding' | 'rerank' | 'graph_extraction' | 'vlm' | 'chat';
export type EndpointAdapter = 'openai_embeddings' | 'openai_chat' | 'openai_multimodal_chat' | 'cohere_rerank' | 'bailian_rerank';
export interface ModelEndpoint {
  id: ID; name: string; adapter: EndpointAdapter;
  base_url: string; host: string;
  category: 'external' | 'internal';
  capabilities: ModelCapability[];
  version: number;
  status: 'active' | 'disabled';
  allowed_spaces: { mode: 'all' | 'selected'; space_ids: ID[] };
  shared_credential: { id: ID; masked_key: string } | null;
  created_at: ISODateTime; updated_at: ISODateTime;
}
export interface ModelEndpointInput {
  name: string; adapter: EndpointAdapter; base_url: string; category: 'external' | 'internal';
  capabilities: ModelCapability[]; status: 'active' | 'disabled';
  allowed_spaces: ModelEndpoint['allowed_spaces'];
  shared_api_key?: string;   // 可选：平台共享凭证，仅写
}
export interface SpaceEndpointView {
  id: ID; name: string; adapter: EndpointAdapter; host: string; category: 'external' | 'internal';
  capabilities: ModelCapability[]; version: number; status: 'active' | 'disabled';
  shared_credential_available: boolean;
}
export interface EgressPolicy {
  external_enabled: boolean;
  grants: Array<{ endpoint_id: ID; capabilities: ModelCapability[] }>;   // 仅 external 端点需要授权
  updated_by?: UserRef | null; updated_at?: ISODateTime | null;
}
export type EgressPolicyUpdate = Omit<EgressPolicy, 'updated_by' | 'updated_at'>;
export interface Credential {
  id: ID; owner: 'space' | 'platform_shared';
  endpoint_id: ID; endpoint_name: string; name: string;
  masked_key: string;           // 如 sk-****abcd
  status: 'active' | 'invalid' | 'revoked';
  last_verified_at?: ISODateTime | null;
  last_verify?: CredentialVerifyResult | null;
  bindings_count: number;       // 被多少 KB Profile 引用
  created_by: UserRef | null; created_at: ISODateTime; rotated_at?: ISODateTime | null;
}
export interface CredentialVerifyResult { ok: boolean; latency_ms?: number; code?: string; message: string; checked_at: ISODateTime }

// ===== src/api/types/audit.ts =====
export interface AuditLog {
  id: ID; at: ISODateTime;
  actor: { type: 'user' | 'mcp_token' | 'api_token' | 'system'; id: ID | null; name: string };
  space_id?: ID | null; kb_id?: ID | null;
  action: string;                // 如 document.upload、chunk.disable、mcp.tool_call、credential.rotate
  resource: { type: string; id: ID | null; name?: string | null };
  result: 'success' | 'denied' | 'failed';
  ip?: string | null; user_agent?: string | null;
  details?: Record<string, string | number | boolean | null>;   // 不含密钥/正文
}
export interface AuditQuery extends CursorParams {
  from?: ISODateTime; to?: ISODateTime;
  actor_type?: AuditLog['actor']['type']; actor_id?: ID;
  action?: string[]; result?: AuditLog['result'][]; resource_type?: string; kb_id?: ID;
}
export interface AuditActionDef { action: string; label: string; group: string }

// ===== src/api/types/admin.ts =====
export interface AdminSpace extends Space {
  member_count: number;
  kb_count: number;
  owner: UserRef | null;
  pending_owner_invitation?: { id: ID; email: string; expires_at: ISODateTime } | null;
}
export interface AdminUser extends User { spaces: Array<{ space_id: ID; space_name: string; role: SpaceRole }> }

// ===== src/api/types/health.ts =====
export type ComponentName = 'api' | 'worker' | 'postgres' | 'redis' | 'opensearch' | 'neo4j' | 'object_storage' | 'parser_light' | 'parser_heavy';
export interface HealthReport {
  status: 'ok' | 'degraded' | 'down'; checked_at: ISODateTime;
  components: Array<{ name: ComponentName; status: 'ok' | 'degraded' | 'down' | 'unknown'; latency_ms?: number; version?: string; message?: string }>;
  queues: Array<{ name: string; pending: number; active: number; failed_24h: number; oldest_pending_age_s: number }>;
  metrics?: { ingest_success_rate_24h?: number; search_p95_ms_1h?: number; mcp_calls_1h?: number };
}
export type ParserStrategyID = 'grpc_v1' | 'opensandbox_v1';
export interface ParserMode { id: ParserStrategyID; display_name: string; available: boolean; status: 'ready' | 'unconfigured' }
export interface ParserSettings { active_mode: ParserStrategyID; settings_version: number; updated_at: ISODateTime; available_modes: ParserMode[] }
```

## 5. 枚举：文案、颜色、终态

所有状态展示通过 `StatusTag`（`kind` + `value`）渲染，映射集中在 `src/components/status/statusMaps.ts`。颜色为 antd Tag `color` 值。

### 5.1 ProcessingStatus（最新版本处理）

| 值 | 文案 | 颜色 | 图标 | 终态 |
|---|---|---|---|---|
| queued | 排队中 | default | ClockCircle | 否 |
| processing | 解析中 | processing | Sync(spin) | 否 |
| indexing | 建索引中 | processing | Sync(spin) | 否 |
| completed | 已完成 | success | CheckCircle | 是 |
| failed | 失败 | error | CloseCircle | 是 |
| cancelled | 已取消 | default | MinusCircle | 是 |

`processing` 时若有 `current_stage`，文案改为阶段名（见 5.6），Tooltip 显示 `progress`。

### 5.2 PublishState（版本发布）

| 值 | 文案 | 颜色 | 终态 |
|---|---|---|---|
| pending | 待发布 | default | 否（hybrid 下视为终态，显示“已切片，待接入检索”） |
| publishing | 发布中 | processing | 否 |
| published | 生效中 | success | 是 |
| superseded | 已被替代 | default | 是 |
| withdrawn | 已撤下 | warning | 是 |
| discarded | 已丢弃 | default | 是 |

### 5.3 GraphStatus

| 值 | 文案 | 颜色 | 终态 |
|---|---|---|---|
| disabled | 未启用 | default | 是 |
| pending | 待抽取 | default | 否 |
| running | 抽取中 | processing | 否 |
| ready | 已就绪 | success | 是 |
| failed | 抽取失败 | error | 是 |
| budget_exceeded | 超出预算 | warning | 是 |

### 5.4 SyncState / IndexSync

| 值 | 文案 | 颜色 |
|---|---|---|
| synced | 已同步 | success |
| pending | 同步中 | processing |
| failed | 同步失败 | error |
| n/a | 不适用 | default（灰色短横线，不用 Tag） |

### 5.5 其他

| 枚举 | 值 → 文案（颜色） |
|---|---|
| SpaceRole | owner 所有者(gold) / admin 管理员(blue) / editor 编辑者(green) / viewer 查看者(default) |
| Space status | pending_owner 待首位 Owner 接受(processing) / active 正常(success) / archived 已归档(default) |
| KB visibility | space_members 空间成员可见 / restricted 受限 |
| KB status | active 正常(success) / archived 已归档(default) / deleting 删除中(warning) |
| Chunk status | enabled 启用(无 Tag) / disabled 已停用(default，正文置灰+删除线背景) |
| DisableReason | header_footer 页眉页脚 / disclaimer 免责声明 / ocr_noise OCR 噪声 / duplicate 重复内容 / other 其他 |
| BatchType | upload 批量上传 / reparse 批量重解析 / retry_failed 重试失败项 |
| BatchStatus | open 提交中(processing) / running 处理中(processing) / completed 已完成(success) / completed_with_errors 部分失败(warning) / cancelled 已取消(default) |
| BatchItemStatus | pending 等待 / queued 排队中 / processing 处理中 / succeeded 成功(success) / failed 失败(error) / skipped_duplicate 重复已跳过(warning) / cancelled 已取消 |
| McpToken status | active 有效(success) / revoked 已吊销(default) / expired 已过期(warning) |
| Credential status | active 可用(success) / invalid 验证失败(error) / revoked 已吊销(default) |
| Endpoint category | external 外部(orange) / internal 企业内网(cyan) |
| ModelCapability | embedding 向量化 / rerank 重排 / graph_extraction 图谱抽取 / vlm 视觉识别 / chat 对话生成 |
| SourceType | upload 文件上传 / text 粘贴文本 / url 网页导入 |
| Audit result | success 成功(success) / denied 拒绝(warning) / failed 失败(error) |
| Health status | ok 正常(success) / degraded 降级(warning) / down 不可用(error) / unknown 未知(default) |
| Invitation status | pending 待接受(processing) / accepted 已接受(success) / revoked 已吊销(default) / expired 已过期(warning) |

### 5.6 StageName 文案

fetch 抓取 / store 保存原件 / parse 解析 / ocr OCR 识别 / chunk 切片 / embed 向量化 / index_bm25 关键词索引 / index_vector 向量索引 / publish 发布 / graph_extract 图谱抽取。

### 5.7 状态机（帮助理解 UI 何时出现哪些按钮）

```mermaid
stateDiagram-v2
    [*] --> queued: 上传/新版/重解析/重试
    queued --> processing
    processing --> indexing
    indexing --> completed
    processing --> failed
    indexing --> failed
    queued --> cancelled: 取消
    processing --> cancelled: 取消
    failed --> queued: 重试(新 Attempt)
```

```mermaid
stateDiagram-v2
    [*] --> pending: 处理完成
    pending --> publishing: 微批发布
    publishing --> published: 两通道可搜后切换
    publishing --> pending: 部分失败(继续用旧序号)
    published --> superseded: 新版本发布
    published --> withdrawn: 紧急撤下
    withdrawn --> published: 恢复
    pending --> discarded: 被更新的版本取代/删除
```

按钮出现规则（文档/版本）：

| 操作 | 条件 |
|---|---|
| 重试（版本） | `doc.retry`；真实模式仅允许未撤下文档的最新版本，状态为 `failed` 或 `cancelled` |
| 取消（版本） | `processing_status ∈ {queued, processing, indexing}` 且 `doc.cancel` 且 FF `cancel` |
| 上传新版 | 未归档、未撤下且 `doc.new_version` + FF `versions`；真实模式禁止在途版本上叠加新版 |
| 重新解析 | 存在已完成版本且 `doc.reparse` 且 FF `reparse` |
| 撤下 | `current_version.publish_state=published`、未归档且 `doc.withdraw` + FF `withdraw` |
| 恢复 | `withdrawn != null` 且 `doc.restore` + FF `restore`，限符合发布条件的活动库；`pending` 时暂停重复提交并轮询，仍可再次紧急撤下 |
| 编辑/停用 Chunk | `chunk.editable=true` 且权限 |
| 图谱重试 | `graph_status ∈ {failed, budget_exceeded}` 且 `graph.retry` |

终态判断函数（`utils/status.ts`）：

```ts
export const isProcessingTerminal = (s: ProcessingStatus) => s === 'completed' || s === 'failed' || s === 'cancelled';
export const isPublishTerminal = (s: PublishState, hybrid = false) => !(s === 'publishing' || (!hybrid && s === 'pending'));
export const isGraphTerminal = (s: GraphStatus) => !(s === 'pending' || s === 'running');
export function documentNeedsPolling(d: DocumentSummary, hybrid = false) {
  const v = d.latest_version;
  return !isProcessingTerminal(v.processing_status)
    || (v.processing_status === 'completed' && !isPublishTerminal(v.publish_state, hybrid))
    || !isGraphTerminal(v.graph_status)
    || d.metadata_sync === 'pending';
}
```

## 6. 错误码与前端处理

| code | HTTP | 默认中文文案（后端 message 优先） | 前端处理 |
|---|---|---|---|
| unauthenticated | 401 | 登录已过期，请重新登录 | 全局跳转登录（登录接口除外） |
| invalid_credentials | 401/403 | 邮箱或密码错误 | 表单顶部 Alert |
| forbidden | 403 | 没有权限执行该操作 | toast + 刷新 `me` |
| not_found | 404 | 资源不存在或已被删除 | 详情页显示 Result 404；列表操作 toast 并刷新列表 |
| validation_failed | 422 | 输入有误 | `field_errors` 映射到表单 |
| conflict / version_state_conflict | 409 | 状态已变化，请刷新后重试 | toast + 失效相关查询 |
| batch_state_conflict / no_retryable_items | 409 | 批次状态不允许操作，或没有仍可重试的失败项 | 提示并刷新批次 |
| idempotency_conflict | 409 | 同一操作键不可提交不同内容 | 保留本地清单并提示冲突 |
| stale_metadata_version / stale_chunk_revision / stale_schema_version / stale_settings_version | 409 | 内容已被他人修改 | Modal：“查看最新内容”（重新加载并保留本地草稿可复制） |
| manual_changes_unacknowledged | 409 | 当前版本有人工修改，请确认 | 打开人工修改确认弹窗 |
| duplicate_document | 409 | 知识库中已存在相同文件 | 上传队列显示“重复”，链接到 `details.existing_document_id` |
| name_taken | 409 | 名称已被使用 | 表单字段错误 |
| owner_transfer_required | 409 | 请通过所有权转让完成交接 | 冻结账号时列出 `details.spaces`，成员页提示走独立转让入口 |
| space_pending_owner | 409 | 请等待首位所有者接受邀请 | 显示待激活状态 |
| last_platform_admin | 409 | 至少保留一位平台管理员 | toast |
| invitation_invalid | 404/410 | 邀请链接无效或已失效 | 引导联系空间管理员 |
| invitation_reissue_required | 410 | 请联系现任管理员重新发出邀请 | 在邀请页提示重发，响应不暴露内部变更原因 |
| credential_in_use | 409 | 凭证正被知识库使用 | Modal 列出 `details.bindings`（KB 名） |
| read_only_version / kb_archived | 422/409 | 该版本只读 / 知识库已归档 | toast，刷新 |
| payload_too_large | 413 | 文件超过大小上限 | 上传项失败原因 |
| unsupported_media_type | 415 | 不支持的文件格式 | 上传项失败原因 |
| rate_limited / upload_slots_busy | 429 | 请求过于频繁 / 上传任务较多 | 上传自动退避；其他显示“请 N 秒后重试” |
| url_blocked | 422 | 该地址不允许导入（内网/本机/非 http(s)） | URL 表单字段错误 |
| url_empty_content | 422 | 链接没有可解析的文件或网页正文 | 提示检查内容是否能公开读取 |
| url_html_too_large | 413 | 网页响应超过部署上限 | 提示使用较小的网页或文件直链 |
| url_fetch_failed | 502 | 链接抓取失败 | 显示安全提示，可重试 |
| egress_not_authorized / endpoint_not_approved | 403/422 | 空间未授权调用该外部模型 | 链接到“模型与凭证 > 外发授权”（有权限时） |
| credential_invalid | 422 | API Key 验证失败 | 凭证表单/列表显示 |
| budget_exceeded | 429/422 | 图谱抽取超出预算 | 图谱页提示调整预算 |
| metadata_limit_exceeded | 422 | 超出字段/属性数量上限 | 表单错误 |
| feature_unavailable | 501/客户端 | 后端尚未提供该功能 | 禁用入口 |
| internal | 5xx | 服务暂时不可用，请稍后再试 | toast + request_id |
| network_error | 0 | 网络连接失败 | 可重试 |
| timeout | 0 | 请求超时 | 可重试 |
| aborted | 0 | （不提示） | 静默 |

现有后端 `{error: string}` 推断：401→unauthenticated，404→not_found，409→version_state_conflict，413→payload_too_large，415→unsupported_media_type，429→upload_slots_busy（POST）或 rate_limited，400/422→validation_failed，5xx→internal；`message` 直接使用后端中文。

## 7. Mock 数据要求（`src/mocks/seed.ts`）

### 7.1 账号（仅 mock，界面登录页底部在 mock 模式显示提示）

| 邮箱 | 密码 | 平台角色 | 空间角色 |
|---|---|---|---|
| admin@example.com | `Mock#Passw0rd!` | platform_admin | 无 |
| owner@example.com | `Mock#Passw0rd!` | none | 研发中心：owner，人力资源部：owner |
| editor@example.com | `Mock#Passw0rd!` | none | 研发中心：editor |
| viewer@example.com | `Mock#Passw0rd!` | none | 研发中心：viewer |
| nospace@example.com | `Mock#Passw0rd!` | none | 无 |

### 7.2 数据规模与覆盖

- 空间 3 个：研发中心、人力资源部和待首位 Owner 接受的示例空间。另设一名研发中心 Admin，覆盖邀请与成员管理的差异。
- 知识库：研发中心 3 个（员工制度库：三通道全开且图谱有数据，默认开放。技术文档库：受限，覆盖已授权与未授权用户。归档示例库：archived），人力资源部 1 个。种子覆盖 Viewer 的按库下载授权。
- 文档 ≥ 40 篇，覆盖：全部 FileFormat、三种 SourceType、全部 ProcessingStatus/PublishState/GraphStatus 组合中的常见情况，至少 2 篇有多版本（其中 1 篇 v3 处理中、v2 生效），1 篇 withdrawn，2 篇 failed（不同错误码），1 篇 metadata_sync=pending。
- 每个已完成版本 8–120 个 Chunk；包含 PDF 页码定位、XLSX 表行定位、DOCX 标题路径、无定位；部分 edited/disabled。
- IR：每种格式至少 1 份完整 IR（含标题、段落、表格、图片 OCR 块）。
- 图谱（员工制度库）：实体 ≥ 60（类型：制度、部门、岗位、金额阈值、流程），关系 ≥ 120，2 个 hub（如“公司”“员工”，`is_hub=true`），证据含 valid=false 样例。
- 批次 4 个：完成、部分失败、运行中、重试失败项（parent）。
- MCP Token 3 个（active 全部可读 KB、active 选定 KB、revoked），分别覆盖治理人员及普通成员签发。
- 模型端点 4 个：OpenAI 兼容 Embedding（external）、企业内网 Embedding（internal）、Cohere Rerank（external）、百炼 Rerank（external）、OpenAI 兼容 Chat（external，graph_extraction/vlm）。
- 凭证 3 个（active、invalid、platform_shared）。
- 审计日志 ≥ 200 条，覆盖 denied/failed 与 mcp.tool_call。

### 7.3 行为模拟（`simulate.ts`）

- 新上传/新版本/重解析/重试：创建 Attempt，状态按**经过时间**推导（读取时计算，不用定时器）：0–2s queued → 2–5s processing(parse/chunk) → 5–8s indexing(embed/index) → 8s completed；随后 publish_state 8–10s publishing → published，旧版本 superseded；图谱 10–15s running → ready（KB 图谱开启时）。
- 文件名包含 `fail` → parse 阶段 failed（`processing_failed`，消息“文件已损坏或无法解析”）；包含 `ocr` → 走 heavy 队列并多出 ocr 阶段。
- 去重：用 `crypto.subtle.digest('SHA-256')` 计算，按 `(kb_id, sha256)` 在“生效或处理中”版本中查重 → 409 `duplicate_document`。
- 上传接口随机 5% 返回 429（可通过 `localStorage.mk.mock.chaos=0` 关闭），用于验证退避。
- 检索：对当前 KB 已发布且启用的 Chunk 做简单关键词匹配生成 BM25 排名，向量排名用确定性伪随机打乱，图谱通道：问句包含实体名（子串）则召回其证据 Chunk；RRF(k=60) 融合；`query` 包含“降级”时 diagnostics 返回向量降级；Rerank 未配置时 `not_configured`。
- 元数据 PATCH：`metadata_sync` 先 pending，3s 后 synced。
- Chunk PATCH：`index_sync` 各通道 pending，2–4s 后 synced。
- 数据持久化到 `localStorage['mk.mock.db.v1']`；用户菜单“重置 Mock 数据”清除并重新生成；种子用固定随机种子保证可复现（E2E 依赖）。

## 8. 偏差记录（实施时追加）

| 日期 | 接口/字段 | 契约（本文） | 实际后端 | 处理方式（适配位置） | 记录者 |
|---|---|---|---|---|---|
| 2026-11-28 | 全部文档接口 | `/api/v1/spaces/{S}/knowledge-bases/{KB}/...` | 现有 `/v1/...`，空间/KB 固定 | `src/api/legacy/*` 适配（hybrid） | 方案初稿 |
| 2026-11-28 | 知识库基础治理 | 见 §3.4 | `real` 接通建库、基础资料编辑、普通及管理列表和详情、授权名单及变更 | 正式路径仅 `/access-grants`，无旧路由兼容；`kb.manage_access` 区别于尚未接通的检索设置权限 | Go 与管理端实现 |
| 2026-11-28 | 正式文档生命周期 | 见 §3.5 / §3.6 | 支持真实初版和同文档新版上传、同原件重解析、批次、切片人工修订与启停、BM25 发布、紧急撤下及异步恢复 | PDF 派生图片未接通；正式接口不读取 `/v1` 开发内容 | Go 与管理端实现 |
| 2026-11-28 | 管理端 BM25 检索 | 见 §3.7 | `real` 仅开放 BM25、来源与诊断，关闭未接通的通道和过滤参数 | 完整搜索契约等后续能力就绪后逐项开放 | Go 与管理端实现 |
| 2026-11-28 | 平台治理扩展 | 见 §3.9 / §3.12 | 账号停用和个人 MCP 仍为 Mock | 待真实服务端对齐 | 前端对齐（2026-11-28） |
| 2026-11-28 | 首位 Owner 激活 | §3.1、§3.2、§3.3、§3.12 的首个用例 | 登录、退出、会话、建空间和列表、`POST /api/v1/admin/spaces/{id}/owner-invitation`、邀请预览与核销、成员空间读取及初始概览 | `real` 模式接通既有页面和服务层；单 `owner` 字段，待激活状态返回 `pending_owner_invitation` | Go 实现 |
| 2026-11-28 | 空间成员治理 | 见 §3.3 | 成员列表、角色调整、移除和 `POST {S}/ownership-transfer`；普通邀请签发、列表、重发、吊销和核销 | 沿用现有成员页，Mock 与真实接口均使用同一转让路径及公开失效码 `invitation_reissue_required` | Go 实现 |

2026-11-28 前端已率先完成 `doc/access-control.md` 权限基线对齐：
- **单 Owner 与空间生命周期**：`SpaceSummary.status` 含 `pending_owner`；真实和 Mock 重发统一用 `POST /admin/spaces/{id}/owner-invitation`，传 `owner_email` 并返回一次性链接。转让、成员降权和移除已接真实后端，成员移除同事务清理该空间库授权；账号停用仍待接通。
- **知识库权限**：只读详情不会回退到管理视图。授权页面跟随 `kb.manage_access`；正式库每次访问原件路由都会重新核验 `can_download` 对应的有效权限。创建时保存通道偏好，不表示检索通道已运行。
- **个人 MCP 令牌与预览下载分离**：`McpToken` 增加 `owner: UserRef`，支持 `mcp.self_manage` 让有读权限成员签发/编辑/轮换自己名下令牌（默认 `selected`），Owner/Admin 可查看全空间令牌并吊销他人令牌但不可编辑或轮换密钥；`PreviewDrawer` 对 PDF 改用受控派生页预览端点 `GET .../versions/{versionId}/preview-pages/{page}`（回退 IR），不再通过 `/original` 在线流绕过下载权限。
