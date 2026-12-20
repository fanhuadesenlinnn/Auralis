#!/bin/sh
set -eu

PUID="${PUID:-10001}"
PGID="${PGID:-10001}"

mkdir -p /data /music

# On LazyCat Microserver builds, default to the user's netdisk Music directory
# when /music has not been explicitly populated or bound to a custom path.
# Checks only fixed top-level paths (no recursive filesystem traversal).
if [ "${AUTO_DETECT_LAZYCAT_MUSIC:-false}" = "true" ] && [ "${MUSIC_DIRS:-/music}" = "/music" ]; then
  if [ -z "$(ls -A /music 2>/dev/null || true)" ]; then
    DETECTED=""
    if [ -d /lzcapp/run/mnt/home/Music ]; then
      DETECTED="/lzcapp/run/mnt/home/Music"
    elif [ -d /lzcapp/run/mnt/home ]; then
      for dir in /lzcapp/run/mnt/home/*/Music; do
        if [ -d "$dir" ]; then
          if [ -n "$DETECTED" ]; then
            DETECTED="${DETECTED},${dir}"
          else
            DETECTED="$dir"
          fi
        fi
      done
    fi
    if [ -n "$DETECTED" ]; then
      MUSIC_DIRS="$DETECTED"
      export MUSIC_DIRS
    fi
  fi
fi

# Support file-based or auto-generated initial admin credentials for
# packaging targets (such as LazyCat LPK) where plaintext secrets should
# not be embedded in deployment manifests.
if [ -n "${ADMIN_PASSWORD_FILE:-}" ] && [ -f "${ADMIN_PASSWORD_FILE}" ]; then
  ADMIN_PASSWORD="$(tr -d '\r\n' < "${ADMIN_PASSWORD_FILE}")"
  export ADMIN_PASSWORD
elif [ -z "${ADMIN_PASSWORD:-}" ] && [ "${GENERATE_ADMIN_PASSWORD:-false}" = "true" ]; then
  CRED_FILE="${ADMIN_PASSWORD_FILE:-${DATA_DIR:-/data}/credentials/admin-password}"
  mkdir -p "$(dirname "${CRED_FILE}")"
  if [ ! -s "${CRED_FILE}" ]; then
    umask 077
    od -An -N18 -tx1 /dev/urandom | tr -d ' \n' > "${CRED_FILE}"
  fi
  ADMIN_PASSWORD="$(tr -d '\r\n' < "${CRED_FILE}")"
  export ADMIN_PASSWORD
fi

if [ "$(id -u)" = "0" ]; then
  chown -R "${PUID}:${PGID}" /data 2>/dev/null || true
  if [ -n "${ADMIN_PASSWORD_FILE:-}" ] && [ -f "${ADMIN_PASSWORD_FILE}" ]; then
    chmod 600 "${ADMIN_PASSWORD_FILE}" 2>/dev/null || true
  fi
  if [ -n "${CRED_FILE:-}" ] && [ -f "${CRED_FILE}" ]; then
    chmod 600 "${CRED_FILE}" 2>/dev/null || true
  elif [ -f "${DATA_DIR:-/data}/credentials/admin-password" ]; then
    chmod 600 "${DATA_DIR:-/data}/credentials/admin-password" 2>/dev/null || true
  fi
  # Avoid recursive chown on /music (may contain large libraries or read-only NAS mounts).
  if [ -d /music ] && ! su-exec "${PUID}:${PGID}" test -w /music 2>/dev/null; then
    chown "${PUID}:${PGID}" /music 2>/dev/null || true
  fi
  exec su-exec "${PUID}:${PGID}" /app/auralis "$@"
fi

exec /app/auralis "$@"
