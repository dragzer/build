#!/usr/bin/env bash
# Show local stack status.
set -Eeuo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"
[ -n "$WORKSPACE_DIR" ] || WORKSPACE_DIR="$BUILD_DIR"
run_compose "${LOCAL_FILES[@]}" -- ps
