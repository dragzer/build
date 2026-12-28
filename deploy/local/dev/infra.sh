#!/usr/bin/env bash
# Start/stop postgres + redis only, for host-side Go development.
#   bash deploy/local/dev/infra.sh [--stop]
set -Eeuo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/../../lib/common.sh"

case "${1:-}" in
  -h|--help) sed -n '2,3p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
  --stop)
    default_workspace
    require_docker
    run_compose docker-compose.yml -- down "${INFRA_SERVICES[@]}"
    ok "infra stopped"
    ;;
  '') exec bash "$(dirname "${BASH_SOURCE[0]}")/../up.sh" --infra ;;
  *)  die "unknown option: $1" ;;
esac
