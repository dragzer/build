#!/usr/bin/env bash
# Assemble release.json (BOM) and SBOM for a built release.
#   bash bundle/release.sh -v VERSION -e EDITION -s SYSTEM_SHA -l release.lock.json -a ARTIFACT_DIR [-i IMAGES_JSON] -o OUT_DIR
set -Eeuo pipefail
VERSION="${VERSION:-dev}"
EDITION="full"
SYSTEM_SHA=""
LOCK="release.lock.json"
ARTIFACT_DIR=""
IMAGES_JSON=""
OUT_DIR="dist/release"
while [ "$#" -gt 0 ]; do
  case "$1" in
    -v|--version) VERSION="$2"; shift 2 ;;
    -e|--edition) EDITION="$2"; shift 2 ;;
    -s|--system-sha) SYSTEM_SHA="$2"; shift 2 ;;
    -l|--lock) LOCK="$2"; shift 2 ;;
    -a|--artifacts) ARTIFACT_DIR="$2"; shift 2 ;;
    -i|--images) IMAGES_JSON="$2"; shift 2 ;;
    -o|--out) OUT_DIR="$2"; shift 2 ;;
    *) echo "unknown option: $1" >&2; exit 1 ;;
  esac
done
mkdir -p "$OUT_DIR"
LOCK_SHA="$(sha256sum "$LOCK" | awk '{print $1}')"
GO_VERSION="$(go version 2>/dev/null | awk '{print $3}' || echo unknown)"
NODE_VERSION="$(node --version 2>/dev/null || echo unknown)"
PNPM_VERSION="$(pnpm --version 2>/dev/null || echo unknown)"
BUILD_COMMIT="$(git rev-parse HEAD 2>/dev/null || echo unknown)"
export VERSION EDITION SYSTEM_SHA LOCK LOCK_SHA GO_VERSION NODE_VERSION PNPM_VERSION BUILD_COMMIT IMAGES_JSON
export ARTIFACTS_JSON="[]"
if [ -n "$ARTIFACT_DIR" ] && [ -d "$ARTIFACT_DIR" ]; then
  ARTIFACTS_JSON="$(find "$ARTIFACT_DIR" -type f | sort | while read -r f; do
    printf '{"name":"%s","sha256":"%s"}\n' "$(basename "$f")" "$(sha256sum "$f" | awk '{print $1}')"
  done | paste -sd, - | sed 's/^/[/;s/$/]/')"
  export ARTIFACTS_JSON
fi
python3 - <<'PY' > "$OUT_DIR/release.json"
import json, os, sys, datetime
lock = json.load(open(os.environ.get("LOCK", "release.lock.json"), encoding="utf-8"))
artifacts = json.loads(os.environ.get("ARTIFACTS_JSON") or "[]")
doc = {
  "hostVersion": os.environ["VERSION"],
  "edition": os.environ["EDITION"],
  "system": lock.get("system"),
  "plugins": lock.get("plugins", []),
  "lockSha256": os.environ["LOCK_SHA"],
  "deps": lock.get("deps", {}),
  "build": {"commit": os.environ["BUILD_COMMIT"], "cliVersion": lock.get("build", {}).get("version", "unknown")},
  "toolchain": {"go": os.environ["GO_VERSION"], "node": os.environ["NODE_VERSION"], "pnpm": os.environ["PNPM_VERSION"]},
  "artifacts": artifacts,
  "builtAt": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
}
images_path = os.environ.get("IMAGES_JSON", "")
if images_path and os.path.exists(images_path):
    doc["images"] = json.load(open(images_path, encoding="utf-8")).get("images", [])
json.dump(doc, sys.stdout, indent=2, ensure_ascii=False)
print()
PY
# Minimal SPDX-ish SBOM of locked repositories.
python3 - <<'PY' > "$OUT_DIR/sbom.spdx.json"
import json, os, sys
lock = json.load(open(os.environ.get("LOCK", "release.lock.json"), encoding="utf-8"))
packages = []
for p in lock.get("plugins", []):
    packages.append({"name": p["id"], "versionInfo": p.get("version", ""), "downloadLocation": p.get("repo", ""), "externalRefs": [{"referenceType": "purl", "referenceLocator": f"pkg:github/{p.get('repo','')}@{p.get('ref','')}"}]})
doc = {"spdxVersion": "SPDX-2.3", "dataLicense": "CC0-1.0", "SPDXID": "SPDXRef-DOCUMENT", "name": "dragzer-" + os.environ["EDITION"], "documentNamespace": "https://dragzer.dev/spdx/" + os.environ["VERSION"], "packages": packages}
json.dump(doc, sys.stdout, indent=2)
print()
PY
# Named differently from bundle/pack.sh's SHA256SUMS (which checks the CLI
# binaries and deploy bundle) so both can be uploaded to one GitHub release.
(
  cd "$OUT_DIR"
  files=(release.json sbom.spdx.json)
  for extra in openapi-*.json; do
    if [ -e "$extra" ]; then
      files+=("$extra")
    fi
  done
  sha256sum "${files[@]}" > release-SHA256SUMS
)
echo "release: wrote $OUT_DIR/release.json, sbom.spdx.json, release-SHA256SUMS"
