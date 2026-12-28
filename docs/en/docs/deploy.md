# Deploying an assembled build

[中文](../../zh/docs/deploy.md) | **English**

## Layout

```
deploy/
  lib/common.sh              shared helpers (paths, compose wrapper, health checks)
  local/                     local stack and host-dev entrypoints
    compose/                 docker-compose.yml / .local.yml / ports.override.example.yml
    dev/infra.sh             postgres + redis only, for host development
    up.sh / down.sh / logs.sh / ps.sh / reset.sh
    *.bat / dev/infra.bat    Windows entrypoints, each calling wsl bash on its .sh
  prod/                      production deployment
    compose/docker-compose.prod-infra.yml   host postgres + redis
    k3s/                    k3s manifests and external-db.yaml.tpl
    config/                 daemon.json / registries.yaml / go-zero app config
    scripts/                build-and-push.sh / deploy.sh / bootstrap-server.sh / deploy-app.sh
  db/postgres-init.sql       three RLS roles and grants (shared by local and prod)
  .env.prod.example          production environment template
```

The repository-root `.gitattributes` pins `.sh` / `.sql` / `.yaml` / `.yml` to LF
and `.bat` to CRLF so scripts run correctly in WSL2 / Linux containers.

All business Docker images use the assembled staging root as build context:

```bash
WORKSPACE_DIR=/tmp/staging bash deploy/local/up.sh            # full local stack
WORKSPACE_DIR=/tmp/staging bash deploy/local/up.sh --api-only
WORKSPACE_DIR=/tmp/staging bash deploy/local/up.sh --infra    # postgres + redis only
WORKSPACE_DIR=/tmp/staging bash deploy/local/dev/infra.sh     # dev infra (same as --infra)
WORKSPACE_DIR=/tmp/staging bash deploy/local/down.sh
```

When `WORKSPACE_DIR` is unset, local scripts fall back to a sibling `../system`
checkout (production k3s scripts still require an explicit `WORKSPACE_DIR`). On
Windows you can double-click `deploy/local/*.bat` or
`deploy/local/dev/infra.bat`; to use a custom staging tree, set `WORKSPACE_DIR`
to a WSL path such as `/tmp/staging`.

`admin-api` and `jobs-runner` readiness probes point at `/api/ready` (DB +
Redis, plus core migration ledger check for jobs-runner); liveness stays on
`/api/health`.

k3s is split by type: `deploy/prod/k3s/` holds only cluster manifests and
the external-db template, `deploy/prod/config/` holds go-zero app config and
registry-mirror config, and `deploy/prod/scripts/` holds all build/bootstrap/
deploy scripts. `build-and-push.sh` builds and pushes `targets/...` images from
`WORKSPACE_DIR`; `deploy.sh` uploads `deploy/` and `server/migrations/*.sql`
to `/opt/dragz` and runs `deploy-app.sh` on the server.
`deploy/db/postgres-init.sql` creates the three RLS roles and grants.

The deploy bundle (`bundle/pack.sh`) contains `deploy/`, `targets/`,
`server/migrations/` and the `dzb` binary — no secrets.
