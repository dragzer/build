#!/usr/bin/env bash
# Apply core schema migrations and re-assert the RLS role passwords.
#
#   bash deploy/scripts/migrate.sh            # create roles, set passwords, apply pending migrations
#   bash deploy/scripts/migrate.sh --status   # list applied / pending files, change nothing
#   bash deploy/scripts/migrate.sh --prod     # use compose.prod.yaml (registry images, prod data dir)
#
# Idempotent. admin-api also applies pending migrations at startup; this script
# exists for pre-deploy migrations, fresh databases and explicit role resets.
# The ledger is the same schema_migration table admin-api uses: version is the
# filename without .sql, checksum is the sha256 of the file body. A file that
# changed after it was applied is an error, never silently re-run.
set -Eeuo pipefail
# shellcheck source=deploy/scripts/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

STATUS=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --status) STATUS=1 ;;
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

MIGRATIONS_DIR="$STACK_ROOT/server/migrations"
[ -d "$MIGRATIONS_DIR" ] || die "no migrations directory at $MIGRATIONS_DIR"
INIT_SQL="$DEPLOY_DIR/config/postgres/postgres-init.sql"
[ -f "$INIT_SQL" ] || die "missing $INIT_SQL"

psql_migrate() {
  compose exec -T postgres psql -q -v ON_ERROR_STOP=1 -U "$MIGRATE_DB_USER" -d "$PG_DATABASE" "$@"
}

if [ "$STATUS" = "0" ]; then
  log "starting postgres"
  compose up -d postgres
fi
wait_postgres 90

if [ "$STATUS" = "0" ]; then
  log "ensuring RLS roles and grants (postgres-init.sql)"
  compose exec -T postgres psql -q -v ON_ERROR_STOP=1 -U "$PG_USER" -d "$PG_DATABASE" < "$INIT_SQL"

  log "setting role passwords from $ENV_FILE"
  compose exec -T postgres psql -q -v ON_ERROR_STOP=1 -U "$PG_USER" -d "$PG_DATABASE" \
    -v app_pw="$APP_DB_PASSWORD" -v migrate_pw="$MIGRATE_DB_PASSWORD" -v platform_pw="$PLATFORM_DB_PASSWORD" <<'SQL'
ALTER ROLE dragz_app WITH PASSWORD :'app_pw';
ALTER ROLE dragz_migrate WITH PASSWORD :'migrate_pw';
ALTER ROLE dragz_platform WITH PASSWORD :'platform_pw';
SQL

  log "ensuring the migration ledger"
  psql_migrate -c "CREATE TABLE IF NOT EXISTS schema_migration (
    version VARCHAR(128) PRIMARY KEY,
    checksum CHAR(64) NOT NULL,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
  )"
fi

# Load the ledger as the superuser so --status works before the table exists.
HAS_LEDGER="$(compose exec -T postgres psql -q -tA -U "$PG_USER" -d "$PG_DATABASE" \
  -c "SELECT to_regclass('public.schema_migration') IS NOT NULL" | tr -d '\r[:space:]')"
APPLIED=""
if [ "$HAS_LEDGER" = "t" ]; then
  APPLIED="$(compose exec -T postgres psql -q -tA -F '|' -U "$PG_USER" -d "$PG_DATABASE" \
    -c "SELECT version, checksum FROM schema_migration" | tr -d '\r')"
fi

applied_checksum() {
  printf '%s\n' "$APPLIED" | awk -F'|' -v v="$1" '$1 == v { print $2; exit }'
}

APPLIED_COUNT=0
PENDING=0
FILES="$(find "$MIGRATIONS_DIR" -maxdepth 1 -type f -name '*.sql' | LC_ALL=C sort)"
[ -n "$FILES" ] || die "no migration files in $MIGRATIONS_DIR"

while IFS= read -r file; do
  [ -n "$file" ] || continue
  name="$(basename "$file")"
  version="${name%.sql}"
  [[ "$version" =~ ^[0-9]{3}_[A-Za-z0-9_]+$ ]] || die "invalid migration filename: $name (expected NNN_snake_name.sql)"
  sum="$(sha256_of "$file")"
  prev="$(applied_checksum "$version")"

  if [ -n "$prev" ]; then
    if [ "$prev" != "$sum" ]; then
      die "migration $version was edited after it was applied (applied ${prev:0:12}, current ${sum:0:12}) — restore the file or add a new NNN_ file"
    fi
    APPLIED_COUNT=$((APPLIED_COUNT + 1))
    [ "$STATUS" = "1" ] && ok "applied  $version"
    continue
  fi

  if [ "$STATUS" = "1" ]; then
    note "pending  $version"
    PENDING=$((PENDING + 1))
    continue
  fi

  log "applying $version"
  compose exec -T postgres psql -q -v ON_ERROR_STOP=1 -U "$MIGRATE_DB_USER" -d "$PG_DATABASE" < "$file"
  psql_migrate -c "INSERT INTO schema_migration (version, checksum) VALUES ('$version', '$sum')"
  ok "applied  $version"
  APPLIED_COUNT=$((APPLIED_COUNT + 1))
done <<< "$FILES"

if [ "$STATUS" = "1" ]; then
  log "ledger: $APPLIED_COUNT applied, $PENDING pending"
  [ "$PENDING" = "0" ] || exit 1
else
  ok "migrations up to date ($APPLIED_COUNT applied, 0 pending)"
fi
