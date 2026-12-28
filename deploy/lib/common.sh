#!/usr/bin/env bash
# Shared helpers for dzb deployment scripts — source-only.
#
# Paths are resolved from explicit parameters, never from the caller's cwd:
#   BUILD_DIR     this repository root (Dockerfiles, compose/k3s manifests)
#   WORKSPACE_DIR assembled staging root (server/, admin/, deploy/db/)
# On Windows, run these scripts inside WSL2.

set -Eeuo pipefail

trap 'status=$?; printf "  xx error at %s:%s (exit %s)\n" "${BASH_SOURCE[0]:-$0}" "$LINENO" "$status" >&2; exit "$status"' ERR

LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY_DIR="$(cd "$LIB_DIR/.." && pwd)"
BUILD_DIR="$(cd "$DEPLOY_DIR/.." && pwd)"
ROOT_DIR="${DRAGZ_BUNDLE_DIR:-$BUILD_DIR}"
WORKSPACE_DIR="${WORKSPACE_DIR:-}"
if [ -n "$WORKSPACE_DIR" ]; then
  WORKSPACE_DIR="$(cd "$WORKSPACE_DIR" && pwd)"
  SERVER_DIR="$WORKSPACE_DIR/server"
  WEB_DIR="$WORKSPACE_DIR/admin"
else
  SERVER_DIR="$WORKSPACE_DIR/server"
  WEB_DIR="$WORKSPACE_DIR/admin"
fi
export BUILD_DIR WORKSPACE_DIR

# ---------------------------------------------------------------------------
# output
# ---------------------------------------------------------------------------
if [ -t 1 ] && [ "${NO_COLOR:-}" = "" ]; then
  C_DIM=$'\033[2m'; C_RED=$'\033[31m'; C_GRN=$'\033[32m'
  C_YEL=$'\033[33m'; C_CYN=$'\033[36m'; C_RST=$'\033[0m'
else
  C_DIM=""; C_RED=""; C_GRN=""; C_YEL=""; C_CYN=""; C_RST=""
fi

log()  { printf '%s==>%s %s\n' "$C_CYN" "$C_RST" "$*"; }
ok()   { printf '%s  ok%s %s\n' "$C_GRN" "$C_RST" "$*"; }
warn() { printf '%s  !!%s %s\n' "$C_YEL" "$C_RST" "$*" >&2; }
die()  { printf '%s  xx%s %s\n' "$C_RED" "$C_RST" "$*" >&2; exit 1; }
note() { printf '%s     %s%s\n' "$C_DIM" "$*" "$C_RST"; }

# ---------------------------------------------------------------------------
# prerequisites
# ---------------------------------------------------------------------------
[ "$(uname -s)" = "Linux" ] \
  || die "Linux only; on Windows run this script inside WSL2"

require_workspace() {
  [ -n "$WORKSPACE_DIR" ] || die "WORKSPACE_DIR is required (path to the assembled staging root)"
  [ -f "$WORKSPACE_DIR/server/go.mod" ] || die "WORKSPACE_DIR=$WORKSPACE_DIR does not look like a staging root (missing server/go.mod)"
}

# Local dev convenience only: when WORKSPACE_DIR is unset, use a sibling
# `system` checkout if present. Production/k3s scripts call require_workspace
# directly so they never silently pick up an arbitrary local checkout.
default_workspace() {
  if [ -z "$WORKSPACE_DIR" ]; then
    local sibling=""
    sibling="$(cd "$BUILD_DIR/../system" 2>/dev/null && pwd)" || true
    if [ -n "$sibling" ] && [ -f "$sibling/server/go.mod" ]; then
      WORKSPACE_DIR="$sibling"
      export WORKSPACE_DIR
      note "WORKSPACE_DIR not set — using $WORKSPACE_DIR"
    fi
  fi
}

COMPOSE_BIN=(docker compose)
detect_compose() {
  command -v docker >/dev/null 2>&1 || die "docker not found in PATH"
  docker compose version >/dev/null 2>&1 \
    || die "docker compose not found — install Docker Engine/Desktop with the Compose plugin"
}

require_docker() {
  command -v docker >/dev/null 2>&1 || die "docker not found in PATH"
  docker info >/dev/null 2>&1 \
    || die "docker daemon is not running — start Docker Engine/Desktop and retry"
  detect_compose
}

