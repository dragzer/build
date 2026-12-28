#!/usr/bin/env bash
# Tail logs from the local stack: logs.sh [service...]
set -Eeuo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/../lib/common.sh"
[ -n "$WORKSPACE_DIR" ] || WORKSPACE_DIR="$BUILD_DIR"
run_compose "${LOCAL_FILES[@]}" -- logs -f --tail=100 "$@"
