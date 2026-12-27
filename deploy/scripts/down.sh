#!/usr/bin/env bash
# Stop the local stack (compose project name "dragz").
set -Eeuo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"
[ -n "$WORKSPACE_DIR" ] || WORKSPACE_DIR="$BUILD_DIR"
run_compose "${LOCAL_FILES[@]}" -- down "$@"
