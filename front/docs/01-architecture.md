# 01 前端架构与工程规范

> 本文是实现约束。与 02（接口契约）、03（页面规格）冲突时：接口以 02 为准，交互以 03 为准，工程做法以本文为准。

## 1. 目标与边界

### 1.1 管理端要做什么（对应产品方案 §4.2.1 P0）

| 产品 P0 功能域 | 前端承载 | 页面（见 03） |
|---|---|---|
| 1 账号、空间与权限 | 登录、接受邀请、密码、空间切换、成员/邀请、角色 | P-01~P-04、P-17、P-27 |
| 2 管理 UI 与管理 API | 全部管理页面；分页/筛选/校验/错误/权限拒绝反馈 | 全部 |
| 3 知识库管理 | KB 列表/创建/编辑/归档/删除、索引配置、状态与进度 | P-06、P-07、P-16 |
| 4 文档和原始文件 | 上传/粘贴/URL、详情、预览/下载、重解析、删除、标签/元数据 | P-08、P-09、P-11 |
| 5 异步处理与任务治理 | 处理时间线、Attempt、重试/取消、批次 | P-09（时间线）、P-12 |
| 7 分块、模型与索引 | 切片查看、Profile 配置、重建提示 | P-09（切片）、P-10、P-16 |
| 8 基础检索与引用 | 检索调试、通道诊断、引用定位 | P-13、P-11 |
| 9 基础知识图谱 | 实体/关系列表、详情、证据来源（**无画布**） | P-14 |
| 10 只读 MCP | MCP Token 管理（范围/工具/限流/轮换/吊销/用量） | P-18 |
| 11 模型 Provider 与 BYOK | 外发授权、凭证、端点、连接测试、数据外发说明 | P-19、P-24 |
| 12 安全、可观测、运维 | 审计日志、系统健康 | P-20、P-25、P-26 |
| §4.2.3 V1 文档维护 | 换版与撤下、批量上传/重解析/仅重试失败、单 Chunk 停用与恢复 | P-08、P-09、P-10、P-12 |

### 1.2 明确不做（V1）

- 聊天/问答界面、Agent、会话、技能（产品 P2）。
- 交互式图谱画布（P1）、检索评测工作台 UI（P1）、FAQ 专用类型（P1）、目录树与批量归类/批量标签（P1）、Chunk 拆分/合并（P1）、解析试跑（P1）、数据源同步（P1）、批量导出原件（P1）、MCP `ask_knowledge`（P1）。
- 移动端适配（V1 只保证桌面 ≥1280px 完整可用，≥1024px 可用）。
- 任意 Cypher 输入框（永远不做）。

P1 项在界面中**不出现**，除非 03 明确要求放一个禁用占位。

## 2. 技术栈与版本策略

| 类别 | 选型 | 理由 / 约束 |
|---|---|---|
| 语言 | TypeScript（`strict: true`） | 契约类型化，接力时靠类型发现错误 |
| 框架 | React 19 | 生态成熟，各模型熟悉度高 |
| 构建 | Vite（当前稳定大版本）+ `@vitejs/plugin-react` | 开发代理可在服务端注入令牌（§4.3） |
| UI 组件 | Ant Design（当前稳定大版本，≥5.20）+ `@ant-design/icons` | 企业后台表格/表单/上传/抽屉齐全，自带 zh_CN |
| 路由 | `react-router`（v7，使用 `createBrowserRouter` data router 模式，不使用框架模式/SSR） | |
| 服务端状态 | `@tanstack/react-query` v5 | 缓存、轮询、失效、重试 |
| 客户端状态 | `zustand` v5 | 仅会话与 UI 偏好；**禁止**把服务端数据复制进 zustand |
| 表单校验 | antd `Form` + `zod`（共享 schema，见 §12） | |
| 日期 | `dayjs`（antd 依赖）+ `relativeTime`、`zh-cn` locale | |
| Mock | `msw` v2（浏览器 Service Worker + Node 测试） | |
| Markdown 预览 | `react-markdown`（`skipHtml`，不启用 rehype-raw） | 安全，见 §14 |
| PDF 预览 | Go 授权后返回派生页图片 | 支持按页定位，缺少派生页时使用 IR |
| 文本 diff | `diff`（`diffWordsWithSpace` / `diffLines`） | Chunk 修订对比 |
| HTML 净化 | `dompurify`（仅当后端返回 HTML 时使用；默认不需要） | |
| 长列表 | antd Table `virtual` 或 `@tanstack/react-virtual` | 切片列表 > 200 条时 |
| 单元测试 | `vitest` + `@testing-library/react` + `@testing-library/user-event` + `jsdom` | |
| E2E | `@playwright/test`（mock 模式跑） | |
| 代码规范 | ESLint（flat config，typescript-eslint、react-hooks、jsx-a11y）+ Prettier | |
| 包管理 | npm（本机 Node 24 / npm 11 已验证存在；未安装 pnpm） | 提交 `package-lock.json` |

版本策略：初始化时安装各库**当前稳定版**，记录在 `package.json`；不要使用 `latest`/`*` 范围以外的预发布版本。若某库大版本 API 与本文示例不同，以官方文档为准并在 04 交接日志注明。

## 3. 目录结构

