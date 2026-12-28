# Secrets checklist

[中文](../../zh/docs/secrets.md) | **English**

Never commit secrets. Local development defaults live in `etc/*.yaml` and
`deploy/db/postgres-init.sql`; production must override every one of them in
`deploy/.env.prod` (gitignored, see `deploy/.env.prod.example`).

| Secret | Used by | Notes |
|---|---|---|
| `PG_PASSWORD` | postgres infra | superuser for init only |
| `APP_DB_PASSWORD` / `MIGRATE_DB_PASSWORD` / `PLATFORM_DB_PASSWORD` | admin-api, jobs-runner | `dragz_app` (NOSUPERUSER NOBYPASSRLS), `dragz_migrate`, `dragz_platform` (BYPASSRLS) |
| `REDIS_PASSWORD` | admin-api, jobs-runner | |
| `ADMIN_AUTH_SECRET` | admin-api | JWT signing |
| `CONFIG_MASTER_KEY` | admin-api | 32-byte base64 |
| `BOOTSTRAP_ADMIN_PASSWORD` | admin-api | strong non-default; public defaults (`Dragz123`, `Admin12345!`) are rejected in production |
| `REGISTRY_USERNAME` / `REGISTRY_PASSWORD` | CI release, k3s | image registry |
| `ALIDNS_ACCESS_KEY_ID` / `ALIDNS_ACCESS_KEY_SECRET` | k3s cert-manager | optional DNS-01 |
| `DRAGZ_KEY_PATH` / `SSH_KEY` | deploy scripts | operator SSH key, never in repo |

Plugin CI/release never receive production secrets; release signing keys for
mini-program targets (future) live only in CI secrets.
