# MyAI Knowledge 管理端（front）

本目录是 MyAI Knowledge 独立管理 Web UI。**所有实施依据见 [docs/](docs/README.md)**。

- 接力实施者请先读 [docs/README.md](docs/README.md) 的「接力规则」，再按 [docs/04-tasks.md](docs/04-tasks.md) 的当前进度继续。
- 技术栈：React 19 + TypeScript + Vite + Ant Design + TanStack Query + Zustand + MSW（详见 [docs/01-architecture.md](docs/01-architecture.md)）。
- 运行模式：`mock`（全部模拟）/ `hybrid`（文档入库走现有 Go 开发接口，其余模拟）/ `real`（全部走目标接口）。

## 安装与运行

```powershell
cd d:\Go_All\myai-knowledge\front
npm install
```

复制 `.env.example` 为 `.env.local`（`hybrid` 联调时另配 `.env.hybrid.local` 并填入与 `back` 一致的 `KNOWLEDGE_TEST_TOKEN`）。

```powershell
# 1. Mock 模式开发（默认 http://127.0.0.1:5173）
npm run dev

# 2. Hybrid 模式开发（文档接口走 127.0.0.1:8091 Go 开发后端，其余走 MSW）
npm run dev:hybrid

# 3. Real 模式开发（已接通登录、首位 Owner 激活、成员与邀请）
$env:VITE_API_MODE = 'real'
npm run dev

# 4. 质量门禁
npm run lint
npm run typecheck
npm run test
npm run build
```

> 说明：不要手动修改 `public/mockServiceWorker.js`，需要更新时运行 `npm run msw:init`。

## 容器部署

前端镜像使用本目录的 [Dockerfile](Dockerfile) 和 [Nginx 配置](deploy/nginx.conf)。它只发布静态资源，并将正式 REST 请求代理到共享网络中的 Go 服务；完整编排从 `back/` 启动，见[仓库部署说明](../README.md#docker-compose-启动)。
