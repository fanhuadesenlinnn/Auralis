#!/bin/sh
set -eu

PUID="${PUID:-10001}"
PGID="${PGID:-10001}"

mkdir -p /data /music

if [ "$(id -u)" = "0" ]; then
  chown -R "${PUID}:${PGID}" /data 2>/dev/null || true
  # Avoid recursive chown on /music (may contain large libraries or read-only NAS mounts).
  if [ -d /music ] && ! su-exec "${PUID}:${PGID}" test -w /music 2>/dev/null; then
    chown "${PUID}:${PGID}" /music 2>/dev/null || true
  fi
  exec su-exec "${PUID}:${PGID}" /app/auralis "$@"
fi

exec /app/auralis "$@"
