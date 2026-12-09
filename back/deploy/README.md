# 后端与 OpenSandbox 部署

本目录提供两个独立 Compose：`compose.backend.yaml` 部署 MyAI 后端及其独立 PostgreSQL、Redis；`compose.opensandbox.yaml` 部署 OpenSandbox。后端 Go API 与 Python gRPC Parser 是两个独立进程，因此 GitHub Actions 会发布两个 GHCR 镜像。后端服务器只需拉取镜像，不需要源码、Go 或 Python 构建环境。

## 镜像工作流

后端项目位于仓库的 `back/` 目录；仓库级 `../.github/workflows/publish-backend-images.yml` 在推送到 `main` 或 `back-v*` 标签时运行后端 Go/Python 测试，通过后推送镜像；Pull Request 运行测试但不发布镜像。工作流的 Docker 构建上下文限定为 `back/`。

- `ghcr.io/yourgaomu/knowledge-back-api:main` 和 `:latest`
- `ghcr.io/yourgaomu/knowledge-back-parser:main` 和 `:latest`
- 对应不可变的 `:sha-<commit>` 镜像

仓库必须启用 GitHub Actions。Workflow 在运行测试时启动临时 PostgreSQL、Redis、OpenSearch 2.19.3 和 OpenSandbox 1.2.1 服务；OpenSandbox live 测试使用本地构建的 Parser 镜像，明确验收默认拒绝出站、文件/Protobuf 往返、沙盒清理和动态端口绑定地址，配置缺失或测试跳过都会使发布门禁失败。Workflow 使用仓库自带 `GITHUB_TOKEN` 和 `packages: write` 发布到 GHCR，不需要另设发布 PAT。私有镜像部署时，服务器需 `docker login ghcr.io`；同时要在 `.env` 配置 `KNOWLEDGE_OPENSANDBOX_IMAGE_USERNAME` 和只含 `read:packages` 权限的 `KNOWLEDGE_OPENSANDBOX_IMAGE_PASSWORD`，因为 OpenSandbox 的 Docker Runtime 独立拉取 Parser 镜像。不要为了省去凭证而公开企业 Parser 包。

生产部署建议把 `.env` 中两个 `:main` 标签改成同一组 `:sha-...`，固定 Go 与 Python 镜像版本。

## 部署顺序

1. 安装 Docker Engine 和 Docker Compose Plugin，并确保服务器能拉取 GHCR 镜像。
2. 从后端项目目录 `back/` 取出 `deploy/`。首次部署时在该目录将 `.env.example` 复制为 `.env`，填写镜像、对象存储、OpenSandbox 和强随机密钥；后续部署保留现有 `.env`，不要覆盖。不要提交 `.env`。
3. 确认服务器已存在 `web_net`、`minio_net`、`opensearch_default` 和 `neo4j_default` Docker 网络。后端 Compose 会自行创建 `myai-knowledge-data` 与隔离的 `myai-knowledge-sandbox-control` 网络。外部 Nginx 容器加入 `web_net`，使用 `knowledge-edge:8080` 作为后端上游；宿主机本地诊断仍可使用 `127.0.0.1:8091`。后端入口不直接暴露公网。Neo4j 只通过 `neo4j_default` 内网访问，后端使用其 HTTPS Query API；不要依赖公网发布的 Neo4j 端口。
4. PostgreSQL、Redis 会由 `compose.backend.yaml` 创建在 `myai-knowledge-data` 私有网络中，不发布宿主机端口；数据库和队列数据分别保存到 `postgres_data`、`redis_data` 卷。后端启动后会创建供 OpenSandbox 控制面加入的隔离网络。
5. 如需启用 BM25，在已有 OpenSearch 中由索引管理员先创建具体物理索引，例如 `bm25_chunks_cjk_v1`。运行服务不会自动创建或修改索引，且运行凭证不应有建索引或删除索引权限。新建索引时使用下列完整 Mapping；分片和副本按集群容量另行设置：

