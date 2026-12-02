# 后端与 OpenSandbox 部署

本目录提供两个独立 Compose：`compose.backend.yaml` 部署 MyAI 后端及其独立 PostgreSQL、Redis；`compose.opensandbox.yaml` 部署 OpenSandbox。后端 Go API 与 Python gRPC Parser 是两个独立进程，因此 GitHub Actions 会发布两个 GHCR 镜像。后端服务器只需拉取镜像，不需要源码、Go 或 Python 构建环境。

## 镜像工作流

仓库根目录就是后端工程。`.github/workflows/publish-backend-images.yml` 在推送到 `main` 或 `back-v*` 标签时运行 Go/Python 测试，通过后推送；Pull Request 运行测试但不发布镜像。

- `ghcr.io/yourgaomu/knowledge-back-api:main` 和 `:latest`
- `ghcr.io/yourgaomu/knowledge-back-parser:main` 和 `:latest`
- 对应不可变的 `:sha-<commit>` 镜像

仓库必须启用 GitHub Actions。Workflow 使用仓库自带 `GITHUB_TOKEN` 和 `packages: write` 发布到 GHCR，不需要另设发布 PAT。GitHub 官方支持用 `GITHUB_TOKEN` 配合 `packages: write` 从 Actions 发布容器镜像。私有镜像部署时，服务器需 `docker login ghcr.io`；同时要在 `.env` 配置 `KNOWLEDGE_OPENSANDBOX_IMAGE_USERNAME` 和只含 `read:packages` 权限的 `KNOWLEDGE_OPENSANDBOX_IMAGE_PASSWORD`，因为 OpenSandbox 的 Docker Runtime 独立拉取 Parser 镜像。不要为了省去凭证而公开企业 Parser 包。

生产部署建议把 `.env` 中两个 `:main` 标签改成同一组 `:sha-...`，固定 Go 与 Python 镜像版本。

## 部署顺序

1. 安装 Docker Engine 和 Docker Compose Plugin，并确保服务器能拉取 GHCR 镜像。
2. 从后端仓库根目录取出 `deploy/`。首次部署时在该目录将 `.env.example` 复制为 `.env`，填写镜像、对象存储、OpenSandbox 和强随机密钥；后续部署保留现有 `.env`，不要覆盖。不要提交 `.env`。
3. 确认服务器已存在 `web_net`、`minio_net`、`opensearch_default`、`neo4j_default` 和 `myai-knowledge-sandbox-control` Docker 网络。外部 Nginx 容器加入 `web_net`，使用 `knowledge-edge:8080` 作为后端上游；宿主机本地诊断仍可使用 `127.0.0.1:8091`。后端入口不直接暴露公网。
4. PostgreSQL、Redis 会由 `compose.backend.yaml` 创建在 `myai-knowledge-data` 私有网络中，不发布宿主机端口；数据库和队列数据分别保存到 `postgres_data`、`redis_data` 卷。
5. 启动后端：

```bash
cd deploy
docker compose --env-file .env -f compose.backend.yaml pull
docker compose --env-file .env -f compose.backend.yaml up -d
docker compose --env-file .env -f compose.backend.yaml ps
```

6. 如要启用 OpenSandbox，先检查 `/etc/docker/daemon.json` 或 `docker network inspect bridge` 确认 Docker bridge gateway。默认配置为 `172.17.0.1`；不同则同步修改 `opensandbox.toml` 中的 `publish_host`。
7. 启动 OpenSandbox：

```bash
docker compose --env-file .env -f compose.opensandbox.yaml pull
docker compose --env-file .env -f compose.opensandbox.yaml up -d
docker compose --env-file .env -f compose.opensandbox.yaml ps
```

两个 Compose 通过 `myai-knowledge-sandbox-control` 私有 Docker 网络通信，不需要把 OpenSandbox API 发布到公网。`OPENSANDBOX_HOST_PORT` 仅绑定宿主机 loopback 用于健康诊断。OpenSandbox 创建的执行端口只绑定 Docker bridge gateway，需确保宿主机防火墙不把 `40000-60000/tcp` 转发到公网。OpenSandbox 支持通过 `publish_host` 将沙盒端口限制在单一 IPv4 地址。

## 验收

```bash
# 后端入口健康检查。
curl --fail http://127.0.0.1:8091/healthz

# OpenSandbox 主机诊断端口只绑定 localhost；health 路由无需 API Key。
curl --fail http://127.0.0.1:8090/health
```

随后登录管理端“系统健康”页，确认 `OpenSandbox 沙盒解析` 显示“已配置”，运行合成测试，再切换解析模式并上传一份测试文档。OpenSandbox Docker Runtime 需要挂载 Docker Socket；该权限可控制宿主机 Docker，请限制该服务所在网络、妥善保管 API Key，并避免开放控制 API 或 Docker bridge 动态端口到公网。OpenSandbox API Key 仅传给生命周期服务；GHCR 读取 PAT 只用于服务端拉取镜像，不会注入解析沙盒。

后台通过 Go API 拉取公开链接。启用该功能的部署需要可解析真实公网地址的 DNS，以及到目标站点标准 HTTP/HTTPS 端口的出站连接。若代理的 Fake-IP DNS 返回 `198.18.0.0/15` 等保留地址，出站校验会拒绝导入。部署验收可从管理端导入一个公开静态网页和一份公开 PDF，确认两者进入解析时间线。

## 文件大小和断点续传

- 正式管理端上传首版或新版走 S3 Multipart：8 MiB/片、单文件最多 3 片并行。中断后可在 24 小时内重选同一原件，已确认的分片不再重传。空间、知识库及账号不能互相复用会话。
- `KNOWLEDGE_MAX_FILE_MIB` 默认 `64`、可配 `1–128`，适用于本地分片上传和 URL 文件直链；`KNOWLEDGE_URL_HTML_MIB` 默认 `4`、可配 `1–16`，适用于静态网页抓取。更新后端 `.env` 并重建 Go API 容器后生效；无需放大 Nginx 到整个文件的大小。外层代理须允许至少 8 MiB 的分片请求，并给合并确认留下至少 75 秒读超时。
- 原件对象桶需要支持发起/列举/写入/合并/终止 Multipart，以及读取和删除原件对象。不完整会话由后端回收；可额外设置延迟大于 24 小时的对象桶规则，仅终止未完成的 Multipart，用于清理数据库未登记的孤立上传。不要对正式原件配置按本地上传会话过期删除的规则。
- 解析仍需整份文件进入 Go/Python 处理，调大上限前按实际格式和并发压测容器内存。PDF 页数、Office 解包大小、解析时限和 IR 预算不随文件上限提高。

## 更新镜像

在 GitHub Actions 对应工作流显示成功后，在服务器执行：

```bash
docker compose --env-file .env -f compose.backend.yaml pull
docker compose --env-file .env -f compose.backend.yaml up -d
```

此命令不重建镜像；PostgreSQL、Redis、API 日志和 OpenSandbox 元数据位于 Compose named volume，普通容器重建会保留本地数据。不要使用 `docker compose down -v`，除非确实要删除数据库、队列、日志或 OpenSandbox 数据卷。
