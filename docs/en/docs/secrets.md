# Secrets checklist

[中文](../../zh/docs/secrets.md) | **English**

Never commit secrets. Local development defaults live in `etc/*.yaml` and
`deploy/config/postgres/postgres-init.sql`; production must override every one
of them in `deploy/.env` (gitignored, see `deploy/.env.example`).
`deploy.sh --prod` refuses to start while any of them still holds a
development default.

| Secret | Used by | Notes |
|---|---|---|
| `PG_PASSWORD` | postgres infra | superuser for init only |
| `APP_DB_PASSWORD` / `MIGRATE_DB_PASSWORD` / `PLATFORM_DB_PASSWORD` | admin-api, jobs-runner | `dragz_app` (NOSUPERUSER NOBYPASSRLS), `dragz_migrate`, `dragz_platform` (BYPASSRLS); `migrate.sh` re-asserts the role passwords on every run |
| `REDIS_PASSWORD` | admin-api, jobs-runner, redis | |
| `ADMIN_AUTH_SECRET` | admin-api, jobs-runner | JWT signing (>= 32 chars) |
| `CONFIG_MASTER_KEY` | admin-api, jobs-runner | 32-byte base64, must match across both processes |
| `BOOTSTRAP_ADMIN_PASSWORD` | admin-api | >= 12 chars, 3 character classes; public defaults (`Dragz123`, `Admin12345!`) are rejected in production |
| `REGISTRY_USERNAME` / `REGISTRY_PASSWORD` | CI release (release.yml) | registry push, lives only in CI secrets |

`deploy/.env`, `deploy/.deploy-state`, `deploy/backups/` and
`deploy/k8s/secret.yaml` are gitignored, and the deploy bundle
(`bundle/pack.sh`) strips them. In Kubernetes the secrets live in Secret
`dragz-app-secrets` (copy `deploy/k8s/secret.example.yaml` to `secret.yaml`
with real values; never commit it).

Plugin CI/release never receive production secrets; release signing keys for
mini-program targets (future) live only in CI secrets.
