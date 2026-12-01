# MyAI Knowledge 后端

本目录是 MyAI Knowledge 后端工程。Go 提供 REST、权限校验、文档入库和异步任务；Python 通过内部 gRPC 执行文档解析。管理端位于同级 `../front/`，独立构建和部署。

## Docker Compose

在本目录配置 `.env`，具体用途见 [环境模板](.env.example)。接入已有的 MinIO/S3，提前创建私有 bucket 并配置专用凭证。数据库口令和两个独立令牌使用随机 ASCII 字母数字。空库需要初始化管理员时，成对配置管理员邮箱和密码。

```sh
cd back
docker compose config --quiet
docker compose up -d --build
docker compose ps
curl --fail http://127.0.0.1:8181/healthz
```

默认只有 API 网关绑定宿主机 `127.0.0.1:8181`。它只代理 `/api/v1/` 和 `/healthz`，不提供管理页面，不开放开发接口 `/v1`。Go 和 Python 仅监听共享容器网络命名空间的回环地址，PostgreSQL 和 Redis 没有宿主机端口映射。

管理端应通过其同源代理把 `/api/v1/` 转发给后端网关。`KNOWLEDGE_CONSOLE_ORIGIN` 填浏览器实际访问的管理页面 Origin（例如本地 `http://127.0.0.1:5173`），不要填后端网关地址；非回环 Origin 必须使用 HTTPS。若独立部署的管理端代理无法访问后端宿主机回环地址，应另行配置私有连接，不应直接把后端端口开放到公网。

### 可选 OpenSearch

可在 `.env` 填写已有实例的地址和物理索引。仅本地联调可用下列覆盖文件启动单节点 OpenSearch 并初始化 BM25 索引；此实例未开启认证且不发布端口。Docker Linux 宿主机的 `vm.max_map_count` 至少应为 `262144`。

```sh
docker compose -f compose.yaml -f compose.search.yaml config --quiet
docker compose -f compose.yaml -f compose.search.yaml up -d --build
```

Go 日志位于 `api_logs` 卷的 `/app/log/log.txt`。如果现有环境曾用含前端 `web` 服务的编排启动，先用原 Compose 文件停止旧环境，再用本仓库启动。需要改映射端口时，使用本仓库的 `KNOWLEDGE_API_PORT`。保留相同 Compose 项目名可继续使用原数据卷；不要对需保留的数据执行 `down -v`。

## 本地验证

使用 Go 1.26 和 Python 3.12。在 Python 虚拟环境中安装 [解析依赖](parser_worker/requirements.txt)，然后在本目录运行：

```sh
go test ./...
go vet ./...
python -m unittest discover -s parser_worker -v
```
