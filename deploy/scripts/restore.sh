#!/usr/bin/env bash
# Restore a database dump produced by backup.sh into the stack.
#
#   bash deploy/scripts/restore.sh deploy/backups/db-<timestamp>.dump
#   bash deploy/scripts/restore.sh <dump> --uploads deploy/backups/uploads-<timestamp>.tar.gz
#   bash deploy/scripts/restore.sh <dump> --yes        # skip the confirmation prompt
#   bash deploy/scripts/restore.sh <dump> --prod       # restore into the compose.prod.yaml stack
#
# THIS REPLACES ALL DATA IN $PG_DATABASE. Steps: stop the application
# services, drop and recreate the database, pg_restore the dump as $PG_USER,
# re-run postgres-init.sql (roles/grants are idempotent), optionally untar
# uploads into the uploads volume, start the services and wait until healthy.
set -Eeuo pipefail
# shellcheck source=deploy/scripts/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

DUMP=""
UPLOADS=""
ASSUME_YES=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --uploads) UPLOADS="${2:?--uploads requires a file}"; shift ;;
    --uploads=*) UPLOADS="${1#*=}" ;;
    --yes|-y) ASSUME_YES=1 ;;
    --prod) PROD=1 ;;
    -h|--help) usage_from_header "${BASH_SOURCE[0]}"; exit 0 ;;
    -*) die "unknown option: $1" ;;
    *) [ -z "$DUMP" ] || die "unexpected argument: $1"; DUMP="$1" ;;
  esac
  shift
done
export PROD

[ -n "$DUMP" ] || die "usage: restore.sh <db-<timestamp>.dump> [--uploads <uploads-<timestamp>.tar.gz>] [--yes] [--prod]"
[ -f "$DUMP" ] || die "dump not found: $DUMP"
if [ -n "$UPLOADS" ]; then
  [ -f "$UPLOADS" ] || die "uploads archive not found: $UPLOADS"
fi

resolve_stack_root
require_docker
load_env
[[ "$PG_DATABASE" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] || die "invalid PG_DATABASE: $PG_DATABASE"

verify_sha256() { # <file> — check the sibling .sha256 when present
  local file="$1"
  [ -f "$file.sha256" ] || return 0
  local want got
  want="$(awk '{print $1}' "$file.sha256")"
  got="$(sha256_of "$file")"
  [ "$want" = "$got" ] || die "checksum mismatch for $file (expected ${want:0:12}, got ${got:0:12})"
  ok "checksum ok: $(basename "$file")"
}
verify_sha256 "$DUMP"
[ -n "$UPLOADS" ] && verify_sha256 "$UPLOADS"

if [ "$ASSUME_YES" = "0" ]; then
  confirm_yes "This will DROP and recreate database \"$PG_DATABASE\" from $(basename "$DUMP") and replace all its data."
fi

if [ -z "$(compose ps -q postgres 2>/dev/null || true)" ]; then
  log "starting postgres"
  compose up -d postgres
fi
wait_postgres 90

log "stopping application services"
compose stop admin-api jobs-runner admin-web >/dev/null 2>&1 || true

log "recreating database $PG_DATABASE"
compose exec -T postgres psql -q -v ON_ERROR_STOP=1 -U "$PG_USER" -d postgres <<SQL
SELECT pg_terminate_backend(pid) FROM pg_stat_activity
 WHERE datname = '$PG_DATABASE' AND pid <> pg_backend_pid();
DROP DATABASE IF EXISTS "$PG_DATABASE";
CREATE DATABASE "$PG_DATABASE" OWNER "$PG_USER";
SQL

log "restoring $(basename "$DUMP")"
if ! compose exec -T postgres pg_restore -U "$PG_USER" -d "$PG_DATABASE" --exit-on-error < "$DUMP"; then
  die "pg_restore failed — the database may be partially restored and the application services are still stopped"
fi
ok "database restored"

log "re-asserting RLS roles and grants (postgres-init.sql)"
compose exec -T postgres psql -q -v ON_ERROR_STOP=1 -U "$PG_USER" -d "$PG_DATABASE" \
  < "$DEPLOY_DIR/config/postgres/postgres-init.sql"

if [ -n "$UPLOADS" ]; then
  log "restoring uploads from $(basename "$UPLOADS")"
  compose run --rm --no-deps -T admin-api tar -xzf - -C /app/data < "$UPLOADS"
  ok "uploads restored"
fi

log "starting application services"
if [ "$PROD" = "1" ]; then
  compose up -d --no-build --remove-orphans
else
  compose up -d --remove-orphans
fi

log "waiting for services to become healthy"
if ! wait_healthy 240; then
  compose ps
  die "services did not become healthy after restore"
fi
bash "$SCRIPT_DIR/healthcheck.sh" --quiet
ok "restore complete"
