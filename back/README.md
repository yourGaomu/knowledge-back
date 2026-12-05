# MyAI Knowledge 后端

这是 MyAI Knowledge 项目的后端子项目，所有后端源码、运行配置和文档均放在 `back/`。Go 服务负责 REST、授权、业务状态、任务编排和索引发布；Python 解析器通过内部 gRPC 执行文档解析、OCR 等计算。前端是同级的 `front/` 项目，后端仓库不提交或覆盖前端文件。

## 目录结构

```text
back/
├── cmd/                 # Go 服务和评测命令
├── internal/            # 业务、存储、检索和服务适配器
├── parser/              # gRPC/Protobuf 源码及 Go 绑定
├── parser_worker/       # Python 文档解析服务
├── deploy/              # 镜像部署、Nginx 与 OpenSandbox 配置
├── docs/                # 产品基线、架构决策和后端实现记录
├── Dockerfile
└── compose*.yaml
```

GitHub Actions 工作流必须放在 GitHub 要求的仓库级 `../.github/workflows/`；其构建上下文固定为本目录，不会把前端加入后端镜像。

## 本地开发与验证

环境变量模板见 [`.env.example`](.env.example)。使用 Go 1.26 和 Python 3.12；在 Python 虚拟环境中安装 `parser_worker/requirements.txt` 后，从后端项目目录 `back/` 运行：

```sh
go test ./...
go vet ./...
python -m unittest discover -s parser_worker -v
```

本地 Compose 启动方式：先复制模板并填写数据库密码、解析令牌等必填项，然后从后端项目目录 `back/` 运行：

```sh
cp -n .env.example .env
docker compose --env-file .env config --quiet
docker compose --env-file .env up -d --build
docker compose ps
```

`cp -n` 只在 `.env` 不存在时复制模板，避免覆盖本机密钥。PowerShell 下可用 `if (-not (Test-Path .env)) { Copy-Item .env.example .env }` 完成首次复制。

默认 API 网关只绑定宿主机 `127.0.0.1:8181`。生产环境从 GHCR 拉取后端镜像、Nginx 接入及 OpenSandbox 部署说明见 [`deploy/README.md`](deploy/README.md)。后端镜像由仓库级 [GitHub Actions](../.github/workflows/publish-backend-images.yml) 测试并发布。

本地运行 PDF 派生页测试，需要将 Poppler 的 `pdfinfo` 和 `pdftoppm` 放入 PATH。Linux 同时需要 `util-linux` 的 `prlimit`。解析镜像已安装这些工具。

修改 `parser/v1/parser.proto` 后，在 `back/` 目录使用 protoc 29.3、protoc-gen-go 1.36.11 和 protoc-gen-go-grpc 1.6.1 同步 Go 绑定，并在开发虚拟环境用 grpcio-tools 1.78.0 同步 Python 绑定。

```sh
protoc --go_out=. --go_opt=paths=source_relative --go-grpc_out=. --go-grpc_opt=paths=source_relative parser/v1/parser.proto
python -m grpc_tools.protoc -I. --python_out=parser_worker --grpc_python_out=parser_worker parser/v1/parser.proto
```

## 项目方案

- [V1 决策记录](docs/v1-baseline.md)
- [实施决策](docs/implementation-decisions.md)
- [用户、空间与权限方案](docs/access-control.md)
- [WeKnora 调研及 RAG 项目方案](docs/WEKNORA_DEEP_STUDY_AND_RAG_PROJECT_PLAN.md)
- [切片源码调研与落地记录](docs/weknora-chunking-source-study.md)
- [BM25 评测说明](docs/bm25-evaluation.md)
