#!/usr/bin/env bash
# Stage-4 lifecycle smoke: full -> core -> full on one database.
#
# Verifies that:
#   * full edition boots with plugins enabled, plugin migrations create tables
#     and plugin tenant tables enforce FORCE RLS for dragz_app;
#   * switching to the core binary hides plugin menus / routes / plugins without
#     losing menu rows, role grants, scheduled jobs or plugin-table data;
#   * switching back to full restores menus, grants, plugins and job wiring.
#
# Requires Docker Engine + Compose on Linux, a system checkout (SYSTEM_DIR) and
# a staged plugin ref set (editions/full.yaml + editions/core.yaml).
set -Eeuo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BUILD_DIR="${BUILD_DIR:-$(cd "$SCRIPT_DIR/.." && pwd)}"
SYSTEM_DIR="${SYSTEM_DIR:-$(cd "$BUILD_DIR/.." && pwd)/system}"
DRAGZER_BUILD="${DRAGZER_BUILD:-dragzer-build}"
PROJECT="${SMOKE_PROJECT:-dragz-lifecycle-smoke}"
API_PORT="${SMOKE_API_PORT:-25280}"
WORK="$(mktemp -d)"

export BUILD_DIR
export PROJECT API_PORT
SMOKE_WORKSPACE=""
# shellcheck source=scripts/smoke-lib.sh
source "$SCRIPT_DIR/smoke-lib.sh"

cleanup() {
  teardown_stack
  rm -rf "$WORK"
}
trap cleanup EXIT

[ -d "$SYSTEM_DIR/backend" ] || fail "SYSTEM_DIR=$SYSTEM_DIR does not look like a system checkout"
command -v "$DRAGZER_BUILD" >/dev/null 2>&1 || fail "dragzer-build binary not found (set DRAGZER_BUILD)"

assemble_edition() {
  local edition="$1" ws="$2"
  rm -rf "$ws"
  "$DRAGZER_BUILD" staging -system "$SYSTEM_DIR" -workspace "$ws" -force >/dev/null
  python3 - "$BUILD_DIR/editions/$edition.yaml" <<'PY' | while read -r id repo ref; do
import sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
for p in doc.get("plugins") or []:
    print(p["id"], p["repo"], p["ref"])
PY
    "$DRAGZER_BUILD" assemble -workspace "$ws" -repo "$repo" -ref "$ref" -force >/dev/null
  done
  ok "assembled $edition staging"
}

build_images() {
  local edition="$1" ws="$2"
  docker build -q -f "$BUILD_DIR/targets/postgres/Dockerfile.postgres" -t "dragz-postgres:$edition" "$ws" >/dev/null
  docker build -q -f "$BUILD_DIR/targets/backend/admin-api/Dockerfile" -t "dragz-admin-api:$edition" "$ws" >/dev/null
  docker build -q -f "$BUILD_DIR/targets/backend/jobs-runner/Dockerfile" -t "dragz-jobs-runner:$edition" "$ws" >/dev/null
  ok "built $edition images"
}

use_edition() {
  local edition="$1"
  docker tag "dragz-admin-api:$edition" "$PROJECT-admin-api"
  docker tag "dragz-jobs-runner:$edition" "$PROJECT-jobs-runner"
}

start_backend() {
  local ws="$1"
  export SMOKE_WORKSPACE="$ws"
  compose up -d --no-build --force-recreate admin-api jobs-runner >/dev/null
  wait_ready
}

FULL_WS="$WORK/full"
CORE_WS="$WORK/core"
assemble_edition full "$FULL_WS"
assemble_edition core "$CORE_WS"
build_images full "$FULL_WS"
build_images core "$CORE_WS"

SMOKE_WORKSPACE="$FULL_WS"
docker tag dragz-postgres:full dragz-postgres:local
use_edition full
log "starting full stack"
compose up -d --no-build postgres redis >/dev/null
compose up -d --no-build admin-api jobs-runner >/dev/null
wait_ready

TOKEN="$(unlock_admin 'DragzDev2026!')"
log "full: enabling notice + member"
enable_plugin "$TOKEN" notice
enable_plugin "$TOKEN" member

PLUGINS_FULL="$(plugin_ids "$TOKEN")"
assert_contains_csv "$PLUGINS_FULL" notice "full plugin list"
assert_contains_csv "$PLUGINS_FULL" member "full plugin list"
ENABLED_FULL="$(enabled_plugin_ids "$TOKEN")"
assert_contains_csv "$ENABLED_FULL" notice "full enabled plugins"
assert_contains_csv "$ENABLED_FULL" member "full enabled plugins"
MENU_CODES_FULL="$(menu_codes "$TOKEN")"
assert_contains_csv "$MENU_CODES_FULL" member_list "full menus"
assert_contains_csv "$MENU_CODES_FULL" system_notice "full menus"

