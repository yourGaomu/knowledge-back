# 03 页面详细规格与共享组件

> 本文定义全部共享组件（`src/components/`）和 28 个页面/抽屉（P-01 至 P-28）的规格。
> 权限键、功能开关（FF）、接口路径、TypeScript 类型、状态枚举与错误码均以 [02-api-contract.md](02-api-contract.md) 为准；工程规范与样式约定以 [01-architecture.md](01-architecture.md) 为准。

## 1. 文档约定与 V1 红线

每页规格统一包含：**路由与守卫**、**权限与 FF**、**布局与草图**、**展示字段与控件**、**交互、校验与调用接口**、**边界与异常**、**验收标准**。

**V1 实施红线（任何页面不得越线）**：
1. 不做聊天/问答界面、Agent 对话、会话历史或技能调试（P2）。
2. 图谱页**不做交互式图谱画布**（P1），只做结构化实体/关系表格与来源证据列表；**永远不提供任意 Cypher 输入框**。
3. 不伪造定位精度：缺失 `page` 的格式（如 DOCX/XLSX/MD/TXT）不得伪造页码，必须按 `Locator.kind` 诚实展示段落/标题路径/工作表与行/行号或“未定位”。
4. P1 能力（FAQ 专用类型、目录树、Chunk 拆分合并、解析试跑、批量导出原件、评测工作台 UI、`ask_knowledge`）不提前实现。
5. 危险操作（删除 KB/文档/空间、紧急撤下、吊销 Token/凭证）必须经二次确认且输入确认文本或必填原因。
6. 一次性敏感信息（MCP Token、管理 API Token、邀请链接）只在 `SecretRevealModal` 展示一次，**严禁**写入 Query 缓存、`localStorage` 或控制台日志。

---

## 2. 共享组件规格（`src/components/`）

所有跨域组件集中在 `src/components/`，统一通过 `src/components/index.ts` 导出。

### 2.1 `StatusTag`（`src/components/status/StatusTag.tsx`）
- **Props**：
  ```ts
  export interface StatusTagProps {
    kind: 'processing' | 'publish' | 'graph' | 'sync' | 'kb' | 'batch' | 'batch_item' | 'role' | 'mcp' | 'credential' | 'endpoint_category' | 'audit_result' | 'health' | 'invitation';
    value: string;
    stage?: StageName | null;            // kind='processing' 且处理中时覆盖文案为阶段名
    progress?: { done: number; total: number } | null;
    hybridPending?: boolean;             // hybrid 模式下 processing='completed' && publish='pending' 显示“已切片，待接入检索”
    size?: 'default' | 'small';
  }
  ```
- **行为**：映射表完全来自 `02 §5`，页面禁止自写颜色/文案；`sync='n/a'` 渲染灰色 `-`；有 `progress` 时 Tooltip 展示 `进度：done / total`。
- **必测**：每种 `kind` 至少测 2 个值、`stage` 覆盖、`hybridPending` 特例文案、`n/a` 渲染。

### 2.2 `Can` 与 `DisabledWithTip`（`src/components/auth/Can.tsx`）
- **Props**：
  ```ts
  export interface CanProps {
    perm?: Permission | Permission[];    // 传数组默认满足其一（mode='any'|'all'）
    mode?: 'any' | 'all';
    feature?: FeatureFlag;
    fallback?: React.ReactNode;          // 不传则隐藏
    children: React.ReactNode;
  }
  export interface DisabledWithTipProps {
    disabled: boolean;
    reason?: string;                     // disabled=true 时 Tooltip 提示
    children: React.ReactElement;
  }
  ```
- **行为**：同时校验 `usePermission()` 与 `useCapabilities().features[feature]`；若 `feature` 为 `false`，优先提示“当前后端模式尚未提供该功能”。

### 2.3 `PageHeader`（`src/components/layout/PageHeader.tsx`）
- **Props**：`title: React.ReactNode`、`subtitle?: React.ReactNode`、`backTo?: string | (() => void)`、`tags?: React.ReactNode`、`extra?: React.ReactNode`、`polling?: boolean`（为 `true` 时在标题旁显示小型旋转同步图标 + Tooltip“正在自动刷新最新状态”）。

### 2.4 `ConfirmDangerModal`（`src/components/modal/ConfirmDangerModal.tsx`）
- **Props**：
  ```ts
  export interface ConfirmDangerModalProps {
    open: boolean;
    title: string;
    description: React.ReactNode;
    confirmText?: string;                // 默认“确认”
    requireText?: string;                // 如传入资源名，用户必须精确输入才可点确认
    requireTextLabel?: string;           // 默认“请输入以下名称以确认：”
    requireReason?: boolean;             // 为 true 时必须填写原因（trim 后 2–200 字）
    reasonLabel?: string;
    reasonPlaceholder?: string;
    loading?: boolean;
    onConfirm: (payload: { reason?: string }) => Promise<void> | void;
    onCancel: () => void;
  }
  ```
- **行为**：关闭时清空输入框；确认按钮为 `danger` 样式，未满足条件时 `disabled`。

### 2.5 `SecretRevealModal`（`src/components/modal/SecretRevealModal.tsx`）
- **Props**：
  ```ts
  export interface SecretRevealModalProps {
    open: boolean;
    title: string;
    warning?: string;                    // 默认“请立即复制并妥善保存，关闭弹窗后将无法再次查看。”
    items: Array<{ label: string; value: string; mono?: boolean }>;
    snippet?: { title: string; language: 'json' | 'text'; content: string }; // 如 MCP 客户端配置 JSON
    onClose: () => void;                 // 必须清空父组件中保存 secret 的 state
  }
  ```
- **行为**：禁止点击遮罩关闭（`maskClosable={false}`、`keyboard={false}`）；底部强制放 Checkbox `“我已复制并妥善保存上述凭据”`，未勾选前“完成关闭”按钮禁用；打开/关闭都清空内部状态。
- **必测**：未勾选确认框时关闭按钮禁用；勾选后可关闭并触发 `onClose`。

### 2.6 `LocatorBadge`（`src/components/common/LocatorBadge.tsx`）
- **Props**：`locator: Locator`、`headingPath?: string[]`、`onClick?: () => void`、`maxWidth?: number`。
- **格式化规则（`src/utils/locator.ts`）**：
  - `pdf`：`第 ${page} 页`（若有 `bbox` 可加图标提示精确区域）
  - `sheet`：`工作表 ${sheet}` +（有 `row_start` 时 ` 第 ${row_start}${row_end && row_end !== row_start ? '-' + row_end : ''} 行`）
  - `slide`：`第 ${slide} 页幻灯片`
  - `docx`：优先 `heading_path.slice(-2).join(' / ')` +（有 `paragraph` 时 ` · 第 ${paragraph} 段`）
  - `text` / `html`：`heading_path` 或 `第 ${line_start}${line_end && line_end !== line_start ? '-' + line_end : ''} 行`
  - `unknown` 或无有效定位字段：显示 `未定位`（灰色，不展示页码）。
- **行为**：传入 `onClick` 时样式为可点击链接 Tag（带定位图标），点击打开 P-11 预览并跳至该位置。

### 2.7 基础展示与状态组件
- `TimeText`（`src/components/common/TimeText.tsx`）：展示相对时间（`dayjs(value).fromNow()`），Tooltip 为 `YYYY-MM-DD HH:mm:ss`；传 `null/undefined` 显示 `-`。
- `IdCopy`（`src/components/common/IdCopy.tsx`）：等宽字体展示前 8 位（`full` 模式展示全文），右侧复制图标，复制成功 `message.success('已复制')`。
- `CursorPagination`（`src/components/common/CursorPagination.tsx`）：维护 `cursorStack: string[]`；提供“上一页 / 下一页”、每页条数切换（20 / 50 / 100）、可选 `total` 显示；变更 `page_size` 时重置游标栈至首页。
- `EmptyState`（`src/components/common/EmptyState.tsx`）：支持 `variant: 'empty' | 'filtered'`；`filtered` 时提供“清除筛选”按钮。
- `ErrorState`（`src/components/common/ErrorState.tsx`）：展示 `error.message`，若有 `error.requestId` 显示可复制标签，提供“重试”按钮。
- `HybridModeBanner`（`src/components/layout/HybridModeBanner.tsx`）：仅 `mode === 'hybrid'` 时在 `AppShell` 顶栏下方渲染可关闭信息条：“当前处于 Hybrid 模式：仅文档上传/版本/切片预览/重试连接真实 Go 后端，其余模块由本地 Mock 提供。”（关闭状态存 `sessionStorage`）。

