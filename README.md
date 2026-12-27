# dragzer/build

Standalone build, assembly and release tooling for the dragzer repository family
(`dragzer/system`, `dragzer/notice`, `dragzer/member`). It is an independent Go
module (`github.com/dragzer/build`) and never imports the host module: it talks
to a system checkout through files (`backend/contracts/*.json`,
`backend/plugins/all/all.go`, `frontend/admin/src/router/page-map.tsx`, ...).

## Layout

```
cmd/dragzer-build/      CLI: staging / assemble / validate / pack / new-plugin /
                        doctor / version-check / lock / settle / gen-openapi
internal/pluginpkg/     pure file-operation implementation + tests
schemas/                cached copy of system/backend/contracts/*.json
editions/               core.yaml / standard.yaml / full.yaml plugin sets
golden/openapi/         per-edition OpenAPI golden files
targets/                Dockerfiles + build.sh for backend/admin-api,
                        backend/jobs-runner, admin-web, postgres (and future app targets)
deploy/                 compose / k3s / dev / scripts / db (postgres-init.sql)
bundle/                 deploy-bundle.tar.gz + BOM/SBOM scripts
scripts/                stage-4 compose smoke tests (lifecycle, upgrade, shared lib)
docs/                   build, release, deploy, golden SOP, secrets, runbook
.github/workflows/      plugin-ci.yml (reusable), integration.yml, release.yml
```

## Quick start

```bash
# Build a clean staging tree from a system checkout
dragzer-build staging -system ../system -workspace /tmp/staging -force

# Assemble a plugin from a local workspace directory (test mode keeps *_test.go)
dragzer-build assemble -workspace /tmp/staging -dir ../notice -include-tests -force

# Assemble from a GitHub repo pinned to a commit SHA
dragzer-build assemble -workspace /tmp/staging -repo dragzer/notice -ref <sha> -force

# Pre-check an independent plugin repository against the target system contract
dragzer-build validate -dir ../member -system ../system

# Check contracts, edition/lock integrity and dependencies
dragzer-build doctor -system ../system -edition editions/full.yaml -lock release.lock.json

# Resolve refs to commit SHAs and write release.lock.json (independent pre-resolution)
dragzer-build lock -edition editions/full.yaml -system-dir ../system -out release.lock.json -update

# Normalise go.mod/go.sum/pnpm-lock.yaml of an assembled workspace (also run by release CI)
dragzer-build settle -workspace /tmp/staging

# Compare generated OpenAPI with the golden file
dragzer-build gen-openapi -workspace /tmp/staging -edition full -golden-dir golden/openapi
```

## Key contracts

- **Manifest**: `manifest.json` at plugin repo root, validated against the
  target system's `backend/contracts/plugin-manifest.schema.json` and
  `engine.json` (never against CLI constants). Unknown fields are rejected.
- **Frontend layout**: `frontend/pages/...`, `frontend/shared/...`,
  `frontend/locales/{zh,en}.json`, `frontend/page-map.json` (legacy
  single-target) or the same paths under `frontend/admin/`. `frontend/shared`
  is copied to `frontend/admin/src/plugins/<id>/shared/`.
- **Staging manifest**: every assembly writes/updates
  `<staging>/.dragz-assemble-manifest.json` with the files each plugin wrote.
- **Docker context**: every business image builds with the assembled staging
  root as context; Dockerfiles live in `targets/` and non-source assets are
  copied to `<staging>/.build-assets/<target>/`.
- **Lockfile**: `release.lock.json` is produced only by `dragzer-build lock`
  (refs resolved to full commit SHAs, merged go.mod/go.sum/pnpm-lock.yaml
  hashes recorded). Builds verify hashes and never rewrite the lock.

See `docs/` for build, release, deploy, golden SOP and secrets details.