```text
front/
├─ docs/                       # 本方案（实施依据）
├─ public/
│  └─ mockServiceWorker.js     # `npx msw init public` 生成
├─ src/
│  ├─ main.tsx                 # 入口：按模式启动 MSW → 渲染 <App/>
│  ├─ app/
│  │  ├─ App.tsx               # Providers + RouterProvider
│  │  ├─ providers.tsx         # QueryClient、ConfigProvider(antd 主题/locale)、AntdApp(message/modal 上下文)
│  │  ├─ router.tsx            # 路由表（懒加载页面）
│  │  ├─ guards.tsx            # RequireAuth、RequireSpace、RequirePermission、RequirePlatformAdmin
│  │  └─ layouts/
│  │     ├─ AuthLayout.tsx     # 登录/邀请/重置密码
│  │     ├─ AppShell.tsx       # 顶栏 + 侧栏 + 内容区（空间级）
│  │     ├─ KbLayout.tsx       # 知识库头部 + 二级 Tabs
│  │     └─ AdminLayout.tsx    # 平台管理
│  ├─ api/
│  │  ├─ http.ts               # fetch 封装、CSRF、超时、错误归一化
│  │  ├─ upload.ts             # XHR 上传（进度、取消、429 退避）
│  │  ├─ errors.ts             # ApiError 类、错误码、normalizeError()
│  │  ├─ mode.ts               # 读取 VITE_API_MODE
│  │  ├─ paths.ts              # URL 构造：spaceBase()、kbBase()
│  │  ├─ queryKeys.ts          # TanStack Query key 工厂
│  │  ├─ index.ts              # 按模式组装 api 对象（target 或 legacy 混合）
│  │  ├─ types/                # 与 02 文档 §4 一一对应
│  │  │  ├─ common.ts  auth.ts  system.ts  kb.ts  document.ts  chunk.ts  preview.ts
│  │  │  ├─ batch.ts   search.ts graph.ts  member.ts mcp.ts  model.ts  audit.ts  health.ts
│  │  ├─ services/             # 目标契约实现：authApi、spacesApi、kbApi、documentsApi ...
│  │  └─ legacy/               # 现有 Go 开发接口适配器（hybrid 模式）
│  │     ├─ legacyTypes.ts     # 后端原样结构 Version/Chunk/Source
│  │     ├─ legacyMappers.ts   # 映射为目标类型（纯函数，必须有单测）
│  │     └─ legacyDocuments.ts # 实现 documentsApi/versionsApi/chunksApi 的子集
│  ├─ mocks/
│  │  ├─ browser.ts            # setupWorker
│  │  ├─ node.ts               # setupServer（测试用）
│  │  ├─ db.ts                 # 内存数据库 + localStorage 持久化（可重置）
│  │  ├─ seed.ts               # 种子数据（见 02 §7）
│  │  ├─ simulate.ts           # 处理状态按时间推进的模拟器
│  │  └─ handlers/             # 按模块拆分：auth.ts spaces.ts kb.ts documents.ts ...
│  ├─ features/                # 按业务域组织；每个域内 pages/ components/ hooks.ts schemas.ts
│  │  ├─ auth/  spaces/  knowledge-bases/  documents/  chunks/  preview/  batches/
│  │  ├─ search/  graph/  metadata-schema/  members/  mcp-tokens/  models/
│  │  ├─ audit/  platform/  health/  profile/
│  ├─ components/              # 跨域共享组件（规格见 03 §共享组件）
│  ├─ hooks/                   # usePermission、useCurrentSpace、useCurrentKb、useUrlState、useBeforeUnload
│  ├─ stores/                  # session.ts（当前用户/成员关系）、ui.ts（侧栏折叠、表格密度）
│  ├─ utils/                   # format.ts（字节/时间/数字）、locator.ts、file.ts（扩展名/sha256）、safeRedirect.ts
│  ├─ locales/zh-CN.ts         # 全部界面文案
│  ├─ styles/global.css
│  └─ vite-env.d.ts
├─ tests/
│  ├─ setup.ts                 # vitest：jsdom、msw/node、RTL 清理
│  └─ e2e/                     # playwright 用例
├─ index.html
├─ .env.example
├─ eslint.config.js
├─ .prettierrc
├─ playwright.config.ts
├─ tsconfig.json / tsconfig.app.json / tsconfig.node.json
├─ vite.config.ts
└─ package.json
```

规则：
- 导入别名 `@/` → `src/`。
- `features/*` 之间**不要互相导入页面**；共享内容上移到 `components/`、`hooks/`、`api/`。
- 一个组件一个文件，文件名 PascalCase；hooks 文件 camelCase。

## 4. 运行模式与环境变量

### 4.1 三种模式

| `VITE_API_MODE` | 说明 | MSW | 适用阶段 |
|---|---|---|---|
| `mock`（默认） | 全部请求由 MSW 模拟目标契约 | 启动，拦截 `/api/**` | 后端未实现时开发全部页面；E2E |
| `hybrid` | 文档上传/版本列表/切片预览/重试走**现有 Go 开发接口** `/v1/**`（经 Vite 代理），其余功能走 MSW | 启动，只拦截 `/api/**`，`/v1/**` 透传（`onUnhandledRequest: 'bypass'`） | 现在就能和真实后端联调入库链路 |
| `real` | 全部走目标契约 `/api/v1/**` | 不启动 | 后端按 02 实现后 |

hybrid 模式下：
- 空间/知识库固定为 `VITE_DEV_SPACE_ID`/`VITE_DEV_KB_ID`（默认 `dev-space`/`dev-library`，与后端默认一致）。Mock 种子只生成这一对空间/KB，当前用户为 owner。
- `GET /api/v1/system/capabilities` 由 hybrid 能力提供器返回：`upload/versions/retry/pdf_preview?` 等 legacy 支持的特性为 `true`，其余文档特性（`chunk_edit`、`withdraw`、`text_import` 等）为 `false`。页面据此禁用按钮并提示“后端尚未提供（hybrid 模式）”。详见 02 §2.3。

### 4.2 环境变量（`.env.example`）

```dotenv
# ---- 客户端可见（会打进前端包，禁止放任何密钥）----
VITE_API_MODE=mock              # mock | hybrid | real
VITE_DEV_SPACE_ID=dev-space     # hybrid 模式固定空间
VITE_DEV_KB_ID=dev-library      # hybrid 模式固定知识库
VITE_MCP_PUBLIC_URL=            # 可选：MCP 端点对外地址，仅用于展示客户端配置片段；为空则用后端返回值

# ---- 仅 Vite 开发服务器（Node 侧）读取，不会进入前端包 ----
KNOWLEDGE_TEST_TOKEN=           # 与后端同名变量一致；由代理注入 Authorization 头
LEGACY_API_TARGET=http://127.0.0.1:8091
API_TARGET=http://127.0.0.1:8091
```