### 2.8 业务级共享组件
- `MetadataFilterBuilder`（`src/components/metadata/MetadataFilterBuilder.tsx`）：
  - **Props**：`schema: MetadataSchema`、`value: MetadataFilter[]`、`onChange: (next: MetadataFilter[]) => void`、`onlyFilterable?: boolean`（默认 `true`）。
  - **行为**：只列出 `filterable=true` 的自定义字段 + 内置 4 字段；支持添加/删除多条条件；按字段 `type` 渲染控件：`keyword`（若有 `enum_values` 用多选 Select 支持 `in`，否则文本/Tag 输入支持 `eq`/`in`）、`number`（`gte`/`lte` 双 `InputNumber` 区间）、`date`（`RangePicker` 输出 `YYYY-MM-DD`）、`boolean`（是/否 Select）。支持“有值(`exists`)”操作符。
- `MetadataFieldsForm`（`src/components/metadata/MetadataFieldsForm.tsx`）：
  - **Props**：`schema: MetadataSchema`、`mode: 'create' | 'edit'`、`maxAttrsPerDoc: number`、`maxValueLength: number`、`maxTagsPerDoc: number`。
  - **行为**：集成在 antd `Form` 中；渲染内置字段（`doc_type`、`source`、`created_date`、`effective_date`）与 `tags`（Select `mode="tags"` 接 `GET {KB}/tags` 自动补全，限制数量）+ 自定义字段表；校验 `required` 字段、值长度、枚举约束及非空属性总数 ≤ `maxAttrsPerDoc`。
- `ManualChangesConfirmModal`（`src/components/document/ManualChangesConfirmModal.tsx`）：
  - **Props**：`open: boolean`、`spaceId: string`、`kbId: string`、`documentId: string`、`versionId?: string`、`actionLabel: string`（如“上传新版”或“重新解析”）、`onConfirm: () => Promise<void>`、`onCancel: () => void`。
  - **行为**：打开时调 `GET {KB}/documents/{doc_id}/manual-changes`；展示受影响版本的修订/停用列表（`ordinal`、`kind`、`heading_path`、120 字摘录、修改人、时间）；顶部明确说明：“**重新解析/上传新版将基于原件生成新版本并重新切片，不会自动继承上述人工修改；原版本修订记录将保留供对照查看。**”必须勾选“我已知晓，将从原件生成新版本”才可提交 `acknowledge_manual_changes: true`。
- `EgressDataNotice`（`src/components/model/EgressDataNotice.tsx`）：
  - **行为**：用紧凑表格展示产品方案 §4.5 的 4 项外发数据清单（文档解析/OCR→选定页面图像；Embedding→切片正文与查询文本；图谱抽取→选定切片正文与抽取指令；Rerank→查询文本与权限过滤后的候选切片；BM25→完全在本地 OpenSearch 完成，不外发）。供 P-19 与 P-16 共用。
- `AuditLogTable`（`src/components/audit/AuditLogTable.tsx`）：
  - **Props**：`spaceId?: string`（传则为空间级，不传则为平台级）、`kbs?: KnowledgeBase[]`。
  - **行为**：统一封装筛选栏（时间范围、操作者类型、动作字典多选 `GET /audit-actions`、结果 `success/denied/failed`、资源类型、KB/空间筛选）、表格与行展开脱敏 `details` + `user_agent` 查看；游标分页。

---

## 3. 逐页规格（P-01 至 P-28）

### 3.1 认证与入口（P-01 ～ P-04，P-27，P-28）

#### P-01 登录页
- **路由与守卫**：`/login`（`AuthLayout`；已登录自动跳 `/`）。
- **权限与 FF**：公开；FF `auth`。
- **布局**：居中卡片（宽 400px），系统名称 `MyAI Knowledge` + 副标题“企业独立知识管理与检索服务”。
- **字段与控件**：
  - `email`（邮箱格式必填）；
  - `password`（`Input.Password`，必填）；
  - 提交按钮“登录”；
  - 当 `capabilities.features.password_reset === true` 时显示“忘记密码？”链接跳 `/forgot-password`；
  - **明确不提供“注册账号”入口**，底部提示：“本系统采用邀请制，如需账号请联系空间管理员。”
  - **Mock/Hybrid 模式专属面板**：卡片下方展示可折叠“测试账号快捷填入”（列出 `02 §7.1` 的 5 个账号，点击自动填表，方便开发与验收；`real` 模式绝对不编译或展示敏感预设，通过 `import.meta.env.VITE_API_MODE !== 'real'` 隔离）。
- **交互与校验**：
  - 提交 `POST /api/v1/auth/login`；
  - 401 `invalid_credentials` → 表单顶部 Alert；
  - 429 `rate_limited` → 按钮进入倒计时禁用（读 `retryAfterMs`）；
  - 成功 → 写入 `qk.me` 缓存与 `session` store，读取 query `redirect` 经 `safeRedirect()` 校验后跳转，否则跳 `/`。
- **验收**：输入错误密码显示中文 Alert；无注册链接；`redirect=https://evil.com` 被忽略并跳 `/`。

#### P-02 接受邀请页
- **路由与守卫**：`/invite/:token`（`AuthLayout`）。
- **布局与流程**：
  1. 进入即调 `GET /api/v1/invitations/{token}`；加载中显示 Spin；
  2. 404/410 `invitation_invalid` → `Result status="warning"`：“邀请链接无效、已使用或已过期，请联系空间管理员重新发送。”
  3. 有效时顶部摘要卡显示：受邀邮箱（只读）、受邀空间名称、授予角色 `StatusTag(role)`、邀请人、过期时间。
  4. **分支 A（`account_exists === false`）**：显示表单：`display_name`（2–40 字必填）、`password`（按 `capabilities.password_policy` 实时校验长度和字符类别数）、`confirm_password`；提交 `POST /api/v1/invitations/{token}/accept` → 成功后自动登录态写入 `qk.me` 并跳 `/s/{spaceId}/overview`。
  5. **分支 B（`account_exists === true`）**：提示“该邮箱已有账号”。若当前未登录，显示“去登录并接受邀请”按钮（跳 `/login?redirect=/invite/{token}`）；若当前已登录，显示当前登录邮箱与“确认加入该空间”按钮，点击调 `accept`（若 409 `invitation_email_mismatch`，提示退出当前账号并用受邀邮箱登录）。
- **验收**：新账号分支密码策略即时反馈；已有账号邮箱不匹配时给出退出重登引导。

#### P-03 找回与重置密码页
- **路由与守卫**：`/forgot-password`、`/reset-password?token=`（`AuthLayout`）。
- **FF**：`password_reset`（为 `false` 时展示“当前实例未开启自助找回，请联系平台管理员重置”）。
- **交互**：
  - 找回页：输入 `email` 提交 `POST /api/v1/auth/password/forgot`，无论邮箱是否存在统一显示成功提示（防邮箱枚举），支持 60s 重发冷却；
  - 重置页：无 `token` 参数直接报错；输入新密码与确认密码（按 `password_policy` 校验），提交 `POST /api/v1/auth/password/reset`，410 提示链接失效并引导重发；204 提示成功并引导跳 `/login`。

#### P-04 根路由空间分发
- **路由与守卫**：`/`（`RequireAuth`）。
- **逻辑**：读取 `session.memberships`；若 `localStorage['mk.lastSpaceId']` 存在且在当前成员列表中，重定向 `/s/{lastSpaceId}/overview`；否则若列表非空重定向第一个空间；为空则重定向 `/no-space`。

