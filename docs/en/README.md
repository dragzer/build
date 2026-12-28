# dragzer/build

[中文](../zh/README.md) | **English**

Standalone build, assembly and release tooling for the dragzer repository family
(`dragzer/system`, `dragzer/notice`, `dragzer/member`). It is an independent Go
module (`github.com/dragzer/build`) and never imports the host module: it talks
to a system checkout through files (`server/contracts/*.json`,
`server/plugins/all/all.go`, `admin/src/router/page-map.tsx`, ...).

## Layout

```
cmd/dzb/      CLI: staging / assemble / validate / pack / new-plugin /
                        doctor / version-check / lock / settle / gen-openapi
internal/pluginpkg/     pure file-operation implementation + tests
schemas/                cached copy of system/server/contracts/*.json
editions/               core.yaml / standard.yaml / full.yaml plugin sets
golden/openapi/         per-edition OpenAPI golden files
targets/                Dockerfiles + build.sh for server/admin-api,
                        server/jobs-runner, admin-web, postgres (and future app targets)
deploy/                 lib/ (shared helpers) + local/ (compose / lifecycle / dev) + prod/ (compose / config / k3s / scripts) + db/
bundle/                 deploy-bundle.tar.gz + BOM/SBOM scripts
scripts/                stage-4 compose smoke tests (lifecycle, upgrade, shared lib)
docs/                   build, release, deploy, golden SOP, secrets, runbook
website/                Docusaurus 3 shell for the official docs site (content & screenshots from sibling ../system checkout)
.github/workflows/      plugin-ci.yml (reusable), integration.yml, release.yml, docs.yml (Pages)
```

## Quick start

```bash
# Build a clean staging tree from a system checkout
dzb staging -system ../system -workspace /tmp/staging -force

# Assemble a plugin from a local workspace directory (test mode keeps *_test.go)
dzb assemble -workspace /tmp/staging -dir ../notice -include-tests -force

# Assemble from a GitHub repo pinned to a commit SHA
dzb assemble -workspace /tmp/staging -repo dragzer/notice -ref <sha> -force

# Pre-check an independent plugin repository against the target system contract
dzb validate -dir ../member -system ../system

# Check contracts, edition/lock integrity and dependencies
dzb doctor -system ../system -edition editions/full.yaml -lock release.lock.json

# Resolve refs to commit SHAs and write release.lock.json (independent pre-resolution)
dzb lock -edition editions/full.yaml -system-dir ../system -out release.lock.json -update

# Normalise go.mod/go.sum/pnpm-lock.yaml of an assembled workspace (also run by release CI)
dzb settle -workspace /tmp/staging

# Compare generated OpenAPI with the golden file
dzb gen-openapi -workspace /tmp/staging -edition full -golden-dir golden/openapi
```

## Key contracts

- **Manifest**: `manifest.json` at plugin repo root, validated against the
  target system's `server/contracts/plugin-manifest.schema.json` and
  `engine.json` (never against CLI constants). Unknown fields are rejected.
- **Frontend layout**: `admin/pages/...`, `admin/shared/...`,
  `admin/locales/{zh,en}.json`, `admin/page-map.json` (legacy
  single-target) or the same paths under `admin/`. `admin/shared`
  is copied to `admin/src/plugins/<id>/shared/`.
- **Staging manifest**: every assembly writes/updates
  `<staging>/.dragz-assemble-manifest.json` with the files each plugin wrote.
- **Docker context**: every business image builds with the assembled staging
  root as context; Dockerfiles live in `targets/` and non-source assets are
  copied to `<staging>/.build-assets/<target>/`.
- **Lockfile**: `release.lock.json` is produced only by `dzb lock`
  (refs resolved to full commit SHAs, merged go.mod/go.sum/pnpm-lock.yaml
  hashes recorded). Builds verify hashes and never rewrite the lock.

See `docs/` for build, release, deploy, golden SOP and secrets details.
