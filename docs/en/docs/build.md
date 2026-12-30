# Building an edition

[中文](../../zh/docs/build.md) | **English**

1. **Stage** a clean system tree (never assemble into a working checkout):

   ```bash
   dzb staging -system ../system -ref <system-sha> -workspace /tmp/staging -force
   ```

2. **Assemble** plugins in edition order. Test jobs pass `-include-tests`;
   production/release assembly omits it.

   ```bash
   dzb assemble -workspace /tmp/staging -repo dragzer/notice -ref <sha> -force
   dzb assemble -workspace /tmp/staging -dir ../member -include-tests -force
   ```

   A fresh staging tree per build prevents orphan files from deleted pages or
   locale keys surviving a previous `-force` run.

   `-repo` accepts full URLs across organisations and Git hosts (for example
   `https://gitlab.com/acme/notice@v1.0.0`); GitHub, GitLab, public Gitee,
   Gitea and Codeberg use their native archive endpoints, while other
   self-hosted Git servers use a local shallow `git` fetch. Private
   repositories can authenticate with `-token` or `DZB_TOKEN`. See the
   [plugin repository contract](contracts.md).

3. **Run system checks** in `staging/server`:

   ```bash
   bash scripts/check-imports.sh
   bash scripts/check-migrations.sh
   bash scripts/check_fail_i18n.sh
   go build ./... && go vet ./... && go test -race ./...
   ```

4. **Frontend**: `cd staging/admin && pnpm install --frozen-lockfile`,
   then `pnpm run typecheck`, tests and `pnpm build`.

5. **OpenAPI**: `dzb gen-openapi -workspace /tmp/staging -edition <name> -golden-dir website/openapi`.
   Never compare the assembled tree against `system/api/openapi/openapi.json`.

6. **Binaries / images**: `deploy/docker/Dockerfile.server` builds both
   `admin-api` and `jobs-runner` from the same staging tree (one server image,
   the compose service picks the binary via `command:`);
   `deploy/docker/Dockerfile.admin` builds the SPA inside the image and ships
   it with `nginx.conf`. The scripted equivalent is
   `bash deploy/scripts/deploy.sh --build-only`
   (`docker build -f deploy/docker/<Dockerfile> "$WORKSPACE_DIR"`).

## Dependencies

`dzb lock` is the only command that writes `release.lock.json`: it
assembles at pinned refs, runs `go get`, then settles the staging tree through
the same `SettleDeps` path as `dzb settle -workspace <staging>`
(`go mod tidy` + `pnpm install --lockfile-only`), and records the resulting
`go.mod`/`go.sum`/`pnpm-lock.yaml` SHA-256 hashes.

Release builds never rewrite the lock. They assemble the locked refs, run
`dzb settle -workspace <staging>` once, and then fail on any drift
with `dzb doctor -lock release.lock.json -workspace <staging>`.
