#!/bin/sh
set -eu

PUID="${PUID:-10001}"
PGID="${PGID:-10001}"

mkdir -p /data /music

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
  if [ -f "${DATA_DIR:-/data}/credentials/admin-password" ]; then
    chmod 600 "${DATA_DIR:-/data}/credentials/admin-password" 2>/dev/null || true
  fi
  # Avoid recursive chown on /music (may contain large libraries or read-only NAS mounts).
  if [ -d /music ] && ! su-exec "${PUID}:${PGID}" test -w /music 2>/dev/null; then
    chown "${PUID}:${PGID}" /music 2>/dev/null || true
  fi
  exec su-exec "${PUID}:${PGID}" /app/auralis "$@"
fi

exec /app/auralis "$@"