require_pnpm() {
  command -v pnpm >/dev/null 2>&1 \
    || die "pnpm not found — run 'corepack enable pnpm' or install pnpm"
}

# ---------------------------------------------------------------------------
# compose wrapper
# ---------------------------------------------------------------------------
# run_compose <file> [<file>...] -- <compose args...>
# File names resolve against deploy/local/compose/ first, then
# deploy/prod/compose/; absolute paths pass through unchanged.
COMPOSE_DIR="$DEPLOY_DIR/local/compose"
PROD_COMPOSE_DIR="$DEPLOY_DIR/prod/compose"
LOCAL_FILES=(docker-compose.yml docker-compose.local.yml)
INFRA_SERVICES=(postgres redis)
PROD_INFRA_FILES=(docker-compose.prod-infra.yml)

run_compose() {
  detect_compose
  local -a files=()
  local file
  while [ "$#" -gt 0 ] && [ "$1" != "--" ]; do
    case "$1" in
      /*) files+=(-f "$1") ;;
      *)
        if [ -f "$COMPOSE_DIR/$1" ]; then
          file="$COMPOSE_DIR/$1"
        elif [ -f "$PROD_COMPOSE_DIR/$1" ]; then
          file="$PROD_COMPOSE_DIR/$1"
        else
          die "run_compose: compose file not found: $1"
        fi
        files+=(-f "$file")
        ;;
    esac
    shift
  done
  [ "$#" -gt 0 ] || die "run_compose: missing '--' separator"
  shift
  "${COMPOSE_BIN[@]}" --project-directory "$DEPLOY_DIR" "${files[@]}" "$@"
}

if [ -n "${DRAGZ_EXTRA_COMPOSE:-}" ]; then
  read -r -a _extra_files <<< "$DRAGZ_EXTRA_COMPOSE"
  LOCAL_FILES+=("${_extra_files[@]}")
fi

# ---------------------------------------------------------------------------
# health polling
# ---------------------------------------------------------------------------
http_ok() {
  curl -fsS --noproxy '*' --max-time 3 "$1" >/dev/null 2>&1
}

wait_http() {
  local url="$1" limit="${2:-120}" label="${3:-$1}" waited=0
  printf '    waiting for %s ' "$label"
  while [ "$waited" -lt "$limit" ]; do
    if http_ok "$url"; then
      printf ' %sready%s\n' "$C_GRN" "$C_RST"
      return 0
    fi
    printf '.'
    sleep 2
    waited=$((waited + 2))
  done
  printf ' %stimeout%s\n' "$C_RED" "$C_RST"
  return 1
}

# ---------------------------------------------------------------------------
# frontend build (staging workspace)
# ---------------------------------------------------------------------------
build_web() {
  require_workspace
  require_pnpm
  [ -d "$WEB_DIR/node_modules" ] || {
    log "installing frontend dependencies"
    ( cd "$WEB_DIR" && pnpm install --frozen-lockfile )
  }
  rm -rf "$WEB_DIR/dist"
  log "building frontend (tsc + vite)"
  ( cd "$WEB_DIR" && pnpm build )
  [ -f "$WEB_DIR/dist/index.html" ] || die "frontend build produced no dist/index.html"
  mkdir -p "$WORKSPACE_DIR/.build-assets/admin-web"
  cp "$BUILD_DIR/targets/admin-web/nginx.admin.prod.conf" "$WORKSPACE_DIR/.build-assets/admin-web/"
  ok "frontend dist ready"
}

svc_host_port() {
  local service="$1" container_port="$2" fallback="$3" published
  published="$(run_compose "${LOCAL_FILES[@]}" -- port "$service" "$container_port" 2>/dev/null \
    | head -1 | sed 's/.*://' | tr -d '[:space:]')"
  if [ -n "$published" ]; then
    printf '%s' "$published"
  else
    printf '%s' "$fallback"
  fi
}

confirm_yes() {
  local prompt="$1" answer
  printf '%s%s%s\n' "$C_YEL" "$prompt" "$C_RST"
  printf 'type "yes" to continue: '
  read -r answer
  [ "$answer" = "yes" ] || die "aborted"
}
