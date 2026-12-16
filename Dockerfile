# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS builder

WORKDIR /src/backend
ENV CGO_ENABLED=0 \
    GOTOOLCHAIN=auto

COPY backend/go.mod backend/go.sum ./
RUN go mod download

COPY backend/ ./
RUN go build -trimpath -ldflags="-s -w" -o /out/damas-server ./cmd/server

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S app \
    && adduser -S -G app app \
    && mkdir -p /app /data \
    && chown -R app:app /app /data

WORKDIR /app
COPY --from=builder /out/damas-server /app/damas-server
COPY web/ /app/web/

USER app

ENV LISTEN_ADDR=":8080" \
    STATIC_DIR="/app/web" \
    DB_PATH="/data/damas-tma.db" \
    GAME_TZ="America/Sao_Paulo" \
    DEV_MODE="false"

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1

ENTRYPOINT ["/app/damas-server"]
