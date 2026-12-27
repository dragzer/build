#!/usr/bin/env bash
# Stage-4 upgrade smoke: boot the previous release's full stack on a fresh
# database, seed data, then replace only admin-api/jobs-runner with the new
# full edition binaries against the same database.
#
# OLD_SYSTEM_DIR must be a checkout of the previous release's system commit.
# Releases up to v0.1.3 are pre-plugin-extraction trees that still bundle
# notice/member under backend/plugins, so their images build straight from that
# checkout. From v0.1.4 on the system tree no longer carries plugin sources, so
# the previous release's staging is assembled from OLD_SYSTEM_DIR plus the
# plugin pins in OLD_LOCK (that release's release.lock.json). The new system +
# plugins are staged from SYSTEM_DIR and editions/full.yaml.
set -Eeuo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BUILD_DIR="${BUILD_DIR:-$(cd "$SCRIPT_DIR/.." && pwd)}"
SYSTEM_DIR="${SYSTEM_DIR:-$(cd "$BUILD_DIR/.." && pwd)/system}"
OLD_SYSTEM_DIR="${OLD_SYSTEM_DIR:?set OLD_SYSTEM_DIR to the previous release system checkout}"
OLD_LOCK="${OLD_LOCK:-}"
DRAGZER_BUILD="${DRAGZER_BUILD:-dragzer-build}"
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

[ -d "$SYSTEM_DIR/backend" ] || fail "SYSTEM_DIR=$SYSTEM_DIR does not look like a system checkout"
[ -d "$OLD_SYSTEM_DIR/backend" ] || fail "OLD_SYSTEM_DIR=$OLD_SYSTEM_DIR does not look like a system checkout"
command -v "$DRAGZER_BUILD" >/dev/null 2>&1 || fail "dragzer-build binary not found (set DRAGZER_BUILD)"

assemble_edition() {
  local system="$1" ws="$2" edition="$3" label="$4"
  rm -rf "$ws"
  "$DRAGZER_BUILD" staging -system "$system" -workspace "$ws" -force >/dev/null
  python3 - "$edition" <<'PY' | while read -r id repo ref; do
import sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
for p in doc.get("plugins") or []:
    print(p["id"], p["repo"], p["ref"])
PY
    "$DRAGZER_BUILD" assemble -workspace "$ws" -repo "$repo" -ref "$ref" -force >/dev/null
  done
  ok "assembled $label"
}

assemble_from_lock() {
  local system="$1" ws="$2" lock="$3" label="$4"
  rm -rf "$ws"
  "$DRAGZER_BUILD" staging -system "$system" -workspace "$ws" -force >/dev/null
  python3 - "$lock" <<'PY' | while read -r id repo ref; do
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
for p in doc.get("plugins") or []:
    print(p["id"], p["repo"], p["ref"])
PY
    "$DRAGZER_BUILD" assemble -workspace "$ws" -repo "$repo" -ref "$ref" -force >/dev/null
  done
  ok "assembled $label"
}

# Releases up to v0.1.3 bundle the plugin sources in the system tree.
old_tree_bundles_plugins() {
  [ -d "$OLD_SYSTEM_DIR/backend/plugins/notice" ] && [ -d "$OLD_SYSTEM_DIR/backend/plugins/member" ]
}

build_images() {
  local label="$1" context="$2"
  docker build -q -f "$BUILD_DIR/targets/postgres/Dockerfile.postgres" -t "dragz-postgres:$label" "$context" >/dev/null
  docker build -q -f "$BUILD_DIR/targets/backend/admin-api/Dockerfile" -t "dragz-admin-api:$label" "$context" >/dev/null
  docker build -q -f "$BUILD_DIR/targets/backend/jobs-runner/Dockerfile" -t "dragz-jobs-runner:$label" "$context" >/dev/null
  ok "built $label images"
}

use_label() {
  local label="$1"
  docker tag "dragz-admin-api:$label" "$PROJECT-admin-api"
  docker tag "dragz-jobs-runner:$label" "$PROJECT-jobs-runner"
}

NEW_WS="$WORK/new-full"
if old_tree_bundles_plugins; then
  log "building previous-release images from bundled tree $OLD_SYSTEM_DIR"
  build_images old "$OLD_SYSTEM_DIR"
else
  [ -n "$OLD_LOCK" ] && [ -f "$OLD_LOCK" ] || fail "OLD_LOCK must point at the previous release's release.lock.json (system tree no longer bundles plugins)"
  OLD_WS="$WORK/old-full"
  log "assembling previous-release staging from $OLD_SYSTEM_DIR + $OLD_LOCK"
  assemble_from_lock "$OLD_SYSTEM_DIR" "$OLD_WS" "$OLD_LOCK" "previous-release full staging"
  build_images old "$OLD_WS"
fi
log "building new full-edition staging and images"
assemble_edition "$SYSTEM_DIR" "$NEW_WS" "$BUILD_DIR/editions/full.yaml" "new full staging"
build_images new "$NEW_WS"

SMOKE_WORKSPACE="$NEW_WS"
docker tag dragz-postgres:old dragz-postgres:local
use_label old

log "starting previous release stack"
compose up -d --no-build postgres redis admin-api jobs-runner >/dev/null
wait_ready

TOKEN="$(unlock_admin 'DragzDev2026!')"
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

TOKEN="$(unlock_admin "$SMOKE_PASSWORD")"
PLUGINS_NEW="$(plugin_ids "$TOKEN")"
assert_contains_csv "$PLUGINS_NEW" notice "upgraded plugin list"
assert_contains_csv "$PLUGINS_NEW" member "upgraded plugin list"
PENDING="$(api_json "$TOKEN" GET /api/system/plugins | python3 -c '
import json, sys
doc = json.load(sys.stdin)
print(sum(p.get("pendingMigrations", 0) for p in doc["data"]))
')"
assert_eq 0 "$PENDING" "pending plugin migrations after upgrade"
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
