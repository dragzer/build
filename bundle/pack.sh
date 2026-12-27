#!/usr/bin/env bash
# Build release artifacts: cross-compiled dragzer-build binaries, deploy-bundle.tar.gz
# and SHA256SUMS. Contains no secrets.
#
#   WORKSPACE_DIR=/path/to/staging VERSION=v0.1.0 bash bundle/pack.sh [-o OUT_DIR]
set -Eeuo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BUILD_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
OUT_DIR="$BUILD_DIR/dist/bundle"
VERSION="${VERSION:-dev}"
WORKSPACE_DIR="${WORKSPACE_DIR:-}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    -o|--out) OUT_DIR="${2:?--out requires a directory}"; shift 2 ;;
    -h|--help) sed -n '2,7p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 1 ;;
  esac
done

mkdir -p "$OUT_DIR/bin" "$OUT_DIR/bundle/deploy" "$OUT_DIR/bundle/targets"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"
log() { printf '==> %s\n' "$*"; }

log "building dragzer-build binaries ($VERSION)"
for target in "linux amd64" "linux arm64" "windows amd64" "darwin arm64"; do
  set -- $target
  os="$1"; arch="$2"
  ext=""
  [ "$os" = "windows" ] && ext=".exe"
  out="$OUT_DIR/bin/dragzer-build-${os}-${arch}${ext}"
  (cd "$BUILD_DIR" && CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
    -ldflags="-s -w -X main.buildVersion=${VERSION}" -o "$out" ./cmd/dragzer-build)
done

log "assembling deploy bundle"
cp -r "$BUILD_DIR/deploy/." "$OUT_DIR/bundle/deploy/"
cp -r "$BUILD_DIR/targets/." "$OUT_DIR/bundle/targets/"
rm -rf "$OUT_DIR/bundle/deploy/.env.prod" 2>/dev/null || true
if [ -n "$WORKSPACE_DIR" ] && [ -d "$WORKSPACE_DIR/backend/migrations" ]; then
  mkdir -p "$OUT_DIR/bundle/backend/migrations"
  cp "$WORKSPACE_DIR/backend/migrations/"*.sql "$OUT_DIR/bundle/backend/migrations/"
fi
mkdir -p "$OUT_DIR/bundle/bin"
cp "$OUT_DIR/bin/dragzer-build-linux-amd64" "$OUT_DIR/bundle/bin/dragzer-build"
cat > "$OUT_DIR/bundle/BUNDLE_VERSION" <<VEOF
${VERSION}
VEOF

log "creating deploy-bundle.tar.gz"
tar -C "$OUT_DIR/bundle" -czf "$OUT_DIR/deploy-bundle.tar.gz" .
(cd "$OUT_DIR" && sha256sum deploy-bundle.tar.gz > SHA256SUMS)
(cd "$OUT_DIR/bin" && sha256sum dragzer-build-* >> "$OUT_DIR/SHA256SUMS")
echo "bundle: wrote $OUT_DIR/deploy-bundle.tar.gz and $OUT_DIR/SHA256SUMS"
