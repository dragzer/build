#!/usr/bin/env bash
# Stage-4 upgrade smoke: boot the previous release's full stack on a fresh
# database, seed data, then replace only admin-api/jobs-runner with the new
# full edition binaries against the same database.
#
# OLD_SYSTEM_DIR must be a checkout of the previous release's system commit, and
# OLD_BUILD_DIR the build checkout of that same release (its CLI and Dockerfiles
# match the old tree layout, backend/ before v0.1.5 and server/ from v0.1.5 on).
# Releases up to v0.1.3 are pre-plugin-extraction trees that still bundle
# notice/member under {backend,server}/plugins, so their images build straight
# from that checkout. From v0.1.4 on the system tree no longer carries plugin
# sources, so the previous release's staging is assembled from OLD_SYSTEM_DIR
# plus the plugin pins in OLD_LOCK (that release's release.lock.json). The new
# system + plugins are staged from SYSTEM_DIR and release.lock.json (full).
set -Eeuo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BUILD_DIR="${BUILD_DIR:-$(cd "$SCRIPT_DIR/.." && pwd)}"
SYSTEM_DIR="${SYSTEM_DIR:-$(cd "$BUILD_DIR/.." && pwd)/system}"
OLD_SYSTEM_DIR="${OLD_SYSTEM_DIR:?set OLD_SYSTEM_DIR to the previous release system checkout}"
OLD_BUILD_DIR="${OLD_BUILD_DIR:?set OLD_BUILD_DIR to the previous release build checkout}"
OLD_LOCK="${OLD_LOCK:-}"
DZB_BIN="${DZB_BIN:-dzb}"
DZB_OLD_BIN="${DZB_OLD_BIN:-$DZB_BIN}"
PROJECT="${SMOKE_PROJECT:-dragz-upgrade-smoke}"
API_PORT="${SMOKE_API_PORT:-25280}"
WORK="$(mktemp -d)"

export BUILD_DIR
export PROJECT API_PORT

# shellcheck source=scripts/smoke-lib.sh
source "$SCRIPT_DIR/smoke-lib.sh"

cleanup() {
  teardown_stack
  rm -rf "$WORK"
}
trap cleanup EXIT

system_layout() {
  if [ -d "$1/server" ]; then
    echo server
  elif [ -d "$1/backend" ]; then
    echo backend
  else
    return 1
  fi
}

NEW_LAYOUT="$(system_layout "$SYSTEM_DIR")" || fail "SYSTEM_DIR=$SYSTEM_DIR does not look like a system checkout"
[ "$NEW_LAYOUT" = "server" ] || fail "current SYSTEM_DIR must use server/ layout (got $NEW_LAYOUT)"
OLD_LAYOUT="$(system_layout "$OLD_SYSTEM_DIR")" || fail "OLD_SYSTEM_DIR=$OLD_SYSTEM_DIR does not look like a system checkout"
OLD_BUILD_LAYOUT=""
if [ -f "$OLD_BUILD_DIR/deploy/docker/Dockerfile.server" ]; then
  OLD_BUILD_LAYOUT="deploy"
elif [ -d "$OLD_BUILD_DIR/targets/$OLD_LAYOUT" ]; then
  OLD_BUILD_LAYOUT="targets"
else
  fail "OLD_BUILD_DIR=$OLD_BUILD_DIR is neither a deploy/ nor a legacy targets/$OLD_LAYOUT checkout"
fi
command -v "$DZB_BIN" >/dev/null 2>&1 || fail "dzb binary not found (set DZB_BIN)"
command -v "$DZB_OLD_BIN" >/dev/null 2>&1 || fail "previous-release CLI not found (set DZB_OLD_BIN)"

assemble_from_lock() {
  local system="$1" ws="$2" lock="$3" label="$4" cli="$5" build_dir="$6"
  rm -rf "$ws"
  "$cli" staging -system "$system" -workspace "$ws" -build-dir "$build_dir" -force >/dev/null
  python3 - "$lock" <<'PY' | while read -r id repo ref; do
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
for p in doc.get("plugins") or []:
    print(p["id"], p["repo"], p["ref"])
PY
    "$cli" assemble -workspace "$ws" -repo "$repo" -ref "$ref" -build-dir "$build_dir" -force >/dev/null
  done
  ok "assembled $label"
}

