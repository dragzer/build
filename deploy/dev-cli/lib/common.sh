#!/usr/bin/env bash
# Shared helpers for the local development CLI scripts in build/deploy/dev-cli/.
# Source-only, never executed directly. On Windows, run these bash scripts
# inside WSL2 (or use the PowerShell/.bat wrappers for the frontend dev server).

set -Eeuo pipefail

trap 'status=$?; printf "  xx%s error at %s:%s (exit %s)\n" "${C_RED:-}" "${BASH_SOURCE[0]:-$0}" "$LINENO" "$status" >&2; exit "$status"' ERR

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
# paths
# ---------------------------------------------------------------------------
LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CLI_DIR="$(cd "$LIB_DIR/.." && pwd)"
BUILD_DEPLOY_DIR="$(cd "$CLI_DIR/.." && pwd)"
BUILD_DIR="$(cd "$BUILD_DEPLOY_DIR/.." && pwd)"

# The source tree lives in the sibling system checkout (or an assembled
# staging root). Order: STACK_ROOT > DRAGZ_SYSTEM_DIR > sibling ../system >
# this build tree.
if [ -n "${STACK_ROOT:-}" ]; then
  ROOT_DIR="$STACK_ROOT"
elif [ -n "${DRAGZ_SYSTEM_DIR:-}" ]; then
  ROOT_DIR="$DRAGZ_SYSTEM_DIR"
elif [ -f "$BUILD_DIR/../system/server/go.mod" ]; then
  ROOT_DIR="$(cd "$BUILD_DIR/../system" && pwd)"
elif [ -f "$BUILD_DIR/server/go.mod" ]; then
  ROOT_DIR="$BUILD_DIR"
else
  die "cannot locate the system source tree — set STACK_ROOT or DRAGZ_SYSTEM_DIR"
fi
ROOT_DIR="$(cd "$ROOT_DIR" && pwd)"
SERVER_DIR="$ROOT_DIR/server"
WEB_DIR="$ROOT_DIR/admin"

COMPOSE_DIR="$BUILD_DEPLOY_DIR/compose"
ENV_FILE="${ENV_FILE:-$BUILD_DEPLOY_DIR/.env}"
# compose.yaml mounts ${DEPLOY_DIR}/config/postgres/postgres-init.sql.
export DEPLOY_DIR="$BUILD_DEPLOY_DIR"

if [ -z "${DRAGZ_SKIP_LINUX_CHECK:-}" ] && [ "$(uname -s)" != "Linux" ]; then
  die "Linux only; on Windows run this script inside WSL2 (or use admin.bat / admin.ps1)"
fi

# ---------------------------------------------------------------------------
# prerequisites
# ---------------------------------------------------------------------------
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

# ---------------------------------------------------------------------------
# compose wrapper (build/deploy/compose/compose.yaml)
# ---------------------------------------------------------------------------
# run_compose <compose args...>
# Resolves compose.yaml and .env against build/deploy/ so the scripts work from
# any cwd. Uses the same stack/project as dev-gui and deploy/scripts/*.sh.
run_compose() {
  detect_compose
  local -a args=(--project-directory "$BUILD_DEPLOY_DIR")
  if [ -f "$ENV_FILE" ]; then
    args+=(--env-file "$ENV_FILE")
  fi
  args+=(-f "$COMPOSE_DIR/compose.yaml")
  "${COMPOSE_BIN[@]}" "${args[@]}" "$@"
}