#### P-27 个人中心
- **路由与守卫**：`/me?tab=profile|password|tokens`（`RequireAuth`，使用带返回空间按钮的简洁壳或 `AppShell`）。
- **3 个 Tab**：
  1. **个人资料**：展示邮箱（只读）、平台角色（`platform_admin` 时显示 Tag）、所属空间及角色清单；可编辑 `display_name` 提交 `PATCH /api/v1/me`。
  2. **修改密码**：`current_password`、`new_password`（实时密码策略提示）、`confirm_password`，提交 `POST /api/v1/me/password`；403 `invalid_credentials` 字段报错“当前密码不正确”。
  3. **个人管理 API Token**：说明文字“个人管理 Token 供自动化运维脚本调用管理 REST API 使用，**不能**用于客户端 MCP 查询（MCP 请前往对应空间的『MCP 访问』配置）。”；列表展示名称、前缀、状态、创建时间、过期时间、最后使用时间；新建 Modal（`name`、`expires_in_days` 下拉 30/90/365/永不过期）→ 调 `POST /api/v1/me/api-tokens` → `SecretRevealModal` 展示一次性 `secret`；吊销二次确认 `DELETE /api/v1/me/api-tokens/{id}`。

#### P-28 异常与边界页
- **`/no-space`**：提示“你暂未加入任何工作空间，请联系空间或平台管理员邀请。”；若 `user.platform_role === 'platform_admin'`，额外显示主按钮“前往平台管理创建空间”（跳 `/admin/spaces`）；提供退出登录按钮。
- **`/403`**：`Result status="403"`，“没有访问权限”，提供“返回默认空间”按钮。
- **`*`（404）**：`Result status="404"`，“页面不存在”，提供“返回首页”按钮。
- **`ErrorBoundary`**：捕获渲染异常或路由错误，展示错误消息、可选 `request_id` 复制、刷新重试与返回首页按钮。

---

### 3.2 空间与知识库（P-05 ～ P-07）

#### P-05 空间概览
- **路由与权限**：`/s/:spaceId/overview`（`RequireSpace`，`space.view`）。
- **接口**：`GET {S}/overview`。
- **布局与模块**：
  1. **顶部 KPI 卡片行（4 卡）**：知识库总数（点击跳 `/s/:spaceId/kb`）、文档统计（总数 / 生效中 / 已撤下）、处理中 & 失败数（`failed_count > 0` 高亮红字，可点击）、切片总数与原件存储占用（`formatBytes`）。
  2. **治理状态条**：外发授权状态（`egress.external_enabled`：“外部模型已关闭（仅内网/本地）”或“已授权部分外部端点”，有 `model.view` 时可跳 `/models`）+ MCP 概要（活跃 Token 数、24h 调用数、24h 拒绝数，有 `mcp.view` 时可跳 `/mcp-tokens`）。
  3. **最近处理失败（最多 10 条）**：列表展示文档标题、所属 KB、错误消息、时间；点击标题直达 `P-09`（切到时间线 Tab）；无失败时展示绿色空态“暂无处理失败文档”。
  4. **最近批次（最多 5 条）**：展示 KB、批次类型、进度条（succeeded/total）、状态 `StatusTag`；点击跳 `P-12` 批次详情。

#### P-06 知识库列表
- **路由与权限**：`/s/:spaceId/kb`（`RequireSpace`，`kb.view`）。
- **操作权限**：新建需 `kb.create`；归档/恢复需 `kb.archive`；删除需 `kb.delete`；编辑基础信息需 `kb.update_settings`。
- **筛选与控件**：搜索框（名称/描述，300ms 防抖）、状态筛选（全部 / 正常 / 已归档）、排序（更新时间 / 名称 / 文档数）、“新建知识库”主按钮。
- **列表展示（表格或卡片切换，默认表格）**：
  - 名称（点击跳 `documents`）+ 描述摘要 + 标签；
  - 启用的检索通道图标组（`BM25`、`向量`、`图谱`）；
  - 就绪警示徽标：若 `channels.vector && !readiness.embedding_profile_configured` 显示橙色警告“未配置向量模型”；若 `readiness.reindexing` 显示蓝色Tag“索引重建中”；
  - 文档数（生效 / 总数）、切片数、存储占用、最后更新时间；
  - 操作：进入文档、设置（`kb.update_settings`）、更多（编辑名称描述标签 / 归档或取消归档 / 删除）。
- **新建/编辑 Modal**：
  - 字段：`name`（必填 2–60 字）、`description`（选填 ≤500 字）、`tags`（多标签）、初始开启通道（新建时默认勾选 `bm25=true, vector=true, graph=false`，并提示创建后可在知识库设置绑定 Embedding 与图谱模型）；
  - 409 `name_taken` → `name` 字段就地报错。
- **删除确认**：使用 `ConfirmDangerModal`（`requireText={kb.name}`），说明“将删除该知识库下全部文档、切片、搜索索引与图谱事实，操作不可逆”，调 `DELETE {KB}`。

Owner/Admin 可切换到知识库管理视图配置可见性、成员访问名单与 Viewer 下载授权。创建时可选择“空间成员可见”或“受限”。受限库的创建者自动获得内容访问权。管理者打开未授权受限库时只展示管理字段及名单入口，读内容、预览和下载取库级有效权限。

#### P-07 知识库概览
- **路由与权限**：`/s/:spaceId/kb/:kbId/overview`（`RequireSpace`，`kb.view`，`KbLayout`）。
- **接口**：`GET {KB}`、`GET {KB}/settings`、`GET {KB}/documents?page_size=5&processing_status=failed`、`GET {KB}/graph/stats`（图谱开启时）。
- **内容区**：
  1. **就绪检查清单（Checklist）**：
     - 向量检索已开启时检查 `embedding_profile_configured`（未配则高亮“去配置 Embedding”跳 P-16）；
     - 图谱已开启时检查 `graph_extractor_configured`（未配则跳 P-16）；
     - 是否有已发布文档（`published_documents === 0` 则引导“上传首份文档”跳 P-08）；
     - 正在 `reindexing` 时展示进度提示条（跳 P-16 查看）。
  2. **核心指标卡片**：已发布文档 / 总文档、当前已发布序号 `published_seq`、切片总数、原件占用、图谱实体与关系数（未启用显示“未启用”）。
  3. **当前索引与策略摘要（只读）**：分词 Profile、Embedding 模型与维度/距离度量、Rerank 开关、分块参数（`max_chars` / `overlap_chars`）。
  4. **最近异常文档**：最多 5 条失败文档快捷入口。

---

### 3.3 文档、切片、预览与批次（P-08 ～ P-12）

#### P-08 文档列表与导入抽屉
- **路由与权限**：`/s/:spaceId/kb/:kbId/documents`（`RequireSpace`，`doc.view`，`KbLayout`）。
- **知识库归档态**：`kb.status === 'archived'` 时禁用所有导入/重解析/变更按钮，顶部显示“该知识库已归档，当前仅只读查询”。

##### A. 文档列表主区
- **筛选与工具栏（全部同步到 URL query）**：
  - 搜索框（标题/文件名，300ms 防抖）；
  - 下拉多选：`processing_status`、`publish_state`、`graph_status`、`source_type`、`format`；
  - 标签筛选（`GET {KB}/tags` 自动补全）；
  - 开关“仅看已撤下（`withdrawn=true`）”；
  - 折叠区“元数据高级筛选”：内嵌 `MetadataFilterBuilder`（若 `capabilities.features.metadata_schema === false` 则隐藏）；
  - 排序：`updated_at:desc`（默认）/ `title:asc` / `size_bytes:desc`；
  - 主按钮组：“导入文档”（下拉含上传文件 / 粘贴文本 / 网页 URL，按权限 `doc.create` 和 FF 禁用对应项）。
- **批量操作条（勾选 ≥1 行且有 `batch.manage` & `doc.reparse` 时出现）**：
  - 显示“已选 N 篇文档”；
  - 按钮“批量重新解析”：先批量预检或由后端 `POST {KB}/batches` (`type:'reparse'`, `acknowledge_manual_changes: false`) 判断；若任一选中文档当前版本存在人工修订/停用，409 `manual_changes_unacknowledged` 弹窗列出涉及的文档与修改数量，确认勾选后以 `acknowledge_manual_changes: true` 提交并跳转到生成的 `P-12` 批次详情页。
