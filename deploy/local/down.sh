#!/usr/bin/env bash
# Stop the local stack (compose project name "dragz").
set -Eeuo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/../lib/common.sh"
[ -n "$WORKSPACE_DIR" ] || WORKSPACE_DIR="$BUILD_DIR"
run_compose "${LOCAL_FILES[@]}" -- down "$@"
