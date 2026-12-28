#!/usr/bin/env bash
# Build and push Dragz images. Run with Bash on Linux or inside WSL2.
set -Eeuo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck disable=SC1091
source "$SCRIPT_DIR/../../lib/common.sh"

TAG="${1:-}"
case "${1:-}" in
  -h|--help)
    printf 'Usage: bash deploy/prod/scripts/build-and-push.sh [--tag TAG]\n'
    exit 0
    ;;
  --tag) [ "$#" -eq 2 ] || die "--tag requires a value"; TAG="$2" ;;
  --tag=*) TAG="${1#*=}" ;;
  '') ;;
  *) die "unknown argument: $1" ;;
esac

ENV_FILE="$DEPLOY_DIR/.env.prod"
[ -f "$ENV_FILE" ] || die "Missing $ENV_FILE"
set -a
# shellcheck disable=SC1090
source "$ENV_FILE"
set +a
TAG="${TAG:-${APP_TAG:-}}"
[ -n "$TAG" ] || die "No tag. Pass --tag or set APP_TAG in deploy/.env.prod"
[ -n "${REGISTRY_SERVER:-}" ] || die "REGISTRY_SERVER missing"
[ -n "${REGISTRY_USERNAME:-}" ] && [ -n "${REGISTRY_PASSWORD:-}" ] \
  || die "REGISTRY_USERNAME and REGISTRY_PASSWORD are required"

DOCKER_CONFIG="$(mktemp -d)"
export DOCKER_CONFIG
trap 'rm -rf "$DOCKER_CONFIG"' EXIT
log "Logging in to $REGISTRY_SERVER"
printf '%s' "$REGISTRY_PASSWORD" | docker login "$REGISTRY_SERVER" \
  -u "$REGISTRY_USERNAME" --password-stdin

require_workspace
build_web

log "Building images (tag $TAG)"
docker build -f "$BUILD_DIR/targets/admin-web/Dockerfile" -t "$REGISTRY_SERVER/dragz/admin-web:$TAG" "$WORKSPACE_DIR"
docker build -f "$BUILD_DIR/targets/server/admin-api/Dockerfile" -t "$REGISTRY_SERVER/dragz/admin-api:$TAG" "$WORKSPACE_DIR"
docker build -f "$BUILD_DIR/targets/server/jobs-runner/Dockerfile" -t "$REGISTRY_SERVER/dragz/jobs-runner:$TAG" "$WORKSPACE_DIR"

log "Pushing images"
docker push "$REGISTRY_SERVER/dragz/admin-web:$TAG"
docker push "$REGISTRY_SERVER/dragz/admin-api:$TAG"
docker push "$REGISTRY_SERVER/dragz/jobs-runner:$TAG"
ok "Done: $REGISTRY_SERVER/dragz/*:$TAG"
