#!/usr/bin/env bash
# Shared helpers for deploy/scripts/*.sh — source only.
#
# Paths:
#   DEPLOY_DIR  this deploy/ directory (compose/, docker/, config/, scripts/)
#   STACK_ROOT  assembled staging root (server/, admin/) — Docker build context
#   ENV_FILE    deploy/.env (override with ENV_FILE=/path/to/file)
#
# On Windows run the scripts inside WSL2; they need Bash, Docker Engine and the
# Compose plugin.

set -Eeuo pipefail

trap 'status=$?; printf "  xx error at %s:%s (exit %s)\n" "${BASH_SOURCE[0]:-$0}" "$LINENO" "$status" >&2; exit "$status"' ERR

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
BUILD_DIR="$(cd "$DEPLOY_DIR/.." && pwd)"
ENV_FILE="${ENV_FILE:-$DEPLOY_DIR/.env}"
PROD="${PROD:-0}"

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

# usage_from_header <script> — print the leading comment block (after the
# shebang, up to the first non-comment line).
usage_from_header() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "$1"
}

# ---------------------------------------------------------------------------
# paths
# ---------------------------------------------------------------------------
# resolve_stack_root — sets and exports STACK_ROOT.
# Order: explicit STACK_ROOT > WORKSPACE_DIR > sibling ../system > this tree.
resolve_stack_root() {
  if [ -z "${STACK_ROOT:-}" ]; then
    if [ -n "${WORKSPACE_DIR:-}" ]; then
      STACK_ROOT="$WORKSPACE_DIR"
    elif [ -f "$BUILD_DIR/../system/server/go.mod" ]; then
      STACK_ROOT="$(cd "$BUILD_DIR/../system" && pwd)"
    elif [ -d "$BUILD_DIR/server" ] && [ -d "$BUILD_DIR/admin" ]; then
      STACK_ROOT="$BUILD_DIR"
    fi
  fi
  [ -n "${STACK_ROOT:-}" ] || die "cannot locate the staging root — set WORKSPACE_DIR (or STACK_ROOT)"
  [ -d "$STACK_ROOT" ] || die "STACK_ROOT=$STACK_ROOT does not exist"
  STACK_ROOT="$(cd "$STACK_ROOT" && pwd)"
  [ -d "$STACK_ROOT/server" ] || die "STACK_ROOT=$STACK_ROOT has no server/ directory"
  export STACK_ROOT
  export DEPLOY_DIR
}

# Mirror deploy/docker and deploy/config into <STACK_ROOT>/.build-assets/deploy
# so the Dockerfiles (which live in deploy/docker) can COPY context-relative
# files, and seed <STACK_ROOT>/.dockerignore. `dzb staging -build-dir` does the
# same; the copy keeps the scripts usable against a raw checkout.
prepare_build_assets() {
  [ -f "$STACK_ROOT/server/go.mod" ] || die "STACK_ROOT=$STACK_ROOT is not a source tree (missing server/go.mod) — building images needs the assembled staging root"
  local dst="$STACK_ROOT/.build-assets/deploy"
  [ "$DEPLOY_DIR" = "$dst" ] && return 0
  rm -rf "$dst"
  mkdir -p "$dst"
  cp -R "$DEPLOY_DIR/docker" "$DEPLOY_DIR/config" "$dst/"
  if [ -f "$BUILD_DIR/.dockerignore" ] && [ ! -f "$STACK_ROOT/.dockerignore" ]; then
    cp "$BUILD_DIR/.dockerignore" "$STACK_ROOT/.dockerignore"
  fi
}

# ---------------------------------------------------------------------------
# prerequisites
# ---------------------------------------------------------------------------
require_docker() {
  command -v docker >/dev/null 2>&1 || die "docker not found in PATH"
  docker info >/dev/null 2>&1 || die "docker daemon is not running — start Docker Engine/Desktop and retry"
  docker compose version >/dev/null 2>&1 || die "docker compose plugin not found"
}

