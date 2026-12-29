#!/usr/bin/env bash
# Roll the production application containers back to a previous image tag.
#
#   bash deploy/scripts/rollback.sh                # back to PREVIOUS_TAG recorded by the last --prod deploy
#   bash deploy/scripts/rollback.sh --tag v1.2.0   # switch to a specific tag (roll back or forward)
#   bash deploy/scripts/rollback.sh --list         # show the tags recorded in deploy/.deploy-state
#
# Only admin-api, jobs-runner and admin-web are replaced; postgres and redis
# keep running and their data is untouched. Migrations are forward-only, so an
# older image must still understand the current schema — this rolls back code,
# not the database (restore a dump with restore.sh for that).
set -Eeuo pipefail
# shellcheck source=deploy/scripts/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

TAG_ARG=""
LIST=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --tag) TAG_ARG="${2:?--tag requires a value}"; shift ;;
    --tag=*) TAG_ARG="${1#*=}" ;;
    --list) LIST=1 ;;
    -h|--help) usage_from_header "${BASH_SOURCE[0]}"; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
  shift
done

PROD=1
export PROD
resolve_stack_root
require_docker
load_env

STATE_FILE="$DEPLOY_DIR/.deploy-state"
state_value() { # <KEY>
  [ -f "$STATE_FILE" ] || return 0
  sed -n "s/^$1=//p" "$STATE_FILE" | head -n1
}

if [ "$LIST" = "1" ]; then
  if [ -f "$STATE_FILE" ]; then
    printf 'previous: %s\ncurrent:  %s\n' "$(state_value PREVIOUS_TAG)" "$(state_value CURRENT_TAG)"
  else
    note "no $STATE_FILE yet — it is written by deploy.sh --prod"
  fi
  exit 0
fi

if [ -z "$TAG_ARG" ]; then
  TAG_ARG="$(state_value PREVIOUS_TAG)"
  [ -n "$TAG_ARG" ] || die "no previous tag recorded in $STATE_FILE — pass --tag"
fi
[ "$TAG_ARG" != "$TAG" ] || die "already on tag $TAG"

validate_prod_env
old_tag="$TAG"
export TAG="$TAG_ARG"

log "rolling back $REGISTRY: $old_tag -> $TAG_ARG"
compose pull admin-api jobs-runner admin-web
compose up -d --no-build --no-deps --force-recreate admin-api jobs-runner admin-web

log "waiting for services to become healthy"
if ! wait_healthy 180 admin-api jobs-runner admin-web; then
  compose ps
  die "rollback to $TAG_ARG did not become healthy — stack is still on $TAG_ARG; fix or pass --tag $old_tag to switch back"
fi
if ! bash "$SCRIPT_DIR/healthcheck.sh" --quiet --prod; then
  die "rollback to $TAG_ARG failed health checks — pass --tag $old_tag to switch back"
fi

printf 'PREVIOUS_TAG=%s\nCURRENT_TAG=%s\n' "$old_tag" "$TAG_ARG" > "$STATE_FILE"
ok "rolled back to $TAG_ARG (previous: $old_tag)"
