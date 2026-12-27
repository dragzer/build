# Release process

1. Update `editions/<edition>.yaml` refs (tags are allowed for humans; the lock
   records commit SHAs).
2. Run `dragzer-build lock -edition editions/<edition>.yaml -system-dir <system>
   -out release.lock.json -update` and commit `release.lock.json` with the tag.
3. Commit `release.lock.json` and push a `v*` tag. The Release workflow can
   also be dispatched manually against an already-pushed `v*` tag
   (`tag`, `edition`, `lock` inputs); checkout, version and the GitHub release
   all use that tag rather than the branch the dispatch ran from.
4. `release.yml`:
   - verifies every lock ref is a full commit SHA and matches the edition;
   - stages `system` at the locked commit, assembles locked plugins, runs
     `dragzer-build settle`, verifies dependency hashes, runs tests and the
     edition OpenAPI golden check;
   - builds `admin-api`/`jobs-runner` from one staging tree, builds and pushes
     images (recording digests), builds the admin SPA;
   - runs `bundle/pack.sh` (CLI binaries for linux/amd64, linux/arm64,
     windows/amd64, darwin/arm64 + `deploy-bundle.tar.gz` + `SHA256SUMS`);
   - runs `bundle/release.sh` to emit `release.json` (BOM), `sbom.spdx.json`
     and `release-SHA256SUMS`, then publishes the GitHub release. The release
     carries two checksum files on purpose: `SHA256SUMS` covers the CLI
     binaries and `deploy-bundle.tar.gz` (downloaded by `plugin-ci.yml`), while
     `release-SHA256SUMS` covers the BOM/SBOM.

The lock file is a build **input**: release builds never rewrite it. Golden
OpenAPI files are updated only via reviewed pull requests (see
`docs/golden-sop.md`).
