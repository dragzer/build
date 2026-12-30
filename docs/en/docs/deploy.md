# Deploying an assembled build

[中文](../../zh/docs/deploy.md) | **English**

## Layout

```
deploy/
  docker/
    Dockerfile.server          backend image shared by admin-api and jobs-runner (multi-stage Go build)
    Dockerfile.admin           admin SPA build + nginx reverse proxy
    nginx.conf                 SPA hosting, /api and /api/ws proxy, /healthz
  compose/
    compose.yaml               full stack: postgres + redis + admin-api + jobs-runner + admin-web
    compose.prod.yaml          production overlay: registry images, host data dirs, web on 0.0.0.0:80
  dev-gui/
    build.sh                   Rust/egui dev console builder: stages build/bin/dev-gui.exe + air configs
    src/                       dev console source (modes, service toggles, tabbed logs, zh/en, themes)
    air/win/*.toml             Windows-native air configs: watch the active stack's server/, build admin-api / jobs-runner
    air/mac/*.toml             macOS-native air configs
  config/
    postgres/postgres-init.sql three RLS roles and grants (runs on first boot, re-run by migrate.sh)
    server/admin-api.yaml      admin-api runtime config template (${VAR} expanded from container env)
    server/jobs-runner.yaml    jobs-runner runtime config template
  scripts/
    common.sh                  shared helpers (paths, .env loading, compose wrapper, health waits)
    deploy.sh                  build/start/update; --prod uses the production overlay, plus --down/--ps/--logs/--build-only
    migrate.sh                 create roles, reset role passwords, apply pending migrations via schema_migration; --status
    backup.sh                  pg_dump -Fc + uploads volume archive, prunes beyond --keep
    restore.sh                 stop apps -> recreate DB -> pg_restore -> re-run postgres-init.sql -> uploads -> start apps
    rollback.sh                roll admin-api/jobs-runner/admin-web back to the previous (or --tag) image tag
    healthcheck.sh             container state + pg_isready + redis ping + /api/ready + /healthz
  k8s/
    namespace.yaml             namespace dragz-prod
    configmap.yaml             non-secret env vars, dragz-app-env
    secret.example.yaml        secret template (copy to secret.yaml with real values; gitignored)
    external-db.yaml.tpl       selector-less Services + Endpoints for host PostgreSQL / Redis (replace __NODE_IP__)
    admin-api.yaml             admin-api Deployment + Service
    jobs-runner.yaml           jobs-runner Deployment + Service
    admin-web.yaml             admin-web Deployment + Service
    ingress.yaml               Traefik Ingress: / -> admin-web, /api -> admin-api
    tls.yaml                   cert-manager ClusterIssuer (alidns DNS-01) + Certificate
    README.md                  k3s first deploy, release and rollback guide
  dev-gui/                     dev console source and air configs (built exe: build/bin/dev-gui.exe)
  .env.example                 environment template (copy to deploy/.env)
```

The repository root also holds `.dockerignore` (build-context ignores; `dzb staging` copies it into the staging root) and `Makefile` (`make help` lists every target: `up` / `down` / `migrate` / `backup` / `restore` / `rollback` / `deploy`, ...).

The repository-root `.gitattributes` pins `.sh` / `.sql` / `.yaml` / `.yml` to LF so scripts run in WSL2 / Linux containers; `deploy/.env`, `deploy/.deploy-state`, `deploy/backups/`, `deploy/k8s/secret.yaml`, `.dev-staging/` and `build/bin/` are gitignored.

## Build context and staged assets

Every image uses the assembled staging root as build context (`STACK_ROOT`). `dzb staging/assemble -build-dir <build checkout>` copies `deploy/docker` and `deploy/config` into `<staging>/.build-assets/deploy/`, and the scripts fill that in when missing; the Dockerfiles `COPY` the config templates and `nginx.conf` from those `.build-assets/deploy/...` paths.

## Everyday commands