# Releases up to v0.1.3 bundle the plugin sources in the system tree.
old_tree_bundles_plugins() {
  local plugins_dir="$OLD_SYSTEM_DIR/$OLD_LAYOUT/plugins"
  [ -d "$plugins_dir/notice" ] && [ -d "$plugins_dir/member" ]
}

build_images() {
  local label="$1" context="$2" targets="$3" layout="$4"
  docker build -q -f "$targets/postgres/Dockerfile.postgres" -t "dragz-postgres:$label" "$context" >/dev/null
  docker build -q -f "$targets/$layout/admin-api/Dockerfile" -t "dragz-admin-api:$label" "$context" >/dev/null
  docker build -q -f "$targets/$layout/jobs-runner/Dockerfile" -t "dragz-jobs-runner:$label" "$context" >/dev/null
  ok "built $label images"
}

# Releases using the unified deploy/ layout share one server image and the
# stock postgres image, just like the current tree.
build_old_images() {
  local label="$1" context="$2"
  if [ "$OLD_BUILD_LAYOUT" = "deploy" ]; then
    docker build -q -f "$OLD_BUILD_DIR/deploy/docker/Dockerfile.server" -t "dragz-admin-api:$label" "$context" >/dev/null
    ok "built $label image"
  else
    build_images "$label" "$context" "$OLD_BUILD_DIR/targets" "$OLD_LAYOUT"
  fi
}

# The current build tree ships one server image for admin-api and jobs-runner
# (deploy/docker/Dockerfile.server) and uses the stock postgres image.
build_new_images() {
  local label="$1" context="$2"
  docker build -q -f "$BUILD_DIR/deploy/docker/Dockerfile.server" -t "dragz-admin-api:$label" "$context" >/dev/null
  ok "built $label image"
}

use_label() {
  local label="$1"
  docker tag "dragz-admin-api:$label" "$PROJECT-admin-api"
  if docker image inspect "dragz-jobs-runner:$label" >/dev/null 2>&1; then
    docker tag "dragz-jobs-runner:$label" "$PROJECT-jobs-runner"
  else
    docker tag "dragz-admin-api:$label" "$PROJECT-jobs-runner"
  fi
}

NEW_WS="$WORK/new-full"
if old_tree_bundles_plugins; then
  log "building previous-release images from bundled tree $OLD_SYSTEM_DIR"
  build_old_images old "$OLD_SYSTEM_DIR"
else
  [ -n "$OLD_LOCK" ] && [ -f "$OLD_LOCK" ] || fail "OLD_LOCK must point at the previous release's release.lock.json (system tree no longer bundles plugins)"
  OLD_WS="$WORK/old-full"
  log "assembling previous-release staging from $OLD_SYSTEM_DIR + $OLD_LOCK (layout: $OLD_LAYOUT)"
  assemble_from_lock "$OLD_SYSTEM_DIR" "$OLD_WS" "$OLD_LOCK" "previous-release full staging" "$DZB_OLD_BIN" "$OLD_BUILD_DIR"
  build_old_images old "$OLD_WS"
fi
log "building new full-edition staging and images"
assemble_from_lock "$SYSTEM_DIR" "$NEW_WS" "$BUILD_DIR/release.lock.json" "new full staging" "$DZB_BIN" "$BUILD_DIR"
build_new_images new "$NEW_WS"

SMOKE_WORKSPACE="$NEW_WS"
use_label old

log "starting previous release stack"
compose up -d --no-build postgres redis admin-api jobs-runner >/dev/null
wait_ready

