# 密钥检查清单

[English](../../en/docs/secrets.md) | **中文**

绝不提交密钥。本地开发默认值位于 `etc/*.yaml` 与 `deploy/config/postgres/postgres-init.sql`；生产环境必须在 `deploy/.env`（已 gitignore，参见 `deploy/.env.example`）中覆盖全部默认值。`deploy.sh --prod` 在这些值仍为开发默认值时拒绝启动。

| 密钥 | 使用方 | 说明 |
|---|---|---|
| `PG_PASSWORD` | postgres 基础设施 | 仅初始化时使用的超级用户 |
| `APP_DB_PASSWORD` / `MIGRATE_DB_PASSWORD` / `PLATFORM_DB_PASSWORD` | admin-api、jobs-runner | `dragz_app`（NOSUPERUSER NOBYPASSRLS）、`dragz_migrate`、`dragz_platform`（BYPASSRLS）；`migrate.sh` 每次按它们重设角色密码 |
| `REDIS_PASSWORD` | admin-api、jobs-runner、redis | |
| `ADMIN_AUTH_SECRET` | admin-api、jobs-runner | JWT 签名（至少 32 字符） |
| `CONFIG_MASTER_KEY` | admin-api、jobs-runner | 32 字节 base64，两个进程必须一致 |
| `BOOTSTRAP_ADMIN_PASSWORD` | admin-api | 至少 12 位、含 3 类字符；生产环境拒绝公开默认值（`Dragz123`、`Admin12345!`） |
| `REGISTRY_USERNAME` / `REGISTRY_PASSWORD` | CI 发布（release.yml） | 镜像仓库推送，只存在 CI secrets |

`deploy/.env`、`deploy/.deploy-state`、`deploy/backups/`、`deploy/k8s/secret.yaml` 都已 gitignore；部署包（`bundle/pack.sh`）也会剔除它们。Kubernetes 集群中的密钥放在 Secret `dragz-app-secrets`（由 `deploy/k8s/secret.example.yaml` 复制为 `secret.yaml` 后填入真实值，勿提交）。

插件 CI/发布流程不会获得生产密钥；小程序目标（未来）的发布签名密钥仅存放在 CI secrets 中。
