# Cross-repository runbook

[中文](../../zh/docs/runbook.md) | **English**

## Required CI checks (branch protection on `main`)

Configure these required status checks for each repository:

| Repository | Required checks |
| --- | --- |
| `dragzer/system` | `Backend (Go)`, `Tenant isolation (real PostgreSQL)`, `Frontend (admin)`, `Docs (Docusaurus)` |
| `dragzer/build` | `Edition core`, `Edition standard`, `Edition full`, `Lifecycle (full -> core -> full, plugin RLS)`, `Upgrade (previous release DB -> current)` |
| `dragzer/notice` / `dragzer/member` / `dragzer/social` | `Plugin <id> (reusable workflow)` |

Keep `main` protected against force pushes and require a pull request before
merging. Release tags (`v*`) are pushed from `main` only after the full
`Integration` matrix is green.

## Cross-repo change order

1. Contract/API changes in code PRs and the matching edition golden PR
   (see `docs/golden-sop.md`); merge golden first if they must split.
2. When a `system` PR touches the plugin contract, dispatch `Integration` with
   `system_ref=<PR head SHA>` before merging.
3. When a plugin PR touches routes or `page-map.json`, dispatch `Integration`
   with `plugin_ref=<id>=<PR head SHA>` as a non-blocking preview.
4. After merging, wait for `system` CI + plugin CI (against `system@main`) +
   build `Integration` (core, standard, full, lifecycle, upgrade) to pass.

## Release checklist

1. Bump plugin refs if needed and run (the plugin set is inherited from the
   existing `release.lock.json`, or pass `-edition-file <manifest>` explicitly):
   ```bash
   dzb lock -edition full -system-dir ../system \
     -plugin-dir notice=../notice -plugin-dir member=../member \
     -out release.lock.json -update
   ```
2. Commit the lock file (and golden updates) on `main`; wait for green
   `Integration`.
3. Tag and push `vX.Y.Z`:
   ```bash
   git tag vX.Y.Z && git push origin vX.Y.Z
   ```
4. Watch the `Release` workflow. Confirm the GitHub release contains:
   `deploy-bundle.tar.gz` + `SHA256SUMS` + CLI binaries,
   `release.json` + `sbom.spdx.json` + `release-SHA256SUMS`,
   `openapi-<edition>.json` + `openapi-core.json`.
   Configure `REGISTRY_USERNAME` / `REGISTRY_PASSWORD` before tagging if images
   must be pushed to the registry; otherwise the BOM records local image IDs
   with `pushed: false`.
5. Bump plugin repos to the new tag:
   - `.github/workflows/ci.yml`: `uses: dragzer/build/.github/workflows/plugin-ci.yml@vX.Y.Z`,
     `build_version: vX.Y.Z`;
   - `deploy/run.sh` + `deploy/README.md`: default `DRAGZ_BUILD_REF: vX.Y.Z`.
6. If edition baselines changed, confirm `website/openapi/{core,standard,full}.json`
   were updated in the baseline PR; docs Pages builds sync these files
   automatically, so no extra docs PR is needed.
7. Update the `previous_release` default in `Integration` (or pass it on
   dispatch) once the new release becomes the upgrade baseline. The default is
   `v0.2.0`; pass `previous_release` explicitly on `workflow_dispatch` to test an older tag (that tag must exist).

## Stage-4 smoke coverage

`Integration` runs these on every push/PR/dispatch:

- per-edition server/admin tests, OpenAPI golden check, real PostgreSQL
  RLS script (`server/scripts/verify-rls.sh`), image builds and compose smoke
  (`/api/ready`);
- `Lifecycle`: `full -> core -> full` on one database volume, verifying
  plugin menu/route/plugin leakage is hidden in `core`, grants, menus, job row
  and plugin-table data survive, and member plugin tenant tables enforce
  FORCE RLS for `dragz_app`;
- `Upgrade`: boots the previous release's full stack, enables plugins and seeds
  data, then swaps in the new full-edition binaries against the same database.

Legacy forwarding wrappers (`assemble-plugin`, `pack-plugin`, `new-plugin`,
old `deploy/scripts/verify-rls.sh`) have been removed from `dragzer/system`;
the plugin repositories no longer reference them.