`.env.local` 放本机真实值，必须加入 `.gitignore`。

### 4.3 Vite 配置（代理在服务端注入令牌）

现有后端用 `Authorization: Bearer $KNOWLEDGE_TEST_TOKEN` 鉴权。**令牌不得出现在浏览器包或 localStorage**，由 Vite 开发代理在 Node 侧注入：

```ts
// vite.config.ts（示意，实施时按 Vite 当前版本调整）
import { defineConfig, loadEnv } from 'vite';
import react from '@vitejs/plugin-react';
import { fileURLToPath, URL } from 'node:url';

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), ''); // '' = 读取全部变量（仅 Node 侧使用）
  const legacyTarget = env.LEGACY_API_TARGET || 'http://127.0.0.1:8091';
  const apiTarget = env.API_TARGET || 'http://127.0.0.1:8091';
  const injectDevToken = (proxy: any) => {
    proxy.on('proxyReq', (proxyReq: any) => {
      if (env.KNOWLEDGE_TEST_TOKEN) proxyReq.setHeader('Authorization', `Bearer ${env.KNOWLEDGE_TEST_TOKEN}`);
    });
  };
  return {
    plugins: [react()],
    resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
    server: {
      host: '127.0.0.1',
      port: 5173,
      strictPort: true,
      proxy: {
        '/v1': { target: legacyTarget, configure: injectDevToken },   // 现有开发接口
        '/healthz': { target: legacyTarget },
        '/api': { target: apiTarget },                                 // 目标契约（real 模式）
      },
    },
    build: { sourcemap: true, chunkSizeWarningLimit: 900 },
  };
});
```

> 注意：后端开发服务要求监听回环地址（`127.0.0.1:8091`），因此前端 dev server 也绑定 `127.0.0.1`。

### 4.4 入口启动顺序（`main.tsx`）

```ts
async function bootstrap() {
  const mode = import.meta.env.VITE_API_MODE ?? 'mock';
  if (mode === 'mock' || mode === 'hybrid') {
    const { worker } = await import('@/mocks/browser');
    await worker.start({ onUnhandledRequest: 'bypass', serviceWorker: { url: '/mockServiceWorker.js' } });
  }
  createRoot(document.getElementById('root')!).render(<App />);
}
bootstrap();
```

生产构建 `VITE_API_MODE` 必须为 `real`；`src/mocks/**` 只能被动态导入，确保 tree-shaking 后不进入生产包（在 F7 用 `npm run build` + 检查产物验证）。

## 5. 路由设计

所有页面组件用 `lazy()` 懒加载。路由参数统一命名：`spaceId`、`kbId`、`docId`、`batchId`、`entityId`。

| 路径 | 页面 | 守卫 | 规格 |
|---|---|---|---|
| `/` | 产品官网落地页（含核心架构、只读 MCP、安全模型与控制台入口） | 无（公开访问） | 官网 |
| `/login` | 登录 | 已登录则跳转 `/workspace` | P-01 |
| `/invite/:token` | 接受邀请 | 无 | P-02 |
| `/forgot-password`、`/reset-password?token=` | 找回/重置密码 | 无；功能开关 `password_reset` | P-03 |
| `/workspace` | 重定向：最近使用空间（localStorage `mk.lastSpaceId` 且仍有成员关系）→ 第一个空间 → `/no-space` | RequireAuth | P-04 |
| `/no-space` | 无空间提示（平台管理员显示“去创建空间”） | RequireAuth | P-28 |
| `/s/:spaceId/overview` | 空间概览 | RequireSpace | P-05 |
| `/s/:spaceId/kb` | 知识库列表 | RequireSpace | P-06 |
| `/s/:spaceId/kb/:kbId` | 重定向到 `documents` | | |
| `/s/:spaceId/kb/:kbId/overview` | KB 概览 | RequireSpace | P-07 |
| `/s/:spaceId/kb/:kbId/documents` | 文档列表 | RequireSpace | P-08 |
| `/s/:spaceId/kb/:kbId/documents/:docId` | 文档详情（`?tab=&version=&chunk=`） | RequireSpace | P-09 |
| `/s/:spaceId/kb/:kbId/batches` | 批次列表 | `batch.view` | P-12 |
| `/s/:spaceId/kb/:kbId/batches/:batchId` | 批次详情 | `batch.view` | P-12 |
| `/s/:spaceId/kb/:kbId/search` | KB 内检索调试（预选当前 KB） | `search.debug` | P-13 |
| `/s/:spaceId/kb/:kbId/graph` | 图谱实体/关系 | `graph.view` + KB 图谱启用 | P-14 |
| `/s/:spaceId/kb/:kbId/graph/entities/:entityId` | 实体详情 | `graph.view` | P-14 |
| `/s/:spaceId/kb/:kbId/schema` | 元数据字段 | `kb.view`（编辑需 `schema.manage`） | P-15 |
| `/s/:spaceId/kb/:kbId/settings` | KB 设置 | `kb.update_settings` | P-16 |
| `/s/:spaceId/search` | 空间级检索调试（可多选 KB） | `search.debug` | P-13 |
| `/s/:spaceId/members` | 成员与邀请 | `member.view` | P-17 |
| `/s/:spaceId/mcp-tokens` | MCP 访问 | `mcp.view` | P-18 |
| `/s/:spaceId/models` | 模型与凭证（`?tab=egress|credentials|endpoints`） | `model.view` | P-19 |
| `/s/:spaceId/audit` | 空间审计 | `audit.view` | P-20 |
| `/s/:spaceId/settings` | 空间设置 | `space.update` | P-21 |
| `/admin/spaces` | 平台：空间 | platform_admin | P-22 |
| `/admin/users` | 平台：用户 | platform_admin | P-23 |
| `/admin/endpoints` | 平台：模型端点 | platform_admin | P-24 |
| `/admin/health` | 平台：系统健康 | platform_admin | P-25 |
| `/admin/audit` | 平台：审计 | platform_admin | P-26 |
| `/me` | 个人中心（`?tab=profile|password|tokens`） | RequireAuth | P-27 |
| `/403`、`*` | 无权限 / 404 | | P-28 |

