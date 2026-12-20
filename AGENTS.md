# Auralis Development Guidelines

## Dual-Target Compatibility (Docker + LazyCat Microserver)

Auralis targets both standard Docker Compose and LazyCat Microserver native `.lpk` deployments (`deploy/lazycat/`). Every feature change must preserve compatibility with both:

- **Single container & pure Go**: Keep `CGO_ENABLED=0` Go binary + Alpine (`ffmpeg`, `nodejs`) + embedded SQLite (WAL + FTS5). Do not require external databases or Redis.
- **No personal config or secrets in Git**: `deploy/lazycat/*.tpl` and `build-lpk.py` must remain generic and parameterized. Never commit personal domains, `registry.lazycat.cloud` account paths, passwords, or `.lpk` build artifacts.
- **Credential initialization**: Preserve `ADMIN_PASSWORD_FILE` and `GENERATE_ADMIN_PASSWORD=true` behavior in `docker-entrypoint.sh`. Never hardcode plaintext passwords in manifests.
- **Reverse-proxy & multi-origin safety**:
  - Cookie `Secure` flags must rely on `r.TLS != nil || X-Forwarded-Proto == https`.
  - CORS and WebSocket Connect (`/api/ws/connect`) must continue supporting comma-separated `ALLOWED_ORIGINS` (e.g., both public reverse-proxy domain and `*.heiyu.space`).
  - Keep `/api/health` unauthenticated for container healthchecks and tunnel diagnostics, while keeping `/api/*` and `/rest/*` protected when `API_AUTH_ENABLED=true`.
- **Storage & permissions**: Keep all mutable state under `/data` and media libraries under `/music` (LazyCat builds default to `AUTO_DETECT_LAZYCAT_MUSIC=true` + `PUID=0/PGID=0` so user netdisk `Music` directories work out of the box without hardcoding usernames). Do not recursively `chown /music` or recursively scan `/lzcapp/run/mnt/home` in `docker-entrypoint.sh`.
- **Home-broadband friendliness**: Keep `LYRICS_SCRAPER_ENABLED` configurable and LX sources optional.
- **Versioning**: Keep Docker image tag, `deploy/lazycat/` version, and release tags aligned. When shipping server changes, verify `deploy/lazycat/build-lpk.py` still renders cleanly.
