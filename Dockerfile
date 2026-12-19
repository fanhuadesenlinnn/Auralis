# Stage 1: Build pure-Go binary (CGO_ENABLED=0 with modernc.org/sqlite)
FROM golang:1.22-alpine AS builder

WORKDIR /src
COPY server/ ./

RUN go mod download && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/openmusic ./cmd/openmusic

# Stage 2: Slim runtime image with ffmpeg
FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata ffmpeg nodejs \
    && adduser -D -H -u 10001 openmusic

WORKDIR /app
COPY --from=builder /out/openmusic /app/openmusic
COPY web /app/web

RUN mkdir -p /data /music && chown -R openmusic:openmusic /data /app

USER openmusic

ENV PORT=8080 \
    MUSIC_DIRS=/music \
    DATA_DIR=/data \
    WEB_DIR=/app/web \
    STORE_DRIVER=sqlite \
    FFMPEG_PATH=ffmpeg \
    SCAN_ON_START=true \
    API_AUTH_ENABLED=false \
    LYRICS_SCRAPER_ENABLED=true

EXPOSE 8080

VOLUME ["/data", "/music"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -q -O - http://127.0.0.1:${PORT}/api/health >/dev/null || exit 1

ENTRYPOINT ["/app/openmusic"]