守卫行为：
- `RequireAuth`：会话未加载显示全屏 Spin；未登录跳转 `/login?redirect=<当前路径>`。
- `RequireSpace`：`spaceId` 不在当前用户成员关系中 → `/403`（不要暴露空间是否存在）。成功后写 `mk.lastSpaceId`。
- `RequirePermission(perm)`：缺权限 → 渲染内嵌 403 结果页（保留壳与导航）。
- 路由级 `errorElement`：渲染 ErrorBoundary（显示错误摘要、request_id、重试、返回首页）。

## 6. 布局与导航

### 6.1 AppShell（空间级）

```text
┌──────────────────────────────────────────────────────────────────────────┐
│ ◆ MyAI Knowledge │ [空间：研发中心 ▾]                      [?] [张三 ▾] │  顶栏 56px
├──────────────┬───────────────────────────────────────────────────────────┤
│ 概览         │  面包屑：研发中心 / 知识库 / 员工制度库 / 文档             │
│ 知识库       │ ┌───────────────────────────────────────────────────────┐ │
│ 检索调试     │ │  页面内容（PageHeader + 主体）                        │ │
│ MCP 访问     │ │                                                       │ │
│ 模型与凭证   │ └───────────────────────────────────────────────────────┘ │
│ 成员         │                                                           │
│ 审计日志     │                                                           │
│ 空间设置     │                                                           │
│ ──────────   │                                                           │
│ « 折叠       │                                                           │
└──────────────┴───────────────────────────────────────────────────────────┘
```

- 侧栏宽 208px，可折叠到 64px（状态存 `ui` store + localStorage）。
- 菜单项按权限显示：无 `mcp.view` 不显示“MCP 访问”，以此类推。
- 空间切换下拉：列出全部成员关系（空间名 + 角色 Tag），>8 个时顶部带搜索框；切换后跳转到新空间的 `/overview`，并清理 Query 缓存中旧空间的数据（`queryClient.removeQueries({ queryKey: ['spaces', oldId] })`）。
- 用户菜单：个人中心、我的 API Token、平台管理（仅平台管理员）、mock 模式下额外“重置 Mock 数据”、退出登录。
- 顶栏 `[?]`：帮助抽屉（链接到格式支持说明、MCP 接入说明，内容为静态文案）。

### 6.2 KbLayout（知识库内）

```text
│ ← 知识库列表   员工制度库  [生效 128 篇] [处理中 3] [失败 1]   [上传文档 ▾] │
│ 概览 | 文档 | 批次 | 检索调试 | 图谱 | 元数据字段 | 设置                 │
```

- 二级导航使用 antd `Tabs`（`type="line"`），与 URL 同步（点击即 `navigate`）。
- “图谱”Tab：KB `channels.graph=false` 时仍显示但内容为引导卡片（“图谱未启用，可在设置中开启”，有权限才显示按钮）。
- “设置”Tab：无 `kb.update_settings` 时隐藏。
- 头部统计数字来自 `GET kb`，可点击跳到文档列表并带上对应筛选。

### 6.3 AdminLayout

独立侧栏：空间、用户、模型端点、系统健康、审计日志；顶栏左侧显示“平台管理”，右侧“返回空间”。

## 7. 状态管理

| 状态类型 | 放哪里 | 示例 |
|---|---|---|
| 服务端数据 | TanStack Query | 文档列表、KB 详情、成员 |
| 会话 | zustand `session` store（由 `/auth/me` 查询结果同步，不单独请求） | 当前用户、成员关系、权限、csrf |
| UI 偏好 | zustand `ui` store + localStorage | 侧栏折叠、表格密度、检索调试面板布局 |
| 可分享的页面状态 | URL query（`useUrlState`） | 筛选、分页游标、Tab、选中版本、选中 chunk |
| 临时表单 | antd Form | |
| 上传队列 | 组件内 `useReducer`（上传抽屉生命周期内）；跨页面保留不做 | |

### 7.1 QueryClient 默认值

```ts
new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      gcTime: 5 * 60_000,
      refetchOnWindowFocus: true,
      retry: (count, err) => isRetryable(err) && count < 2,   // 仅 network_error/timeout/5xx 重试
    },
    mutations: { retry: 0 },
  },
});
```

### 7.2 Query Key 规范（`src/api/queryKeys.ts`）

层级以空间为根，切换空间时可整体清除：