- **表格列**：
  1. 勾选框；
  2. **文档名称**：标题（点击进 P-09）+ 副行显示 `source_type` 图标、最新文件名、格式、文件大小（`formatBytes`）或 URL 外链（仅展示文本，点击前不预取）；若有 `withdrawn` 显示红色 Tag `已撤下`；
  3. **最新版本处理状态**：`StatusTag(kind='processing', value=latest_version.processing_status, stage=latest_version.current_stage, progress=latest_version.progress, hybridPending=...)`；失败时旁附感叹号 Tooltip 显示 `error.message`；
  4. **生效与发布状态**：若 `current_version` 存在，展示 `v{current_version.number} 生效中`；若 `latest_version.number > current_version?.number`，额外小 Tag 提示 `最新 v{latest_version.number} {publish_state}`（清晰分离“已发布可搜版本”与“最新在途版本”）；`searchable=true` 显示绿色检索圆点；
  5. **图谱状态**：`StatusTag(kind='graph', value=latest_version.graph_status)`；
  6. **标签与元数据同步**：最多展示 3 个 Tag + `+N`；若 `metadata_sync !== 'synced'` 显示 `StatusTag(kind='sync', value=metadata_sync)`；
  7. **更新时间**：`TimeText`；
  8. **操作列**（最多 2 直出 + 更多 Dropdown）：
     - “详情” → `P-09`；
     - 失败时直出“重试”（`doc.retry` + FF `retry`）→ `POST .../versions/{vid}/retry`；
     - 更多菜单：上传新版（`doc.new_version`）、重新解析（`doc.reparse`）、下载原件（`doc.download`）、撤下/恢复（`doc.withdraw`/`doc.restore`）、删除（`doc.delete`，`ConfirmDangerModal` 输入文档标题）。
- **自动轮询**：调用 `documentNeedsPolling(doc, mode==='hybrid')` 检测当前页任意文档为非终态时，每 3 秒静默轮询；全部终态时停止。

##### B. 导入抽屉（宽 720px，3 个 Tab）
顶部公共说明：当前知识库支持的格式列表（来自 `capabilities.upload.allowed_extensions`）与单文件上限（`formatBytes(max_file_bytes)`）。支持展开折叠区“统一设置标签、内置字段与自定义元数据”（内嵌 `MetadataFieldsForm`，`metadata_schema=false` 时仅保留标题/标签）。

1. **Tab 1：文件上传（`doc.create` + FF `upload`）**
   - 拖拽/多选区（一次最多 `max_files_per_batch` 个，默认 100）；客户端预校验扩展名、0 字节、单文件超限，不合法的文件直接在队列标为“校验失败”且不发请求；
   - **批量提交流程**（队列内 `useReducer` 管理，离开抽屉若有进行中上传则二次确认）：
     - 若文件数 > 1 且 `features.batches === true`：先调 `POST {KB}/batches`（`type:'upload'`, `total: validFiles.length`, `meta`）获取 `batch_id`（带 `Idempotency-Key`）；单文件或 hybrid 模式直接单文件上传；
     - 按并发上限 `max_concurrent_uploads`（默认 3）逐个调用 `uploadFile`（FormData 字段固定 `file` + 可选 `meta` + 可选 `batch_id`）；
     - 每项显示进度条、状态（等待 / 上传中 % / 已入队 / 重复已跳过 / 上传失败）；
     - 收到 `409 duplicate_document`：标为“重复已跳过”，展示“查看已有文档”链接（跳 `details.existing_document_id` 的 P-09）；
     - 收到 `429`：自动指数退避重试最多 3 次，UI 显示“服务繁忙，等待重试”；
     - 失败项支持单个“重试”或“移除”；进行中支持“取消”；
     - 全部请求结束后若创建了 `batch_id`，调用 `POST {KB}/batches/{batch_id}/close`，并在抽屉底部提供主按钮“前往批次详情查看处理进度”（跳 `P-12`）。
2. **Tab 2：粘贴文本 / Markdown（`doc.create` + FF `text_import`）**
   - 表单：`title`（必填 1–200 字）、`format`（Radio：`markdown` / `text`）、`content`（大文本框，实时字符计数 / `max_chars`）；
   - 提交 `POST {KB}/documents/text`（带 `Idempotency-Key`）→ 202 后关闭抽屉并跳新文档 `P-09` 或刷新列表。
3. **Tab 3：公开网页 / 文件 URL 导入（`doc.create` + FF `url_import`）**
   - 提示 Alert：“仅支持公开可访问的单个 HTTP/HTTPS 网页或直接文件下载链接；V1 不支持需要登录的网页、整站爬取或依赖 JavaScript 渲染的页面。”
   - 表单：`url`（必填，前端预检必须是 `http://` 或 `https://`）、`title`（选填，留空由服务端从页面/文件名提取）；
   - 提交 `POST {KB}/documents/url`（带 `Idempotency-Key`）；
   - 422 `url_blocked` → `url` 字段下报错“该地址不允许导入（禁止本机、内网或非 HTTP/HTTPS 地址）”；`url_fetch_failed` → 顶部 Alert 展示 `details.reason`；
   - 202 成功后刷新列表或跳转详情。

- **Hybrid 模式降级表现**：仅 Tab 1 可用，Tab 2/3 禁用并 Tooltip；批量上传时不建 `batch_id`，逐个走 `/v1/documents`（每次仅允许 1 文件，最多 4 并发槽，客户端限制 3 并发）。

#### P-09 文档详情页
- **路由与权限**：`/s/:spaceId/kb/:kbId/documents/:docId?tab=chunks|versions|timeline|metadata|graph&version=&chunk=`（`RequireSpace`，`doc.view`，`KbLayout`）。
- **接口**：`GET {KB}/documents/{doc_id}`、`GET {KB}/documents/{doc_id}/versions`；按 `tab` 懒加载子接口。
- **顶部信息与动作区**：
  - 返回文档列表；文档标题 + `source_type` 标签 + 若 `source_url` 展示文本和外链图标；
  - **双状态徽标**：当前生效版本（如 `v2 · 生效中 · 可检索` 或 `暂无生效版本`）与最新提交版本（如 `v3 · 解析中`）；
  - **紧急撤下横幅**：若 `withdrawn != null`，展示撤下原因和退出检索状态。按权限与 `restore` 能力展示恢复入口，`restore_state=pending` 时轮询，仍允许再次紧急撤下；`blocked` 时显示恢复中止，不误报恢复成功；
  - **Hybrid 模式提醒**：若版本号收集达到分页上限，显示“Hybrid 模式下版本历史可能不完整”；
  - **操作按钮**：
    - “上传新版”（`doc.new_version`）：弹窗选文件（若当前版本有 `manual_changes` > 0 先弹 `ManualChangesConfirmModal` 确认；409 `manual_changes_unacknowledged` 同样触发该确认）；
    - “重新解析”（`doc.reparse` + FF `reparse`）：同理经 `ManualChangesConfirmModal` 后调 `POST .../reparse`；
    - “下载当前原件”以知识库有效权限 `doc.download` 为准，触发 `/versions/{activeVid}/original`。
    - “紧急撤下”（`current_version?.publish_state === 'published'` && `doc.withdraw` + FF `withdraw`）：打开 `ConfirmDangerModal(requireReason=true)` → `POST .../withdraw`；
    - “删除文档”（`doc.delete`）：打开 `ConfirmDangerModal(requireText=doc.title)` → `DELETE {KB}/documents/{doc_id}` → 跳回文档列表。