```bash
cp deploy/.env.example deploy/.env                  # works as-is for local/staging; production must replace every default
bash deploy/scripts/deploy.sh                       # build images -> start postgres/redis -> migrate -> start apps -> wait healthy
bash deploy/scripts/deploy.sh --build-only          # build images only
bash deploy/scripts/deploy.sh --down                # stop the stack (volumes kept)
bash deploy/scripts/deploy.sh --logs admin-api      # follow logs
bash deploy/scripts/migrate.sh --status             # show applied / pending migrations
bash deploy/scripts/backup.sh                       # dump DB + uploads into deploy/backups
bash deploy/scripts/restore.sh deploy/backups/db-<timestamp>.dump --yes
bash deploy/scripts/healthcheck.sh --wait 120
bash deploy/dev-gui/build.sh                       # rebuild dev-gui.exe (offline cargo release) and sync air configs into build/bin/
build\bin\dev-gui.exe                              # Windows dev console: assemble plugins + start air/Vite + WSL infra
build\bin\dev-gui.exe --infra-up                   # headless infra: postgres/redis + migrations + host configs (also --no-migrate / --enable-plugins / --stack-root)
build\bin\dev-gui.exe --infra-down                 # headless infra stop (volumes kept)
bash deploy/scripts/deploy.sh --prod --tag v1.2.0   # production: validate .env -> pull images -> migrate -> roll out
bash deploy/scripts/rollback.sh                     # back to the tag of the previous --prod deploy
```

When `WORKSPACE_DIR` / `STACK_ROOT` is unset the scripts fall back to a sibling `../system` checkout; on Windows run them inside WSL2. The defaults in `deploy/.env` are development values: `deploy.sh --prod` refuses to start while `PG_PASSWORD`, the three `*_DB_PASSWORD` values, `REDIS_PASSWORD`, `ADMIN_AUTH_SECRET`, `CONFIG_MASTER_KEY` or `BOOTSTRAP_ADMIN_PASSWORD` still hold them, and the production overlay also forces `ALLOW_DEV_SECRETS=false`.