```ts
export const qk = {
  me: ['me'] as const,
  capabilities: ['capabilities'] as const,
  space: (s: string) => ['spaces', s] as const,
  spaceOverview: (s: string) => ['spaces', s, 'overview'] as const,
  kbs: (s: string, p?: object) => ['spaces', s, 'kbs', p ?? {}] as const,
  kb: (s: string, k: string) => ['spaces', s, 'kb', k] as const,
  kbSettings: (s: string, k: string) => ['spaces', s, 'kb', k, 'settings'] as const,
  metadataFields: (s: string, k: string) => ['spaces', s, 'kb', k, 'metadata-fields'] as const,
  documents: (s: string, k: string, p?: object) => ['spaces', s, 'kb', k, 'documents', p ?? {}] as const,
  document: (s: string, k: string, d: string) => ['spaces', s, 'kb', k, 'document', d] as const,
  versions: (s: string, k: string, d: string) => ['spaces', s, 'kb', k, 'document', d, 'versions'] as const,
  attempts: (s: string, k: string, v: string) => ['spaces', s, 'kb', k, 'version', v, 'attempts'] as const,
  chunks: (s: string, k: string, v: string, p?: object) => ['spaces', s, 'kb', k, 'version', v, 'chunks', p ?? {}] as const,
  chunk: (s: string, k: string, c: string) => ['spaces', s, 'kb', k, 'chunk', c] as const,
  ir: (s: string, k: string, v: string) => ['spaces', s, 'kb', k, 'version', v, 'ir'] as const,
  batches: (s: string, k: string, p?: object) => ['spaces', s, 'kb', k, 'batches', p ?? {}] as const,
  batch: (s: string, k: string, b: string) => ['spaces', s, 'kb', k, 'batch', b] as const,
  graphStats: (s: string, k: string) => ['spaces', s, 'kb', k, 'graph', 'stats'] as const,
  entities: (s: string, k: string, p?: object) => ['spaces', s, 'kb', k, 'graph', 'entities', p ?? {}] as const,
  entity: (s: string, k: string, e: string) => ['spaces', s, 'kb', k, 'graph', 'entity', e] as const,
  members: (s: string) => ['spaces', s, 'members'] as const,
  invitations: (s: string) => ['spaces', s, 'invitations'] as const,
  mcpTokens: (s: string) => ['spaces', s, 'mcp-tokens'] as const,
  egress: (s: string) => ['spaces', s, 'egress'] as const,
  credentials: (s: string) => ['spaces', s, 'credentials'] as const,
  spaceEndpoints: (s: string) => ['spaces', s, 'endpoints'] as const,
  audit: (s: string, p?: object) => ['spaces', s, 'audit', p ?? {}] as const,
  admin: {
    spaces: (p?: object) => ['admin', 'spaces', p ?? {}] as const,
    users: (p?: object) => ['admin', 'users', p ?? {}] as const,
    endpoints: ['admin', 'endpoints'] as const,
    health: ['admin', 'health'] as const,
    audit: (p?: object) => ['admin', 'audit', p ?? {}] as const,
  },
};
```

### 7.3 Hooks 命名

- 查询：`useDocumentsQuery(spaceId, kbId, params)`、`useDocumentQuery(...)`。
- 变更：`useUploadNewVersionMutation()`、`useWithdrawDocumentMutation()`。
- 变更成功后**精确失效**相关 key（在 hook 内写好），页面不自己调用 `invalidateQueries`。
- 乐观更新只用于：Chunk 启用/停用切换、Tag 编辑。其余等待服务端返回。

## 8. API 层

### 8.1 `http.ts` 要求

```ts
export interface RequestOptions {
  query?: Record<string, string | number | boolean | string[] | undefined | null>;
  body?: unknown;              // 自动 JSON.stringify；FormData 原样传
  headers?: Record<string, string>;
  signal?: AbortSignal;
  timeoutMs?: number;          // 默认 20_000；检索 30_000；上传不用此函数
  idempotencyKey?: string;     // 写入 Idempotency-Key 头（批次创建、URL 导入、文本导入）
}
export const http = {
  get:  <T>(url: string, o?: RequestOptions) => request<T>('GET', url, o),
  post: <T>(url: string, o?: RequestOptions) => request<T>('POST', url, o),
  put:  <T>(url: string, o?: RequestOptions) => request<T>('PUT', url, o),
  patch:<T>(url: string, o?: RequestOptions) => request<T>('PATCH', url, o),
  del:  <T>(url: string, o?: RequestOptions) => request<T>('DELETE', url, o),
};
```

行为：
1. `credentials: 'include'`（同源 Cookie 会话）。
2. 非 GET/HEAD 请求附加 `X-CSRF-Token`（取自 `session.csrfToken`，或 Cookie `mk_csrf` 双提交）。
3. 数组 query 用重复键：`?status=failed&status=queued`。空值不序列化。
4. 超时用 `AbortController`；超时抛 `ApiError{code:'timeout'}`；网络错误 `network_error`；用户取消 `aborted`。
5. 2xx：`204` 返回 `undefined`；其他按 JSON 解析。
6. 非 2xx：调用 `normalizeError(status, body, headers)` → 抛 `ApiError`。兼容两种错误体：
   - 目标格式 `{ "error": { "code", "message", "field_errors?", "details?", "request_id?" } }`
   - 现有后端格式 `{ "error": "中文消息" }`（按状态码推断 code，见 02 §6）。
7. `401`：触发全局 `onUnauthenticated()` → 清会话、`queryClient.clear()`、跳转登录（带 redirect）。登录接口自身的 401 不触发全局跳转。
8. `429`：读取 `Retry-After`（秒）放入 `ApiError.retryAfterMs`。
9. 每个响应读取 `X-Request-Id` 放入错误对象，错误提示中可复制。

### 8.2 `ApiError`

```ts
export class ApiError extends Error {
  constructor(
    public code: ErrorCode,          // 见 02 §6
    message: string,                 // 已是可直接展示的中文
    public status: number,           // 客户端错误为 0
    public fieldErrors?: Record<string, string>,
    public details?: Record<string, unknown>,
    public requestId?: string,
    public retryAfterMs?: number,
  ) { super(message); }
}
export const isRetryable = (e: unknown) =>
  e instanceof ApiError && (e.code === 'network_error' || e.code === 'timeout' || e.status >= 500);
```

### 8.3 上传（`upload.ts`）

fetch 不能可靠报告上传进度，使用 XHR：

```ts
export function uploadFile(opts: {
  url: string; file: File; fields?: Record<string, string>;  // 例如 meta(JSON 字符串)、batch_id
  onProgress?: (loaded: number, total: number) => void;
  signal?: AbortSignal; idempotencyKey?: string;
}): Promise<unknown>;
```

