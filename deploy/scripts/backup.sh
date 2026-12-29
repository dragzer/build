#!/usr/bin/env bash
# Back up PostgreSQL (custom-format pg_dump) and the uploads volume.
#
#   bash deploy/scripts/backup.sh                 # write into $BACKUP_DIR (default deploy/backups)
#   bash deploy/scripts/backup.sh --out DIR       # write somewhere else
#   bash deploy/scripts/backup.sh --keep 7        # keep the newest 7 sets (default BACKUP_KEEP or 14)
#   bash deploy/scripts/backup.sh --no-uploads    # database only
#   bash deploy/scripts/backup.sh --prod          # back up the compose.prod.yaml stack
#
# Writes db-<timestamp>.dump (+ .sha256) and uploads-<timestamp>.tar.gz, then
# prunes older sets beyond --keep. Safe to run from cron. pg_dump -Fc keeps the
# archive restorable with pg_restore (see restore.sh).
set -Eeuo pipefail
# shellcheck source=deploy/scripts/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

OUT_DIR=""
KEEP=""
WITH_UPLOADS=1
while [ "$#" -gt 0 ]; do
  case "$1" in
    --out) OUT_DIR="${2:?--out requires a directory}"; shift ;;
    --out=*) OUT_DIR="${1#*=}" ;;
    --keep) KEEP="${2:?--keep requires a number}"; shift ;;
    --keep=*) KEEP="${1#*=}" ;;
    --no-uploads) WITH_UPLOADS=0 ;;
    --prod) PROD=1 ;;
    -h|--help) usage_from_header "${BASH_SOURCE[0]}"; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
  shift
done
export PROD

resolve_stack_root
require_docker
load_env

[ -n "$KEEP" ] || KEEP="$BACKUP_KEEP"
[[ "$KEEP" =~ ^[0-9]+$ ]] && [ "$KEEP" -ge 1 ] || die "--keep must be a positive integer"
if [ -z "$OUT_DIR" ]; then
  OUT_DIR="${BACKUP_DIR:-$DEPLOY_DIR/backups}"
fi
case "$OUT_DIR" in
  /*) ;;
  *) OUT_DIR="$BUILD_DIR/$OUT_DIR" ;;
esac
mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"

write_sha256() { # <file>
  printf '%s  %s\n' "$(sha256_of "$1")" "$(basename "$1")" > "$1.sha256"
}

if [ -z "$(compose ps -q postgres 2>/dev/null || true)" ]; then
  log "starting postgres"
  compose up -d postgres
fi
wait_postgres 90

TS="$(date +%Y%m%d-%H%M%S)"
DUMP="$OUT_DIR/db-$TS.dump"

log "dumping database $PG_DATABASE"
compose exec -T postgres pg_dump -U "$PG_USER" -d "$PG_DATABASE" --format=custom --compress=6 > "$DUMP"
[ -s "$DUMP" ] || { rm -f "$DUMP"; die "pg_dump produced an empty file"; }
# Sanity check: the archive is readable by pg_restore.
if ! compose exec -T postgres pg_restore --list < "$DUMP" >/dev/null 2>&1; then
  rm -f "$DUMP"
  die "dump $DUMP failed pg_restore --list"
fi
write_sha256 "$DUMP"
ok "wrote $DUMP ($(du -h "$DUMP" | cut -f1))"

if [ "$WITH_UPLOADS" = "1" ]; then
  UP="$OUT_DIR/uploads-$TS.tar.gz"
  if [ -n "$(compose ps -q admin-api 2>/dev/null || true)" ]; then
    log "archiving uploads volume"
    if compose run --rm --no-deps -T admin-api tar -czf - -C /app/data uploads > "$UP" 2>/dev/null && [ -s "$UP" ]; then
      write_sha256 "$UP"
      ok "wrote $UP"
    else
      rm -f "$UP"
      warn "uploads archive failed — the database dump is still valid"
    fi
  else
    warn "admin-api container not created — skipping uploads archive"
  fi
fi

prune() { # <prefix> <extension>
  local prefix="$1" ext="$2" file
  while IFS= read -r file; do
    [ -n "$file" ] || continue
    rm -f "$file" "$file.sha256"
    note "pruned $(basename "$file")"
  done < <({ ls -1t "$OUT_DIR"/"$prefix"-*."$ext" 2>/dev/null || true; } | tail -n +"$((KEEP + 1))")
}
prune db dump
[ "$WITH_UPLOADS" = "1" ] && prune uploads tar.gz

ok "backup complete in $OUT_DIR (keeping the newest $KEEP)"
