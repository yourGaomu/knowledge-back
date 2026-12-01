# MyAI Knowledge

MyAI Knowledge 采用前后端分目录管理：

```text
myai-knowledge/
├── back/       # Go/Python 后端、部署文件和后端测试
├── front/      # React 管理端
├── doc/        # 产品方案、架构决策和联调记录
├── baseline/   # 上游项目研究源码（不参与本项目构建）
└── .github/    # 仓库级 GitHub Actions 工作流
```

## 后端

后端工程位于 [`back/`](back/)，包含 Go API、Python 文档解析器、Docker 构建文件、Compose 部署文件和后端测试。

```powershell
cd back
go test ./...
go vet ./...
python -m unittest discover -s parser_worker -v
```

生产部署说明见 [`back/deploy/README.md`](back/deploy/README.md)。后端镜像由仓库级 GitHub Actions 构建并发布到 GHCR。

## 前端

管理端位于 [`front/`](front/)，使用独立的 Node.js 工程、环境变量和部署配置。

```powershell
cd front
npm install
npm run lint
npm run typecheck
npm run test
npm run build
```

## 方案与研究资料

- [V1 决策记录](doc/v1-baseline.md)
- [实施决策](doc/implementation-decisions.md)
- [用户、空间与权限方案](doc/access-control.md)
- [WeKnora 调研及 RAG 项目方案](doc/WEKNORA_DEEP_STUDY_AND_RAG_PROJECT_PLAN.md)
- [前端接力实施记录](front/docs/04-tasks.md)
