#!/usr/bin/env bash
# Shared helpers for the stage-4 compose smoke tests.
# Source-only. Expects PROJECT, BUILD_DIR, SMOKE_WORKSPACE, API_PORT,
# SMOKE_PASSWORD and BASE to be set by the caller.

set -Eeuo pipefail

log()  { printf '==> %s\n' "$*"; }
ok()   { printf '  ok %s\n' "$*"; }
fail() { printf '  FAIL %s\n' "$*" >&2; exit 1; }

BASE="${BASE:-http://127.0.0.1:${API_PORT:-25280}}"
SMOKE_PASSWORD="${SMOKE_PASSWORD:-DragzSmoke2026!}"

# Compose wrapper for the smoke stacks: deploy/compose/compose.yaml driven from
# the assembled staging workspace, with every published port moved off the
# defaults so it can run next to a host postgres/redis.
compose() {
  STACK_ROOT="$SMOKE_WORKSPACE" DEPLOY_DIR="$BUILD_DIR/deploy" \
  DB_BIND=127.0.0.1 API_BIND=127.0.0.1 WEB_BIND=127.0.0.1 \
  DB_PORT="${SMOKE_DB_PORT:-25432}" \
  REDIS_PORT="${SMOKE_REDIS_PORT:-26379}" \
  API_PORT="${API_PORT:-25280}" \
  WEB_PORT="${SMOKE_WEB_PORT:-25279}" \
  docker compose -p "$PROJECT" -f "$BUILD_DIR/deploy/compose/compose.yaml" "$@"
}

teardown_stack() {
  compose down -v --remove-orphans >/dev/null 2>&1 || true
}

wait_ready() {
  local waited=0
  while [ "$waited" -lt 180 ]; do
    if curl -fsS --noproxy '*' --max-time 3 "$BASE/api/ready" >/dev/null 2>&1; then
      ok "api ready ($BASE/api/ready)"
      return 0
    fi
    sleep 2
    waited=$((waited + 2))
  done
  printf 'stack did not become ready after 180s\n' >&2
  compose ps -a >&2 || true
  compose logs --no-color --tail=250 >&2 || true
  return 1
}

psql_q() {
  compose exec -T postgres psql -q -tA -U dragz_admin -d dragz_admin -c "$1" | tr -d '\r' | sed '/^$/d'
}

psql_exec() {
  compose exec -T postgres psql -q -v ON_ERROR_STOP=1 -U dragz_admin -d dragz_admin -c "$1" >/dev/null
}

login_token() {
  local password="$1" response token
  response="$(curl -sS --noproxy '*' -X POST "$BASE/api/auth/login" \
    -H 'Content-Type: application/json' \
    -d "{\"username\":\"admin\",\"password\":\"$password\"}")" || {
    printf 'login request failed: %s\n' "$response" >&2
    return 1
  }
  token="$(printf '%s' "$response" | python3 -c '
import json, sys
doc = json.load(sys.stdin)
if doc.get("code") != 0:
    raise SystemExit("login failed: %r" % doc)
print(doc["data"]["accessToken"])
')" || return 1
  printf '%s' "$token"
}

# Logs in and clears mustChangePassword by rotating to SMOKE_PASSWORD.
unlock_admin() {
  local current="$1" token profile must_change
  token="$(login_token "$current")"
  profile="$(curl -fsS --noproxy '*' "$BASE/api/auth/profile" -H "Authorization: Bearer $token")"
  must_change="$(printf '%s' "$profile" | python3 -c 'import json,sys; print(str(json.load(sys.stdin)["data"]["mustChangePassword"]).lower())')"
  if [ "$must_change" = "true" ]; then
    curl -fsS --noproxy '*' -X POST "$BASE/api/auth/change-password" \
      -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
      -d "{\"oldPassword\":\"$current\",\"newPassword\":\"$SMOKE_PASSWORD\"}" >/dev/null
    token="$(login_token "$SMOKE_PASSWORD")"
  fi
  printf '%s' "$token"
}

# api_json TOKEN METHOD PATH [BODY] -> prints body, fails on non-2xx or code != 0.
api_json() {
  local token="$1" method="$2" path="$3" body="${4:-}" tmp status response
  tmp="$(mktemp)"
  if [ -n "$body" ]; then
    status="$(curl -sS --noproxy '*' -o "$tmp" -w '%{http_code}' -X "$method" "$BASE$path" \
      -H "Authorization: Bearer $token" -H 'Content-Type: application/json' -d "$body")" || status="000"
  else
    status="$(curl -sS --noproxy '*' -o "$tmp" -w '%{http_code}' -X "$method" "$BASE$path" \
      -H "Authorization: Bearer $token")" || status="000"
  fi
  response="$(cat "$tmp")"
  rm -f "$tmp"
  if [ "$status" != "200" ]; then
    printf '%s %s -> HTTP %s\n%s\n' "$method" "$path" "$status" "$response" >&2
    return 1
  fi
  if ! printf '%s' "$response" | python3 -c '
import json, sys
doc = json.load(sys.stdin)
if doc.get("code") != 0:
    raise SystemExit("api error: %r" % doc)
'; then
    printf '%s %s -> %s\n' "$method" "$path" "$response" >&2
    return 1
  fi
  printf '%s' "$response"
}

http_status() {
  local token="$1" path="$2"
  curl -sS --noproxy '*' -o /dev/null -w '%{http_code}' "$BASE$path" -H "Authorization: Bearer $token"
}

enable_plugin() {
  local token="$1" id="$2"
  api_json "$token" PUT "/api/system/plugins/$id/enabled" '{"enabled":true}' >/dev/null
  ok "enabled plugin $id"
}

plugin_ids() {
  local token="$1"
  api_json "$token" GET /api/system/plugins | python3 -c '
import json, sys
doc = json.load(sys.stdin)
print(",".join(sorted(p["id"] for p in doc["data"])))
'
}

enabled_plugin_ids() {
  local token="$1"
  api_json "$token" GET /api/auth/plugins | python3 -c '
import json, sys
print(",".join(sorted(json.load(sys.stdin)["data"])))
'
}

menu_codes() {
  local token="$1"
  api_json "$token" GET /api/auth/menus | python3 -c '
import json, sys
def walk(nodes):
    for node in nodes or []:
        yield node.get("name", "")
        yield from walk(node.get("children"))
doc = json.load(sys.stdin)
print(",".join(sorted({c for c in walk(doc["data"]) if c})))
'
}

assert_eq() {
  local expected="$1" actual="$2" label="$3"
  if [ "$expected" != "$actual" ]; then
    fail "$label: expected [$expected], got [$actual]"
  fi
  ok "$label = $actual"
}

assert_contains_csv() {
  local csv="$1" needle="$2" label="$3"
  case ",$csv," in
    *",$needle,"*) ok "$label contains $needle" ;;
    *) fail "$label is missing $needle (got: $csv)" ;;
  esac
}

assert_not_contains_csv() {
  local csv="$1" needle="$2" label="$3"
  case ",$csv," in
    *",$needle,"*) fail "$label must not contain $needle (got: $csv)" ;;
    *) ok "$label hides $needle" ;;
  esac
}

assert_gt() {
  local actual="$1" min="$2" label="$3"
  if [ "$actual" -le "$min" ]; then
    fail "$label: expected > $min, got $actual"
  fi
  ok "$label = $actual (> $min)"
}

assert_ge() {
  local actual="$1" min="$2" label="$3"
  if [ "$actual" -lt "$min" ]; then
    fail "$label: expected >= $min, got $actual"
  fi
  ok "$label = $actual (>= $min)"
}
