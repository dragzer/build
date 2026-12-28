#!/usr/bin/env bash
# Stop the local stack and remove its volumes (data is lost).
set -Eeuo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/../lib/common.sh"
[ -n "$WORKSPACE_DIR" ] || WORKSPACE_DIR="$BUILD_DIR"
confirm_yes "This removes local postgres/redis/upload volumes."
run_compose "${LOCAL_FILES[@]}" -- down -v
ok "local stack and volumes removed"