```http
PUT bm25_chunks_cjk_v1
Content-Type: application/json

{
  "settings": {
    "number_of_shards": 1,
    "number_of_replicas": 0
  },
  "mappings": {
    "dynamic": "strict",
    "properties": {
      "space_id": { "type": "keyword" },
      "kb_id": { "type": "keyword" },
      "version_id": { "type": "keyword" },
      "text": { "type": "text", "analyzer": "cjk", "similarity": "BM25" },
      "chunk_revision": { "type": "integer" },
      "visible_from": { "type": "long" },
      "visible_to": { "type": "long" },
      "tags": { "type": "keyword" },
      "metadata_version": { "type": "integer" },
      "metadata_schema_version": { "type": "integer" },
      "metadata_attributes": {
        "type": "nested",
        "properties": {
          "key": { "type": "keyword" },
          "type": { "type": "keyword" },
          "value_keyword": { "type": "keyword" },
          "value_number": { "type": "double" },
          "value_date": { "type": "date", "format": "strict_date" },
          "value_boolean": { "type": "boolean" }
        }
      }
    }
  }
}
```

对于已有 BM25 物理索引，升级前先由索引管理员确认现有 `space_id`、`kb_id`、`version_id`、`text`、`chunk_revision`、`visible_from`、`visible_to` 与 `tags` 字段类型和 CJK/BM25 设置正确，然后通过 `PUT /bm25_chunks_cjk_v1/_mapping` 以同一字段定义补齐元数据字段（若 `tags` 尚不存在也同时添加）：

```http
PUT bm25_chunks_cjk_v1/_mapping
Content-Type: application/json

{
  "properties": {
    "tags": { "type": "keyword" },
    "metadata_version": { "type": "integer" },
    "metadata_schema_version": { "type": "integer" },
    "metadata_attributes": {
      "type": "nested",
      "properties": {
        "key": { "type": "keyword" },
        "type": { "type": "keyword" },
        "value_keyword": { "type": "keyword" },
        "value_number": { "type": "double" },
        "value_date": { "type": "date", "format": "strict_date" },
        "value_boolean": { "type": "boolean" }
      }
    }
  }
}
```

这是 OpenSearch 的增量 Mapping 更新：保留现有索引 UUID、数据和知识库发布目标；不要删索引、改名或创建新 UUID，否则现有知识库绑定的发布目标不会自动迁移。若现有字段类型不兼容，当前版本不提供自动重建/切换流程，须先安排受控索引迁移，不能直接滚动升级服务。

026 数据迁移会为所有已发布且仍活动的知识库文档登记一次元数据投影，索引 Worker 在启动校验通过后逐批补齐新字段并刷新；迁移期间这些文档的 `metadata_sync` 为 `pending`，完成后恢复为 `synced`。配置 `KNOWLEDGE_OPENSEARCH_URL` 和 `KNOWLEDGE_OPENSEARCH_BM25_INDEX` 指向原物理索引；Basic Auth 用户名和密码必须同时填写。内部 HTTPS 部署可将 PEM 根 CA 放入 `deploy/secrets/`，容器只读挂载到 `/run/secrets/`，再将 `KNOWLEDGE_OPENSEARCH_CA_FILE` 设为容器内绝对路径。Go 客户端在系统信任链基础上追加该 CA，仍严格验证证书链、有效期和 URL 主机名；不支持跳过证书校验。后端启动时校验索引 UUID 及严格字段/CJK/BM25 Mapping，不兼容时失败关闭。向量检索依赖已配置的 BM25 服务，但 BM25-only 不需要 Embedding 配置。

6. 如需向量检索，先在 `.env` 完整配置 `KNOWLEDGE_EMBEDDING_BASE_URL`、`KNOWLEDGE_EMBEDDING_MODEL`、`KNOWLEDGE_EMBEDDING_MODEL_VERSION`、`KNOWLEDGE_EMBEDDING_DIMENSIONS` 和密钥管理器提供的 `KNOWLEDGE_EMBEDDING_API_KEY`，并配置 OpenSearch 连接。该部署级密钥只进入 Go API 进程，通过受限 OpenAI-compatible Embedding 出站端口调用；不写数据库、日志、Asynq 或解析沙盒。V1 当前是单部署 Embedding Profile，不是空间 BYOK 凭证管理。
7. 向量 Profile 由 Provider、Base URL 身份、模型/版本、`index_prefix+chunk_text_v1` 预处理、维度、`cosinesimil` 距离及 `unit_l2` 归一化组成。每一项都会参与 SHA-256；变更任一项须使用新物理索引并重建，不能修改已有向量索引 mapping。

