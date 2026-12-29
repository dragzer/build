#!/usr/bin/env bash
# Start local dev infrastructure (postgres + redis) in Docker and render
# Windows-host runtime configs for air.
#
# Windows no longer calls this script: deploy/dev.bat drives scripts/dev.ps1,
# which runs every step as a Windows host process and only shells into
# `wsl docker` for the container calls. dev.sh remains for manual runs from
# inside WSL and for CI.
#
#   bash deploy/scripts/dev.sh              # infra + migrate + render host configs
#   bash deploy/scripts/dev.sh --down       # stop infra and remove rendered configs
#   bash deploy/scripts/dev.sh --no-migrate # skip migrate.sh
#   bash deploy/scripts/dev.sh --enable-plugins notice,member
#                                           # mark compiled-in plugins enabled in sys_plugin
#
# STACK_ROOT is passed in as an environment variable by dev.bat (POSIX path of
# the raw ../system checkout or the assembled staging tree); otherwise it falls
# back to resolve_stack_root (WORKSPACE_DIR or ../system).
#
# Go processes are NOT run in Docker: deploy/dev.bat runs admin-api and
# jobs-runner natively on Windows under air so edits made in Windows / WorkBuddy
# are watched directly (no WSL directory needs to be added to the IDE).
set -Eeuo pipefail
# shellcheck source=deploy/scripts/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

ACTION=up
MIGRATE=1
ENABLE_PLUGINS="${ENABLE_PLUGINS:-}"

usage() { usage_from_header "${BASH_SOURCE[0]}"; }

while [ "$#" -gt 0 ]; do
  case "$1" in
    --down) ACTION=down ;;
    --no-migrate) MIGRATE=0 ;;
    --enable-plugins) ENABLE_PLUGINS="${2:?--enable-plugins requires a comma-separated list}"; shift ;;
    --enable-plugins=*) ENABLE_PLUGINS="${1#*=}" ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
  shift
done

resolve_stack_root
require_docker
load_env

dev_local="$STACK_ROOT/server/.dev-local"
enabled_plugins_file="$DEPLOY_DIR/.dev-enabled-plugins"

case "$ACTION" in
  down)
    compose down
    rm -rf "$dev_local" "$enabled_plugins_file"
    ok "dev infra stopped (volumes kept)"
    exit 0
    ;;
esac

# dev.bat writes the assembled plugin list here; --enable-plugins overrides it.
if [ -z "$ENABLE_PLUGINS" ] && [ -f "$enabled_plugins_file" ]; then
  ENABLE_PLUGINS="$(head -n1 "$enabled_plugins_file")"
fi

# Mark compiled-in plugins enabled before admin-api boots: RunStartup then
# applies their migrations, menus, tenant settings and scheduled-job seeds.
enable_plugins() {
  [ -n "$ENABLE_PLUGINS" ] || return 0
  local ids=() clean=() id
  IFS=',' read -r -a ids <<< "$ENABLE_PLUGINS"
  for id in "${ids[@]}"; do
    # .dev-enabled-plugins is written by Windows echo (CRLF), so strip \r too.
    id="$(printf '%s' "$id" | tr -d '[:space:]')"
    [[ "$id" =~ ^[a-z][a-z0-9]{2,15}$ ]] || die "invalid plugin id: $id"
    clean+=("$id")
  done
  ids=("${clean[@]}")
  log "enabling plugins in sys_plugin: ${ids[*]}"
  python3 - "${ids[@]}" <<'PY' | compose exec -T postgres psql -U "$PG_USER" -d "$PG_DATABASE" -v ON_ERROR_STOP=1 -q
import sys
for pid in sys.argv[1:]:
    print(f"INSERT INTO sys_plugin (plugin_id, name, version, description, is_builtin, enabled) "
          f"VALUES ('{pid}', '{pid}', '0.0.0', '', false, true) "
          f"ON CONFLICT (plugin_id) DO UPDATE SET enabled = true, updated_at = NOW();")
PY
  ok "plugins enabled: ${ids[*]}"
}

# Render config/server/*.yaml with host-loopback addresses (Windows -> WSL
# localhost forwarding). The templates keep ${VAR} placeholders, so the three
# RLS identities and secrets stay identical to the compose stack.
render_host_configs() {
  local host_db="127.0.0.1:${DB_PORT:-5432}"
  local host_redis="127.0.0.1:${REDIS_PORT:-6379}"
  export HOST_DB_DSN="postgres://${APP_DB_USER}:${APP_DB_PASSWORD}@${host_db}/${PG_DATABASE}?sslmode=disable"
  export HOST_DB_MIGRATE_DSN="postgres://${MIGRATE_DB_USER}:${MIGRATE_DB_PASSWORD}@${host_db}/${PG_DATABASE}?sslmode=disable"
  export HOST_DB_PLATFORM_DSN="postgres://${PLATFORM_DB_USER}:${PLATFORM_DB_PASSWORD}@${host_db}/${PG_DATABASE}?sslmode=disable"
  export HOST_REDIS_ADDR="$host_redis"

  python3 - "$DEPLOY_DIR" "$dev_local" <<'PY'
import os, re, sys

deploy_dir, out_dir = sys.argv[1], sys.argv[2]
os.makedirs(out_dir, exist_ok=True)
env = os.environ
values = {
    "DB_DSN": env["HOST_DB_DSN"],
    "DB_MIGRATE_DSN": env["HOST_DB_MIGRATE_DSN"],
    "DB_PLATFORM_DSN": env["HOST_DB_PLATFORM_DSN"],
    "REDIS_ADDR": env["HOST_REDIS_ADDR"],
}
for key in (
    "ALLOW_DEV_SECRETS", "LOG_LEVEL", "REDIS_PASSWORD", "TZ",
    "ADMIN_AUTH_SECRET", "COOKIE_SECURE", "COOKIE_DOMAIN",
    "BOOTSTRAP_ADMIN_USERNAME", "BOOTSTRAP_ADMIN_PASSWORD",
    "CONFIG_MASTER_KEY", "METRICS_ENABLED",
):
    values[key] = env.get(key, "")

for name in ("admin-api", "jobs-runner"):
    src = os.path.join(deploy_dir, "config", "server", f"{name}.yaml")
    txt = open(src, encoding="utf-8").read()
    rendered = re.sub(
        r"\$\{([A-Za-z_][A-Za-z0-9_]*)\}",
        lambda m: values.get(m.group(1), m.group(0)),
        txt,
    )
    with open(os.path.join(out_dir, f"{name}.yaml"), "w", encoding="utf-8", newline="\n") as f:
        f.write(rendered)
PY
}

log "starting postgres and redis"
compose up -d postgres redis
wait_postgres 90

if [ "$MIGRATE" = "1" ]; then
  log "running migrations"
  bash "$SCRIPT_DIR/migrate.sh"
fi

enable_plugins

log "rendering Windows host configs into $dev_local"
render_host_configs

ok "dev infra is ready"
note "stack root -> $STACK_ROOT"
note "postgres -> 127.0.0.1:${DB_PORT:-5432}   redis -> 127.0.0.1:${REDIS_PORT:-6379}"
note "next: run deploy/dev.bat on Windows to start admin-api + jobs-runner under air"