- **5 个子 Tab（与 URL `?tab=` 双向同步）**：
  1. **Tab 1：切片列表（`chunks`）**
     - 顶部**版本选择器**：下拉列出所有版本（标出 `生效中` / `最新` / `已替代`），默认选 `current_version.id ?? latest_version.id`；同步到 URL `?version=`；
     - 只读提示：若所选版本 `processing_status !== 'completed'` 显示“当前版本尚未切片完成”；若非可编辑版本提示“历史或待发布版本只读”；
     - 筛选栏：正文关键词 `q`、状态（全部/启用/已停用）、仅看人工修订；
     - 列表/表格（`>200` 条启用虚拟滚动）：序号 `#ordinal`、正文预览（已停用切片置灰+删除线标识+停用原因 Tag；已修订切片带蓝色`已修订 v{revision}` Tag）、`LocatorBadge`（点击直开 `P-11` 原文定位）、索引同步三小点（BM25/向量/图谱，鼠标悬停显示 `StatusTag(sync)`）；
     - 行操作：点击整行或“查看/编辑”打开 `P-10`（同步 `?chunk={chunkId}` 支持直链分享）；快捷停用/启用切换（`chunk.toggle`）。
  2. **Tab 2：版本历史（`versions`）**
     - 表格展示所有版本：`v{number}`、文件名、格式、SHA-256（前 8 位+复制）、大小、`processing_status`、`publish_state`、`graph_status`、切片数、人工修改统计（`edited_chunks` 修订 / `disabled_chunks` 停用）、创建时间、发布时间；
     - 操作：查看该版本切片（切到 Tab1 并选该版本）、查看时间线（切到 Tab3 并选该版本）、下载原件、失败版本点“重试”（`doc.retry`）、处理中版本点“取消”（`doc.cancel`）。
  3. **Tab 3：处理时间线（`timeline`）**
     - 顶部版本选择器（默认 `latest_version.id`）；展示该版本的 `Attempt[]` 列表（`GET .../versions/{vid}/attempts`，最新在最上）；
     - 若存在非终态 Attempt，每 **2s** 自动轮询；
     - 每个 Attempt 折叠卡片：头部显示 `Attempt #{number}`、触发方式（`upload`/`retry`/`reparse`/`new_version`/`batch`/`reindex`）、队列标识（`light` 轻队列 / `heavy` 重队列）、若 `stale=true` 显示灰色警告 Tag `已过期（不会覆盖新版结果）`、总耗时；
     - **阶段时间线（antd `Timeline` / `Steps`）**：按 `StageName` 顺序展示 `fetch → store → parse → ocr → chunk → embed → index_bm25 → index_vector → publish → graph_extract`；
       - 每阶段显示状态颜色、耗时、关键计数badges（如 `pages: 24`、`chunks: 68`、`reused_vectors: 42`（标注“复用向量”）、`embedded: 26`、`entities: 19`、`relations: 31`）；
       - 失败阶段高亮红色错误框（错误码 + 中文可读说明）；
       - 底部按钮：若当前 Attempt 失败且符合条件提供“重试此版本”；若图谱阶段独立失败或超预算，提供“仅重试图谱抽取”（`POST .../versions/{vid}/graph/retry`）。
  4. **Tab 4：元数据与标签（`metadata`）**
     - 展示当前 `metadata_version` 与 `metadata_sync` 状态（`StatusTag(sync)`；若 `pending` 提示“索引过滤投影异步同步中”）；
     - 内嵌 `MetadataFieldsForm(mode='edit')`；有 `doc.edit_metadata` 才可编辑保存；
     - 保存调用 `PATCH {KB}/documents/{doc_id}` 带 `expected_metadata_version`；409 `stale_metadata_version` 弹窗提示“元数据已被他人修改”并允许刷新覆盖或保留草稿对照。
  5. **Tab 5：图谱实体（`graph`）**
     - `GET {KB}/documents/{doc_id}/graph`（KB 未开图谱显示引导说明）；
     - 展示当前版本图谱状态 `graph_status`、抽取实体数与关系数；若 `failed`/`budget_exceeded` 且有 `graph.retry` 提供“重试图谱抽取”；
     - 表格列出本文档抽取的实体（名称、类型、规范名、在本篇文档中的证据数），点击实体名称跳转 `P-14` 实体详情。

#### P-10 Chunk 详情、修订与停用抽屉
- **承载方式**：右侧抽屉（宽 720px），由 P-09 或 P-13 打开。
- **接口**：`GET {KB}/chunks/{chunk_id}`、`PATCH {KB}/chunks/{chunk_id}`、`POST .../disable`、`POST .../enable`、`GET .../revisions`、`GET .../context`。
- **顶部信息**：`#{chunk.ordinal}`、`StatusTag`（启用/停用）、`revision`、字数、`LocatorBadge`（可点击打开 P-11 原文定位）、三通道 `index_sync` 状态（任一 `pending` 时每 2s 轮询 `GET chunk`，最长 2 分钟）。
- **3 个 Tab**：
  1. **正文与修订**：
     - 顶部展示 `heading_path` 面包屑；
     - 正文编辑器（`TextArea` 等宽字体，实时字符数；`chunk.editable=false` 或无 `chunk.edit` 权限时只读）；
     - 如有修改未保存：可点击切换“预览本次变更 Diff”（调用 `diff` 库高亮增删）；填写可选修订原因 `reason`；有未保存变更关闭抽屉时二次确认；
     - 保存调 `PATCH .../chunks/{id}` 带 `expected_revision`；409 `stale_chunk_revision` 弹窗提供“加载最新内容并对比我的草稿”；保存后提示“已保存修订版本，正在同步关键词/向量索引与图谱证据”；
     - **停用 / 恢复区**（`chunk.toggle` + FF `chunk_toggle`）：启用态显示“停用此切片”按钮 → 弹小框必选 `DisableReason`（页眉页脚/免责声明/OCR噪声/重复内容/其他）+ 可选备注 → 调 `POST .../disable`；停用态显示停用原因、操作人、时间及“恢复启用”按钮。
  2. **修订历史**：调用 `GET .../revisions`（按 `revision` 倒序），展示每条记录类型（原始/编辑/停用/恢复）、操作人、时间、原因，支持选定两条或对比上一版本展示文本 Diff。
  3. **邻接上下文**：**不自动加载**，仅在切到该 Tab 时显式调 `GET .../chunks/{id}/context?before=2&after=2`（支持调整前后各 1–5 块）。清晰展示前 N 块、高亮当前目标块、后 N 块；若 `truncated=true` 顶部提示“受返回字节上限限制，部分邻接内容已截断”；提示说明“仅返回同一生效版本中未停用的邻接切片”。

#### P-11 原文预览与引用定位抽屉
- **路由/承载**：右侧宽抽屉（宽 840px，可切换全屏），从 P-09 切片、P-10、P-13 检索命中、P-14 图谱证据点击打开。
- **顶部栏**：文档标题、版本号、**定位精度标签**（严格按 `IrPage.location_precision` 或 `locator.kind` 诚实说明：如 PDF 显示“精确到页码（及可选区域）” / DOCX 显示“按章节与段落定位（非原版分页页码）” / XLSX 显示“按工作表与行号定位” / 未知显示“无精确原文位置”）、“下载原件”按钮按库级有效权限 `doc.download` 显示。
- **渲染分流**：
  1. **PDF 分支**（`format === 'pdf'` 且 `features.pdf_preview === true`）：
     - 从 `GET .../versions/{vid}/preview/pdf` 获取页数，按需请求 `.../preview/pdf/pages/{page}` 渲染派生页。
     - 支持翻页、跳页、缩放（75% / 100% / 125% / 150%）；
     - 按 `locator.page` 定位。有可靠的 `locator.bbox` 时将 PDF 坐标转换到派生页坐标后高亮。
     - 若没有派生页或加载失败，回退到对应页的解析结构视图（IR）。此处的下载按钮仍依据知识库有效权限显示。
  2. **结构化 IR 分支**（DOCX/DOC/XLSX/XLS/PPTX/PPT/MD/TXT/HTML，或 PDF 回退）：
     - 调 `GET .../versions/{vid}/ir?from=0&limit=200`（支持滚动加载更多）；
     - 若为 XLSX 且 `sheets` 非空，顶部渲染工作表切换 Tabs；
     - 按 `IrBlock.type` 安全渲染（**禁止未经净化的 raw HTML**）：
       - `heading`：按 `level` 渲染 h1–h4；
       - `paragraph`：纯文本保留换行；
       - `table`：渲染结构化 HTML `<table>`（表头吸顶、横向滚动，单元格纯文本转义）；
       - `code`：等宽 `<pre><code>`；
       - `image`：展示已授权图片缩略图（如有）与折叠的 `ocr_text`；
     - 若传入 `locator.block_range: [start, end]`，高亮对应 `ordinal` 范围内的全部块并平滑滚动到首个命中块。