# ---------------------------------------------------------------------------
# environment
# ---------------------------------------------------------------------------
# load_env — read ENV_FILE into the environment and fill development defaults.
# Without a file the defaults are used (CI/smoke); production always needs one.
load_env() {
  if [ -f "$ENV_FILE" ]; then
    set -a
    # shellcheck disable=SC1090
    . "$ENV_FILE"
    set +a
  elif [ "$PROD" = "1" ]; then
    die "missing $ENV_FILE — cp $DEPLOY_DIR/.env.example $ENV_FILE and fill in the production values"
  else
    warn "no $ENV_FILE — using the built-in development defaults"
  fi
  apply_defaults
}

apply_defaults() {
  : "${PG_DATABASE:=dragz_admin}"
  : "${PG_USER:=dragz_admin}"
  : "${PG_PASSWORD:=dragz_admin}"
  : "${APP_DB_USER:=dragz_app}"
  : "${APP_DB_PASSWORD:=dragz_app}"
  : "${MIGRATE_DB_USER:=dragz_migrate}"
  : "${MIGRATE_DB_PASSWORD:=dragz_migrate}"
  : "${PLATFORM_DB_USER:=dragz_platform}"
  : "${PLATFORM_DB_PASSWORD:=dragz_platform}"
  : "${REDIS_PASSWORD:=dragz_redis_dev}"
  : "${ADMIN_AUTH_SECRET:=development-only-replace-before-production-123456}"
  : "${CONFIG_MASTER_KEY:=MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=}"
  : "${BOOTSTRAP_ADMIN_USERNAME:=admin}"
  : "${BOOTSTRAP_ADMIN_PASSWORD:=Dragz123}"
  : "${ALLOW_DEV_SECRETS:=true}"
  : "${COOKIE_SECURE:=false}"
  : "${COOKIE_DOMAIN:=}"
  : "${LOG_LEVEL:=info}"
  : "${METRICS_ENABLED:=false}"
  : "${TZ:=Asia/Shanghai}"
  : "${COMPOSE_PROJECT_NAME:=dragz}"
  : "${TAG:=dev}"
  : "${REGISTRY:=dragz}"
  : "${DATA_DIR:=/data/dragz}"
  : "${BACKUP_KEEP:=14}"
  export PG_DATABASE PG_USER PG_PASSWORD \
    APP_DB_USER APP_DB_PASSWORD MIGRATE_DB_USER MIGRATE_DB_PASSWORD \
    PLATFORM_DB_USER PLATFORM_DB_PASSWORD REDIS_PASSWORD \
    ADMIN_AUTH_SECRET CONFIG_MASTER_KEY BOOTSTRAP_ADMIN_USERNAME BOOTSTRAP_ADMIN_PASSWORD \
    ALLOW_DEV_SECRETS COOKIE_SECURE COOKIE_DOMAIN LOG_LEVEL METRICS_ENABLED TZ \
    COMPOSE_PROJECT_NAME TAG REGISTRY DATA_DIR BACKUP_KEEP

  # DSNs use the compose network hostnames (postgres:5432) and the three RLS
  # identities; the containers never connect as the superuser at runtime.
  DB_DSN="postgres://${APP_DB_USER}:${APP_DB_PASSWORD}@postgres:5432/${PG_DATABASE}?sslmode=disable"
  DB_MIGRATE_DSN="postgres://${MIGRATE_DB_USER}:${MIGRATE_DB_PASSWORD}@postgres:5432/${PG_DATABASE}?sslmode=disable"
  DB_PLATFORM_DSN="postgres://${PLATFORM_DB_USER}:${PLATFORM_DB_PASSWORD}@postgres:5432/${PG_DATABASE}?sslmode=disable"
  export DB_DSN DB_MIGRATE_DSN DB_PLATFORM_DSN
}

# require_secret <NAME> [dev-default] — refuse empty or shipped default values.
require_secret() {
  local name="$1" dev_default="${2:-}"
  local value="${!name-}"
  [ -n "$value" ] || die "$name is empty — set it in $ENV_FILE"
  if [ -n "$dev_default" ] && [ "$value" = "$dev_default" ]; then
    die "$name still holds the development default — set a real value in $ENV_FILE"
  fi
}

