#!/usr/bin/env bash
# Build the admin SPA in the staging tree and stage the nginx config asset.
#   bash targets/admin-web/build.sh
set -Eeuo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BUILD_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
WORKSPACE_DIR="${WORKSPACE_DIR:-}"
[ -n "$WORKSPACE_DIR" ] || { echo "WORKSPACE_DIR is required" >&2; exit 1; }
WEB_DIR="$WORKSPACE_DIR/frontend/admin"
command -v pnpm >/dev/null 2>&1 || { echo "pnpm not found" >&2; exit 1; }
if [ ! -d "$WEB_DIR/node_modules" ]; then
  (cd "$WEB_DIR" && pnpm install --frozen-lockfile)
fi
(cd "$WEB_DIR" && pnpm build)
mkdir -p "$WORKSPACE_DIR/.build-assets/admin-web"
cp "$BUILD_DIR/targets/admin-web/nginx.admin.prod.conf" "$WORKSPACE_DIR/.build-assets/admin-web/"
echo "built admin SPA and staged .build-assets/admin-web"
