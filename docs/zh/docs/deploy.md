# 部署装配产物

[English](../../en/docs/deploy.md) | **中文**

## 目录结构

```
deploy/
  docker/
    Dockerfile.server           admin-api + jobs-runner 共用的后端镜像（多阶段 Go 构建）
    Dockerfile.admin            管理后台 SPA 构建 + nginx 反向代理
    nginx.conf                  SPA 静态托管、/api 与 /api/ws 反代、/healthz
  compose/
    compose.yaml                全栈：postgres + redis + admin-api + jobs-runner + admin-web
    compose.prod.yaml           生产覆盖层：镜像仓库预构建镜像、数据落宿主机目录、web 绑 0.0.0.0:80
  dev/
    air.win.admin-api.toml      Windows 原生 air 配置：监听当前栈 server/，构建 ./cmd/admin-api
    air.win.jobs-runner.toml    Windows 原生 air 配置：监听当前栈 server/，构建 ./cmd/jobs-runner
  config/
    postgres/postgres-init.sql  三个 RLS 角色与授权（空库首次启动挂载执行，migrate.sh 可重复执行）
    server/admin-api.yaml       admin-api 运行时配置模板（${VAR} 由容器环境展开）
    server/jobs-runner.yaml     jobs-runner 运行时配置模板
  scripts/
    common.sh                   公共函数（路径解析、.env 加载、compose 封装、健康等待）
    deploy.sh                   构建/启动/更新；--prod 走生产覆盖层，另有 --down/--ps/--logs/--build-only
    migrate.sh                  建角色、重设角色密码、按 schema_migration 台账增量执行迁移；--status
    backup.sh                   pg_dump -Fc + uploads 卷归档，按 --keep 清理旧备份
    restore.sh                  停应用 → 重建库 → pg_restore → 重跑 postgres-init.sql → 恢复 uploads → 起应用
    rollback.sh                 回滚 admin-api/jobs-runner/admin-web 到上一个（或 --tag 指定）镜像标签
    healthcheck.sh              容器状态 + pg_isready + redis ping + /api/ready + /healthz
    dev.sh                      开发基础设施：起 postgres/redis → 迁移 → 生成 Windows 宿主机配置；--down/--no-migrate
  k8s/
    namespace.yaml              命名空间 dragz-prod
    configmap.yaml              非敏感环境变量 dragz-app-env
    secret.example.yaml         敏感变量样例（复制为 secret.yaml 并填入真实值，已 gitignore）
    external-db.yaml.tpl        宿主机 PostgreSQL / Redis 的无选择器 Service + Endpoints（替换 __NODE_IP__）
    admin-api.yaml              admin-api Deployment + Service
    jobs-runner.yaml            jobs-runner Deployment + Service
    admin-web.yaml              admin-web Deployment + Service
    ingress.yaml                Traefik Ingress：/ → admin-web，/api → admin-api
    tls.yaml                    cert-manager ClusterIssuer（alidns DNS-01）+ Certificate
    README.md                   k3s 首次部署、发布、回滚说明
  dev.bat                       Windows 开发入口：自动发现并装配同级插件 → 重启本机 air 后端 + Vite 前端 + WSL 基础设施；--raw/--edition/--plugins/--down
  .env.example                  环境变量样例（复制为 deploy/.env）
```

仓库根还有 `.dockerignore`（构建上下文忽略规则，`dzb staging` 会把它放进 staging 根目录）与 `Makefile`（`make help` 查看全部目标：`up` / `down` / `migrate` / `backup` / `restore` / `rollback` / `deploy` 等）。

仓库根 `.gitattributes` 固定 `.sh` / `.sql` / `.yaml` / `.yml` 为 LF、`.bat` 为 CRLF，保证脚本在 WSL2 / Linux 容器中可执行且批处理在 Windows 正常换行；`deploy/.env`、`deploy/.deploy-state`、`deploy/backups/`、`deploy/k8s/secret.yaml` 已在 `.gitignore` 中。

## 构建上下文与装配资源

所有镜像都以装配后的 staging 根目录为构建上下文（`STACK_ROOT`）。`deploy/docker` 与 `deploy/config` 由 `dzb staging/assemble -build-dir <build 仓库>` 复制到 `<staging>/.build-assets/deploy/`，脚本在缺失时也会自动补齐；Dockerfile 以 `.build-assets/deploy/...` 相对路径 `COPY` 配置模板与 `nginx.conf`。

## 常用命令