# validate_prod_env — run before `deploy.sh --prod` / `rollback.sh`.
validate_prod_env() {
  require_secret PG_PASSWORD dragz_admin
  require_secret APP_DB_PASSWORD dragz_app
  require_secret MIGRATE_DB_PASSWORD dragz_migrate
  require_secret PLATFORM_DB_PASSWORD dragz_platform
  require_secret REDIS_PASSWORD dragz_redis_dev
  require_secret ADMIN_AUTH_SECRET development-only-replace-before-production-123456
  require_secret CONFIG_MASTER_KEY MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=
  require_secret BOOTSTRAP_ADMIN_PASSWORD Dragz123
  case "${BOOTSTRAP_ADMIN_PASSWORD}" in
    Dragz123|Admin12345!) die "BOOTSTRAP_ADMIN_PASSWORD is a public development default — set a real value in $ENV_FILE" ;;
  esac
  [ "${#ADMIN_AUTH_SECRET}" -ge 32 ] || die "ADMIN_AUTH_SECRET must be at least 32 characters"
  require_secret REGISTRY dragz
}

# ---------------------------------------------------------------------------
# compose wrapper
# ---------------------------------------------------------------------------
# compose <args...> — docker compose for this deploy directory. Uses
# compose.prod.yaml on top of compose.yaml when PROD=1.
compose() {
  local -a args=(compose -p "$COMPOSE_PROJECT_NAME")
  if [ -f "$ENV_FILE" ]; then
    args+=(--env-file "$ENV_FILE")
  fi
  args+=(-f "$DEPLOY_DIR/compose/compose.yaml")
  if [ "$PROD" = "1" ]; then
    args+=(-f "$DEPLOY_DIR/compose/compose.prod.yaml")
  fi
  docker "${args[@]}" "$@"
}

# wait_postgres [timeout-seconds] — wait until the postgres container answers.
wait_postgres() {
  local timeout="${1:-90}" waited=0
  printf '    waiting for postgres '
  while [ "$waited" -lt "$timeout" ]; do
    if compose exec -T postgres pg_isready -q -U "$PG_USER" -d "$PG_DATABASE" >/dev/null 2>&1; then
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

# wait_healthy [timeout-seconds] [service...] — wait until the named compose
# services report "healthy" (or "running" for services without a healthcheck).
wait_healthy() {
  local timeout="${1:-180}"; shift || true
  local -a targets=("$@")
  [ "${#targets[@]}" -gt 0 ] || targets=(postgres redis admin-api jobs-runner admin-web)
  local deadline=$((SECONDS + timeout)) name cid status pending
  while :; do
    pending=0
    for name in "${targets[@]}"; do
      cid="$(compose ps -q "$name" 2>/dev/null | head -n1 || true)"
      if [ -z "$cid" ]; then
        pending=1
        continue
      fi
      status="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$cid" 2>/dev/null || echo unknown)"
      if [ "$status" != "healthy" ] && [ "$status" != "running" ]; then
        pending=1
      fi
    done
    [ "$pending" = "0" ] && return 0
    if [ "$SECONDS" -ge "$deadline" ]; then
      compose ps >&2 || true
      return 1
    fi
    sleep 2
  done
}

# http_ok <url> — GET succeeds (2xx).
http_ok() {
  if command -v curl >/dev/null 2>&1; then
    curl -fsS --noproxy '*' --max-time 3 "$1" >/dev/null 2>&1
  elif command -v wget >/dev/null 2>&1; then
    wget -q -T 3 -O /dev/null "$1" >/dev/null 2>&1
  else
    return 127
  fi
}

# local_bind <addr> — a published bind address reachable from this host.
local_bind() {
  case "$1" in
    0.0.0.0|::|"[::]") printf '127.0.0.1' ;;
    *) printf '%s' "$1" ;;
  esac
}

# sha256_of <file> — hex digest, sha256sum on Linux/WSL, shasum on macOS.
sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

confirm_yes() {
  local prompt="$1" answer
  printf '%s%s%s\n' "$C_YEL" "$prompt" "$C_RST"
  printf 'type "yes" to continue: '
  read -r answer
  [ "$answer" = "yes" ] || die "aborted"
}