#### P-12 批次列表与批次详情
- **路由与权限**：`/s/:spaceId/kb/:kbId/batches` 与 `/s/:spaceId/kb/:kbId/batches/:batchId`（`RequireSpace`，`batch.view`，`KbLayout`；重试失败需 `batch.manage`）。
- **列表页**：筛选类型（全部/批量上传/批量重解析/重试失败项）、状态；表格展示批次 ID（`IdCopy`）、类型、进度条（`succeeded`/`total`，含 `failed` 标红、`skipped` 标黄）、状态 `StatusTag(batch)`、发起人、创建时间、完成时间；若存在 `parent_batch_id` 显示“重试源自 #{前8位}”。
- **详情页**：
  - 顶部概览卡：类型、状态、6 项计数统计（总数/等待/处理中/成功/失败/跳过）、整体进度条、若 `parent_batch_id` 展示父批次链接；
  - 操作按钮：当 `counts.failed > 0` 且有 `batch.manage` 权限时，高亮主按钮**“仅重试失败项（{counts.failed}）”** → 二次确认后调 `POST {KB}/batches/{batch_id}/retry-failed` → 202 返回新批次并直接跳转新批次详情；
  - 逐项明细表：顶部快速状态过滤 Tab（全部 / 失败 / 处理中 / 成功 / 重复已跳过），展示文件名、关联文档（链接到 P-09）、版本 ID、`BatchItemStatus`、错误信息（失败项直接完整显示可读错误）、更新时间；
  - **轮询**：当 `batch.status ∈ {'open', 'running'}` 时每 3s 刷新批次与当前明细页。

---

### 3.4 检索调试与图谱（P-13 ～ P-14）

#### P-13 检索调试页
- **路由与权限**：`/s/:spaceId/search`（空间级，可多选 KB）与 `/s/:spaceId/kb/:kbId/search`（KB 级，默认锁定或预选当前 KB）（`RequireSpace`，`search.debug`）。FF `search`（为 false 时显示能力未开通空态）。
- **布局**：桌面 ≥1440 三区/双栏（左查询控制 320px + 中命中结果 + 右可收起诊断抽屉/面板 380px）；1024–1440 右诊断改为结果区顶部 Tabs（“命中结果 (N)” / “召回诊断”）。
- **左侧查询控制区**：
  - 知识库选择：多选下拉（仅列出当前空间 `status='active'` 的 KB，最多 20 个）；
  - 查询输入框：`TextArea`（1–1000 字），支持 `Ctrl/⌘ + Enter` 快捷键提交；
  - 召回通道复选：`BM25 关键词`、`向量召回`、`图谱扩展`（至少选 1 项；若选中 KB 均未开图谱，图谱复选框提示“所选知识库未启用图谱”）；
  - `Top-K` 数字输入（1–50，默认 10）；
  - `Rerank` 开关：`自动（按知识库配置）` / `关闭`；
  - 过滤器折叠区：标签多选 + 文档类型 +（当且仅当选中单个 KB 时）加载该 KB `MetadataSchema` 并渲染 `MetadataFilterBuilder`；
  - 最近查询历史（读自 `sessionStorage`，最多 20 条，点击回填，提供“清空历史”按钮）。
- **中部命中结果区**：
  - 提交调 `POST {S}/search`（`debug: true`，超时 30s）；
  - 若 `diagnostics.degraded` 非空，顶部渲染醒目黄色 Warning Alert 逐条列出降级原因（如“向量检索超时，已降级为 BM25 结果”、“Rerank 未配置，使用融合排序”）；若 `diagnostics.truncated`，提示“结果受响应大小上限截断”；若 `diagnostics.retried_due_to_publish_switch`，提示“检索期间检测到知识库版本发布切换，已自动以最新已发布版本重试”；
  - 每条命中卡片（最多渲染 50 条）：
    - 头部：`#rank`、文档标题（跳 P-09）、`v{version_number}`、融合分 `score.fused`（保留 4 位小数）与可选 `score.rerank`；
    - 通道徽章：`BM25 #r (s)`、`向量 #r (s)`、`图谱 (via: 实体A, 实体B)`；
    - `LocatorBadge`（点击打开 P-11 原文定位）；
    - 片段正文：严格按 `highlights` UTF-16 下标切片并包裹 `<mark>` 高亮渲染（纯文本安全拼接，**不用** `dangerouslySetInnerHTML`）；
    - 卡片底部操作：“查看邻接上下文”（打开 P-10 并切到上下文 Tab）、“打开原文定位”（打开 P-11）。
- **右侧/Tab 诊断面板（`diagnostics`）**：
  - 基础元数据：`request_id`（可复制）、各 KB 查询时读取的 `published_seq` 快照；
  - 耗时分布条：`total` 及分阶段 `embed_query / bm25 / vector / graph / fusion / rerank / hydrate`（毫秒）；
  - 候选数量漏斗：`bm25 / vector / graph` 各自召回数 → `after_fusion` → `after_filter` → `returned`；
  - 图谱诊断（有图谱通道时）：问句命中的实体列表（`matched_text → name (type)`）、被度数上限跳过的泛化 Hub 实体列表（红色警示“因超过度数上限已跳过扩展”）、扩展关系数；
  - Rerank 状态：`applied / skipped / failed / disabled / not_configured` + 模型与端点主机；
  - 各通道原始排名对照表（`channel_results`）：并排对比 BM25 / Vector / Graph 各自的前 K `chunk_id` 与排名，鼠标悬停高亮同一 `chunk_id` 在各通道的位置。

#### P-14 图谱实体/关系列表与实体详情
- **路由与权限**：`/s/:spaceId/kb/:kbId/graph` 与 `/s/:spaceId/kb/:kbId/graph/entities/:entityId`（`RequireSpace`，`graph.view`，`KbLayout`）。
- **注意**：**绝对不渲染图谱力导向画布、不提供 Cypher 输入**。
- **未启用引导**：若 `kb.channels.graph === false`，渲染居中引导卡片：“当前知识库未启用基础知识图谱”，有 `kb.update_settings` 权限时显示“前往知识库设置开启”按钮。

##### A. 图谱主页面（`/graph`）
- **顶部概览区（`GET {KB}/graph/stats`）**：
  - 实体总数、关系总数、文档图谱就绪分布（就绪 / 进行中 / 失败 / 超预算）；
  - **日抽取预算条**：`used_tokens_today / tokens_per_day` 进度条 + 状态（`ok` 绿 / `throttled` 橙 / `exceeded` 红并提示去空间设置调整预算）；
  - **词典状态**：当前 Aho–Corasick 自动机词典代次 `generation` 与加载时间（只读运维信息）。
- **两个 Tab**：
  1. **实体列表**：筛选框（实体名/别名搜索）、实体类型下拉（`GET .../graph/entity-types`）、开关“仅看高连接度 Hub 节点”、排序（默认 `degree:desc`）；表格列：规范名（点击跳实体详情）、实体类型 Tag、别名列表、关联关系数（`degree`；`is_hub=true` 带红色`Hub`徽标及 Tooltip“查询期可能跳过扩展”）、有效证据数、更新时间。
  2. **关系列表**：筛选框（实体或关系类型）、关系类型过滤；表格列：`源实体`（可点跳详情）→ `[关系类型]` → `目标实体`（可点跳详情）、有效证据数、置信度；点击行打开**关系详情抽屉**（显示 `GET .../relations/{id}` 返回的全部来源证据列表并可跳 P-11）。

##### B. 实体详情页（`/graph/entities/:entityId`）
- **接口**：`GET {KB}/graph/entities/{entity_id}`、`GET {KB}/graph/entities/{entity_id}/relations`。
- **内容**：
  - 顶部：实体名称、类型、规范名 `normalized_name`、所有别名 Tags、`is_hub` 警示条；
  - 区块 1：**关联关系**（分页表格：方向/关联实体/关系类型/证据数，可点进关联实体）；
  - 区块 2：**来源证据列表**：按文档分组或卡片列表，展示来源文档标题（跳 P-09）、`LocatorBadge`（点开 P-11）、高亮 `span` 片段文本、抽取器信息（`llm/rule`、`model_id`、`prompt_version`）；默认只展示 `valid=true` 的有效证据，提供勾选框“显示已失效历史证据（仅供诊断）”，失效证据半透明标灰。

---

### 3.5 知识库配置（P-15 ～ P-16）