# Dev compose keeps the seeded Dragz123 (ALLOW_DEV_SECRETS=true). If the
# previous release was started with ALLOW_DEV_SECRETS=false, its bootstrap
# rotates Dragz123 to Bootstrap.AdminPassword — pass that via
# SMOKE_INITIAL_PASSWORD in that case.
ADMIN_PASSWORD="${SMOKE_INITIAL_PASSWORD:-Dragz123}"
TOKEN="$(unlock_admin "$ADMIN_PASSWORD")"
log "previous release: enabling plugins and seeding data"
enable_plugin "$TOKEN" notice
enable_plugin "$TOKEN" member
PLUGINS_OLD="$(plugin_ids "$TOKEN")"
assert_contains_csv "$PLUGINS_OLD" notice "previous release plugins"
assert_contains_csv "$PLUGINS_OLD" member "previous release plugins"
psql_exec "INSERT INTO member_level (tenant_id, code, name, min_growth) VALUES (1, 'legacy-level', 'Legacy Level', 0) ON CONFLICT DO NOTHING"
psql_exec "INSERT INTO sys_role_menu (role_id, menu_id, tenant_id) SELECT 1, id, 1 FROM sys_menu WHERE code = 'member_list' AND deleted_at IS NULL ON CONFLICT DO NOTHING"

MENUS_VISIBLE_OLD="$(psql_q "SELECT count(*) FROM sys_menu WHERE plugin_id IN ('notice','member') AND deleted_at IS NULL")"
GRANTS_OLD="$(psql_q "SELECT count(*) FROM sys_role_menu rm JOIN sys_menu m ON m.id = rm.menu_id WHERE m.plugin_id IN ('notice','member')")"
JOB_OLD="$(psql_q "SELECT cron_expression || '|' || plugin_id || '|' || enabled::text FROM sys_scheduled_job WHERE handler = 'notice.publish_due' AND deleted_at IS NULL")"
assert_gt "$MENUS_VISIBLE_OLD" 0 "visible plugin menus (previous release)"
assert_ge "$GRANTS_OLD" 1 "plugin menu grants (previous release)"
assert_eq 1 "$(psql_q "SELECT count(*) FROM member_level WHERE code = 'legacy-level'")" "legacy member_level row"
case "$JOB_OLD" in
  *"|notice|"*) ok "previous release notice job row ($JOB_OLD)" ;;
  *) fail "unexpected notice.publish_due row: [$JOB_OLD]" ;;
esac

log "swapping in new full-edition binaries against the same database"
compose stop admin-api jobs-runner >/dev/null
use_label new
compose up -d --no-build --force-recreate admin-api jobs-runner >/dev/null
wait_ready

TOKEN="$(unlock_admin "$ADMIN_PASSWORD")"
PLUGINS_NEW="$(plugin_ids "$TOKEN")"
assert_contains_csv "$PLUGINS_NEW" notice "upgraded plugin list"
assert_contains_csv "$PLUGINS_NEW" member "upgraded plugin list"
PENDING="$(api_json "$TOKEN" GET /api/system/plugins | python3 -c '
import json, sys
doc = json.load(sys.stdin)
# Disabled plugins (social here) keep pending migrations until first enable;
# only the plugins running in this stack must be fully migrated.
print(sum(p.get("pendingMigrations", 0) for p in doc["data"] if p.get("enabled")))
')"
assert_eq 0 "$PENDING" "pending plugin migrations of enabled plugins after upgrade"
assert_eq 200 "$(http_status "$TOKEN" /api/system/notices)" "upgraded /api/system/notices"
assert_eq 200 "$(http_status "$TOKEN" /api/member/levels)" "upgraded /api/member/levels"
MENU_CODES_NEW="$(menu_codes "$TOKEN")"
assert_contains_csv "$MENU_CODES_NEW" member_list "upgraded menus"
assert_contains_csv "$MENU_CODES_NEW" system_notice "upgraded menus"

assert_eq 1 "$(psql_q "SELECT count(*) FROM member_level WHERE code = 'legacy-level'")" "legacy member_level row after upgrade"
assert_eq "$MENUS_VISIBLE_OLD" "$(psql_q "SELECT count(*) FROM sys_menu WHERE plugin_id IN ('notice','member') AND deleted_at IS NULL")" "visible plugin menus after upgrade"
assert_eq "$GRANTS_OLD" "$(psql_q "SELECT count(*) FROM sys_role_menu rm JOIN sys_menu m ON m.id = rm.menu_id WHERE m.plugin_id IN ('notice','member')")" "plugin menu grants after upgrade"
assert_eq "$JOB_OLD" "$(psql_q "SELECT cron_expression || '|' || plugin_id || '|' || enabled::text FROM sys_scheduled_job WHERE handler = 'notice.publish_due' AND deleted_at IS NULL")" "notice job row after upgrade"

log "upgrade smoke passed"
