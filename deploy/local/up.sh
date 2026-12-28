#!/usr/bin/env bash
# One-click local stack from an assembled staging root:
#   WORKSPACE_DIR=/path/to/staging bash deploy/local/up.sh [--no-web] [--no-build] [--api-only] [--infra]
set -Eeuo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/../lib/common.sh"

WITH_WEB=1
DOCKER_BUILD=1
API_ONLY=0
INFRA_ONLY=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --no-web)   WITH_WEB=0 ;;
    --no-build) DOCKER_BUILD=0 ;;
    --api-only) API_ONLY=1; WITH_WEB=0 ;;
    --infra)    INFRA_ONLY=1; WITH_WEB=0 ;;
    -h|--help)  sed -n '2,3p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *)          die "unknown option: $1" ;;
  esac
  shift
done

default_workspace
require_workspace
require_docker

if [ "$INFRA_ONLY" = "1" ]; then
  log "starting infra only"
  run_compose docker-compose.yml -- up -d "${INFRA_SERVICES[@]}"
  ok "infra up (postgres 5432, redis 6379)"
  exit 0
fi

if [ "$WITH_WEB" = "1" ]; then
  build_web
elif [ ! -f "$WEB_DIR/dist/index.html" ]; then
  warn "admin/dist missing and --no-web given — the web image will fail to build"
fi

UP_ARGS=(up -d)
[ "$DOCKER_BUILD" = "1" ] && UP_ARGS+=(--build)
COMPOSE_UP_ARGS=("${UP_ARGS[@]}")
if [ "$API_ONLY" = "1" ]; then
  log "starting infra + backend (no web)"
  COMPOSE_UP_ARGS+=(postgres redis admin-api jobs-runner)
else
  log "starting full local stack"
fi

if ! run_compose "${LOCAL_FILES[@]}" -- "${COMPOSE_UP_ARGS[@]}"; then
  warn "compose failed to start the stack"
  note "common cause: host port already in use (5432 / 6379 / 5280 / 5279)."
  note "remap with DRAGZ_EXTRA_COMPOSE=\$PWD/deploy/local/compose/ports.override.yml"
  exit 1
fi

API_PORT="$(svc_host_port admin-api 5280 5280)"
WEB_PORT="$(svc_host_port admin-web 80 5279)"
FAILED=0
wait_http "http://127.0.0.1:$API_PORT/api/ready" 180 "admin-api  http://127.0.0.1:$API_PORT/api/ready" || FAILED=1
if [ "$API_ONLY" != "1" ]; then
  wait_http "http://127.0.0.1:$WEB_PORT/healthz" 120 "admin-web  http://127.0.0.1:$WEB_PORT" || FAILED=1
fi
echo
if [ "$FAILED" = "1" ]; then
  warn "one or more services did not become healthy — showing recent logs"
  run_compose "${LOCAL_FILES[@]}" -- ps
  note "inspect with: WORKSPACE_DIR=$WORKSPACE_DIR bash deploy/local/logs.sh"
  exit 1
fi
log "stack is up"
[ "$API_ONLY" != "1" ] && ok "admin web  -> http://127.0.0.1:$WEB_PORT"
ok "admin api  -> http://127.0.0.1:$API_PORT/api/ready"
note "login: admin / DragzDev2026!  (dev password; public default Dragz123 is rotated on startup)"
note "logs: WORKSPACE_DIR=$WORKSPACE_DIR bash deploy/local/logs.sh   stop: bash deploy/local/down.sh"
