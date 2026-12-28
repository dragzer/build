# 密钥检查清单

[English](../../en/docs/secrets.md) | **中文**

绝不提交密钥。本地开发默认值位于 `etc/*.yaml` 与 `deploy/db/postgres-init.sql`；生产环境必须在 `deploy/.env.prod`（已 gitignore，参见 `deploy/.env.prod.example`）中覆盖全部默认值。

| 密钥 | 使用方 | 说明 |
|---|---|---|
| `PG_PASSWORD` | postgres 基础设施 | 仅初始化时使用的超级用户 |
| `APP_DB_PASSWORD` / `MIGRATE_DB_PASSWORD` / `PLATFORM_DB_PASSWORD` | admin-api、jobs-runner | `dragz_app`（NOSUPERUSER NOBYPASSRLS）、`dragz_migrate`、`dragz_platform`（BYPASSRLS） |
| `REDIS_PASSWORD` | admin-api、jobs-runner | |
| `ADMIN_AUTH_SECRET` | admin-api | JWT 签名 |
| `CONFIG_MASTER_KEY` | admin-api | 32 字节 base64 |
| `BOOTSTRAP_ADMIN_PASSWORD` | admin-api | 强密码且不可为默认值；生产环境拒绝公开默认值（`Dragz123`、`Admin12345!`） |
| `REGISTRY_USERNAME` / `REGISTRY_PASSWORD` | CI 发布、k3s | 镜像仓库 |
| `ALIDNS_ACCESS_KEY_ID` / `ALIDNS_ACCESS_KEY_SECRET` | k3s cert-manager | 可选 DNS-01 |
| `DRAGZ_KEY_PATH` / `SSH_KEY` | 部署脚本 | 运维 SSH 密钥，绝不入仓 |

插件 CI/发布流程不会获得生产密钥；小程序目标（未来）的发布签名密钥仅存放在 CI secrets 中。