```bash
cp deploy/.env.example deploy/.env                  # 本地/预发可直接用；生产必须改掉所有默认密钥
bash deploy/scripts/deploy.sh                       # 构建镜像 → 起 postgres/redis → 迁移 → 起应用 → 等健康
bash deploy/scripts/deploy.sh --build-only          # 只构建镜像
bash deploy/scripts/deploy.sh --down                # 停栈（保留数据卷）
bash deploy/scripts/deploy.sh --logs admin-api      # 跟踪日志
bash deploy/scripts/migrate.sh --status             # 查看已应用 / 待执行迁移
bash deploy/scripts/backup.sh                       # 备份库 + uploads 到 deploy/backups
bash deploy/scripts/restore.sh deploy/backups/db-<时间戳>.dump --yes
bash deploy/scripts/healthcheck.sh --wait 120
deploy\dev.bat                                     # Windows 开发：自动装配同级插件 + 重启本机 air 热更新后端
bash deploy/scripts/deploy.sh --prod --tag v1.2.0   # 生产：校验 .env → 拉镜像 → 迁移 → 滚动更新
bash deploy/scripts/rollback.sh                     # 回滚到上一次 --prod 部署的标签
```

未设置 `WORKSPACE_DIR` / `STACK_ROOT` 时脚本自动采用同级 `../system` 检出；Windows 在 WSL2 内运行。`deploy/.env` 的默认值是开发默认值，`deploy.sh --prod` 在 `PG_PASSWORD`、`*_DB_PASSWORD`、`REDIS_PASSWORD`、`ADMIN_AUTH_SECRET`、`CONFIG_MASTER_KEY`、`BOOTSTRAP_ADMIN_PASSWORD` 仍为默认值时拒绝启动，生产覆盖层同时强制 `ALLOW_DEV_SECRETS=false`。

`admin-api` 与 `jobs-runner` 的就绪探针指向 `/api/ready`（数据库 + Redis，jobs-runner 还包含核心迁移账本检查），存活探针为 `/api/health`；nginx 的 `/healthz` 供 admin-web 健康检查使用，`/api/*` 与 `/api/ws` 反代到 `admin-api:5280`（上游按请求解析 Docker 内置 DNS，重建 admin-api 容器不会留下失效 IP）。

## 生产部署（compose.prod.yaml）

- 镜像来自 `REGISTRY`（默认 `hub.cszqq.top/dragz`）：`admin-api:<TAG>`（admin-api 与 jobs-runner 共用）与 `admin-web:<TAG>`，不在服务器上构建。
- PostgreSQL 与 Redis 数据落在 `${DATA_DIR}/pg`、`${DATA_DIR}/redis`（默认 `/data/dragz`），`uploads` 仍是命名卷；除 admin-web 绑定 `0.0.0.0:80` 外，其余端口只绑回环。
- 空库首次启动由 `config/postgres/postgres-init.sql` 建角色；`migrate.sh` 每次都会用 `deploy/.env` 中的密码重设三个角色，并按 `schema_migration` 台账（版本 = 文件名去掉 `.sql`，校验和 = 文件 sha256）增量执行 `server/migrations/*.sql`；已应用文件被改动会直接报错。
- `deploy.sh --prod` 把上一次标签写入 `deploy/.deploy-state`，`rollback.sh` 据此只重建三个应用容器（postgres/redis 不动；迁移只进不退，回滚的是代码不是库）。

## 开发热更新（dev.bat / air 运行在 Windows 本机）

air **必须运行在 Windows 本机**、监听 Windows 源码目录，WorkBuddy / IDE 的保存才能直接触发重编译；把源码放到 WSL 目录再让容器里的 air 监听，编辑器无法感知变更。因此：

