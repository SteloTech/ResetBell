# syntax=docker/dockerfile:1.7

# ---- 构建阶段 ----
FROM --platform=$BUILDPLATFORM golang:1.27.3-alpine AS builder

WORKDIR /src

# 先拷依赖清单,利用层缓存。
COPY go.mod go.sum ./
RUN go mod download

# 再拷源码并静态构建(纯 Go,无 cgo 依赖;modernc.org/sqlite 为纯 Go 驱动)。
# CGO_ENABLED=0 产出纯静态二进制,可跑在 distroless 上;
# -ldflags -s -w 去掉调试信息,缩小体积。
COPY cmd/ ./cmd/
COPY internal/ ./internal/
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w" \
    -o /out/resetbell ./cmd/resetbell

# ---- 运行阶段 ----
# distroless/static:无 shell、无包管理器;nonroot 以 UID 65532 运行,避免 root。
FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app

# 二进制与示例配置进镜像;真实 config.yaml / 密钥由挂载或 env_file 注入,
# 不烧进镜像(避免密钥进镜像层)。
COPY --from=builder /out/resetbell /app/resetbell
COPY LICENSE NOTICE THIRD_PARTY_NOTICES.md DEPENDENCIES.txt /app/
COPY config.yaml.example /app/config.yaml.example

# SQLite 数据目录(容器内);运行时挂卷持久化。
VOLUME ["/app/data"]

ENTRYPOINT ["/app/resetbell"]
CMD ["/app/config.yaml"]
