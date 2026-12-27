#!/usr/bin/env bash
# Build the admin-api binary from an assembled staging tree.
#   bash targets/backend/admin-api/build.sh [OUT_DIR]
set -Eeuo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BUILD_DIR="$(cd "$SCRIPT_DIR/../../.." && pwd)"
WORKSPACE_DIR="${WORKSPACE_DIR:-}"
[ -n "$WORKSPACE_DIR" ] || { echo "WORKSPACE_DIR is required" >&2; exit 1; }
OUT_DIR="${1:-$BUILD_DIR/dist}"
mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"
VERSION="${VERSION:-dev}"
BOM_DIGEST="${BOM_DIGEST:-}"
(cd "$WORKSPACE_DIR/backend" && CGO_ENABLED=0 go build -trimpath \
  -ldflags="-s -w -X main.version=$VERSION -X main.bomDigest=$BOM_DIGEST" \
  -o "$OUT_DIR/admin-api" ./cmd/admin-api)
echo "built $OUT_DIR/admin-api ($VERSION)"