- FormData 字段名固定 `file`（与现有后端一致），**一次请求一个文件**（现有后端拒绝多文件）。
- 并发由上传队列控制：默认 `capabilities.upload.max_concurrent_uploads`（缺省 3；现有后端全局只有 4 个上传槽）。
- 收到 `429`（`upload_slots_busy`/`rate_limited`）：按 `Retry-After` 或 1s→2s→4s 退避，最多 3 次，之后标记失败可手动重试。
- 失败可单个重试；取消用 `xhr.abort()`。
- 客户端预校验（扩展名、大小、空文件）只是体验，服务端仍会校验。

### 8.4 服务模块与模式组装

```ts
// src/api/index.ts
import { mode } from './mode';
import * as target from './services';
import { legacyDocumentsApi, legacyVersionsApi, legacyChunksApi, hybridSystemApi } from './legacy/legacyDocuments';

export const api = mode === 'hybrid'
  ? { ...target, documents: legacyDocumentsApi, versions: legacyVersionsApi, chunks: legacyChunksApi, system: hybridSystemApi }
  : target;
```

- 每个 service 方法签名与 02 文档一致，入参第一位是 `spaceId`，第二位 `kbId`（KB 级资源）。
- legacy 实现中没有对应能力的方法抛 `ApiError('feature_unavailable', '后端尚未提供该功能（hybrid 模式）', 0)`；但页面应先用 capabilities 禁用入口，避免用户触发。

## 9. 认证与会话

- 目标方案：后端 HttpOnly + Secure + SameSite=Lax 会话 Cookie；前端**不保存任何访问令牌**到 localStorage/sessionStorage。
- 启动：`useQuery(qk.me, api.auth.me)`；成功写入 `session` store；401 视为未登录。
- 登录成功：`setQueryData(qk.me, me)` → 跳转 `redirect`（经 `safeRedirect()` 校验：必须以 `/` 开头、不以 `//` 开头、不含 `\`、不含协议）。
- 退出：`POST /auth/logout` → `queryClient.clear()` → 跳 `/login`。
- 会话过期（任何请求 401）：全局提示“登录已过期，请重新登录”，跳转登录并保留 redirect。
- 多标签页：用 `BroadcastChannel('mk-session')` 广播 logout，其他标签页同步跳转登录（可选，F2 内实现）。
- 管理 API Token（个人中心）与 MCP Token 都是**给机器用的**，管理端自身从不使用它们发请求。

## 10. 权限模型

### 10.1 权限键

后端在 `/auth/me` 返回空间权限，在知识库响应返回当前用户的 `effective_permissions`。文档、图谱、检索和下载入口使用库级有效权限。成员治理还要按目标角色展示可用操作，最终由 Go 校验。

```ts
export type Permission =
  | 'space.view' | 'space.update' | 'space.transfer_ownership'
  | 'member.view' | 'member.manage'
  | 'kb.view' | 'kb.create' | 'kb.update_settings' | 'kb.archive' | 'kb.delete' | 'kb.access.manage'
  | 'schema.manage'
  | 'doc.view' | 'doc.download' | 'doc.create' | 'doc.new_version' | 'doc.reparse' | 'doc.retry' | 'doc.cancel'
  | 'doc.edit_metadata' | 'doc.withdraw' | 'doc.restore' | 'doc.delete'
  | 'chunk.edit' | 'chunk.toggle'
  | 'batch.view' | 'batch.manage'
  | 'search.debug'
  | 'graph.view' | 'graph.retry'
  | 'mcp.view' | 'mcp.issue' | 'mcp.manage'
  | 'model.view' | 'model.manage'
  | 'audit.view';