```bash
cd deploy
docker compose --env-file .env -f compose.backend.yaml pull api
docker compose --env-file .env -f compose.backend.yaml up -d edge
docker compose --env-file .env -f compose.backend.yaml run --rm --no-deps --entrypoint /app/knowledge-vector-index api
```

一次性命令只创建精确名称 `vec_chunks_<Profile SHA-256>` 的空 OpenSearch 物理索引；同名已存在时会失败关闭，不会覆盖、清空或接管。初始化成功后再启动后端。完整 Embedding 配置存在时，Go 启动会校验 BM25/向量的物理索引身份和 mapping；向量索引缺失或 Profile 不一致时服务启动失败，不回退成 BM25-only 并谎报双通道可用。未启用向量时五项 Embedding 配置全部留空，知识库向量通道保持关闭。

### 可选：模型凭证 KEK 密钥环预配置

`KNOWLEDGE_CREDENTIAL_KEK_CURRENT` 与 KEK 来源可以同时留空；可通过 `KNOWLEDGE_CREDENTIAL_KEKS_FILE` 指向只读挂载的密钥文件（推荐），或在受控环境用 `KNOWLEDGE_CREDENTIAL_KEKS_JSON` 内联 JSON，二选一。两项都提供时，Go 启动会校验当前版本及最多 16 把 32 字节 Base64 KEK，并在平台管理员“实例运行配置”页显示是否已加载。任一只提供一项或密钥环无效时服务拒绝启动，不会将密钥写到日志、数据库、Asynq 或解析容器。

示例结构如下，值必须是本机或密钥管理系统生成的随机密钥，不要使用此占位文本或提交真实值：

```dotenv
KNOWLEDGE_CREDENTIAL_KEK_CURRENT=kek-2026-01
KNOWLEDGE_CREDENTIAL_KEKS_FILE=/run/secrets/knowledge-credential-keks.json
```

空间模型凭证管理需要装载 KEK 密钥环，并完成后端数据库迁移。平台管理员先登记端点，空间 Owner/Admin 再授权外发能力并保存自己的密钥。连接验证发送合成样例，可为企业端点指定测试模型。生产 KEK 应由受控部署密钥设施注入；轮换期间保留新旧版本，完成并验收数据库 DEK 重包后再移除旧版本。平台共享凭证与知识库模型绑定另有上线门槛。

生产 Compose 可用 `compose.credential-secrets.yaml` 作为可选覆盖，不把 KEK 内容放进 `.env`：在 `deploy/.env` 设置 `KNOWLEDGE_CREDENTIAL_KEK_CURRENT` 和 `KNOWLEDGE_CREDENTIAL_KEKS_HOST_FILE`，将宿主机的 secret 文件权限限制为部署管理员可读，然后使用两个 Compose 文件共同运行：

```bash
cd deploy
docker compose --env-file .env -f compose.backend.yaml -f compose.credential-secrets.yaml config --quiet
docker compose --env-file .env -f compose.backend.yaml -f compose.credential-secrets.yaml up -d
```

该覆盖只将 KEK 文件作为只读 Compose Secret 挂给 Go API，解析器容器不获得该 Secret。不要在 `deploy/.env` 同时设置 `KNOWLEDGE_CREDENTIAL_KEKS_JSON`；若无需密钥环则不添加此覆盖文件。

8. 启动后端：

```bash
cd deploy
docker compose --env-file .env -f compose.backend.yaml pull
docker compose --env-file .env -f compose.backend.yaml up -d
docker compose --env-file .env -f compose.backend.yaml ps
```