#### P-15 元数据字段定义
- **路由与权限**：`/s/:spaceId/kb/:kbId/schema`（`RequireSpace`，查看需 `kb.view`，增删改需 `schema.manage`，`KbLayout`）。FF `metadata_schema`。
- **接口**：`GET {KB}/metadata-fields`、`PUT {KB}/metadata-fields`。
- **内容区**：
  1. **系统内置字段（只读折叠卡）**：固定展示 `doc_type`（文档类型，keyword）、`source`（来源，keyword）、`created_date`（创建日期，date）、`effective_date`（生效日期，date），提示“内置字段无需定义，所有文档默认支持”。
  2. **自定义字段表**：顶部配额指示 `已定义 {fields.length} / {capabilities.metadata.max_fields_per_kb} 个字段`，明确说明“所有可过滤字段通过受限类型化槽位投影至 OpenSearch，不会动态扩展顶层索引字段”；
  - 字段列：`key`（等宽，**创建后不可修改**）、`label`、类型 `type`（`keyword / number / date / boolean`）、必填（是/否）、加入检索过滤 `filterable`（开关）、枚举值预览（`keyword` 可选枚举）、操作（编辑 / 删除）。
  - **新增/编辑字段 Modal**：`key` 正则校验 `^[a-z][a-z0-9_]{0,39}$` 且不允许与内置字段或同 KB 已有字段重复（编辑态 `key` 与 `type` 置灰不可改，防止历史文档类型冲突）；`keyword` 类型可维护最多 50 个 `enum_values`。
  - **保存机制**：整表点击“保存 Schema 变更”或每次编辑确认后调 `PUT` 带 `expected_schema_version`；409 `stale_schema_version` 提示刷新；422 `metadata_limit_exceeded` 提示数量超限。

#### P-16 知识库设置
- **路由与权限**：`/s/:spaceId/kb/:kbId/settings`（`RequireSpace`，`kb.update_settings`，`KbLayout`）。
- **接口**：`GET {KB}/settings`、`PUT {KB}/settings`、`GET {KB}/reindex-jobs/{job_id}`、`GET {S}/model-endpoints`、`GET {S}/credentials`、`GET {S}/egress-policy`。
- **顶部状态**：若当前 KB 存在正在运行的 `ReindexJob`（或 `readiness.reindexing=true`），顶部置顶蓝色进度横幅（原因、`done_chunks / total_chunks` 进度条，每 5s 轮询）。
- **分卡片配置（统一带 `expected_settings_version` 保存，或按区域表单分别校验；若有未保存改动离开前弹确认）**：
  1. **基础信息与通道开关**：名称、描述、标签；开关 `BM25 关键词` / `向量检索` / `基础知识图谱`（至少保留一种文本通道）。
  2. **解析、OCR 与可选 VLM**：`ocr_enabled` 开关 + OCR 语言多选（默认 `chi_sim, eng`）；`vlm_enabled` 开关 + VLM 模型选择（启用 VLM 时内嵌简要外发提示，若所选为外部端点且空间未授权外发则报错并引导至 P-19）。
  3. **切片参数**：`max_chars`（200–4000）、`overlap_chars`（0–500，必须 `< max_chars`）、`prepend_heading_path`（将章节路径前置入检索文本）、`keep_table_rows`（只读固定勾选并解释“V1 强制保证表格完整行不截断”）。提示修改切片参数仅对后续新入库或重解析生效。
  4. **Embedding Profile 与分词配置（核心卡片）**：
     - 只读显示：`analyzer_profile.label`、`preprocess_version`、当前 `fingerprint`；
     - 选择：从空间可用且具有 `embedding` 能力的端点中选端点 → 选凭证（空间自有或平台共享，外网端点检查 `EgressPolicy` 未授权时禁用并跳转引导）→ 输入 `model_id`、`dimension`、`distance`（`cosine/l2/inner_product`）、`normalize` 开关；
     - **重大变更二次确认**：若改动了端点/模型/维度/距离/归一化，提交前弹警告 Modal：“修改 Embedding Profile 将导致向量空间变化，保存后系统将在后台重建当前知识库全部文档的向量索引（旧向量索引在切换完成前仍可继续提供检索）。”；提交后返回 `reindex_job` 即时显示进度条。
  5. **Rerank 重排配置**：开关 `rerank.enabled`、绑定端点与凭证（`rerank` 能力）、`model_id`、`candidate_limit`（5–100）、`max_chars_per_candidate`、`timeout_ms`（500–10000）。注明“Rerank 不可用或超时时检索自动回退融合排序”。
  6. **图谱抽取配置**：与 `channels.graph` 联动；选择抽取器 `llm` / `rule`；选择 `llm` 时绑定具 `graph_extraction` 能力的端点/凭证/`model_id`；配置目标实体类型标签（默认 `制度, 部门, 岗位, 金额阈值, 流程`）。
  7. **检索默认参数**：`top_k`、`bm25_candidates`、`vector_candidates`、`rrf_k`、`graph_max_seeds`、`graph_max_degree`。
  8. **危险区**：归档 / 取消归档知识库（`kb.archive`）；删除知识库（`kb.delete`，`ConfirmDangerModal(requireText=kb.name)`）。

---

### 3.6 空间治理（P-17 ～ P-21）

#### P-17 成员与邀请
- **路由与权限**：`/s/:spaceId/members`（`RequireSpace`，查看需 `member.view`，变更/邀请需 `member.manage`）。
- **2 个 Tab**：
  1. **成员列表**：搜索（昵称/邮箱）、角色筛选；表格展示成员姓名/邮箱、角色 `StatusTag(role)`、加入时间、最后活跃；
     - 修改角色与移除均排除 Owner。Owner 可管理 Admin、Editor、Viewer，Admin 仅可管理 Editor、Viewer。转让入口独立搜索当前空间成员，不受成员表格游标和筛选条件影响；有效性由服务端确认。确认框告知当前 Owner 在转让后成为 Admin。
  2. **邀请记录**支持按状态筛选并批量邀请。Owner 可选 Admin、Editor、Viewer，Admin 可选 Editor、Viewer。
     - 提交 `POST {S}/invitations` 后：逐条展示结果（成功 / 已是成员 / 格式错误）；当 `capabilities.features.invite_email === false`（未开启邮件发送）时，将全部生成的 `invite_url` 汇入 `SecretRevealModal` 供管理员复制发给受邀人；
     - 允许对授权范围内的待接受邀请重发或吊销，已过期的待接受邀请也可重发。重发生成新链接。受邀人遇到 `invitation_reissue_required` 时看到联系现任管理员重发的提示。

#### P-18 MCP 访问管理
- **路由与权限**为 `/s/:spaceId/mcp-tokens`。`mcp.view` 可看本人 Token，`mcp.issue` 可签发和维护本人 Token，`mcp.manage` 用于查看及撤销本空间他人 Token。功能开关为 `mcp_tokens`。
- **顶部说明条**：
  - 展示本实例 MCP Streamable HTTP 接入地址（优先 `VITE_MCP_PUBLIC_URL` 否则 `capabilities.mcp.endpoint_url`）+ 一键复制；
  - 明确声明：**“每枚 MCP Token 严格绑定当前空间，默认仅开放只读检索与溯源工具；工具列表与调用执行均由服务端强制校验。”**
- **列表**展示凭证名称、前缀、签发人、KB 范围、工具、状态、限额、过期及最近使用。本人可编辑范围、轮换和撤销。他人凭证在空间治理视图只展示管理信息和撤销入口。
- **创建 / 编辑抽屉（宽 600px）**：
  - 名称（必填）、有效期（创建时可选 30/90/365 天或永不过期，编辑态不可改）；
  - KB 范围默认“仅限选定知识库”，候选只展示当前可读库。可改选“签发人当前可访问的全部知识库”。
  - 允许工具多选（来自 `capabilities.mcp.tools`）：展示每个工具名称与只读说明（`list_knowledge_bases`、`search_knowledge`、`read_source`、`read_chunk_context`、`query_graph`）；选中 `query_graph` 时标注“仅对开启图谱的 KB 生效”；
  - 限流设置：`rate_limit_per_minute`（1 至 `capabilities.mcp.max_rate_limit_per_minute`）、`max_response_tokens`（500 至 `capabilities.mcp.max_response_tokens`）；
  - 创建或点击“轮换”后，立即打开 `SecretRevealModal`，同时展示：**一次性 Token Secret** + **可复制的 MCP Client JSON 配置片段**（含 `url` 和 `Authorization: Bearer <secret>`）。
