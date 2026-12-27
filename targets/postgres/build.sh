#!/usr/bin/env bash
# Build the postgres bootstrap image from an assembled staging tree.
#   bash targets/postgres/build.sh [IMAGE]
set -Eeuo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BUILD_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
WORKSPACE_DIR="${WORKSPACE_DIR:-}"
[ -n "$WORKSPACE_DIR" ] || { echo "WORKSPACE_DIR is required" >&2; exit 1; }
IMAGE="${1:-dragz-postgres:local}"
docker build -f "$BUILD_DIR/targets/postgres/Dockerfile.postgres" -t "$IMAGE" "$WORKSPACE_DIR"
echo "built $IMAGE"
