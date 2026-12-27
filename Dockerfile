# syntax=docker/dockerfile:1

FROM golang:1.24-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/tooko ./cmd/tooko

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata \
    && mkdir -p /data

WORKDIR /app
COPY --from=builder /out/tooko /app/tooko

ENV TOOKO_PORT=8080 \
    TOOKO_DATA_DIR=/data \
    TOOKO_FILE_RETENTION_DAYS=7 \
    TOOKO_MAX_UPLOAD_MB=256 \
    TZ=Asia/Shanghai

EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/api/health || exit 1

ENTRYPOINT ["/app/tooko"]