- **用量抽屉**：调 `GET {S}/mcp-tokens/{id}/usage?window=24h|7d`，切换 `24h/7d`，展示总调用数、错误数、权限拒绝数、限流次数、按工具调用分布条形列表、最近 20 次调用审计。

#### P-19 模型与凭证（BYOK）
- **路由与权限**：`/s/:spaceId/models?tab=egress|credentials|endpoints`（`RequireSpace`，查看 `model.view`，管理 `model.manage`）。FF `byok`。
- **3 个 Tab**：
  1. **Tab 1：外发授权（`egress`）**
     - 顶部放置 `EgressDataNotice`（清晰展示什么环节发什么数据）；
     - **外部模型总开关**：默认关闭；提示“关闭时本空间所有知识库仅允许调用企业内网端点及本地解析/BM25”；
     - 若开启总开关，下方列出平台批准本空间访问的 `external` 端点清单，每个端点可按其支持的能力（`embedding` / `rerank` / `graph_extraction` / `vlm`）勾选授权；
     - 保存前若有任何新增外部授权，弹出确认框明确列出**目标端点域名**与**对应将发送的数据类型**，确认后调 `PUT {S}/egress-policy`。
  2. **Tab 2：API Key 凭证（`credentials`）**
     - 顶部“新增空间自有凭证”按钮（`model.manage`）：Drawer 选可用端点 → 输入凭证名称 → `Input.Password` 输入 API Key → 勾选“保存时用合成样例测试连接”（提交后立即清空表单字段）；
     - 表格区分两类：`空间自有`（可测试、轮换、吊销）与 `平台共享`（只读显示，不可在此修改 Key）；
     - 字段：名称、绑定端点（含内网/外网 Tag）、`masked_key`、状态 `StatusTag(credential)`、被引用 KB 数 `bindings_count`、最近验证结果（耗时/消息）、轮换时间；
     - 操作：
       - “连接测试”：调 `POST .../verify`（后台使用合成样例），即时刷新展示成功延迟或失败原因；
       - “轮换 Key”：弹出输入新 Key Modal（提示“同一模型端点轮换 Key 不会重建向量索引”）；
       - “吊销”：`ConfirmDangerModal`；若返回 409 `credential_in_use`，弹窗列出 `details.bindings` 中正在使用该凭证的知识库名称，提示先到对应 KB 设置更换凭证。
  3. **Tab 3：可用模型端点（`endpoints`）**
     - 只读列表（`GET {S}/model-endpoints`），展示端点名称、Adapter 类型、Host、内网/外部、版本号、支持能力、是否有平台共享凭证、状态。提示“如需新增模型端点，请联系平台管理员在平台管理中登记”。

#### P-20 空间审计日志
- **路由与权限**：`/s/:spaceId/audit`（`RequireSpace`，`audit.view`）。FF `audit`。
- **页面内容**：`PageHeader("空间审计日志")` + `AuditLogTable(spaceId=currentSpaceId, kbs=spaceKbs)`。

#### P-21 空间设置
- **路由与权限**：`/s/:spaceId/settings`（`RequireSpace`，`space.update`）。
- **表单 1（空间信息）**：`name`、`description`，提交 `PATCH {S}`。
- **表单 2（图谱抽取预算）**：`GET/PUT {S}/settings`（带 `expected_version`）；字段：`tokens_per_day`（每日最大抽取 Token）、`calls_per_minute`（每分钟最大调用）、`concurrency`（并发抽取数）；说明“图谱抽取超出空间预算时将暂停并标记 `budget_exceeded`，不影响基础文本检索”。

---

### 3.7 平台管理（P-22 ～ P-26，`AdminLayout`）

> 全部要求 `user.platform_role === 'platform_admin'` 且 FF `platform_admin`。平台管理员不自动拥有空间数据权限，列表与操作均不展示任何空间文档/切片内容。

#### P-22 平台空间管理
- **路由**：`/admin/spaces`。
- **列表**展示空间名称、描述、状态、成员数、知识库数、唯一 Owner 和创建时间。待激活时显示“待首位 Owner 接受”，支持重发首位 Owner 邀请。已归档空间恢复时需有有效 Owner。
- **新建空间 Modal**：`name`、`description`、`owner_email`（首个空间所有者邮箱）→ `POST /api/v1/admin/spaces` → 若 `owner_invitation.invite_url` 存在，弹出 `SecretRevealModal` 展示一次性所有者邀请链接。

#### P-23 平台用户管理
- **路由**：`/admin/users`。
- **列表**：搜索（邮箱/昵称）、状态筛选（active/disabled/invited）；展示邮箱、昵称、状态、平台角色、所属空间及角色 Tags、最后登录时间；
- **操作**：
  - 空间常规邀请通过 P-17 发起。平台只能在 P-22 创建空间或重发待激活空间的首位 Owner 邀请。
  - 启用和冻结账号需要二次确认。若返回 `owner_transfer_required`，列出需先交接的空间。
  - 授予/撤销 `platform_admin`（二次确认；处理 409 `last_platform_admin` 提示“至少需要保留一位平台管理员”）。

#### P-24 平台模型端点管理
- **路由**：`/admin/endpoints`。
- **列表**：端点名称、Adapter、Base URL（完整展示，方便核对网段）、Host、归属（`internal` 企业内网 / `external` 外部）、**版本号 `v{version}`**、能力 Tags、允许空间范围（全部/指定）、共享凭证脱敏标识、状态。
- **新增 / 编辑抽屉（宽 620px）**：
  - 字段：`name`、`adapter`（`openai_embeddings` / `openai_chat` / `openai_multimodal_chat` / `cohere_rerank` / `bailian_rerank`）、`category`（外部 / 企业内网，附说明“外网禁止私网/回环/metadata 地址，内网仅允许登记网段且服务端固定解析 IP 建连”）、`base_url`、`capabilities` 多选、`allowed_spaces`（全部空间 / 选定空间列表）、可选 `shared_api_key`（`Input.Password`，编辑时留空表示不修改）、`status`；
  - **Base URL 变更提示**：编辑时若修改了 `base_url`，表单显示黄色提示“修改 Base URL 将生成新的端点版本号；已绑定旧版本端点的知识库需由空间管理员主动确认更新绑定”。
- **操作**：连接测试（`POST .../test`，使用合成样例）、启用/停用。

#### P-25 系统健康
- **路由**：`/admin/health`。
- **行为**：进入后每 **15s** 自动刷新 `GET /api/v1/admin/health`，支持“立即刷新”按钮。
- **内容区**：
  1. **总览横幅**：`status`（`ok` 绿 / `degraded` 黄 / `down` 红）+ 最近检测时间；
  2. **9 组件状态网格（3×3 卡片）**：`api`、`worker`、`postgres`、`redis`、`opensearch`、`neo4j`、`object_storage`、`parser_light`、`parser_heavy`；每卡显示状态 `StatusTag(health)`、响应延迟 `latency_ms`、版本 `version`、异常时的 `message`；
  3. **Asynq 异步队列状态表**：队列名（轻解析/重解析/索引/图谱/投影等）、等待中 `pending`、执行中 `active`、24h 失败数 `failed_24h`、最老等待任务耗时 `oldest_pending_age_s`（格式化为时长，过长标橙）；
  4. **运行摘要指标（3 卡）**：24h 入库成功率、1h 检索 P95 延迟、1h MCP 调用量。

#### P-29 实例运行配置
- **路由**：`/admin/runtime-config`。
- **接口**：`GET /api/v1/admin/runtime-config`，仅限 `platform_admin`，读取启动期冻结的脱敏配置快照。
- **内容区**：展示上传/断点续传限制、URL 抓取与 SSRF 防护边界、gRPC/OpenSandbox 解析资源、BM25/向量/图谱通道状态、对象存储摘要和 Asynq 队列配置。
- **安全边界**：不展示密码、Token、API Key、私有镜像凭证或完整内部连接串；环境变量变更需要重启服务后重新读取。

#### P-26 平台审计日志
- **路由**：`/admin/audit`。
- **内容**：`PageHeader("平台审计日志")` + 空间选择器（全部空间 / 指定空间）+ `AuditLogTable`（不传固定 `spaceId`，走 `/api/v1/admin/audit-logs`）。