9. 如要启用 OpenSandbox，使用 Server/execd/egress 同一版本的 1.2.1 稳定镜像与 Go SDK。该版本在 Docker Runtime 增加 `publish_host`，可将临时沙盒端口绑定到明确 IPv4 地址；见 [release-1.2.1 官方 BOM](https://github.com/opensandbox-group/OpenSandbox/blob/release-1.2.1/docs/releases/1.2.1.yaml)、[Docker 配置](https://github.com/opensandbox-group/OpenSandbox/blob/release-1.2.1/server/configuration.md)及[端口分配器](https://github.com/opensandbox-group/OpenSandbox/blob/release-1.2.1/server/opensandbox_server/services/docker/port_allocator.py)。升级前先确认 Docker 默认 bridge 网关，并把 `opensandbox.toml` 的 `publish_host` 改为该 Gateway：

```bash
# 读取 Docker 默认 bridge 的 Gateway；当前配置文件示例使用 172.17.0.1。
docker network inspect bridge --format '{{(index .IPAM.Config 0).Gateway}}'
```

`host_ip = "host.docker.internal"` 是返回给 Go SDK 的可达主机名；`publish_host` 必须填写上一步实际的 IPv4 地址，而不是该主机名。后端和 OpenSandbox Compose 都将 `host.docker.internal` 映射到 Docker `host-gateway`，使容器从 bridge gateway 访问动态端口。`publish_host` 只绑定 Docker bridge 网关地址，不监听公网网卡；不要设置为 `0.0.0.0` 或公网地址。云侧仍建议拒绝公网 TCP/UDP `40000-60000` 作为纵深防护。使用 iptables 后端时可对公网入口网卡额外加拒绝规则（将 `eth0` 换成实际公网网卡；先备份现有防火墙配置并持久化）：

```bash
# 查看默认公网路由并人工确认网卡名称，不要直接假定为 eth0。
ip -4 route show default

# 以 root 执行；仅当 Docker 使用 iptables 防火墙后端且 DOCKER-USER 链已存在时执行。
EXT_IF=eth0
iptables -C DOCKER-USER -i "$EXT_IF" -p tcp -m conntrack --ctorigdstport 40000:60000 -j DROP 2>/dev/null \
  || iptables -I DOCKER-USER 1 -i "$EXT_IF" -p tcp -m conntrack --ctorigdstport 40000:60000 -j DROP
iptables -C DOCKER-USER -i "$EXT_IF" -p udp -m conntrack --ctorigdstport 40000:60000 -j DROP 2>/dev/null \
  || iptables -I DOCKER-USER 1 -i "$EXT_IF" -p udp -m conntrack --ctorigdstport 40000:60000 -j DROP
```

`DOCKER-USER` 中的 `--ctorigdstport` 匹配 Docker DNAT 前的宿主机发布端口。此主机防火墙规则是纵深防护；即使未添加，正确的 `publish_host` 也不应把监听端口绑定到公网地址。若 Docker 使用 nftables 后端，上述 iptables 命令不适用，应在宿主机自己的转发防火墙链中实现并实测等效规则。规则需要通过服务器实际使用的防火墙管理器持久化，并确保 Docker 重启后仍生效。不得清空或重建 Docker 管理的防火墙链。
10. 启动 OpenSandbox：

```bash
docker compose --env-file .env -f compose.opensandbox.yaml pull
docker compose --env-file .env -f compose.opensandbox.yaml up -d
docker compose --env-file .env -f compose.opensandbox.yaml ps
```

两个 Compose 通过 `myai-knowledge-sandbox-control` 私有 Docker 网络通信，不需要把 OpenSandbox API 发布到公网。`OPENSANDBOX_HOST_PORT` 仅绑定宿主机 loopback 用于健康诊断。release-1.2.1 会将每个临时执行端口绑定到 `publish_host` 指定的 Docker bridge Gateway；必须核实其不是公网网卡地址。上线验收同时确认：服务器动态端口只绑定 bridge Gateway、后端容器能通过 `host.docker.internal` 完成文件往返、公网侧无法访问该动态端口。现有 release-1.1.0 不支持此绑定设置；在完成镜像升级前，其动态端口仍可能监听所有 IPv4 网卡，不能因修改 TOML 或容器只绑定 localhost 的管理 API 而视为已隔离。解析请求固定发送 `defaultAction=deny` 且不配置任何允许规则；`opensandbox.toml` 同时启用 `dns+nft` 并关闭沙盒 IPv6，避免通过直接 IP 或 IPv6 绕过域名策略。该限制意味着解析沙盒不应访问互联网、Embedding 服务、PostgreSQL、Redis、MinIO 或 OpenSearch；模型密钥和业务凭证不会传入沙盒。

## 验收

Neo4j 服务应加入已有 `neo4j_default` Docker 网络，证书 SAN 覆盖 Docker DNS 名 `neo4j`、`myai-neo4j`。推荐在 Neo4j Compose 中采用以下 HTTPS 设置；证书目录包含 `https/private.key`、`https/public.crt` 和供健康检查使用的 `neo4j-root-ca.pem`，Neo4j 进程只需读取证书目录：

```yaml
ports:
  # 仅宿主机本地 SSH 隧道可访问 HTTPS 管理页面，不公开到公网。
  - "127.0.0.1:7473:7473"
  # Bolt 仅供本机 SSH 隧道管理；容器内网仍可按网络策略访问。
  - "127.0.0.1:7687:7687"
environment:
  # 关闭明文 HTTP，避免经公网或 Docker 网络发送未加密的凭证。
  NEO4J_server_http_enabled: "false"
  # 启用 Query API 所用 HTTPS 连接器。
  NEO4J_server_https_enabled: "true"
  # 启用 HTTPS 证书策略并指定证书子目录。
  NEO4J_dbms_ssl_policy_https_enabled: "true"
  NEO4J_dbms_ssl_policy_https_base__directory: "/ssl/https"
  # 使用证书目录中的标准服务器私钥和证书文件名。
  NEO4J_dbms_ssl_policy_https_private__key: "private.key"
  NEO4J_dbms_ssl_policy_https_public__certificate: "public.crt"
volumes:
  # 证书私钥只挂载进 Neo4j，并以只读方式提供。
  - ./neo4j/certificates:/ssl:ro
```

后端仅使用 `https://neo4j:7473` 访问 Query API，不连接宿主机映射端口。TLS 私钥、CA 私钥不得复制到后端；只将 CA 公钥证书放入后端部署目录的 `secrets/neo4j-root-ca.pem`，只读挂载只提供给 Go API，并将 `KNOWLEDGE_NEO4J_CA_FILE=/run/secrets/neo4j-root-ca.pem` 写入后端 `.env`。容器按 URL 主机名校验证书 SAN，不得关闭校验。

配置图谱投影时，先在目标 Neo4j 数据库执行 [neo4j-constraints.cypher](neo4j-constraints.cypher)，再在后端 `.env` 中配置 `KNOWLEDGE_NEO4J_URL`、`KNOWLEDGE_NEO4J_DATABASE`、`KNOWLEDGE_NEO4J_WRITE_USER` 和 `KNOWLEDGE_NEO4J_WRITE_PASSWORD`。回环测试地址可使用 HTTP。图谱 Worker 需要正式 BM25 发布索引和空间凭证密钥环。`KNOWLEDGE_GRAPH_*_DAILY_*` 控制每 UTC 日的请求次数及待抽取原文 MiB。装配后可在“知识库设置 → 图谱抽取”绑定已有空间凭证，健康页会报告 Neo4j 探针和 `knowledge-graph` 队列。

`KNOWLEDGE_GRAPH_MODEL_TIMEOUT_SECONDS` 控制图谱抽取及对应凭证测试的单次模型请求时限，默认 60 秒，范围 15–65 秒。HTTP 中间件为凭证验证和结果归档预留 72 秒，自定义反向代理建议使用至少 75 秒的读取超时。异步图谱投影单次 Neo4j 写入最多等待 20 秒，图谱读取时限为 6 秒。连续三次抽取失败后任务暂停，可从文档图谱证据页重试生效版本。

配置 `KNOWLEDGE_NEO4J_READ_USER` 和 `KNOWLEDGE_NEO4J_READ_PASSWORD` 后开放图谱证据查询、混合检索的图谱通道及 MCP `query_graph`。Neo4j Community 支持多个数据库用户，但没有角色级权限分离：每个用户都具有管理员权限。查询与投影可使用不同凭证以便区分用途、独立轮换和审计，但**查询凭证仍能修改/管理数据库，并不是真正的数据库只读凭证**。应用发出的图查询仍限制为固定只读语句，但不能代替数据库权限控制。该部署接受 Community 管理员权限，安全边界依赖强凭证、Neo4j TLS、仅 Docker 内网可达和 MyAI 应用层授权；若之后要求数据库侧读写隔离，应升级到提供角色/权限控制的版本。用配置过图谱抽取的知识库执行一次实体查询，核对返回来源可定位到当前版本，再用无库访问权的成员或 Token 验证应用层拒绝路径。

```bash
# 后端入口健康检查。
curl --fail http://127.0.0.1:8091/healthz

# OpenSandbox 主机诊断端口只绑定 localhost；health 路由无需 API Key。
curl --fail http://127.0.0.1:8090/health
```

GitHub Actions 会自动在一次性 Runner 上启动固定摘要的 OpenSandbox Server 1.2.1、execd、egress 镜像及本地 Parser 镜像，运行以下 live 用例；必须显示 PASS，未配置或 SKIP 会使发布失败。手动运行时，设置 `KNOWLEDGE_TEST_OPENSANDBOX_ENDPOINT`、`KNOWLEDGE_TEST_OPENSANDBOX_API_KEY`、`KNOWLEDGE_TEST_OPENSANDBOX_IMAGE`；要同时核验 Docker 实际绑定地址，还需设置 `KNOWLEDGE_TEST_OPENSANDBOX_EXPECTED_PUBLISH_HOST`，测试主机需安装 Docker CLI 且可访问同一 Daemon。然后从后端项目根目录运行：

```bash
go test -count=1 -v ./internal/ingest -run 'TestOpenSandboxLive(DefaultDeny|ParserRoundTrip)'
```

拒绝出站用例会在一次性合成沙盒中直连尝试公共 IPv4 和 IPv6 地址，并要求连接均失败；同时逐项检查 Docker 实际发布端口都只绑定到 `KNOWLEDGE_TEST_OPENSANDBOX_EXPECTED_PUBLISH_HOST`，拒绝 `0.0.0.0`、其他网卡或空端口映射。解析往返用例要求镜像内包含 `parser_worker/sandbox_task.py` 及其依赖，实际检查文件上传、Protobuf IR 下载及来源行号。所有用例都会清理一次性沙盒。可用 `KNOWLEDGE_TEST_OPENSANDBOX_PROTOCOL`、`KNOWLEDGE_TEST_OPENSANDBOX_TASK` 指定测试协议或镜像内解析入口；私有镜像凭证通过 `KNOWLEDGE_TEST_OPENSANDBOX_IMAGE_USERNAME` 与 `KNOWLEDGE_TEST_OPENSANDBOX_IMAGE_PASSWORD` 成对提供。不要把生产控制面凭证写入 `.env.example` 或提交到仓库。

随后登录管理端“系统健康”页，确认 `OpenSandbox 沙盒解析` 显示“已配置”，运行合成测试，再切换解析模式并上传一份测试文档。OpenSandbox Docker Runtime 需要挂载 Docker Socket；该权限可控制宿主机 Docker，请限制该服务所在网络并妥善保管 API Key。OpenSandbox API Key 仅传给生命周期服务；GHCR 读取 PAT 只用于服务端拉取镜像，不会注入解析沙盒。CI live 测试仅证明隔离测试主机上的配置和行为；部署服务器升级到 1.2.1 后仍须实测动态端口仅绑定 Docker bridge Gateway、后端容器连通、外网不可达及真实解析健康状态。服务器上仍运行 1.1.0 时，不得把未来配置的 `publish_host` 当成已生效的隔离措施。

发布 PDF 派生页功能时，同步更新 API、常驻 Python Parser 和 OpenSandbox 使用的 Parser 镜像。页图按查询时的活动解析策略生成。常驻 gRPC 与沙盒共用 Poppler 渲染器，页图最长边为 1800 像素，总页数包含空白页。一次预览只生成所请求的一页，产物不进入持久化文件或共享 HTTP 缓存。沙盒镜像需支持 `sandbox_task.py --preview-page`，可通过上面的解析往返用例验证。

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

此命令不重建镜像；PostgreSQL、Redis 和 API 日志使用 Compose named volume，OpenSandbox SQLite 元数据保存在 `deploy/opensandbox-data/`（相对 `compose.opensandbox.yaml` 的同级目录）中，普通容器重建会保留本地数据。不要使用 `docker compose down -v`，除非确实要删除 PostgreSQL、Redis 或 API 日志数据卷。
