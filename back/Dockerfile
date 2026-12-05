# Go 构建镜像选择仓库 go.mod 使用的 1.26 系列；构建工具不会进入运行镜像。
FROM golang:1.26-bookworm AS go-build
# 仓库根目录即后端源码根目录。
WORKDIR /src
# 先复制模块锁定信息，使源码变更可复用依赖下载层。
COPY go.mod go.sum ./
# 下载 go.mod 声明的模块版本，供后续编译使用。
RUN go mod download
# 仅复制构建后端所需源码、SQL 迁移和已生成的 Go gRPC 绑定。
COPY cmd ./cmd
COPY internal ./internal
COPY parser ./parser
# 关闭 CGO 生成可移植二进制；trimpath 去掉构建机路径，-o 指定输出文件。
RUN CGO_ENABLED=0 go build -trimpath -o /out/knowledge ./cmd/knowledge \
    && CGO_ENABLED=0 go build -trimpath -o /out/knowledge-vector-index ./cmd/knowledge-vector-index

# Go 运行阶段仅保留二进制、CA 根证书和健康检查需要的 curl。
FROM debian:bookworm-slim AS api
# --no-install-recommends 不装推荐软件包；安装后清理包索引并为非 root 创建日志目录。
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/* \
    && install -d -o 10001 -g 10001 /app/log
# 日志工厂以当前工作目录为起点写入 /app/log/log.txt。
WORKDIR /app
# --from 只从 Go 构建阶段复制已编译程序。
COPY --from=go-build /out/knowledge /app/knowledge
COPY --from=go-build /out/knowledge-vector-index /app/knowledge-vector-index
# 固定非 root UID/GID，Compose 的日志卷沿用镜像目录权限。
USER 10001:10001
# 执行形式直接启动 Go 进程，由 Compose 按 SIGINT 请求优雅停止。
ENTRYPOINT ["/app/knowledge"]

# Python 解析服务采用与本地开发一致的 Python 3.12，独立于 Go 进程。
FROM python:3.12-slim-bookworm AS parser
# PYTHONDONTWRITEBYTECODE 禁止写 pyc；PYTHONUNBUFFERED 让启动状态及时出现在容器输出。
ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1
# Poppler 只在 Python 解析镜像中运行；CJK 字符映射和字体用于渲染未嵌字体的中文 PDF。
RUN apt-get update \
    && apt-get install -y --no-install-recommends poppler-utils poppler-data fonts-noto-cjk util-linux \
    && rm -rf /var/lib/apt/lists/*
# 将解析入口和生成的 parser 包放在同一模块查找路径下。
WORKDIR /app/parser_worker
# 按 requirements.txt 安装具体版本；不为镜像保留 pip 缓存。
COPY parser_worker/requirements.txt ./
RUN python -m pip install --no-cache-dir -r requirements.txt
# 复制解析逻辑、gRPC 绑定和部署辅助脚本；构建上下文已排除本机 .env 与虚拟环境。
COPY parser_worker/ ./
COPY deploy/check-parser.py deploy/init-bm25.py ./
# 解析器无权使用 root；不能访问业务数据库密钥或日志卷。
USER 10002:10002
# 默认启动 gRPC 服务，Compose 可用 command 为一次性索引初始化任务换入口。
CMD ["python", "server.py"]

# 网关独立代理正式 REST，不包含或构建前端页面。
FROM nginxinc/nginx-unprivileged:1.28-alpine AS gateway
# 替换默认站点，只允许明确列出的后端路由。
COPY deploy/gateway.conf /etc/nginx/conf.d/default.conf
# 非 root 网关监听 8080；宿主机发布地址由 Compose 决定。
EXPOSE 8080