log "full: seeding state and checking plugin-table RLS"
psql_exec "INSERT INTO member_level (tenant_id, code, name, min_growth) VALUES (1, 'smoke-level', 'Smoke Level', 0) ON CONFLICT DO NOTHING"
psql_exec "INSERT INTO sys_role_menu (role_id, menu_id, tenant_id) SELECT 1, id, 1 FROM sys_menu WHERE code = 'member_list' AND plugin_id = 'member' AND deleted_at IS NULL ON CONFLICT DO NOTHING"

RLS_TABLES="$(psql_q "SELECT count(*) FROM pg_class WHERE relname IN ('member_level','member_tenant_member','member_ledger') AND relkind = 'r' AND relrowsecurity AND relforcerowsecurity")"
assert_eq 3 "$RLS_TABLES" "member plugin tables with FORCE RLS"
APP_BYPASS="$(psql_q "SELECT CASE WHEN rolbypassrls THEN 't' ELSE 'f' END FROM pg_roles WHERE rolname = 'dragz_app'")"
assert_eq f "$APP_BYPASS" "dragz_app rolbypassrls"

rls_count() {
  local tenant="$1"
  compose exec -T postgres psql -q -tA -v ON_ERROR_STOP=1 -U dragz_app -d dragz_admin \
    -c "SET app.tenant_id = '$tenant'" \
    -c "SELECT count(*) FROM member_level WHERE code = 'smoke-level'" | tr -d '\r' | sed '/^$/d' | tail -1
}
assert_eq 1 "$(rls_count 1)" "dragz_app sees own tenant member_level"
assert_eq 0 "$(rls_count 2)" "dragz_app cannot cross tenant boundary"

MENUS_VISIBLE_FULL="$(psql_q "SELECT count(*) FROM sys_menu WHERE plugin_id IN ('notice','member') AND deleted_at IS NULL")"
MENUS_TOTAL_FULL="$(psql_q "SELECT count(*) FROM sys_menu WHERE plugin_id IN ('notice','member')")"
GRANTS_FULL="$(psql_q "SELECT count(*) FROM sys_role_menu rm JOIN sys_menu m ON m.id = rm.menu_id WHERE m.plugin_id IN ('notice','member')")"
# Super-admin grants must survive an edition switch untouched; tenant_admin
# grants are re-derived from the plan bound on every boot (and regain hidden
# plugin pages once the plugin returns because their plan binding survives).
SUPER_GRANTS_FULL="$(psql_q "SELECT count(*) FROM sys_role_menu rm JOIN sys_menu m ON m.id = rm.menu_id JOIN sys_role r ON r.id = rm.role_id WHERE m.plugin_id IN ('notice','member') AND r.code = 'super_admin'")"
PLAN_BINDINGS_FULL="$(psql_q "SELECT count(*) FROM sys_plan_menu pm JOIN sys_menu m ON m.id = pm.menu_id WHERE m.plugin_id IN ('notice','member')")"
JOB_FULL="$(psql_q "SELECT cron_expression || '|' || plugin_id || '|' || enabled::text FROM sys_scheduled_job WHERE handler = 'notice.publish_due' AND deleted_at IS NULL")"
assert_gt "$MENUS_VISIBLE_FULL" 0 "visible plugin menus (full)"
assert_ge "$GRANTS_FULL" 1 "plugin menu grants (full)"
assert_gt "$PLAN_BINDINGS_FULL" 0 "plugin menu plan bindings (full)"
case "$JOB_FULL" in
  *"|notice|"*) ok "notice job seeded with plugin_id=notice ($JOB_FULL)" ;;
  *) fail "unexpected notice.publish_due row: [$JOB_FULL]" ;;
esac

log "switching to core edition (same database)"
compose stop admin-api jobs-runner >/dev/null
use_edition core
start_backend "$CORE_WS"
TOKEN="$(unlock_admin "$SMOKE_PASSWORD")"

PLUGINS_CORE="$(plugin_ids "$TOKEN")"
assert_eq system "$PLUGINS_CORE" "core plugin list"
ENABLED_CORE="$(enabled_plugin_ids "$TOKEN")"
assert_eq system "$ENABLED_CORE" "core enabled plugins"
MENU_CODES_CORE="$(menu_codes "$TOKEN")"
assert_not_contains_csv "$MENU_CODES_CORE" member_list "core menus"
assert_not_contains_csv "$MENU_CODES_CORE" system_notice "core menus"
assert_eq 404 "$(http_status "$TOKEN" /api/system/notices)" "core hides /api/system/notices"
assert_eq 404 "$(http_status "$TOKEN" /api/member/levels)" "core hides /api/member/levels"