- `deploy/dev.bat`（不带参数）：先停止旧的 `admin-api.exe` / `jobs-runner.exe` / 本项目 air 与 Vite 进程；自动发现 `dragzer/` 下除 `system`、`build` 外所有带 `manifest.json` 的同级插件仓库（当前为 `member,notice`），用 `dzb`（缺失时自动构建到 `build/bin/dzb.exe`）执行 `dzb staging -force` + 逐个 `dzb assemble -force` + `dzb settle`，装配到 `build/.dev-staging/<plugins>/`；随后调用 `wsl bash ./dev.sh` 起 WSL Docker 里的 postgres/redis、跑 `migrate.sh`、在 `sys_plugin` 中把插件标记为 enabled（非内置插件默认 `enabled=false`），并把 `config/server/*.yaml` 按 `deploy/.env` 渲染成 `${STACK_ROOT}/server/.dev-local/{admin-api,jobs-runner}.yaml`（DSN 指向 `127.0.0.1:${DB_PORT}` / `127.0.0.1:${REDIS_PORT}`，走 WSL2 localhost 转发）；最后在 Windows 找（或 `go install` 安装 `github.com/air-verse/air@v1.61.7`）并打开三个控制台窗口：两个 air 分别运行 `admin-api` 与 `jobs-runner`，第三个运行前端 Vite（缺 pnpm 时用 corepack 安装 pnpm 12，缺 `node_modules` 时先 `pnpm install --frozen-lockfile`）。
- 修改当前栈的 `server/` 下 `.go` / `.sql` 文件后，Windows 原生 air 约 3–5 秒自动 `go build` 并重启进程；`admin-api` 监听 `127.0.0.1:5280`，`jobs-runner` 监听 `127.0.0.1:8890`，Vite 监听 `127.0.0.1:5279` 并把 `/api` 代理到 5280。两个后端进程都用部署模板里的三个 RLS 角色，与 compose 环境一致。
- **改了原始插件源码怎么生效**：staging 模式下 `dev.bat` 还会启动 `build/bin/devsync.exe`（源码 `build/cmd/devsync`），每 400ms 增量同步原始 `system/server`、`notice/server`、`member/server` 到 `${STACK_ROOT}/server` 与 `${STACK_ROOT}/server/plugins/<id>/`，保存后约 1 秒内触发 air 重建（跳过装配生成或修补的 `go.mod`、`go.sum`、`plugins/all`、`manifest.json` 与后端 locale `internal/pkg/i18n/locale`）；前端资源、manifest 或依赖变更仍需重跑一次不带参数的 `dev.bat` 重新装配（不会丢数据库数据）。`--raw` 则直接使用同级 `../system`（只含内置 `system` 插件，air 直接监听原始 `system/server`）；`--edition full`（读 `editions/<name>.yaml`）或 `--plugins notice,member` 可覆盖插件集。装配时 `admin-api` 的 `RunStartup` 会按 `schema_migration` 台账应用插件迁移、菜单、租户设置与定时任务种子；`dev.bat` 通过 `STACK_ROOT` 环境变量把 POSIX 路径传给 `dev.sh`（不写 `.dev-stack-root` 状态文件）；暂存目录与 `deploy/.dev-enabled-plugins` 均已 gitignore。
- `dev.bat --down` 结束 Vite 与两个 Go 进程，并 `dev.sh --down` 停掉基础设施（保留数据卷）；也可在对应窗口按 Ctrl+C 单独停一个服务，`dev.bat --no-migrate` 启动基础设施时跳过迁移。
- air 配置在 `deploy/dev/air.win.{admin-api,jobs-runner}.toml`，`poll = false` 使用 Windows 原生文件监听，临时产物落在 `${STACK_ROOT}/server/.air-*` 与 `.dev-local/`（均已被 `system/.gitignore` 忽略）。

## Kubernetes（k3s）

`deploy/k8s/` 提供一套面向单节点 k3s 的清单：应用跑在集群里，PostgreSQL / Redis 仍在宿主机（通过无选择器 Service + 手动 Endpoints 暴露），Ingress 直接把 `/api` 路由到 admin-api（不经 nginx）。首次部署、发布与回滚步骤见 `deploy/k8s/README.md`，要点：

- 镜像与 compose 生产一致：`admin-api:<TAG>` 同时用于 admin-api 与 jobs-runner（`command:` 选择二进制），`admin-web:<TAG>` 用于前端；`imagePullSecrets: hub-registry`。
- 环境变量来自 ConfigMap `dragz-app-env` + Secret `dragz-app-secrets`；`secret.yaml` 不入库，`deploy.sh` 也不管理集群，发布前先跑 `migrate.sh --prod`（admin-api 启动时也会按 `schema_migration` 台账补齐核心/插件迁移，jobs-runner 不执行 DDL），再用 `kubectl -n dragz-prod set image` 更新三个 Deployment（jobs-runner 的容器名是 `jobs-runner`，但镜像与 admin-api 同为 `admin-api:<TAG>`）。
- uploads 用 hostPath `/data/dragz/uploads`（`DirectoryOrCreate`，属主需为 uid 1000）；TLS 由 cert-manager + alidns DNS-01 签发，域名/`COOKIE_DOMAIN` 需与 `ingress.yaml`、`configmap.yaml` 保持一致。

部署包（`bundle/pack.sh`）包含 `deploy/`、`.dockerignore`、`server/migrations/` 以及 `dzb` 二进制——不含 `deploy/.env`、`deploy/k8s/secret.yaml`、回滚状态与备份。
