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
  .env.example                 environment template (copy to deploy/.env)
```

The repository root also holds `.dockerignore` (build-context ignores; `dzb staging` copies it into the staging root) and `Makefile` (`make help` lists every target: `up` / `down` / `migrate` / `backup` / `restore` / `rollback` / `deploy`, ...).

The repository-root `.gitattributes` pins `.sh` / `.sql` / `.yaml` / `.yml` to LF so scripts run in WSL2 / Linux containers; `deploy/.env`, `deploy/.deploy-state`, `deploy/backups/`, `deploy/k8s/secret.yaml`, `.dev-staging/`, `build/bin/` and `build/.dev/` (dev runtime state) are gitignored.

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
go build -o bin/dzb ./cmd/dzb                      # build dzb (packaging/contract entry)
go build -o bin/dev ./cmd/dev                      # build dev (local-dev orchestration entry, includes internal/dev)
dev up                                       # start services only (infra untouched; run `up infra` first when postgres is down); up all also runs migrations/configs
dev status [--json]                          # infra and service state
dev down                                     # stop all services (infra stays up; down all stops infra too)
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

## Dev hot reload (dev)

The dev entrypoint is `dev` (a standalone CLI built from `cmd/dev`; the runtime lives in `internal/dev/`; air rebuilds still go through `dzb devbuild`) — one implementation covering Windows / WSL / macOS:

- **local**: everything runs on the current host — postgres/redis in Docker (docker engine on Linux/WSL; on Windows dev auto-selects the Docker Desktop named pipe or the WSL engine, see below), Go services hot-reloaded by air (`.go`/`.sql` edits rebuild and restart within 3-5s), Vite hot-reloads admin; admin-api listens on 5280, jobs-runner on 5890, Vite on 5279 proxying `/api` to 5280.

Common commands (full reference in the system docs `docs/deploy/local-dev.md`, section "`dev` command reference"):

```bash
dev                           # interactive panel (TUI when stdout is a terminal: ↑↓ select · s start · x stop · r restart · o open frontend · enter refresh · q quit)
dev help                      # short usage for every subcommand

# Start / stop
dev up                        # default: start all services (infra never touched; errors with an `up infra` hint when postgres is down or configs are missing)
dev up all                    # infra + migrations + plugin enablement + rendered configs + all services (--plugin a,b / --no-migrate / --foreground)
dev up infra                  # postgres/redis + migrations only (no services)
dev up pg                     # ensure postgres only (up redis likewise)
dev up admin-api              # start a single service (admin-api / jobs-runner / admin-web)
dev down                      # default: stop all services (infra stays up)
dev down all                  # stop services + infra (volumes kept)
dev down infra                # stop services, then infra, and remove rendered configs under system/server/.dev-local/
dev down pg                   # stop postgres only (redis likewise) / down admin-api stops just that service

# Status and logs
dev status [--json]           # postgres/redis and service state, ports, PIDs, plugin list; --json for machine-readable output
dev logs [targets...] [-f]    # logs (default admin-api jobs-runner admin-web, plus pg/postgres/redis); -f/--follow streams, --tail N keeps the last N lines

