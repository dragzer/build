# Deploying an assembled build

[中文](../../zh/docs/deploy.md) | **English**

All business Docker images use the assembled staging root as build context:

```bash
WORKSPACE_DIR=/tmp/staging bash deploy/scripts/up.sh            # full local stack
WORKSPACE_DIR=/tmp/staging bash deploy/scripts/up.sh --api-only
WORKSPACE_DIR=/tmp/staging bash deploy/scripts/up.sh --infra    # postgres + redis only
WORKSPACE_DIR=/tmp/staging bash deploy/scripts/down.sh
```

`admin-api` and `jobs-runner` readiness probes point at `/api/ready` (DB +
Redis, plus core migration ledger check for jobs-runner); liveness stays on
`/api/health`.

k3s: `deploy/k3s/` contains manifests, config and `build-and-push.sh` /
`deploy.sh` / `deploy-app.sh`. `build-and-push.sh` builds and pushes
`targets/...` images from `WORKSPACE_DIR`; `deploy.sh` uploads `deploy/` and
`backend/migrations/*.sql` to `/opt/dragz` and runs `deploy-app.sh` on the
server. `deploy/db/postgres-init.sql` creates the three RLS roles and grants.

The deploy bundle (`bundle/pack.sh`) contains `deploy/`, `targets/`,
`backend/migrations/` and the `dzb` binary — no secrets.
