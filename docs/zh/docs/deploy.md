# 部署装配产物

[English](../../en/docs/deploy.md) | **中文**

## 目录结构

```
deploy/
  lib/common.sh              公共脚本库（路径解析、compose 封装、健康检查）
  local/                     本地栈与开发入口
    compose/                 docker-compose.yml / .local.yml / ports.override.example.yml
    dev/infra.sh            仅起 postgres + redis，供宿主机开发使用
    up.sh / down.sh / logs.sh / ps.sh / reset.sh
    *.bat / dev/infra.bat    Windows 入口，统一通过 wsl bash 调用同名 .sh
  prod/                      生产部署
    compose/docker-compose.prod-infra.yml   宿主机 postgres + redis
    k3s/                    k3s 清单与 external-db.yaml.tpl
    config/                 daemon.json / registries.yaml / go-zero 应用配置
    scripts/                build-and-push.sh / deploy.sh / bootstrap-server.sh / deploy-app.sh
  db/postgres-init.sql       三个 RLS 角色与授权（本地与生产共用）
  .env.prod.example          生产环境变量样例
```

仓库根 `.gitattributes` 固定 `.sh` / `.sql` / `.yaml` / `.yml` 为 LF、`.bat` 为 CRLF，保证脚本在 WSL2 / Linux 容器中可执行。

所有业务 Docker 镜像均以装配后的 staging 根目录作为构建上下文：

```bash
WORKSPACE_DIR=/tmp/staging bash deploy/local/up.sh            # 完整本地栈
WORKSPACE_DIR=/tmp/staging bash deploy/local/up.sh --api-only
WORKSPACE_DIR=/tmp/staging bash deploy/local/up.sh --infra    # 仅 postgres + redis
WORKSPACE_DIR=/tmp/staging bash deploy/local/dev/infra.sh     # 开发基础设施（等价 --infra）
WORKSPACE_DIR=/tmp/staging bash deploy/local/down.sh
```

未设置 `WORKSPACE_DIR` 时，本地脚本会自动采用同级 `../system` 检出（生产 k3s 脚本仍要求显式传入）。Windows 可直接双击 `deploy/local/*.bat` 或 `deploy/local/dev/infra.bat`；若自定义 staging 路径，请把 `WORKSPACE_DIR` 设为 WSL 路径（如 `/tmp/staging`）。

`admin-api` 与 `jobs-runner` 的就绪探针指向 `/api/ready`（数据库 + Redis，jobs-runner 还包含核心迁移账本检查）；存活探针仍为 `/api/health`。

k3s 部署按类型分层：`deploy/prod/k3s/` 只放集群清单与 external-db 模板，`deploy/prod/config/` 放 go-zero 应用配置与镜像加速配置，`deploy/prod/scripts/` 放全部构建/初始化/部署脚本。`build-and-push.sh` 从 `WORKSPACE_DIR` 构建并推送 `targets/...` 镜像；`deploy.sh` 上传 `deploy/` 与 `server/migrations/*.sql` 到 `/opt/dragz`，并在服务器上执行 `deploy-app.sh`。`deploy/db/postgres-init.sql` 创建三个 RLS 角色及授权。

部署包（`bundle/pack.sh`）包含 `deploy/`、`targets/`、`server/migrations/` 以及 `dzb` 二进制——不含任何密钥。
