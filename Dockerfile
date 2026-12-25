# Stage 1: Build pure-Go binary (CGO_ENABLED=0 with modernc.org/sqlite)
FROM golang:1.22-alpine AS builder

WORKDIR /src
COPY server/ ./

RUN go mod download && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/auralis ./cmd/openmusic

# Stage 2: Slim runtime image with ffmpeg, nodejs & yt-dlp
FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata ffmpeg chromaprint nodejs python3 curl su-exec \
    && curl -fsSL --http1.1 --retry 5 --retry-all-errors --retry-delay 2 https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp -o /usr/local/bin/yt-dlp \
    && chmod a+rx /usr/local/bin/yt-dlp \
    && adduser -D -H -u 10001 auralis

WORKDIR /app
COPY --from=builder /out/auralis /app/auralis
COPY web /app/web
COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh

RUN chmod +x /usr/local/bin/docker-entrypoint.sh \
    && mkdir -p /data /music \
    && chown -R auralis:auralis /data /music /app

ENV PORT=8080 \
    MUSIC_DIRS=/music \
    DATA_DIR=/data \
    WEB_DIR=/app/web \
    STORE_DRIVER=sqlite \
    FFMPEG_PATH=ffmpeg \
    SCAN_ON_START=true \
    API_AUTH_ENABLED=true \
    LYRICS_SCRAPER_ENABLED=true \
    PUID=10001 \
    PGID=10001

EXPOSE 8080

VOLUME ["/data", "/music"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -q -O - http://127.0.0.1:${PORT}/api/health >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
