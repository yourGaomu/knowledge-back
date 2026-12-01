# Node 仅负责用 npm lockfile 编译管理端，不进入静态运行镜像。
FROM node:24-bookworm-slim AS web-build
# npm 命令从前端工程目录执行。
WORKDIR /src/front
# 先用 lockfile 安装确定的依赖版本；构建不运行 npm 审计和募资提示。
COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund
# 依赖安装完成后再复制源码，方便构建缓存复用。
COPY . ./
# 容器部署固定为 real，经同源 Nginx 访问实际后端；不加入 Mock Worker 或源映射。
RUN VITE_API_MODE=real npm run build \
    && rm -f dist/mockServiceWorker.js \
    && find dist -type f -name '*.map' -delete

# 非 root Nginx 运行阶段，仅包含静态文件和固定的同源反代规则。
FROM nginxinc/nginx-unprivileged:1.28-alpine AS web
# 只发布编译生成的页面与资源，不发布源码或 Node 依赖。
COPY --from=web-build /src/front/dist/ /usr/share/nginx/html/
# 替换默认站点，使用项目定义的正式 API 路径与上传限制。
COPY deploy/nginx.conf /etc/nginx/conf.d/default.conf
# 声明内部 HTTP 端口；实际宿主机映射由 Compose 控制。
EXPOSE 8080
