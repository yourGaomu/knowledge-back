# MyAI Knowledge 后端

这是 MyAI Knowledge 的独立后端仓库。Go 服务负责 REST、授权、业务状态、任务编排和索引发布；Python 解析器通过内部 gRPC 执行文档解析、OCR 等计算。前端位于独立的 `knowledge-front` 仓库，本仓库不包含前端源码或前端构建入口。

## 目录结构

```text
knowledge-back/
├── cmd/                 # Go 服务和评测命令
├── internal/            # 业务、存储、检索和服务适配器
├── parser/              # gRPC/Protobuf 源码及 Go 绑定
├── parser_worker/       # Python 文档解析服务
├── deploy/              # 镜像部署、Nginx 与 OpenSandbox 配置
├── docs/                # 产品基线、架构决策和后端实现记录
├── .github/workflows/   # 后端测试与 GHCR 镜像发布
├── Dockerfile
└── compose*.yaml
```

## 本地开发与验证

环境变量模板见 [`.env.example`](.env.example)。使用 Go 1.26 和 Python 3.12；在 Python 虚拟环境中安装 `parser_worker/requirements.txt` 后，从仓库根目录运行：

```sh
go test ./...
go vet ./...
python -m unittest discover -s parser_worker -v
```

本地 Compose 启动方式：先复制模板并填写数据库密码、解析令牌等必填项，然后从仓库根目录运行：

```sh
cp -n .env.example .env
docker compose --env-file .env config --quiet
docker compose --env-file .env up -d --build
docker compose ps
```

`cp -n` 只在 `.env` 不存在时复制模板，避免覆盖本机密钥。PowerShell 下可用 `if (-not (Test-Path .env)) { Copy-Item .env.example .env }` 完成首次复制。

默认 API 网关只绑定宿主机 `127.0.0.1:8181`。生产环境从 GHCR 拉取后端镜像、Nginx 接入及 OpenSandbox 部署说明见 [`deploy/README.md`](deploy/README.md)。后端镜像由 [GitHub Actions](.github/workflows/publish-backend-images.yml) 测试并发布。

## 项目方案

- [V1 决策记录](docs/v1-baseline.md)
- [实施决策](docs/implementation-decisions.md)
- [用户、空间与权限方案](docs/access-control.md)
- [WeKnora 调研及 RAG 项目方案](docs/WEKNORA_DEEP_STUDY_AND_RAG_PROJECT_PLAN.md)
- [切片源码调研与落地记录](docs/weknora-chunking-source-study.md)
- [BM25 评测说明](docs/bm25-evaluation.md)