MENUS_VISIBLE_CORE="$(psql_q "SELECT count(*) FROM sys_menu WHERE plugin_id IN ('notice','member') AND deleted_at IS NULL")"
assert_eq 0 "$MENUS_VISIBLE_CORE" "core hides plugin menu rows"
assert_eq "$MENUS_TOTAL_FULL" "$(psql_q "SELECT count(*) FROM sys_menu WHERE plugin_id IN ('notice','member')")" "core keeps plugin menu rows"
assert_eq "$SUPER_GRANTS_FULL" "$(psql_q "SELECT count(*) FROM sys_role_menu rm JOIN sys_menu m ON m.id = rm.menu_id JOIN sys_role r ON r.id = rm.role_id WHERE m.plugin_id IN ('notice','member') AND r.code = 'super_admin'")" "core keeps super_admin plugin menu grants"
assert_eq "$PLAN_BINDINGS_FULL" "$(psql_q "SELECT count(*) FROM sys_plan_menu pm JOIN sys_menu m ON m.id = pm.menu_id WHERE m.plugin_id IN ('notice','member')")" "core keeps plugin menu plan bindings"
assert_eq "$JOB_FULL" "$(psql_q "SELECT cron_expression || '|' || plugin_id || '|' || enabled::text FROM sys_scheduled_job WHERE handler = 'notice.publish_due' AND deleted_at IS NULL")" "core keeps notice job row"
assert_eq 1 "$(psql_q "SELECT count(*) FROM member_level WHERE code = 'smoke-level'")" "core keeps plugin table data"

log "switching back to full edition (same database)"
compose stop admin-api jobs-runner >/dev/null
use_edition full
start_backend "$FULL_WS"
TOKEN="$(unlock_admin "$SMOKE_PASSWORD")"

PLUGINS_BACK="$(plugin_ids "$TOKEN")"
assert_contains_csv "$PLUGINS_BACK" notice "full-restored plugin list"
assert_contains_csv "$PLUGINS_BACK" member "full-restored plugin list"
ENABLED_BACK="$(enabled_plugin_ids "$TOKEN")"
assert_contains_csv "$ENABLED_BACK" notice "full-restored enabled plugins"
assert_contains_csv "$ENABLED_BACK" member "full-restored enabled plugins"
MENU_CODES_BACK="$(menu_codes "$TOKEN")"
assert_contains_csv "$MENU_CODES_BACK" member_list "full-restored menus"
assert_contains_csv "$MENU_CODES_BACK" system_notice "full-restored menus"
assert_eq 200 "$(http_status "$TOKEN" /api/system/notices)" "full-restored /api/system/notices"
assert_eq 200 "$(http_status "$TOKEN" /api/member/levels)" "full-restored /api/member/levels"
assert_eq "$MENUS_VISIBLE_FULL" "$(psql_q "SELECT count(*) FROM sys_menu WHERE plugin_id IN ('notice','member') AND deleted_at IS NULL")" "full-restored visible plugin menus"
assert_eq "$GRANTS_FULL" "$(psql_q "SELECT count(*) FROM sys_role_menu rm JOIN sys_menu m ON m.id = rm.menu_id WHERE m.plugin_id IN ('notice','member')")" "full-restored plugin menu grants"
assert_eq "$SUPER_GRANTS_FULL" "$(psql_q "SELECT count(*) FROM sys_role_menu rm JOIN sys_menu m ON m.id = rm.menu_id JOIN sys_role r ON r.id = rm.role_id WHERE m.plugin_id IN ('notice','member') AND r.code = 'super_admin'")" "full-restored super_admin plugin menu grants"
assert_eq "$PLAN_BINDINGS_FULL" "$(psql_q "SELECT count(*) FROM sys_plan_menu pm JOIN sys_menu m ON m.id = pm.menu_id WHERE m.plugin_id IN ('notice','member')")" "full-restored plugin menu plan bindings"
assert_eq "$JOB_FULL" "$(psql_q "SELECT cron_expression || '|' || plugin_id || '|' || enabled::text FROM sys_scheduled_job WHERE handler = 'notice.publish_due' AND deleted_at IS NULL")" "full-restored notice job row"
assert_eq 1 "$(psql_q "SELECT count(*) FROM member_level WHERE code = 'smoke-level'")" "full-restored plugin table data"

log "lifecycle smoke passed"
