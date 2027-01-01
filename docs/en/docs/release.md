# Release process

[中文](../../zh/docs/release.md) | **English**

1. Determine the plugin set and refs for the target edition (e.g. `full`): the
   build repo no longer ships `editions.yaml`; `dzb lock` inherits the plugin
   set from the existing `release.lock.json` (override individual refs with
   `-plugin-dir` / `-plugin-ref`), or accept an explicit
   `-edition-file <manifest>` / `-edition <manifest.yaml>`.
2. Run `dzb lock -edition <edition> -system-dir <system>
   -out release.lock.json -update` and commit `release.lock.json` with the tag.
3. Commit `release.lock.json` and push a `v*` tag. The Release workflow can
   also be dispatched manually against an already-pushed `v*` tag
   (`tag`, `edition`, `lock` inputs); checkout, version and the GitHub release
   all use that tag rather than the branch the dispatch ran from.
4. `release.yml`:
   - verifies every lock ref is a full commit SHA and matches the edition;
   - stages `system` at the locked commit, assembles locked plugins, runs
     `dzb settle`, verifies dependency hashes, runs tests and the
     edition OpenAPI golden check;
   - builds `admin-api`/`jobs-runner` from one staging tree, builds images and
     records their image refs / digests (`dist/artifacts/images.json`), and
     builds the admin SPA. Images are pushed only when the repository secrets
     `REGISTRY_USERNAME` / `REGISTRY_PASSWORD` are configured (and optional
     variable `REGISTRY_SERVER` overrides `hub.cszqq.top`); otherwise the run
     warns and keeps the locally built image IDs so the BOM stays honest;
   - runs `bundle/pack.sh` (CLI binaries for linux/amd64, linux/arm64,
     windows/amd64, darwin/arm64 + `deploy-bundle.tar.gz` + `SHA256SUMS`);
   - copies `openapi-<edition>.json` and `openapi-core.json` from the verified
     `website/openapi/<edition>.json` and `website/openapi/core.json`;
   - runs `bundle/release.sh` to emit `release.json` (BOM, including plugin
     refs, dependency hashes and image list), `sbom.spdx.json` and
     `release-SHA256SUMS` (covering BOM, SBOM and OpenAPI files), then
     publishes the GitHub release. The release carries two checksum files on
     purpose: `SHA256SUMS` covers the CLI binaries and `deploy-bundle.tar.gz`
     (downloaded by `plugin-ci.yml`), while `release-SHA256SUMS` covers the
     BOM/SBOM/OpenAPI artifacts.

After tagging a release, bump the plugin repositories' reusable workflow to the
new tag (`uses: dragzer/build/.github/workflows/plugin-ci.yml@vX.Y.Z` plus
`build_version: vX.Y.Z`) and their `deploy/run.sh` default `DRAGZ_BUILD_REF`.
The next `Integration` run's `Upgrade` job uses the previous release tag's
`release.lock.json` (`workflow_dispatch` input `previous_release`, default
`v0.2.0`) to prove in-place database upgrades.

The lock file is a build **input**: release builds never rewrite it. OpenAPI
baselines are updated only via reviewed pull requests (see
`docs/golden-sop.md`).
