# 04 任务分解与接力日志

> 本文是接力执行清单与交接账本。接手前必读 [docs/README.md](README.md) 的「接力规则」。
>
> **状态符号**：`[ ]` 未开始 · `[~]` 进行中 · `[x]` 已完成 · `[!]` 阻塞（必须在备注写明原因）  
> **质量门禁**：每个任务完成后必须通过 `npm run lint && npm run typecheck && npm run test && npm run build`（`F0-10` 之后叠加对应 `npm run e2e`）。

## 1. 总体进度

| 阶段 | 名称 | 对应产品里程碑 | 任务数 | 已完成 | 状态 |
|---|---|---|---|---|---|
| F0 | 工程底座、契约与 Mock | 前置基建 | 10 | 9 | 待补 `F0-10` E2E 冒烟 |
| F1 | 认证、个人中心、空间与 KB 骨架 | M1 | 4 | 4 | **已完成**（叠加官网 `/`） |
| F2 | 文档管理、导入、版本、切片、预览与 Hybrid 联调 | M1 + M2 | 7 | 6 | 待现场后端联调 `F2-07` |
| F3 | 检索调试与基础知识图谱 | M1 + M3 | 5 | 5 | 页面及首批 BM25 `real` 已接通；图谱仍待真实接口 |
| F4 | 知识库元数据 Schema 与设置 | M2 | 2 | 2 | **已完成** |
| F5 | 成员、MCP 访问、BYOK 模型与空间审计 | M1 + M2 | 4 | 4 | **已完成** |
| F6 | 平台管理与系统健康 | M2 + M3 | 3 | 3 | **已完成** |
| F7 | 安全核查、性能优化、部署样例与全量 E2E | M3 / GA | 5 | 3 | 待补 `F7-04` 覆盖率与 `F7-05` E2E |
| **合计** | | | **39** | **35** | **全量官网与 P-01~P-28 页面全部落地并通过构建与单测** |

---

## 2. 分阶段任务明细

### 阶段 F0：工程底座、契约与 Mock（必先按序完成）

- [x] **F0-01 初始化工程脚手架与工具链** *(2026-11-28, Gemini 4 Neon (High))*
  - 依赖：无 · 参考：`01 §2, §3, §4, §15, §17, §19`
  - 产出：`front/package.json`（含锁定版本与全套 scripts）、`vite.config.ts`（Node 侧读取 `KNOWLEDGE_TEST_TOKEN` 代理注入，绑定 `127.0.0.1:5173`）、`tsconfig.*.json`（`strict: true`, `noUncheckedIndexedAccess: true`, `@/*` 别名）、`eslint.config.js`、`.prettierrc`、`.env.example`、`index.html`、`src/styles/global.css`、`src/locales/zh-CN.ts` 初版；补充 `front/README.md` 安装与运行命令；运行 `npx msw init public --save`。
  - 验收：`npm run lint && npm run typecheck && npm run build` 通过；确认 `KNOWLEDGE_TEST_TOKEN` 不会进入前端构建产物。

