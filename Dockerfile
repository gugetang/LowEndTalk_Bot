# LowEndTalk_Bot 多架构镜像：buildx 交叉编译 linux/amd64、linux/arm64、linux/arm/v7。
# 作者：Alilang
#
# 构建示例（多架构 manifest）：
#   docker buildx build --platform linux/amd64,linux/arm64,linux/arm/v7 \
#     -t gugetang/lowendtalk_bot:latest --push .
# 单架构本地构建：docker build -t gugetang/lowendtalk_bot .
#
# 构建阶段固定跑在构建机架构（BUILDPLATFORM），用 TARGETOS/TARGETARCH 交叉编译，
# 不依赖 QEMU 模拟，arm 镜像构建也快。

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src

# TARGET* 由 buildx 按目标平台自动注入；普通 docker build 时为空，回退构建机架构。
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT
# 版本号注入：docker buildx build --build-arg VERSION=v1.0.0
ARG VERSION=dev

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS:-linux} \
    GOARCH=${TARGETARCH:-$(go env GOARCH)} \
    GOARM=$(echo "${TARGETVARIANT}" | tr -dc '0-9') \
    CGO_ENABLED=0 \
    go build -trimpath \
      -ldflags="-s -w -X main.version=${VERSION}" \
      -o /out/lowendtalk_bot .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata su-exec \
    && adduser -D -u 10001 appuser \
    && mkdir -p /app/data \
    && chown -R appuser:appuser /app
WORKDIR /app
COPY --from=build /out/lowendtalk_bot /app/lowendtalk_bot
COPY entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh
# 不设 USER：entrypoint 以 root 修数据目录权限后 su-exec 降权到 appuser。
ENV DATA_DIR=/app/data ADMIN_HOST=0.0.0.0 ADMIN_PORT=2918
VOLUME ["/app/data"]
EXPOSE 2918
ENTRYPOINT ["/entrypoint.sh"]
# 默认单容器同时跑 engine + admin；分开部署时用 command 覆盖为 engine / admin。
CMD ["all"]
