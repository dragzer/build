# 部署装配产物

[English](../../en/docs/deploy.md) | **中文**

所有业务 Docker 镜像均以装配后的 staging 根目录作为构建上下文：

```bash
WORKSPACE_DIR=/tmp/staging bash deploy/scripts/up.sh            # 完整本地栈
WORKSPACE_DIR=/tmp/staging bash deploy/scripts/up.sh --api-only
WORKSPACE_DIR=/tmp/staging bash deploy/scripts/up.sh --infra    # 仅 postgres + redis
WORKSPACE_DIR=/tmp/staging bash deploy/scripts/down.sh
```

`admin-api` 与 `jobs-runner` 的就绪探针指向 `/api/ready`（数据库 + Redis，jobs-runner 还包含核心迁移账本检查）；存活探针仍为 `/api/health`。

k3s：`deploy/k3s/` 包含清单、配置以及 `build-and-push.sh` / `deploy.sh` / `deploy-app.sh`。`build-and-push.sh` 从 `WORKSPACE_DIR` 构建并推送 `targets/...` 镜像；`deploy.sh` 上传 `deploy/` 与 `backend/migrations/*.sql` 到 `/opt/dragz`，并在服务器上执行 `deploy-app.sh`。`deploy/db/postgres-init.sql` 创建三个 RLS 角色及授权。

部署包（`bundle/pack.sh`）包含 `deploy/`、`targets/`、`backend/migrations/` 以及 `dzb` 二进制——不含任何密钥。
