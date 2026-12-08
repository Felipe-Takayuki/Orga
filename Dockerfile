# syntax=docker/dockerfile:1

ARG GO_VERSION=1.27

# ---- build ----
FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src

# Cache de módulos separado do código.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o /out/agente ./cmd/agente

# ---- runtime ----
FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 -S agente \
    && adduser -S -u 10001 -G agente -h /app agente \
    && mkdir -p /data /data/backups \
    && chown -R agente:agente /data

WORKDIR /app
COPY --from=build /out/agente /app/agente

USER agente
ENV DB_PATH=/data/app.db \
    BACKUP_DIR=/data/backups \
    LISTEN_ADDR=:8080 \
    TZ=America/Sao_Paulo

EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1

ENTRYPOINT ["/app/agente"]
CMD ["serve"]
