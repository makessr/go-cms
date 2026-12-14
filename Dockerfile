# syntax=docker/dockerfile:1

# ---- 构建阶段：纯 Go 编译，CGO 关闭（生产用 MySQL/PostgreSQL；SQLite 仅本地、测试与旧站兼容，glebarez/sqlite 无需 C 依赖） ----
# 固定在构建机架构上编译，再用 GOOS/GOARCH 交叉编译到目标架构：
# 多架构构建不需要为 arm64 启 QEMU 跑整个 Go 编译器，构建时间大幅缩短。
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build

ARG VERSION=dev
ARG BUILD_TIME=
ARG TARGETOS
ARG TARGETARCH

WORKDIR /src
ENV CGO_ENABLED=0

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath \
        -ldflags "-s -w -X gocms/internal/cms.Version=${VERSION} -X gocms/internal/cms.BuildTime=${BUILD_TIME}" \
        -o /out/gocms .

# ---- 运行阶段：只保留二进制、模板、静态资源、主题与 IP 归属地库 ----
FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 gocms \
    && adduser -D -u 10001 -G gocms gocms

ENV TZ=Asia/Shanghai \
    CMS_ADDR=:8080 \
    CMS_DATA_DIR=/app/data

WORKDIR /app

COPY --from=build /out/gocms ./gocms
COPY templates ./templates
COPY static ./static
COPY assets ./assets
COPY themes ./themes
COPY README.md VERSION ./

# 数据目录（数据库、上传文件、备份、config.json）都在这里，交给非 root 用户。
RUN mkdir -p /app/data/uploads && chown -R gocms:gocms /app

USER gocms
EXPOSE 8080
VOLUME ["/app/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1

ENTRYPOINT ["./gocms"]
