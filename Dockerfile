# LowEndTalk_Bot 多阶段构建：编译单二进制，运行镜像仅含 ca-certificates。
# 作者：Alilang
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/lowendtalk_bot .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 appuser \
    && mkdir -p /app/data \
    && chown -R appuser:appuser /app
WORKDIR /app
COPY --from=build /out/lowendtalk_bot /app/lowendtalk_bot
USER appuser
ENV DATA_DIR=/app/data ADMIN_HOST=0.0.0.0 ADMIN_PORT=2918
VOLUME ["/app/data"]
EXPOSE 2918
ENTRYPOINT ["/app/lowendtalk_bot"]
CMD ["admin"]