```

### 10.2 V1 目标角色矩阵

| 权限 | Owner | Admin | Editor | Viewer |
|---|:-:|:-:|:-:|:-:|
| space.view / kb.view / doc.view / batch.view / graph.view / search.debug | ✓ | ✓ | ✓ | ✓ |
| doc.download（仍需库内容访问权） | ✓ | ✓ | ✓ | 按库授权 |
| member.view | ✓ | ✓ | ✓ | ✓ |
| doc.create / new_version / reparse / retry / cancel / edit_metadata | ✓ | ✓ | ✓ | |
| doc.withdraw / doc.restore / doc.delete | ✓ | ✓ | ✓ | |
| chunk.edit / chunk.toggle / batch.manage / graph.retry | ✓ | ✓ | ✓ | |
| kb.create / kb.update_settings / kb.archive / kb.delete / schema.manage | ✓ | ✓ | | |
| member.manage（Owner 管 Admin/Editor/Viewer，Admin 只管 Editor/Viewer） | ✓ | ✓ | | |
| space.transfer_ownership（仅当前 Owner） | ✓ | | | |
| kb.access.manage（库访问及下载名单） | ✓ | ✓ | | |
| mcp.view / mcp.issue（个人 Token，签发须有可读库） | ✓ | ✓ | ✓ | ✓ |
| mcp.manage（查看和撤销本空间他人 Token） | ✓ | ✓ | | |
| model.view / model.manage | ✓ | ✓ | | |
| audit.view | ✓ | ✓ | | |
| space.update | ✓ | ✓ | | |

平台管理员（`user.platform_role === 'platform_admin'`）额外可访问 `/admin/**`；平台管理员身份**不自动**获得某个空间的数据权限（除非也是该空间成员）。

### 10.3 用法

```tsx
const canWithdraw = kb.effective_permissions.includes('doc.withdraw');
```

- 无权限操作：默认**隐藏**；若隐藏会让用户困惑（如详情页主要按钮），显示禁用按钮 + Tooltip 说明所需角色。
- 服务端返回 403：toast “没有权限执行该操作” 并刷新 `me`（权限可能已变化）。

## 11. 轮询与实时更新

V1 只用轮询（不做 SSE/WebSocket）。规则：

| 场景 | 间隔 | 停止条件 |
|---|---|---|
| 文档列表含非终态行（queued/processing/indexing/publishing/graph running、metadata_sync pending） | 3s | 本页全部终态 |
| 文档详情 / 处理时间线（当前 Attempt 未结束） | 2s | Attempt 终态 |
| 批次详情（running） | 3s | 批次终态 |
| Chunk 保存后 index_sync pending | 2s | 全部 synced/failed，最长 2 分钟后改为 10s |
| KB 设置 reindex 任务 | 5s | 完成/失败 |
| 系统健康 | 15s | 离开页面 |

- 实现：`refetchInterval: (query) => hasNonTerminal(query.state.data) ? 3000 : false`。
- `refetchIntervalInBackground: false`（标签页隐藏时暂停）。
- 连续 3 次轮询失败：显示顶部轻提示“状态刷新失败，正在重试”，间隔退避到 15s。

## 12. 表单与校验

- 每个表单在 `features/<域>/schemas.ts` 定义 zod schema；antd `Form.Item rules` 通过小工具 `zodRule(schema.shape.field)` 复用。
- 提交时再 `schema.safeParse` 一次。
- 后端 `422 validation_failed` 的 `field_errors`（键为字段名，如 `name`、`metadata.owner`）→ `form.setFields([{ name, errors: [msg] }])`；无对应字段的错误显示在表单顶部 Alert。
- 有未保存修改离开页面：`useBeforeUnload` + 路由 blocker（react-router `useBlocker`）弹确认。
- 数字输入统一 `InputNumber`，给出 min/max；日期用 `DatePicker`，提交格式 `YYYY-MM-DD`（元数据 date 类型）或 ISO8601（时间范围筛选）。

## 13. 加载 / 空 / 错误状态规范

| 状态 | 做法 |
|---|---|
| 首次加载 | 表格用 `loading`；详情页用 `Skeleton`；整页守卫用居中 `Spin` |
| 后台刷新 | 不遮挡内容；可在标题旁显示小型同步图标 |
| 空数据 | antd `Empty` + 一句说明 + 主操作按钮（有权限时） |
| 筛选无结果 | “没有符合条件的结果” + “清除筛选”按钮 |
| 加载失败 | `Result status="error"` 或内嵌 Alert：错误信息 + request_id（可复制）+ 重试按钮 |
| 变更成功 | `message.success`（≤2 行），异步任务提示“已提交，正在后台处理” |
| 变更失败 | `message.error(err.message)`；表单错误就地显示；冲突（409）用 Modal 解释并提供“刷新” |
| 功能不可用 | 按钮禁用 + Tooltip（原因：无权限 / 后端未提供 / 前置条件不满足，如“需先配置 Embedding Profile”） |

## 14. 安全要求（前端侧）

1. **不渲染不可信 HTML**：解析结果、Chunk 正文、文件名、实体名、错误消息一律作为文本渲染。禁止 `dangerouslySetInnerHTML`；唯一例外是后端明确返回的 HTML 片段，且必须经 `DOMPurify.sanitize(html, { USE_PROFILES: { html: true } })`，并禁止 `<a target>`、`style`、`on*`。
2. Markdown 预览使用 `react-markdown` + `skipHtml`；链接渲染为 `rel="noopener noreferrer nofollow"`、`target="_blank"`，只允许 `http/https/mailto` 协议。
3. 文档来源 URL 显示为文本 + 外链图标，点击前不自动预取。
4. **一次性密钥**（MCP Token、管理 API Token、邀请链接）：只在创建/轮换响应中展示一次，组件卸载即丢弃；不写入 Query 缓存（mutation 结果只存在于组件 state）；不 console.log。
5. API Key 输入使用 `Input.Password`，提交后清空表单字段；列表只显示后端返回的 `masked_key`。
6. 不在 localStorage 保存任何令牌、查询内容或文档内容。检索历史只存 `sessionStorage`（同一标签页会话，最多 20 条，可一键清空）。
7. `redirect` 参数经 `safeRedirect()` 校验，防开放重定向。
8. 危险操作二次确认：删除 KB/文档/空间需输入名称；撤下需填写原因；吊销 Token 需确认。
9. 生产部署配合 CSP：`default-src 'self'; img-src 'self' data: blob:; worker-src 'self' blob:; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'`（antd 的 CSS-in-JS 需要 `style-src 'unsafe-inline'` 或配置 nonce；pdf.js worker 需要 `worker-src blob:` 或同源 worker 文件）。
10. 下载原件使用后端返回的同源下载地址或短时签名 URL，通过 `<a download>` 触发；不把签名 URL 存入任何持久化位置。

## 15. UI 设计规范

### 15.1 主题

```ts
// providers.tsx
<ConfigProvider
  locale={zhCN}
  theme={{
    token: {
      colorPrimary: '#2f54eb',       // 极客蓝，区别于 MyAI 主站
      borderRadius: 6,
      fontSize: 14,
      fontFamily: `-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', sans-serif`,
    },
    components: { Layout: { headerBg: '#ffffff', siderBg: '#ffffff' }, Table: { headerBg: '#fafafa' } },
  }}
>
  <AntdApp>{children}</AntdApp>   {/* 使用 App.useApp() 获取 message/modal/notification，禁止静态方法 */}
