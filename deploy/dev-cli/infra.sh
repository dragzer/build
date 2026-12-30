#!/usr/bin/env bash
# One-click: start only the infrastructure (postgres + redis) from the build
# deploy compose stack, so the Go services can run on the host with hot-reload.
#
#   bash deploy/dev-cli/infra.sh          # start postgres + redis
#   bash deploy/dev-cli/infra.sh --stop   # stop the stack (volumes kept)
set -Eeuo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

if [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ]; then
    cat <<'EOF'
Usage:
  bash deploy/dev-cli/infra.sh           # start postgres + redis
  bash deploy/dev-cli/infra.sh --stop    # stop the stack (volumes kept)

Uses build/deploy/compose/compose.yaml and build/deploy/.env, the same stack as
dev-gui and deploy/scripts/*.sh. Host ports default to those in .env.

Environment:
  STACK_ROOT         system source tree (default: sibling ../system)
  DRAGZ_SYSTEM_DIR   alias for STACK_ROOT
  ENV_FILE           compose env file (default: build/deploy/.env)
EOF
    exit 0
fi

if [ "$#" -gt 1 ] || { [ "$#" -eq 1 ] && [ "$1" != "--stop" ]; }; then
    die "unknown option: $1 (try --help)"
fi

require_docker

if [ "${1:-}" = "--stop" ]; then
    log "stopping infrastructure"
    run_compose down
    ok "infrastructure stopped"
    exit 0
fi

log "starting postgres + redis"
run_compose up -d postgres redis

printf '    waiting for postgres '
for _ in $(seq 1 60); do
    if run_compose exec -T postgres pg_isready -q >/dev/null 2>&1; then
        printf ' %sready%s\n' "$C_GRN" "$C_RST"
        break
    fi
    printf '.'
    sleep 2
done

config_value() {
  local key="$1" fallback="$2" value
  value="$(sed -nE "s|^[[:space:]]*${key}=[[:space:]]*\"?([^\"#]*)\"?[[:space:]]*(#.*)?\$|\\1|p" "$ENV_FILE" 2>/dev/null | tail -1)"
  printf '%s' "${value:-$fallback}"
}

PG_DATABASE="$(config_value PG_DATABASE dragz_admin)"
DB_PORT="$(config_value DB_PORT 5432)"
REDIS_PORT="$(config_value REDIS_PORT 6379)"

echo
log "infrastructure is up — run the services on the host:"
note "cd server && go run ./cmd/admin-api -f etc/admin-api.local.yaml"
note "cd server && go run ./cmd/jobs-runner -f etc/jobs-runner.local.yaml"
echo
# The API connects as dragz_app (no BYPASSRLS) so row-level security is
# enforced; dragz_admin is the initdb superuser and is only used to
# administer the database.
note "app:      postgres://dragz_app:dragz_app@127.0.0.1:${DB_PORT}/${PG_DATABASE}"
note "migrate:  postgres://dragz_migrate:dragz_migrate@127.0.0.1:${DB_PORT}/${PG_DATABASE}"
note "platform: postgres://dragz_platform:dragz_platform@127.0.0.1:${DB_PORT}/${PG_DATABASE}"
note "redis:    127.0.0.1:${REDIS_PORT}"
note "stop:     bash deploy/dev-cli/infra.sh --stop"