# Data and infrastructure
dev pg restart                # restart postgres alone; pg|redis both support install|init|start|restart|stop|status
dev pg migrate [--status]     # apply migrations / --status lists applied and pending only
dev pg backup [--out FILE]    # dump pg into build/.dev/backups/pg/ (timestamped by default)
dev pg import FILE [--yes]    # restore over the current database; destructive ops require --yes when non-interactive
dev pg reset --yes            # drop and recreate the database, then re-run all migrations
dev redis backup|import|reset # redis data operations (backup defaults to build/.dev/backups/pg/redis-<timestamp>.rdb)
dev docker [host|wsl|auto] [-probe]  # show/persist the docker backend; -probe forces re-detection
```

- **Zero-copy assembly**: the devgen stage generates `system` plus the selected plugins (all discovered plugins by default; `--plugin a,b` narrows the list and is not persisted) into `.dev/state/.gen/<16-hex>/` (FNV-1a hash of the canonical plugin list); air rebuilds run `dzb devbuild`, which refreshes the generated tree before each build. Host configs are rendered to `system/server/.dev-local/{admin-api,jobs-runner}.yaml` (DSNs point at `127.0.0.1:${DB_PORT}` / `127.0.0.1:${REDIS_PORT}`); Vite reads the generated page-map/registry/locales and plugin page dirs via `DEV_VITE_PLUGIN`/`DEV_VITE_CONFIG`.
- **Migrations**: same `schema_migration` ledger as production `migrate.sh` (checksum = file sha256); editing an applied file is reported as drift; `dev pg reset --yes` recreates the database and re-applies everything.
- **Data management**: `pg backup/import/reset`, `redis backup/import/reset` (destructive operations require `--yes`; backups land in `.dev/backups/pg/`).
- **Prerequisites**: docker available; `go`, `air` (`go install github.com/air-verse/air@v1.61.7`), `node`/`pnpm` on PATH; missing tools fail the start with a one-line install hint (no auto-install).
- **Stopping**: `dev down` stops only the services by default, infra stays up; `down all` / `down infra` also stop postgres/redis (volumes kept); quitting the TUI does not stop services.

### Windows: docker backend auto-selection

On Windows pg/redis are always containers; dev only picks one docker daemon and both services (and their volumes) live there:

- **Resolution order**: `DZB_DOCKER_BACKEND` env var → the `docker_backend` override in `.dev/app.conf` (persisted by `dev docker host|wsl`) → `DOCKER_HOST` from the environment (used verbatim) → `host` backend: probing the Docker Desktop named pipe, then the WSL relay `tcp://127.0.0.1:2375` → `wsl` backend: the docker CLI inside WSL (runs docker/compose through `wsl.exe`; no Windows docker CLI needed on PATH).
- **Auto-detection results** are cached in `app.conf` (`docker_backend_detected`); the next run probes the known-good endpoint first and falls back to a full probe on failure.
- **Override**: `dev docker host|wsl|auto` (persisted in `app.conf`) or the `DZB_DOCKER_BACKEND=host|wsl` environment variable; `dev docker [-probe]` shows the current backend and endpoint (`-probe` re-detects and refreshes the cache); `dev status` displays the backend kind.
- **Path translation**: the `wsl` backend and the relay endpoint of the `host` backend map bind-mount sources to `/mnt/c/...` via wslpath automatically; other `host` endpoints (Docker Desktop) pass Windows paths through.
- **Switching backends**: images and volumes are not shared across daemons. Run `dev pg backup` / `redis backup` first and `import` after switching.

## Kubernetes (k3s)

`deploy/k8s/` holds a manifest set for single-node k3s: the apps run in the cluster while PostgreSQL / Redis stay on the host (exposed through selector-less Services with manual Endpoints), and the Ingress routes `/api` straight to admin-api (bypassing nginx). See `deploy/k8s/README.md` for first-time deploy, release and rollback; key points:

- Images match compose production: `admin-api:<TAG>` serves both admin-api and jobs-runner (`command:` picks the binary) and `admin-web:<TAG>` serves the SPA; `imagePullSecrets: hub-registry`.
- Env comes from ConfigMap `dragz-app-env` plus Secret `dragz-app-secrets`; `secret.yaml` is never committed and `deploy.sh` does not manage the cluster, so run `migrate.sh --prod` first (admin-api also applies core + plugin migrations on startup via the `schema_migration` ledger; jobs-runner runs no DDL) and then update the three Deployments with `kubectl -n dragz-prod set image` (the jobs-runner container is named `jobs-runner`, but its image is the same `admin-api:<TAG>`).
- uploads uses hostPath `/data/dragz/uploads` (`DirectoryOrCreate`, must be owned by uid 1000); TLS is issued by cert-manager with alidns DNS-01, and the domain / `COOKIE_DOMAIN` must stay in sync between `ingress.yaml` and `configmap.yaml`.

The deploy bundle (`bundle/pack.sh`) contains `deploy/`, `.dockerignore`, `server/migrations/` and the `dzb` binary — no `deploy/.env`, `deploy/k8s/secret.yaml`, rollback state or backups.
