#!/usr/bin/env bash
# Check that every service in the stack is up and answering.
#
#   bash deploy/scripts/healthcheck.sh              # one-shot; exit 1 on any failure
#   bash deploy/scripts/healthcheck.sh --wait 180   # poll up to N seconds first
#   bash deploy/scripts/healthcheck.sh --quiet      # print failures only
#   bash deploy/scripts/healthcheck.sh --prod       # check the compose.prod.yaml stack
#
# Checks: container state, postgres pg_isready, redis ping, admin-api
# /api/ready, jobs-runner /api/ready and admin-web /healthz. Cron/CI friendly.
set -Eeuo pipefail
# shellcheck source=deploy/scripts/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

WAIT=0
QUIET=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --wait) WAIT="${2:?--wait requires seconds}"; shift ;;
    --wait=*) WAIT="${1#*=}" ;;
    --quiet|-q) QUIET=1 ;;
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

API_URL="http://$(local_bind "${API_BIND:-127.0.0.1}"):${API_PORT:-5280}"
WEB_URL="http://$(local_bind "${WEB_BIND:-127.0.0.1}"):${WEB_PORT:-5279}"

FAIL=0
pass() { [ "$QUIET" = "1" ] || ok "$*"; }
fail() { FAIL=1; printf '  xx %s\n' "$*" >&2; }

check_service() { # <service>
  local name="$1" cid status health
  cid="$(compose ps -q "$name" 2>/dev/null | head -n1 || true)"
  if [ -z "$cid" ]; then
    fail "$name: not created"
    return
  fi
  status="$(docker inspect --format '{{.State.Status}}' "$cid" 2>/dev/null || echo unknown)"
  health="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}-{{end}}' "$cid" 2>/dev/null || echo unknown)"
  if [ "$status" = "running" ] && { [ "$health" = "healthy" ] || [ "$health" = "-" ]; }; then
    if [ "$health" = "-" ]; then
      pass "$name: running"
    else
      pass "$name: running ($health)"
    fi
  else
    fail "$name: state=$status health=$health"
  fi
}

check_http() { # <label> <url> [<service> <in-container-url>]
  local label="$1" url="$2" svc="${3:-}" inner="${4:-}" rc=0
  http_ok "$url" || rc=$?
  if [ "$rc" = "0" ]; then
    pass "$label $url"
    return
  fi
  # No curl/wget on the host (rc=127): ask the container itself.
  if [ "$rc" = "127" ] && [ -n "$svc" ]; then
    if compose exec -T "$svc" wget -q -O - "$inner" >/dev/null 2>&1; then
      pass "$label $url (via $svc)"
      return
    fi
  fi
  fail "$label $url"
}

run_checks() {
  FAIL=0
  check_service postgres
  check_service redis
  check_service admin-api
  check_service jobs-runner
  check_service admin-web

  if compose exec -T postgres pg_isready -q -U "$PG_USER" -d "$PG_DATABASE" >/dev/null 2>&1; then
    pass "postgres: accepting connections"
  else
    fail "postgres: pg_isready failed"
  fi

  if compose exec -T redis redis-cli ping 2>/dev/null | tr -d '\r' | grep -q PONG; then
    pass "redis: PONG"
  else
    fail "redis: no PONG"
  fi

  check_http "admin-api: GET" "$API_URL/api/ready" admin-api "http://127.0.0.1:5280/api/ready"
  check_http "admin-web: GET" "$WEB_URL/healthz" admin-web "http://127.0.0.1/healthz"

  if compose exec -T jobs-runner wget -q -O - http://127.0.0.1:8890/api/ready >/dev/null 2>&1; then
    pass "jobs-runner: GET /api/ready"
  else
    fail "jobs-runner: /api/ready failed"
  fi
  return "$FAIL"
}

if [ "$WAIT" -gt 0 ]; then
  deadline=$((SECONDS + WAIT))
  while :; do
    if run_checks >/dev/null 2>&1; then
      break
    fi
    [ "$SECONDS" -ge "$deadline" ] && break
    sleep 2
  done
fi

run_checks || true
if [ "$FAIL" = "1" ]; then
  die "one or more health checks failed"
fi
ok "all health checks passed"
