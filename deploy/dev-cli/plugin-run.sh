#!/usr/bin/env bash
# Assemble a plugin with the system host and start the local stack from the
# build deploy scripts:
#   1. locate the local build checkout and system host checkout
#   2. build (or reuse) the dzb CLI
#   3. assemble a staging workspace (host + this plugin) with dzb
#   4. start the stack with build/deploy/scripts/deploy.sh
#
# Usage:
#   bash deploy/dev-cli/plugin-run.sh <plugin-id-or-dir> [deploy.sh args...]
#   bash deploy/dev-cli/plugin-run.sh member --no-build
#
# Environment:
#   STACK_ROOT / DRAGZ_SYSTEM_DIR  system checkout (default: sibling ../system)
#   DRAGZ_BUILD_DIR                build checkout (default: this dev-cli's ../../..)
#   DRAGZ_WORK_DIR                 scratch directory (default: <plugin>/.dragz-work)
#   DRAGZ_DZB_BIN                  dzb binary (default: build/bin/dzb[.exe] or built to work dir)
set -Eeuo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

DRY_RUN=0
ARGS=()
for arg in "$@"; do
    if [ "$arg" = "--dry-run" ]; then
        DRY_RUN=1
    else
        ARGS+=("$arg")
    fi
done
set -- "${ARGS[@]}"

if [ "$#" -lt 1 ] || [ "$1" = "-h" ] || [ "$1" = "--help" ]; then
    cat <<'EOF'
Usage:
  bash deploy/dev-cli/plugin-run.sh <plugin-id-or-dir> [deploy.sh args...]

Examples:
  bash deploy/dev-cli/plugin-run.sh member
  bash deploy/dev-cli/plugin-run.sh ../social --no-build
  bash deploy/dev-cli/plugin-run.sh member --dry-run --no-build

A plugin id resolves to the sibling ../<id> checkout; a path is used as-is.
Extra arguments are forwarded to build/deploy/scripts/deploy.sh.
--dry-run prints the commands without assembling or starting the stack.
EOF
    exit 0
fi

PLUGIN_ARG="$1"
shift

if [ -d "$PLUGIN_ARG" ] || [[ "$PLUGIN_ARG" == */* ]]; then
    PLUGIN_ROOT="$(cd "$PLUGIN_ARG" && pwd)"
else
    sibling="$(cd "$BUILD_DIR/.." && pwd)/$PLUGIN_ARG"
    [ -d "$sibling" ] \
        || die "plugin checkout not found at $sibling — pass an explicit plugin directory"
    PLUGIN_ROOT="$(cd "$sibling" && pwd)"
fi

PLUGIN_ID="$(sed -nE 's/^[[:space:]]*"id"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/p' "$PLUGIN_ROOT/manifest.json" 2>/dev/null | head -1)"
[ -n "$PLUGIN_ID" ] || PLUGIN_ID="$(basename "$PLUGIN_ROOT")"

WORK_DIR="${DRAGZ_WORK_DIR:-$PLUGIN_ROOT/.dragz-work}"
STAGING_DIR="$WORK_DIR/staging"
[ "$DRY_RUN" = "1" ] || mkdir -p "$WORK_DIR"

DZB_BIN="${DRAGZ_DZB_BIN:-}"
if [ -z "$DZB_BIN" ]; then
    for candidate in "$BUILD_DIR/bin/dzb" "$BUILD_DIR/bin/dzb.exe"; do
        if [ -f "$candidate" ]; then
            DZB_BIN="$candidate"
            break
        fi
    done
fi
if [ -z "$DZB_BIN" ]; then
    DZB_BIN="$WORK_DIR/dzb"
    log "building dzb CLI"
    (cd "$BUILD_DIR" && go build -o "$DZB_BIN" ./cmd/dzb)
fi

log "assembling $PLUGIN_ID into $STAGING_DIR"
if [ "$DRY_RUN" = "1" ]; then
    note "$DZB_BIN assemble -workspace $STAGING_DIR -system $ROOT_DIR -dir $PLUGIN_ROOT -build-dir $BUILD_DIR -force"
else
    rm -rf "$STAGING_DIR"
    "$DZB_BIN" assemble \
        -workspace "$STAGING_DIR" \
        -system "$ROOT_DIR" \
        -dir "$PLUGIN_ROOT" \
        -build-dir "$BUILD_DIR" \
        -force
fi

export WORKSPACE_DIR="$STAGING_DIR"
export STACK_ROOT="$STAGING_DIR"
export DRAGZ_BUNDLE_DIR="$BUILD_DIR"
log "starting stack for $PLUGIN_ID"
if [ "$DRY_RUN" = "1" ]; then
    note "bash $BUILD_DIR/deploy/scripts/deploy.sh $*"
    exit 0
fi
exec bash "$BUILD_DIR/deploy/scripts/deploy.sh" "$@"
