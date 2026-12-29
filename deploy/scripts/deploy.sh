#!/usr/bin/env bash
# Build and start (or update) the 知序 stack.
#
#   bash deploy/scripts/deploy.sh                     # build images from the staging tree, migrate, up -d
#   bash deploy/scripts/deploy.sh --build-only        # build images and exit
#   bash deploy/scripts/deploy.sh --no-build          # start without rebuilding
#   bash deploy/scripts/deploy.sh --down              # stop the stack (volumes kept)
#   bash deploy/scripts/deploy.sh --ps                # container status
#   bash deploy/scripts/deploy.sh --logs [service]    # follow logs
#   bash deploy/scripts/deploy.sh --prod --tag v1.2.0 # production: pull registry images and roll out
#
# Options:
#   --prod        use compose.prod.yaml (registry images, ALLOW_DEV_SECRETS=false,
#                 data under DATA_DIR, admin-web on 0.0.0.0:80); validates deploy/.env
#   --tag TAG     image tag for --prod (default: TAG from deploy/.env)
#   --no-migrate  skip migrate.sh before starting the application services
set -Eeuo pipefail
# shellcheck source=deploy/scripts/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

ACTION=up
BUILD=1
MIGRATE=1
TAG_ARG=""
REST=()

usage() { usage_from_header "${BASH_SOURCE[0]}"; }

while [ "$#" -gt 0 ]; do
  case "$1" in
    --prod) PROD=1 ;;
    --no-build) BUILD=0 ;;
    --build-only) ACTION=build ;;
    --no-migrate) MIGRATE=0 ;;
    --down) ACTION=down ;;
    --ps) ACTION=ps ;;
    --logs) ACTION=logs ;;
    --tag) TAG_ARG="${2:?--tag requires a value}"; shift ;;
    --tag=*) TAG_ARG="${1#*=}" ;;
    -h|--help) usage; exit 0 ;;
    -*) die "unknown option: $1" ;;
    *) REST+=("$1") ;;
  esac
  shift
done
export PROD
[ -n "$TAG_ARG" ] && TAG="$TAG_ARG"

resolve_stack_root
require_docker
load_env
export TAG

case "$ACTION" in
  down)
    compose down
    ok "stack stopped (volumes kept)"
    exit 0
    ;;
  ps)
    compose ps
    exit 0
    ;;
  logs)
    compose logs -f --tail=200 "${REST[@]}"
    exit 0
    ;;
esac

if [ "$PROD" = "1" ]; then
  validate_prod_env
  if [ "$BUILD" = "1" ]; then
    warn "--no-build is ignored with --prod: images come from $REGISTRY"
  fi
  if [ "$(id -u)" = "0" ]; then
    mkdir -p "$DATA_DIR/pg" "$DATA_DIR/redis"
  fi
  log "pulling $REGISTRY/*:$TAG"
  compose pull postgres redis admin-api jobs-runner admin-web
else
  prepare_build_assets
  if [ "$BUILD" = "1" ]; then
    log "building images from $STACK_ROOT (VERSION=$TAG)"
    compose build \
      --build-arg VERSION="$TAG" \
      --build-arg BOM_DIGEST="${BOM_DIGEST:-}"
  fi
  if [ "$ACTION" = "build" ]; then
    ok "images built"
    exit 0
  fi
fi

log "starting postgres and redis"
compose up -d postgres redis
wait_postgres 90

if [ "$MIGRATE" = "1" ]; then
  log "running migrations"
  bash "$SCRIPT_DIR/migrate.sh"
fi

if [ "$PROD" = "1" ]; then
  # Remember the outgoing tag so rollback.sh can return to it.
  state="$DEPLOY_DIR/.deploy-state"
  prev=""
  if [ -f "$state" ]; then
    prev="$(sed -n 's/^CURRENT_TAG=//p' "$state" | head -n1)"
  fi
  printf 'PREVIOUS_TAG=%s\nCURRENT_TAG=%s\n' "$prev" "$TAG" > "$state"
  log "rolling out $REGISTRY/*:$TAG"
  compose up -d --no-build --remove-orphans
else
  log "starting the application services"
  if [ "$BUILD" = "1" ]; then
    compose up -d --remove-orphans
  else
    compose up -d --no-build --remove-orphans
  fi
fi

log "waiting for services to become healthy"
if ! wait_healthy 240; then
  warn "one or more services did not become healthy"
  compose ps
  note "inspect logs with: bash deploy/scripts/deploy.sh --logs"
  exit 1
fi
bash "$SCRIPT_DIR/healthcheck.sh" --quiet
log "stack is up"
if [ "$PROD" = "1" ]; then
  ok "admin web  -> http://$(local_bind "${WEB_BIND:-0.0.0.0}"):${WEB_PORT:-80}"
  ok "admin api  -> http://$(local_bind "${API_BIND:-127.0.0.1}"):${API_PORT:-5280}/api/ready"
else
  ok "admin web  -> http://$(local_bind "${WEB_BIND:-127.0.0.1}"):${WEB_PORT:-5279}"
  ok "admin api  -> http://$(local_bind "${API_BIND:-127.0.0.1}"):${API_PORT:-5280}/api/ready"
  note "first login: ${BOOTSTRAP_ADMIN_USERNAME} / (BOOTSTRAP_ADMIN_PASSWORD in $ENV_FILE)"
fi