`admin-api` and `jobs-runner` readiness probes point at `/api/ready` (DB + Redis, plus the core migration ledger check for jobs-runner); liveness stays on `/api/health`. nginx serves `/healthz` for the admin-web healthcheck and proxies `/api/*` and `/api/ws` to `admin-api:5280` (the upstream is resolved per request through Docker's embedded DNS, so recreating admin-api never leaves nginx pinned to a dead IP).

## Production (compose.prod.yaml)

- Images come from `REGISTRY` (default `hub.cszqq.top/dragz`): `admin-api:<TAG>` (shared by admin-api and jobs-runner) and `admin-web:<TAG>`; nothing is built on the server.
- PostgreSQL and Redis data live on `${DATA_DIR}/pg` and `${DATA_DIR}/redis` (default `/data/dragz`); `uploads` stays a named volume. Only admin-web binds `0.0.0.0:80`; every other port stays on loopback.
- On an empty database `config/postgres/postgres-init.sql` creates the roles on first boot; `migrate.sh` re-asserts the three role passwords from `deploy/.env` on every run and applies `server/migrations/*.sql` incrementally against the `schema_migration` ledger (version = filename without `.sql`, checksum = sha256 of the file). An applied file that changed is an error.
- `deploy.sh --prod` records the outgoing tag in `deploy/.deploy-state`; `rollback.sh` uses it to recreate only the three application containers (postgres/redis stay up; migrations are forward-only, so a rollback moves code, not the schema).

## Dev hot reload (dev-gui / air on Windows)

air **must run natively on Windows** watching the Windows source tree so saves from WorkBuddy / IDE trigger rebuilds; watching a WSL path from a container does not work when the editor cannot see WSL directories. The dev entrypoint is therefore the Rust/egui console `build/bin/dev-gui.exe` (source `deploy/dev-gui/`, built with `bash deploy/dev-gui/build.sh`, which stages the exe and `air/{win,mac}` configs into `build/bin/`):

- **Modes and plugins**: the default "Auto-discover plugins" mode lists every sibling repo under `dragzer/` except `system` and `build` that has a root `manifest.json` (currently `member,notice,social`); you can also switch to "Raw (system only)", toggle individual plugin chips manually, or pick an edition from `editions.yaml`; the "Skip migrations (--no-migrate)" toggle skips migrations.
- **Start flow** (click "▶ Start"): first stops the previous `admin-api.exe` / `jobs-runner.exe` / project air and Vite processes; builds `dzb` into `build/bin/dzb.exe` if missing and runs `dzb staging -force` + one `dzb assemble -force` per plugin + `dzb settle` into `build/.dev-staging/<plugins>/`. It then orchestrates infra directly in `deploy/dev-gui/src/infra.rs` (passing `STACK_ROOT` and the plugin list directly; no state file is written) to start postgres + redis in WSL Docker, run migrations, mark the plugins enabled in `sys_plugin` (non-builtin plugins default to `enabled=false`), and render `config/server/*.yaml` using `deploy/.env` into `${STACK_ROOT}/server/.dev-local/{admin-api,jobs-runner}.yaml` (DSNs point at `127.0.0.1:${DB_PORT}` / `127.0.0.1:${REDIS_PORT}` via WSL2 localhost forwarding). Finally it finds (or installs with `go install github.com/air-verse/air@v1.61.7`) air, installs pnpm 12 via corepack and runs `pnpm install --frozen-lockfile` when needed, and spawns devsync + two air instances + Vite inside the GUI (no console windows; logs are shown in `deploy` / `devsync` / `admin-api` / `jobs-runner` / `vite` tabs with filtering, auto-scroll and copy).
- Editing `.go` / `.sql` under the active stack's `server/` makes Windows-native air rebuild and restart in ~3-5s; `admin-api` listens on `127.0.0.1:5280`, `jobs-runner` on `127.0.0.1:8890`, and Vite on `127.0.0.1:5279` proxying `/api` to 5280 (use "↗ Open Frontend"). Both backend processes use the same three RLS roles as the compose stack; `admin-api`, `jobs-runner` and `vite` can also be toggled individually.
- **Applying edits to original plugin sources**: in staging mode dev-gui starts `build/bin/devsync.exe` (source `build/cmd/devsync`), which incrementally mirrors the original `system/server`, `notice/server` and `member/server` into `${STACK_ROOT}/server` and `${STACK_ROOT}/server/plugins/<id>/` every 400ms, triggering an air rebuild within ~1s of saving (generated or patched `go.mod`, `go.sum`, `plugins/all`, `manifest.json` and the backend locale packs under `internal/pkg/i18n/locale` are skipped); frontend assets, manifest or dependency changes still need a Stop + Start re-assembly (database data is preserved). Raw mode uses the sibling `../system` checkout directly (builtin `system` plugin only, air watches the original `system/server`) and does not start devsync. On startup `admin-api` `RunStartup` applies plugin migrations, menus, tenant settings and scheduled-job seeds via the `schema_migration` ledger. The staging dir `.dev-staging/` and `build/bin/` are gitignored.
- Click "■ Stop" to end Vite, both Go processes and devsync, and run the built-in `--down` infra flow to stop the WSL Docker infra (volumes kept); **closing the GUI does not stop services** (a confirmation dialog warns about this).
- air configs live in `deploy/dev-gui/air/win/{admin-api,jobs-runner}.toml` (copied to `build/bin/dev-gui/air/` at build time) with `poll = false` (native Windows file watching); temporary output goes to `${STACK_ROOT}/server/.air-*` and `.dev-local/` (both gitignored by `system/.gitignore`).

## Kubernetes (k3s)

`deploy/k8s/` holds a manifest set for single-node k3s: the apps run in the cluster while PostgreSQL / Redis stay on the host (exposed through selector-less Services with manual Endpoints), and the Ingress routes `/api` straight to admin-api (bypassing nginx). See `deploy/k8s/README.md` for first-time deploy, release and rollback; key points:

- Images match compose production: `admin-api:<TAG>` serves both admin-api and jobs-runner (`command:` picks the binary) and `admin-web:<TAG>` serves the SPA; `imagePullSecrets: hub-registry`.
- Env comes from ConfigMap `dragz-app-env` plus Secret `dragz-app-secrets`; `secret.yaml` is never committed and `deploy.sh` does not manage the cluster, so run `migrate.sh --prod` first (admin-api also applies core + plugin migrations on startup via the `schema_migration` ledger; jobs-runner runs no DDL) and then update the three Deployments with `kubectl -n dragz-prod set image` (the jobs-runner container is named `jobs-runner`, but its image is the same `admin-api:<TAG>`).
- uploads uses hostPath `/data/dragz/uploads` (`DirectoryOrCreate`, must be owned by uid 1000); TLS is issued by cert-manager with alidns DNS-01, and the domain / `COOKIE_DOMAIN` must stay in sync between `ingress.yaml` and `configmap.yaml`.

The deploy bundle (`bundle/pack.sh`) contains `deploy/`, `.dockerignore`, `server/migrations/` and the `dzb` binary — no `deploy/.env`, `deploy/k8s/secret.yaml`, rollback state or backups.