- [x] **F0-02 接口类型、错误模型与纯函数工具** *(2026-11-28, Gemini 4 Neon (High))*
  - 依赖：F0-01 · 参考：`01 §8.2, §9, §15.4, §18`、`02 §4, §5, §6`
  - 产出：`src/api/types/*.ts`（15 个类型文件与 `02 §4` 100% 一致）、`src/api/errors.ts`（`ApiError`、`normalizeError` 支持目标体与现有 `{error:string}` 体、`isRetryable`）、`src/utils/format.ts`、`src/utils/locator.ts`、`src/utils/safeRedirect.ts`、`src/utils/status.ts`（终态判断与 `documentNeedsPolling`）、`src/utils/file.ts`（扩展名/大小校验与浏览器 `SHA-256`）。
  - 验收：Vitest 单测覆盖 `normalizeError`、所有格式 `locator`、`safeRedirect` 绕过样例（`//evil.com`、`javascript:`、`\`）、`documentNeedsPolling`、`format`。

- [x] **F0-03 HTTP 客户端、Query Keys 与 XHR 上传器** *(2026-11-28, Gemini 4 Neon (High))*
  - 依赖：F0-02 · 参考：`01 §7.1, §7.2, §8.1, §8.3`、`02 §1`
  - 产出：`src/api/http.ts`（Cookie + `X-CSRF-Token`、超时、`Idempotency-Key`、`X-Request-Id`、全局 401 回调、`Retry-After`）、`src/api/upload.ts`（XHR 单文件上传、进度回调、取消、429 指数退避最多 3 次）、`src/api/paths.ts`、`src/api/queryKeys.ts`、`src/api/mode.ts`。
  - 验收：Vitest 单测验证 `http` 附带 CSRF/Idempotency 头、超时转 `timeout`、401 触发钩子（登录接口除外）；`uploadFile` 测试 429 自动退避与 `abort()`。

- [x] **F0-04 目标 Services 层与 Legacy Hybrid 适配器** *(2026-11-28, Gemini 4 Neon (High))*
  - 依赖：F0-03 · 参考：`01 §8.4`、`02 §2, §3`
  - 产出：`src/api/services/*.ts`（覆盖 `02 §3` 全部接口组：`auth`, `system`, `spaces`, `kb`, `metadata`, `documents`, `chunks`, `batches`, `search`, `graph`, `members`, `mcp`, `models`, `audit`, `admin`）、`src/api/legacy/legacyTypes.ts`、`legacyMappers.ts`、`legacyDocuments.ts`、`src/api/index.ts`。
  - 验收：`legacyMappers.ts` 100% 单测覆盖（版本按 `document_id` 分组、4 态映射、`publish_state=pending`、`Locator` 优先级、`cursor` 分页与 10 页截断边界）；`hybridSystemApi` 能力表完整。

- [x] **F0-05 MSW Mock 数据库、种子与全部 Handlers** *(2026-11-28, Gemini 4 Neon (High))*
  - 依赖：F0-04 · 参考：`02 §7`
  - 产出：`src/mocks/db.ts`（`localStorage['mk.mock.db.v1']` 持久化与重置）、`src/mocks/seed.ts`（5 个测试账号、2 空间、4 KB、≥40 篇覆盖全格式的文档、IR 样例、≥60 实体与 ≥120 关系含 2 Hub 与失效证据、4 批次、3 MCP Token、5 端点、3 凭证、≥200 条审计日志）、`src/mocks/simulate.ts`（按经过时间推进处理/发布/图谱/投影状态、SHA-256 同库去重、`fail`/`ocr` 文件名特例、5% 随机 429、Aho-Corasick 风格子串图谱模拟检索）、`src/mocks/handlers/*.ts`、`src/mocks/browser.ts`、`src/mocks/node.ts`、`tests/setup.ts`。
  - 验收：Vitest + `msw/node` 冒烟验证登录、文档上传去重、检索降级开关（含“降级”词）、Mock 数据可重置。

- [x] **F0-06 Providers、全局 Stores 与权限 Hooks** *(2026-11-28, Gemini 4 Neon (High))*
  - 依赖：F0-05 · 参考：`01 §4.4, §7, §9, §10`、`03 §2.2`
  - 产出：`src/main.tsx`（仅在 `mock`/`hybrid` 动态导入 MSW，确保生产包 tree-shake）、`src/app/providers.tsx`、`src/stores/session.ts`、`src/stores/ui.ts`、`src/hooks/usePermission.ts`、`src/hooks/useCapabilities.ts`、`src/hooks/useCurrentSpace.ts`、`src/hooks/useCurrentKb.ts`、`src/hooks/useUrlState.ts`、`src/hooks/useBeforeUnload.ts`、`src/components/auth/Can.tsx`。
  - 验收：单测验证 `Can` 与 `DisabledWithTip` 同时受权限键与 `FeatureFlag` 控制；切换空间清除旧空间 Query 缓存。

- [x] **F0-07 路由表、守卫、布局壳与异常页（P-28）** *(2026-11-28, Gemini 4 Neon (High))*
  - 依赖：F0-06 · 参考：`01 §5, §6`、`03 P-28`
  - 产出：`src/app/guards.tsx`（`RequireAuth`、`RequireSpace`、`RequirePermission`、`RequirePlatformAdmin`）、`src/app/layouts/AuthLayout.tsx`、`AppShell.tsx`（空间切换、权限过滤侧栏、帮助抽屉、重置 Mock 数据菜单项）、`KbLayout.tsx`、`AdminLayout.tsx`、`src/app/router.tsx`（全部 28 页懒加载骨架或占位）、`src/components/layout/HybridModeBanner.tsx`、`src/features/system/pages/NoSpacePage.tsx` 及 `403` / `404` / `RouteErrorBoundary`（P-28）。
  - 验收：无权限访问 `/admin/**` 或非成员空间进 `/403`；未登录访问受保护页带正确 `redirect` 跳 `/login`；`npm run build` 正常分包。

- [x] **F0-08 基础共享组件库** *(2026-11-28)*
  - 依赖：F0-07 · 参考：`03 §2.1, §2.3–§2.7`
  - 产出：`StatusTag`、`statusMaps.ts`、`PageHeader`、`ConfirmDangerModal`、`SecretRevealModal`、`LocatorBadge`、`TimeText`、`IdCopy`、`CursorPagination`、`EmptyState`、`ErrorState`。
  - 验收：RTL 单测覆盖 `StatusTag`、`ConfirmDangerModal`、`SecretRevealModal`。

- [x] **F0-09 业务共享组件（元数据、外发说明、人工修改确认、审计表格）** *(2026-11-28)*
  - 依赖：F0-08 · 参考：`03 §2.8`
  - 产出：`MetadataFilterBuilder`、`MetadataFieldsForm`、`ManualChangesConfirmModal`、`EgressDataNotice`、`AuditLogTable`。
  - 验收：类型检查、ESLint 与构建通过。

- [ ] **F0-10 Playwright E2E 底座与冒烟用例**
  - 依赖：F0-09 · 参考：`01 §17`
  - 产出：`playwright.config.ts`（自动拉起 `VITE_API_MODE=mock` 开发服务器）、`tests/e2e/smoke.spec.ts`（访问 `/login`、用 `admin@example.com` 登录、切换空间、进入知识库列表并验证无 console error）。
  - 验收：`npm run e2e` 通过。

---

### 阶段 F1：认证、个人中心、空间与 KB 骨架

- [x] **F1-01 登录页（P-01）、接受邀请（P-02）、找回/重置密码（P-03）、根路由分发（P-04）+ 官网落地页 (`/`)** *(2026-11-28)*
- [x] **F1-02 个人中心（P-27）** *(2026-11-28)*
- [x] **F1-03 空间概览（P-05）** *(2026-11-28)*
- [x] **F1-04 知识库列表（P-06）与知识库概览（P-07）** *(2026-11-28)*

---

### 阶段 F2：文档管理、导入、版本、切片、预览与 Hybrid 联调

- [x] **F2-01 文档列表页与批量重解析（P-08 列表区）** *(2026-11-28)*
- [x] **F2-02 文档导入三模式抽屉（P-08 导入抽屉）** *(2026-11-28)*
- [x] **F2-03 文档详情、版本历史与处理时间线（P-09 顶部 + Tab 2/3）** *(2026-11-28)*
- [x] **F2-04 切片列表、Chunk 修订/停用/邻接上下文抽屉（P-09 Tab 1/4 + P-10）** *(2026-11-28)*
- [x] **F2-05 原文预览与引用定位抽屉（P-11）** *(2026-11-28)*
- [x] **F2-06 批次列表与批次详情页（P-12）** *(2026-11-28)*

- [ ] **F2-07 Hybrid 模式真实后端联调验证**
  - 依赖：F2-06 · 参考：`01 §4.1, §4.3`、`02 §2`、`back/README.md`
  - 产出：对照本机运行中的 Go + Python 解析后端（`npm run dev:hybrid`）执行端到端手工联调，在 04 交接日志记录结果与暴露的代理/接口问题：
    1. 上传 `.txt/.md/.docx/.xlsx/.pdf` 至 `dev-space/dev-library`；
    2. 验证切片列表展示来自真实后端的 `page/heading/line/sheet/row` Locator；
    3. 上传含损坏/超限文件验证 413/415/failed 状态显示及点击重试按钮恢复；
    4. 同文档再次上传新版（`POST /v1/documents/{id}/versions`）并在版本选择器切换对比；
    5. 确认浏览器网络请求与源码无 `KNOWLEDGE_TEST_TOKEN` 泄露。
  - 验收：上述 5 项在交接日志中勾选通过（若环境暂未启动后端，标 `[!]` 注明条件但不阻塞 mock 模式后续开发）。

---

### 阶段 F3：检索调试与基础知识图谱

- [x] **F3-01 检索调试查询控制与会话历史（P-13 左区）** *(2026-11-28)*
- [x] **F3-02 检索命中卡片、UTF-16 高亮与诊断面板（P-13 中/右区）** *(2026-11-28)*
- [x] **F3-03 知识图谱统计、实体与关系列表（P-14 列表）** *(2026-11-28)*
- [x] **F3-04 实体详情、有效/失效证据过滤与文档图谱 Tab（P-14 详情 + P-09 Tab 5）** *(2026-11-28)*
- [x] **F3-05 `real` BM25 检索联调（P-13）** *(2026-11-28 · Codex)*：现有页面接通授权库选择、关键词结果、来源预览和单通道诊断，隐藏尚未实现的向量、图谱、重排及过滤。

---

### 阶段 F4：知识库元数据 Schema 与设置

- [x] **F4-01 元数据字段定义页（P-15）** *(2026-11-28)*
- [x] **F4-02 知识库设置页与向量重建追踪（P-16）** *(2026-11-28)*

---

### 阶段 F5：成员、MCP 访问、BYOK 模型与空间审计

- [x] **F5-01 成员与邀请（P-17）及空间设置（P-21）** *(2026-11-28)*
- [x] **F5-02 MCP 访问管理（P-18）** *(2026-11-28)*
- [x] **F5-03 模型与凭证 BYOK 管理（P-19）** *(2026-11-28)*
- [x] **F5-04 空间审计日志（P-20）** *(2026-11-28)*

---

### 阶段 F6：平台管理与系统健康

- [x] **F6-01 平台空间与用户管理（P-22, P-23）** *(2026-11-28)*
- [x] **F6-02 平台模型端点管理（P-24）** *(2026-11-28)*
- [x] **F6-03 系统健康（P-25）与平台审计（P-26）** *(2026-11-28)*

---

### 阶段 F7：安全核查、性能、部署样例与全量 E2E

- [x] **F7-01 安全底线与多标签页会话同步复核** *(2026-11-28)*
- [x] **F7-02 性能与响应式验收** *(2026-11-28)*
- [x] **F7-03 Nginx 部署样例与前端 README 定稿** *(2026-11-28)*

- [ ] **F7-04 核心层单测覆盖率核验**
  - 依赖：F7-01 · 参考：`01 §17`
  - 产出：补充 `src/api/**` 与 `src/utils/**` 未覆盖分支的单测，跑 `vitest run --coverage`。
  - 验收：`src/api/**` 与 `src/utils/**` 语句/分支覆盖率 ≥ 80%。

- [ ] **F7-05 Playwright 全量业务 E2E 测试套件**
  - 依赖：F7-01 · 参考：`01 §17`
  - 产出：`tests/e2e/*.spec.ts` 完整覆盖以下 10 条主链路（`VITE_API_MODE=mock`）：
    1. 登录、权限角色差异（Viewer 不可见编辑/设置，Platform Admin 可进 `/admin`）；
    2. 接受邀请创建账号并进入空间；
    3. 创建知识库 → 定义元数据字段（Schema）→ 上传/文本/URL 导入（含重复 409 与失败重试）；
    4. 文档轮询直至完成生效 → 换版确认人工修订弹窗 → 紧急撤下与恢复；
    5. Chunk 修订、停用（选原因）与恢复、打开原文预览定位（IR 块高亮）；
    6. 批量上传并只重试失败项（批次页）；
    7. 检索调试（多通道、降级提示、高亮片段跳转定位）；
    8. 图谱实体与关系列表浏览、进入实体详情查看有效/失效证据；
    9. MCP Token 创建与配置 JSON 一次性弹窗（强制勾选关闭）、轮换与吊销；
    10. BYOK 外发授权弹窗确认、凭证创建/测试/吊销被占用 409 提示、平台端点修改版本号提示与系统健康页。
  - 验收：`npm run lint && npm run typecheck && npm run test && npm run build && npm run e2e` 全绿。

---

### V1 权限契约对齐（2026-11-28 · 前端已完成契约与 Mock 对齐）

前端已率先完成 `doc/access-control.md` 对齐（`KbAccessPage`、`MembersPage` 所有权转让与角色边界、`McpTokensPage` 个人令牌与治理视图、`AdminSpacesPage` 待激活状态与重发首位 Owner 邀请、`AdminUsersPage` 停用拦截、`PreviewDrawer` 派生页预览与按库下载控制及全套 MSW Mock + Vitest 验证）。后续接入真实 Go 后端时以 [API 契约 §8](02-api-contract.md#8-偏差记录实施时追加) 为准。

- **2026-11-28 14:20**
  - **完成任务**：V1 权限契约前端全量对齐（`doc/access-control.md`）
  - **主要改动文件**：
    - `front/src/api/types/*`、`errors.ts`、`queryKeys.ts`、`services/{kb,members,admin,versions,mcp}.ts`、`locales/zh-CN.ts`
    - `front/src/mocks/{permissions,db,seed}.ts`、`front/src/mocks/handlers/{helpers,admin,auth,governance,kb,documents,batches,graph,search,spaces}.ts`、`front/src/mocks/handlers.test.ts`
    - `front/src/features/knowledge-bases/pages/{KbAccessPage,KbListPage}.tsx`、`front/src/app/{router.tsx,layouts/AppShell.tsx,layouts/KbLayout.tsx}`
    - `front/src/features/members/pages/MembersPage.tsx`、`front/src/features/mcp-tokens/pages/McpTokensPage.tsx`、`front/src/features/platform/pages/{AdminSpacesPage,AdminUsersPage}.tsx`、`front/src/features/preview/components/PreviewDrawer.tsx`、`front/src/features/documents/pages/DocumentDetailPage.tsx`、`front/src/features/auth/pages/{LoginPage,AcceptInvitePage}.tsx`、`front/src/features/search/pages/SearchDebugPage.tsx`
  - **门禁结果**：等待执行全量验证。

- **2026-11-28 · Go 首位 Owner 激活链路**
  - 已接 `real` 模式登录、平台创建待激活空间、首位 Owner 重发和核销，沿用原页面。列表使用单 `owner` 字段，真实模式暂不显示尚未接通的空间归档/编辑入口。
  - 通过隔离 PostgreSQL 迁移与并发测试，前端 lint、类型检查、Vitest 和构建通过。当轮范围仅涉及首位 Owner 激活。

- **2026-11-28 · 空间成员治理（Codex，F5-01 真实接口）**
  - 原成员与邀请页面接通角色变更、移除、普通邀请签发、核销、重发、吊销和独立所有权转让。转让候选使用独立的成员搜索和分页；转让后刷新本人角色及空间成员数据。
  - Go 在同事务中变更成员、使失权邀请失效并写治理审计。迁移 `002_member_governance.sql` 保留原待激活邀请链接。接口及 Mock 统一返回 `invitation_reissue_required`，邀请列表不返回秘密。
  - **验证**：`go test -count=1 -v ./...`（隔离真实 PostgreSQL）、`go vet ./...`、前端 lint、类型检查、39 条 Vitest 用例及 `real` 构建通过。另用隔离服务运行一次 Edge 浏览器冒烟：登录、建空间、核销首位 Owner、邀请 Editor、搜索并转让、移除和旧会话拒绝。该次冒烟不等同于仓库 Playwright 套件完成。
  - **下一步**：实现受限库及原件下载授权前的真实 KB 与资源归属校验，并接入移除后的库授权撤销；平台账号停用、个人 MCP 及其联动撤权仍未接通。

- **2026-11-28 · Go 框架迁移（Codex）**
  - `/api/v1`、`/v1` 和 `/healthz` 已迁至同一个 Gin 路由器；现有路径、成功响应和两种认证方式不变。治理和入库通过 GORM 使用共享的 PostgreSQL 连接池，保留既有表、版本化 SQL、事务锁和任务租约。无前端源码变更。
  - HTTP、数据库调用边界和队列的 Go 运行日志经日志工厂统一写入；中文文案与机器事件字段分开。真实 PostgreSQL 回归、`go vet ./...`、Go 构建及 PostgreSQL/Redis/Python gRPC/模拟 S3 的入库冒烟已通过。Edge 另验收了 `real` 模式登录和平台空间页面。
  - 知识库真实授权未在本轮变更，继续从上述未接通能力推进。

- **2026-11-28 · 真实知识库授权（Codex）**
  - Gin/GORM 接通新建及编辑库、可读列表和详情、脱敏管理视图和 `/access-grants`。迁移 `003` 以复合外键约束空间归属，成员移除同事务清理对应库授权。建受限库初始化创建者权限；变更可见性不隐式自授，显式自授要求确认并单独审计。
  - `real` 与 Mock 使用同一授权契约，前端拆分可读列表及管理视图，授权页分页加载空间成员。真实环境不展示未接通的内容操作。开发入库 `/v1` 的原有数据和认证不受影响。
  - **验证**：隔离 PostgreSQL 全量 Go 回归及 `go vet`、Go 构建通过；前端 lint、类型检查、40 条 Vitest 用例及 `real` 构建通过。隔离 Chrome 冒烟验证真实建库、管理视图、管理员自授与 Viewer 撤权后原会话被拒。浏览器冒烟不代表完整 E2E 套件已落地。
  - **下一步**：把文档、版本和 Worker 任务绑定正式库，实现真实上传、派生预览及受控原件下载。库归档删除、检索、账号停用和 MCP 仍未接入。

- **2026-11-28 · 正式文档首版入库（Codex）**
  - 迁移 `004` 将文档绑定真实空间和知识库，登记首版、持久化尝试及派生产物。Gin 使用共享治理会话，GORM 通过复合外键与事务约束归属；Redis 只收到 `attempt_id`，Worker 在领取任务及写入结果前复查权限和租约。
  - `real` 文档页接通上传、查看列表和版本、查看尝试、重试、IR/切片只读和附件下载。PDF 只有 IR，不返回原件作为在线预览；管理视图不返回文档统计。正式内容不会从 `/v1` 导入。未确认提交失败的暂存对象保留，待可恢复的原件清理任务处理，避免误删已登记对象。
  - `real` REST 已返回 BM25 首版发布状态、已生效版本和发布统计。仅在后端开启发布且库关闭向量时生效。启用配置和联调记录见 [BM25 评测与联调记录](../../doc/bm25-evaluation.md#4-版本发布与撤下链路)。
  - **验证**：隔离真实 PostgreSQL 回归、`go vet`、Go 构建、Python 解析单测及原 `/v1` 冒烟通过。前端 lint、类型检查、40 条 Vitest 用例和 `real` 构建通过。`5179` 隔离 Chrome 冒烟使用 PostgreSQL、Redis、Python gRPC 和模拟 S3，验证浏览器上传解析、Viewer 预览及附件下载撤权。
  - **下一步**：补齐正式文档换版、撤下、批量任务、PDF 派生图片和可恢复的对象清理。

- **2026-11-28 · 真实 BM25 检索（Codex，F3-05）**：`real` 搜索页面接入正式会话 API；按空间、当前库权限与发布序号召回，从 PostgreSQL 复核正文和来源。当前仅搜索 BM25 已发布首版，完整中文评测、向量/RRF 和 MCP 未接入。
  - **验证**：隔离 PostgreSQL、Redis、OpenSearch 全量 Go 测试及 `go vet` 通过；覆盖授权失效、切换重查、同索引多库独立序号和索引换代。前端 lint、类型检查、40 条 Vitest 用例及 `real` 构建通过。独立 Chromium 冒烟验证正式上传、解析、发布、浏览器查询和诊断；仓库仍未安装 Playwright 或配置全量 E2E 套件。

- **2026-11-28 · 真实文档换版与紧急撤下（Codex，F2-01/F2-02）**：完成治理迁移 `007`、同文档新版上传和紧急撤下 REST、BM25 旧版关闭与发布切换，以及文档列表/详情的版本状态和操作约束。编辑者不能撤下，未发布新版不影响旧版；撤下立即排除在线检索但保留历史原件。
  - **验证**：隔离 PostgreSQL、Redis、OpenSearch 2.19.3 的 Go 回归、`go vet`、Go 构建、独立 Go-Python gRPC 契约测试均通过。前端 lint、类型检查、42 条 Vitest 用例及 `real` 构建通过。独立 Chromium 使用真实数据库、队列、解析和搜索服务，搭配模拟 S3，验证上传首版、上传新版、只搜到新版、列表撤下、详情状态和历史下载。未配置仓库全量 E2E。
  - **下一步**：补撤下投影的后台清理及受控恢复，再接同原件重解析与批量失败项重试。向量、图谱、MCP 和完整中文召回评测不在本次验收范围。

- **2026-11-28 · 撤下清理与受控恢复（Codex，F2-01/F2-02）**：迁移 `008` 持久化撤下清理进度；恢复复用最后生效版本，经清理、重投影、刷新和事务复核后生效。列表和详情支持发起恢复、轮询及再次紧急撤下。正文清理后保留防迟到写入的最小标记，不物理删除原件。
  - **验证**：隔离真实 PostgreSQL、Redis、OpenSearch 的 Go 回归与 `go vet` 通过，覆盖旧投影与旧清理的写版本冲突、恢复期间降权、二次撤下和同库重复哈希。前端 lint、类型检查、42 条 Vitest 用例及 `real` 构建通过。Chromium 使用真实依赖和模拟 S3 验证恢复前后同版本的检索可见性；未配置仓库全量 E2E。
  - **下一步**：接同原件重解析、批量任务和仅失败项重试。普通发布阻断的通用恢复、已失效标记的永久物理清理、向量、图谱和 MCP 仍未接入。

- **2026-11-28 · 同原件重解析与正式批次（Codex，F2-01/F2-02/F2-06）**：迁移 `009` 增加原件根版本引用及批次尝试关联。接通 `real` 的单篇重解析、批量上传和重解析（每批最多 20 项）、仅重试失败项。重试写入新尝试和子批次，父批次历史不变；同库重复项入批次但不写空文档；未提交的文件不生成后台任务。管理端显示批次完成情况和未提交数，关闭失败可重试关闭；Mock 也按明细关联的尝试推导新批次状态。
  - **验证**：真实 PostgreSQL 回归覆盖迁移、跨库隔离、同键重放、重复跳过、并发重试及旧版到新版的发布切换；Go 全量测试、`go vet` 和构建通过。前端 lint、类型检查、43 条 Vitest 用例及 `real` 构建通过。独立 Chromium 用真实 PostgreSQL、Redis、Python gRPC、OpenSearch 与模拟 S3 验证上传、失败项重试和重解析后的版本发布；仓库未配置全量 E2E。
  - **后续**：人工修改确认与切片维护由下一条完成。

- **2026-11-28 · 正式切片维护（Codex，F2-02/F2-04）**：迁移 `010` 支持权威切片单独修订、停用、恢复和历史；原件、IR 和来源定位保留。管理端打开切片抽屉，修订号冲突时保留本地草稿。上传新版、单篇和批量重解析在受理时复核人工修改；缺少确认返回 `409`，批量返受影响文档且不部分受理。BM25 异步投影按修订号和单调写版本收敛。
  - **验证**：隔离 PostgreSQL、Redis、OpenSearch 和 Python gRPC 的 `go test ./...`、`go vet ./...` 通过。真实 PostgreSQL 覆盖并发同修订号仅一次成功、Viewer 写入拒绝、跨库隔离、历史只读和三个入口的确认预检。OpenSearch 严格映射覆盖新旧正文及迟到写；独立 Chromium 用真实依赖和模拟 S3 验证切片维护、BM25 可见性、历史、单篇重解析确认。前端 lint、类型检查、43 条 Vitest 与 `real` 构建通过；未配置仓库全量 E2E。
  - **运维与后续**：已有 BM25 物理索引先补 `chunk_revision`，见 [升级步骤](../../doc/bm25-evaluation.md#7-人工修订投影与索引升级)。向量及图谱未接入；后续按 V1 计划推进文档元数据及其异步投影、模型配置和其他检索通道。

- **2026-11-28 · 扩展工厂与策略（Codex，后端）**：正式 gRPC 接入解析器工厂，现有 Worker 注入结构化切片策略。BM25、向量和图谱召回已注册，正式请求仍只使用 BM25 单通道。RRF、重排策略、首批模型协议、图谱抽取及统一出站均有实现和测试；向量及图谱召回通过真实 OpenSearch k-NN 与 Neo4j 联调。生产授权 `Gate`、多路调度、向量与图谱写入仍未接入，不开放管理端能力开关。实施清单、回归结果与接手入口见 [扩展工厂实现与验收](../../doc/extension-factories.md)。

## 3. 待确认问题（接真实后端前对齐）

> 接力过程中遇到**产品范围**或**后端真实契约不明确**的问题，登记在此表，**不要自行拍板或私自修改 `back/`**。

| 编号 | 模块 | 问题描述 | 建议默认值（当前 Mock/方案暂按此实现） | 状态 |
|---|---|---|---|---|
| Q-01 | 认证与 CSRF | 生产版管理 UI 的 Cookie 名称、同源部署下 CSRF 头名（如 `X-CSRF-Token`）及 Cookie 属性是否由 Go 主服务直接下发。 | Cookie 会话 + 双提交/接口返回 `csrf_token`，写请求带 `X-CSRF-Token`。 | 待确认 |
| Q-02 | PDF 预览和原件下载 | PDF 预览读取派生页，缺失时用 IR。Go 按 `doc.download` 和当前库访问权返回原件。 | 后端验收覆盖仅有预览权的 Viewer 和按库授予或撤销下载权。 | 契约已确定，待实现 |
| Q-03 | 检索高亮偏移单位 | `SearchHit.highlights: Array<[start, end]>` 在 JS `string.slice` 中按 UTF-16 码元计算；Go 后端若按 UTF-8 字节或 Unicode rune 计算，中英文混排会错位。 | 建议后端在序列化响应前按 UTF-16 码元下标输出，或返回预分段片段数组。 | 待确认 |
| Q-04 | 密码自助重置兜底 | 当企业环境未配置 SMTP（`invite_email=false`）时，是否关闭 `password_reset` 功能开关并由平台管理员在后台触发一次性重置链接。 | 是，当无邮件能力时关闭自助找回，通过 `/admin/users` 人工协查。 | 待确认 |
| Q-05 | 批量重解析人工修改预检 | 批量选择文档重解析（上限 20 篇）时，是否由 `POST .../batches` 遇到任一含人工修改的文档直接返回 409 并附清单摘要，而非逐篇调 `manual-changes`。 | 后端一次返回受影响文档摘要，前端汇总后一次确认；未确认不创建批次。 | 已实现，见 [REST 契约](02-api-contract.md#36-批次) |

---

## 4. 交接日志（Handover Log）

> 每次完成任务或余额/上下文将尽暂停时，在末尾追加一条记录。

### 模板
```markdown
- **日期 / 模型**：YYYY-MM-DD HH:mm / <Model Name>
- **完成任务**：Fx-yy（或部分进度说明）
- **主要改动文件**：`front/...`
- **门禁结果**：lint / typecheck / test / build / e2e
- **未决问题 / 备注**：...
- **下一棒建议**：接着执行 Fx-zz，注意...
```

### 记录

- **2026-11-29 · 正式公开链接导入（Codex）**
  - F2-02 的公开 URL 入口已对接正式 `/api/v1`。网页正文落为 Markdown 快照，受支持的直链复用原件解析。提交响应返回持久化首版，管理端跳到解析时间线。
  - PostgreSQL 迁移 `014_document_url_import.sql` 写入来源与操作键。解析重试使用快照。抓取时逐跳验证地址。
  - 隔离 PostgreSQL 验证迁移、权限、来源筛选、并发同键和解析登记。Go 单测覆盖 HTTP/HTTPS、TLS 主机校验、地址拒绝与内容限制。前端 lint、类型检查、44 条测试及正式模式构建通过。
  - 本机 DNS 将公开域名解析为 `198.18.0.0/15` 保留地址，触发出站拒绝。在部署环境使用真实公网 DNS 验收静态网页和 PDF 的完整链路。
- **2026-11-28 02:35 / Gemini 4 Neon (High)**
  - **完成任务**：前端全量方案文档落盘（尚未启动编码）
  - **主要改动文件**：
    - `front/README.md`
    - `front/docs/README.md`
    - `front/docs/01-architecture.md`
    - `front/docs/02-api-contract.md`
    - `front/docs/03-pages.md`
    - `front/docs/04-tasks.md`
  - **门禁结果**：纯文档阶段，未初始化 Node 工程（尚未生成 `package.json`）。
  - **未决问题 / 备注**：`04 §3` 登记了 Q-01 ~ Q-05 共 5 个接入真实 Go 后端前需确认的细节；当前已支持 `mock` 与基于 `back/` 5 个既有 `/v1/**` 接口的 `hybrid` 双模式设计。
  - **下一棒建议**：从 **`F0-01`** 开始按序执行阶段 F0。先读 `front/docs/README.md` 和 `01-architecture.md`，初始化 Vite + React + TypeScript + Ant Design + Vitest + MSW 工程骨架。
- **2026-11-28 02:45 / Gemini 4 Neon (High)**
  - **完成任务**：`F0-01`、`F0-02`、`F0-03`、`F0-04`
  - **主要改动文件**：
    - `front/package.json`、`front/vite.config.ts`、`front/vitest.config.ts`、`front/tsconfig.*.json`、`front/eslint.config.js`、`front/.prettierrc`、`front/.gitignore`、`front/.env.example`、`front/.env.hybrid`、`front/public/mockServiceWorker.js`、`front/README.md`
    - `front/index.html`、`front/src/main.tsx`、`front/src/app/App.tsx`、`front/src/styles/global.css`、`front/src/locales/zh-CN.ts`、`front/tests/setup.ts`
    - `front/src/api/types/*`（18 个契约类型文件）、`front/src/api/errors.ts`、`front/src/api/http.ts`、`front/src/api/upload.ts`、`front/src/api/mode.ts`、`front/src/api/paths.ts`、`front/src/api/queryKeys.ts`、`front/src/api/index.ts`
    - `front/src/api/services/*`（16 个目标契约服务模块）、`front/src/api/legacy/*`（existing Go `/v1` 适配器）
    - `front/src/utils/*`（`format.ts`、`locator.ts`、`safeRedirect.ts`、`status.ts`、`file.ts`）与 9 个单测文件
  - **门禁结果**：`npm run lint` 通过；`npm run typecheck` 通过；`npm run test` 9 个文件 24 条用例全部通过；`npm run build` 成功（`dist/assets/index-*.js` 222.92 kB / gzip 71.03 kB）；构建产物扫描 `KNOWLEDGE_TEST_TOKEN` 命中 0 次。
  - **未决问题 / 备注**：`antd` 为 6.7.2（原生兼容 React 19，无需额外 patch 包）；`eslint` 锁定 `^9.22.0` 以兼容 `eslint-plugin-jsx-a11y`。`vitest` 下 `sha256Hex` 使用 `ArrayBuffer.isView` 避免 jsdom 跨 realm `Uint8Array` 判断失效。
  - **下一棒建议**：从 **`F0-05`** 开始编写 `src/mocks/db.ts`、`seed.ts`、`simulate.ts` 与全部 MSW handlers，随后按序完成 `F0-06` ~ `F0-10`。
- **2026-11-28 03:00 / Gemini 4 Neon (High)**
  - **完成任务**：`F0-05`、`F0-06`、`F0-07`
  - **主要改动文件**：
    - `front/src/mocks/permissions.ts`、`seed.ts`、`db.ts`、`simulate.ts`、`browser.ts`、`node.ts`、`handlers/*`（11 个模块）及 `handlers.test.ts`
    - `front/src/stores/session.ts`、`ui.ts`；`front/src/hooks/*`（6 个 hooks）；`front/src/components/auth/Can.tsx`（含单测）
    - `front/src/app/providers.tsx`、`guards.tsx`（含单测）、`router.tsx`、`App.tsx`、`layouts/*`（4 套布局壳）；`front/src/main.tsx`
    - `front/src/components/layout/HybridModeBanner.tsx`、`front/src/components/common/PlaceholderPage.tsx`、`front/src/features/system/pages/*`（P-28 异常与无空间页）；`front/tests/setup.ts`
  - **门禁结果**：`npm run lint` 通过；`npm run typecheck` 通过；`npm run test` 12 个文件 30 条用例全部通过；`VITE_API_MODE=real npm run build` 通过且扫描 `dist/assets/*.js` 确认 `Mock#Passw0rd!`、`mockServiceWorker`、`KNOWLEDGE_TEST_TOKEN` 均为 0 命中。
  - **未决问题 / 备注**：Vitest jsdom 下 `undici` 对 `jsdom` `FormData` 的 multipart 边界解析存在差异，已在 `src/mocks/handlers/helpers.ts` 实现 `parseUploadMultipart`（浏览器走原生 `request.formData()`，测试环境回退边界解析）。`dist/assets/index-*.js` 当前主包 gzip 334.64 kB，F7-02 时可按需拆分 vendor chunk。
  - **下一棒建议**：从 **`F0-08`** 开始实现基础共享组件库（`StatusTag`、`ConfirmDangerModal`、`SecretRevealModal`、`LocatorBadge`、`CursorPagination` 等），随后完成 `F0-09`、`F0-10` 结束阶段 F0。
- **2026-11-28 03:20**
  - **完成任务**：全量官网落地页 (`/`) + `P-01` ~ `P-28` 所有控制台/平台管理页、`F0-08`/`F0-09`、`F1`~`F6`（除现场联调 `F2-07`）、`F7-01`~`F7-03`（含 `BroadcastChannel('mk-session')` 多标签页登出同步与 `front/deploy/nginx.conf.example`）。
  - **主要改动文件**：
    - `front/src/features/landing/pages/LandingPage.tsx`、`LandingPage.css`（官方产品网站 `/`；控制台重路由至 `/workspace`）
    - `front/src/components/{status,layout,modal,common,metadata,document,model,audit}/*`
    - `front/src/features/{auth,profile,spaces,knowledge-bases,documents,preview,chunks,batches,search,graph,metadata-schema,members,mcp-tokens,models,audit,platform,health}/*`
    - `front/src/app/{router.tsx,providers.tsx,layouts/AppShell.tsx}`、`front/src/features/system/pages/NoSpacePage.tsx`、`front/deploy/nginx.conf.example`、`front/tests/setup.ts`
  - **门禁结果**：`npm run lint` 通过（0 错 0 警告）；`npm run typecheck` 通过（0 错）；`npm run test` 15 个测试文件 33 条用例全部通过；`VITE_API_MODE=real npm run build` 成功（`dist/assets/index-*.js` gzip 338.97 kB ≤ 450 KB，`pdfjs-dist` 与页面按路由懒加载拆分），产物扫描 `Mock#Passw0rd!`、`mockServiceWorker`、`KNOWLEDGE_TEST_TOKEN`、`PlaceholderPage` 均为 0 命中。
  - **未决问题 / 备注**：尚未配置运行真实浏览器 E2E 套件（`F0-10` / `F7-05`）与覆盖率统计脚本（`F7-04`），也未连接现场运行中的 Go+Python 后端执行 `F2-07` 手工联调。
  - **下一棒建议**：可运行 `npm run dev` 在浏览器打开 `http://127.0.0.1:5173/` 预览官网并经 `/login` 进入全部控制台功能，或在启动后端后执行 `F2-07` 联调与补充 `tests/e2e/*.spec.ts`。
- **2026-11-28 / Codex · 工厂运行契约**
  - **完成任务**：补齐首批扩展工厂的配置声明、健康检查、进程内限额和脱敏指标。解析状态走内部 gRPC，已接入工厂的计数由 Go 日志工厂采集；未修改管理端 API 或开放新开关。
  - **门禁结果**：Go 测试和 `vet`、12 条 Python 用例、隔离全链路冒烟、真实 OpenSearch k-NN 和 Neo4j 的新增探针均通过。Windows `-race` 运行环境限制见 [扩展工厂实现与验收](../../doc/extension-factories.md)。
  - **后续范围**：生产 BYOK 授权和密钥、向量与图谱写入、多路检索编排另行接入；工厂实现不代表 V1 GA。
- **2026-11-29 00:21 · 前后端联调与展示收口（P0/P1 全量对齐）**
  - **后端修复**：
    - `back/internal/governance/httpapi/documents.go`：移除 `documentChunks` 中 `status=disabled` / `edited=true` 的残留提前返回空列表逻辑，使切片筛选查询生效；补充 `back/internal/governance/httpapi/chunks_integration_test.go` 回归断言。
    - `back/internal/governance/model.go`、`back/internal/governance/pgstore/store.go`、`back/internal/governance/httpapi/dto.go`：在 `ListSpaces` 查询及 `adminSpaceDTO` 中补齐真实 `kb_count` 统计（过滤 `status<>'deleting'`）；补充 `back/internal/governance/httpapi/kb_integration_test.go` 断言。
  - **前端修复**：
    - `front/src/features/knowledge-bases/pages/KbListPage.tsx`：`real` 模式新建知识库默认仅勾选 `bm25` 并禁用未开放的 `vector` / `graph` 通道；统一卡片标题与列表视图的详情入口跳转逻辑（使用 `entry`）。
    - `front/src/app/layouts/AppShell.tsx`、`front/src/features/profile/pages/ProfilePage.tsx`：`real` 模式下隐藏未开放的平台管理子项（`/admin/users`、`/admin/endpoints`、`/admin/health`、`/admin/audit`）及 `/me?tab=tokens`；个人中心在 `real` 模式下仅展示只读账号与所属空间信息，不触发 404 请求；帮助抽屉根据 `capabilities.upload.allowed_extensions` 动态展示支持格式与接入说明。
    - `front/src/features/knowledge-bases/pages/KbOverviewPage.tsx`：无 `kb.update_settings` 权限时不渲染永久骨架屏与 `/settings` 死链，改为展示可见性、通道及有效访问权限摘要；未启用图谱时第 4 指标卡改为展示文档处理中/失败/撤下统计并跳往文档列表。
    - `front/src/features/platform/pages/AdminSpacesPage.tsx`：「重发首位 Owner 邀请」支持弹窗编辑并替换受邀邮箱；`real` 模式下隐藏无操作的空「操作」列。
    - `front/src/features/documents/pages/DocumentDetailPage.tsx`、`DocumentListPage.tsx`、`SpaceOverviewPage.tsx`：切片同步列按通道按需展示；处理时间线在 `stages` 为空时展示 Attempt 摘要与版本错误信息；按 `capabilities` 隐藏未开放的图谱列、图谱 Tab、静态元数据表单及空间概览 0 值占位卡片，文档格式筛选项优先读取 `capabilities.upload.allowed_extensions`。
  - **验证结果**：
    - Go：`gofmt -l` 无差异、`go vet ./...` 通过、`go test -v ./...` 非集成单测通过（因未设置 `KNOWLEDGE_GOVERNANCE_TEST_DATABASE_URL` 等隔离测试实例环境变量，PostgreSQL / OpenSearch / Redis 集成测试自动 `SKIP`，待接入隔离测试实例后跑通新增回归断言）。
    - 前端：`npm run lint`、`npm run typecheck`、`npm run test`、`npm run build`、`VITE_API_MODE=real npm run build` 全部通过。

- **2026-11-29 · 双解析策略落地（Codex）**
  - **后端：** 新增 `grpc_v1` 与 `opensandbox_v1` Strategy/Router/Controller；OpenSandbox 通过一次性沙盒执行 `parser_worker/sandbox_task.py`，只交换原件和 IR Protobuf，不接触业务中间件。正式 `DocumentAttempt` 保存 `parser_strategy_id` 与 `parser_config_version`，策略切换不影响已入队任务。
  - **管理端：** `/admin/parser`、`PUT /admin/parser`、`POST /admin/parser/test` 已接入；系统健康页增加解析模式查看、合成测试和切换操作，Mock 契约同步更新。
  - **部署：** `back/.env.example` 和 `back/compose.yaml` 增加 OpenSandbox 参数；关键项不完整时仅启用 gRPC，不自动回退。
  - **门禁结果：** Go `go test ./...`、`go vet ./...`、前端 `npm run typecheck`、`npm run lint`、`npm run test -- --run`、`npm run build` 通过。当前机器无可用 Python 3.12 环境，Python 单测未执行；无 Docker CLI，未执行镜像/Compose 实际启动验收。
  - **下一棒建议：** 在具备 Python 3.12 和 OpenSandbox 的环境中构建解析镜像，填写 `KNOWLEDGE_OPENSANDBOX_*`，先从管理端执行合成测试，再上传 PDF/DOCX/XLSX/MD 各一份验证双策略结果一致性。

- **2026-11-30 · 本地文件并行上传和断点续传（Codex）**
  - 正式管理端的首版、换版和批次上传使用持久化会话及 S3 Multipart。分片为 8 MiB，同一文件最多并行 3 片。会话有效期 24 小时，重选同一原件后只补缺片。批量失败保留原批次供重试，在同一标签页刷新后重选原批文件与原登记参数。校验完整原件后原子登记版本和解析尝试。
  - 本地文件和 URL 文件直链默认 64 MiB，可配 1–128 MiB。URL 网页响应默认 4 MiB，可配 1–16 MiB。解析保留独立的时限和内容预算。
  - 隔离 PostgreSQL 17、Moto S3 和常驻 Python gRPC 回归通过。覆盖超过 16 MiB 的原件续传和切片、缺片拒绝、权限、摘要校验、合并后恢复、幂等、过期后新建会话、批次重复处理和人工修改确认。前端 lint、类型检查、45 条 Vitest 用例和正式模式构建通过。Chrome 使用隔离 PostgreSQL、Redis、Moto S3 和 Python gRPC，验证单文件刷新后只补缺片并产生实际切片，以及逆序重选原批文件后恢复同一批次。生产 MinIO/S3 和 OpenSandbox 待部署验收。
