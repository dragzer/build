# Building an edition

1. **Stage** a clean system tree (never assemble into a working checkout):

   ```bash
   dragzer-build staging -system ../system -ref <system-sha> -workspace /tmp/staging -force
   ```

2. **Assemble** plugins in edition order. Test jobs pass `-include-tests`;
   production/release assembly omits it.

   ```bash
   dragzer-build assemble -workspace /tmp/staging -repo dragzer/notice -ref <sha> -force
   dragzer-build assemble -workspace /tmp/staging -dir ../member -include-tests -force
   ```

   A fresh staging tree per build prevents orphan files from deleted pages or
   locale keys surviving a previous `-force` run.

3. **Run system checks** in `staging/backend`:

   ```bash
   bash scripts/check-imports.sh
   bash scripts/check-migrations.sh
   bash scripts/check_fail_i18n.sh
   go build ./... && go vet ./... && go test -race ./...
   ```

4. **Frontend**: `cd staging/frontend/admin && pnpm install --frozen-lockfile`,
   then `pnpm run typecheck`, tests and `pnpm build`.

5. **OpenAPI**: `dragzer-build gen-openapi -workspace /tmp/staging -edition <name> -golden-dir golden/openapi`.
   Never compare the assembled tree against `system/api/openapi/openapi.json`.

6. **Binaries / images**: `targets/backend/admin-api/build.sh` and
   `targets/backend/jobs-runner/build.sh` build from the same staging tree;
   `targets/admin-web/build.sh` builds the SPA and stages
   `.build-assets/admin-web/nginx.admin.prod.conf`; then
   `docker build -f targets/<target>/Dockerfile "$WORKSPACE_DIR"`.

## Dependencies

`dragzer-build lock` is the only command that writes `release.lock.json`: it
assembles at pinned refs, runs `go get`, then settles the staging tree through
the same `SettleDeps` path as `dragzer-build settle -workspace <staging>`
(`go mod tidy` + `pnpm install --lockfile-only`), and records the resulting
`go.mod`/`go.sum`/`pnpm-lock.yaml` SHA-256 hashes.

Release builds never rewrite the lock. They assemble the locked refs, run
`dragzer-build settle -workspace <staging>` once, and then fail on any drift
with `dragzer-build doctor -lock release.lock.json -workspace <staging>`.