</ConfigProvider>
```

- 等宽字体（SHA-256、ID、代码块、Chunk 编辑器）：`'JetBrains Mono', 'Cascadia Code', Consolas, monospace`。
- 间距使用 antd token（8 的倍数）；页面内容区 padding 24px；卡片间距 16px。

### 15.2 交互容器选择

| 场景 | 容器 |
|---|---|
| 新建/编辑简单对象（≤6 字段） | Modal（宽 520–640） |
| 复杂表单、上传、需要边看列表边操作 | Drawer（宽 640–880） |
| 有多个子视图、需要可分享 URL | 独立页面 + Tabs |
| 危险确认 | `modal.confirm` 或 `ConfirmDangerModal` |

### 15.3 表格约定

- 默认 `size="middle"`，可切换紧凑；行 hover 显示操作。
- 操作列最多 2 个直出按钮，其余放“更多”Dropdown。
- 时间列使用 `TimeText`（相对时间 + Tooltip 绝对时间 `YYYY-MM-DD HH:mm:ss`）。
- 长文本单行省略 + Tooltip；ID 显示前 8 位 + 复制按钮。
- 分页：游标分页用“上一页/下一页”（维护游标栈）+ 每页条数（20/50/100）；有 `total` 时显示总数。

### 15.4 格式化（`utils/format.ts`）

- 字节：`1.2 MB`（1024 进制，保留 1 位）；数字千分位；耗时 `850 ms` / `1.4 s` / `2 分 03 秒`；百分比 1 位小数。
- 状态文案与颜色**只能**从 02 §5 的映射表取（`StatusTag` 组件内置），不允许页面自定义颜色。

### 15.5 文案集中

`src/locales/zh-CN.ts` 导出嵌套对象 `t`（如 `t.documents.upload.title`）。V1 不引入 i18n 框架，但不要在组件里硬编码超过一次的文案；状态/错误码文案必须集中。

## 16. 可访问性与响应式

- 所有图标按钮带 `aria-label`/Tooltip；表单项有 label；颜色之外用图标/文字表达状态。
- 键盘：检索调试 `Ctrl/⌘+Enter` 提交；抽屉 `Esc` 关闭（有未保存修改时先确认）。
- 断点：≥1440 宽屏双栏（预览页、检索调试）；1280–1440 正常；1024–1280 双栏改为上下或可收起侧栏；<1024 显示“建议使用桌面浏览器”提示但不阻止。

## 17. 测试策略

| 层级 | 工具 | 必测内容 |
|---|---|---|
| 纯函数单测 | vitest | `normalizeError`、`legacyMappers`（状态/定位/分组）、`safeRedirect`、`format`、`locator` 文案、权限判断、上传退避、`hasNonTerminal` |
| 组件测试 | RTL + msw/node | StatusTag 映射、ConfirmDangerModal、SecretRevealModal（关闭前必须勾选）、上传队列（并发/429/重复）、Chunk 编辑冲突、权限隐藏 |
| 页面集成 | RTL + msw/node | 文档列表筛选与轮询停止、文档详情 Tab 切换、MCP 创建向导 |
| E2E | Playwright（`VITE_API_MODE=mock`） | 见 04 F7-05 用例清单 |
| hybrid 联调 | 手工清单 + 可选 Playwright `@hybrid` 标签 | 上传→处理→切片预览→失败重试（需本地后端） |

覆盖率目标：`src/api/**`、`src/utils/**` ≥ 80%；组件不设硬指标。

`package.json` scripts（F0-01 建立）：

```json
{
  "dev": "vite",
  "dev:hybrid": "vite --mode hybrid",
  "build": "tsc -b && vite build",
  "preview": "vite preview",
  "typecheck": "tsc -b --noEmit",
  "lint": "eslint .",
  "format": "prettier --write .",
  "test": "vitest run",
  "test:watch": "vitest",
  "e2e": "playwright test",
  "msw:init": "msw init public --save"
}
```

`--mode hybrid` 读取 `.env.hybrid` / `.env.hybrid.local`（其中 `VITE_API_MODE=hybrid`）。

## 18. 代码规范

- 禁止 `any`（确需时 `unknown` + 收窄）；`noUncheckedIndexedAccess: true`。
- 组件 props 用 `interface XxxProps`；导出命名导出，页面组件默认导出（便于 `lazy`）。
- 不在组件中直接调用 `fetch`/`http`，必须经 `api.*` + hooks。
- 不在组件中拼接 URL，统一 `paths.ts`。
- 列表渲染 key 用稳定 ID，禁止 index（Chunk 用 `chunk.id`）。
- 副作用清理：轮询、XHR、pdf.js 文档对象在卸载时释放。
- 注释写“为什么”，不写“做了什么”；与契约偏差处写 `// CONTRACT-DEVIATION: ...` 并在 02 登记。
- 提交前：lint、typecheck、test、build 全绿。

## 19. 构建与部署

- 产物：`front/dist/` 纯静态文件。
- 部署：由反向代理（已有 HTTPS 入口）托管静态文件，`/api/` 反代到 Go API；SPA 回退到 `index.html`。
- 缓存：`/assets/*`（带 hash）`Cache-Control: public, max-age=31536000, immutable`；`index.html` `no-cache`。
- Nginx 示例（F7 写入 `front/deploy/nginx.conf.example`）：

```nginx
server {
  listen 443 ssl;
  server_name knowledge.example.internal;
  root /srv/myai-knowledge/front/dist;
  client_max_body_size 64m;                       # 与后端上传上限协调
  add_header Content-Security-Policy "default-src 'self'; img-src 'self' data: blob:; worker-src 'self' blob:; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'" always;
  add_header X-Content-Type-Options nosniff always;
  add_header Referrer-Policy same-origin always;
  location /api/ { proxy_pass http://127.0.0.1:8091; proxy_set_header Host $host; proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for; proxy_read_timeout 60s; }
  location /mcp  { proxy_pass http://127.0.0.1:8091; proxy_buffering off; }
  location /assets/ { expires 1y; add_header Cache-Control "public, immutable"; }
  location / { try_files $uri /index.html; add_header Cache-Control "no-cache"; }
}
```

- 可选：后续由 Go 用 `embed` 打包 `dist`，属于后端决定，前端不依赖。

## 20. 性能

- 按路由分割代码，`react-markdown` 和 `diff` 按需动态导入。
- 首屏（登录后概览页）JS gzip 目标 ≤ 450 KB（antd 按需由 ES 模块 tree-shaking 保证）。
- 切片列表超过 200 条启用虚拟滚动；检索结果最多渲染 50 条。
- 文档列表筛选输入防抖 300ms；URL 同步用 `replace` 避免历史栈爆炸。
