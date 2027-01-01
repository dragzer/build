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
  .env.example                  环境变量样例（复制为 deploy/.env）
```

仓库根还有 `.dockerignore`（构建上下文忽略规则，`dzb staging` 会把它放进 staging 根目录）与 `Makefile`（`make help` 查看全部目标：`up` / `down` / `migrate` / `backup` / `restore` / `rollback` / `deploy` 等）。

仓库根 `.gitattributes` 固定 `.sh` / `.sql` / `.yaml` / `.yml` 为 LF，保证脚本在 WSL2 / Linux 容器中可执行；`deploy/.env`、`deploy/.deploy-state`、`deploy/backups/`、`deploy/k8s/secret.yaml` 与 `bin/`、`/.dev/`（dev 运行时状态）已在 `.gitignore` 中。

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
go build -o bin/dzb ./cmd/dzb                      # 构建 dzb（打包/契约入口）
go build -o bin/dev ./cmd/dev                      # 构建 dev（本地开发编排入口，含 internal/dev）
dev up                                       # 只启动服务（不管 infra；postgres 未起先跑 up infra）；up all 连迁移与渲染一起跑
dev status [--json]                          # 基础设施与服务状态
dev down                                     # 停全部服务（infra 保持运行；down all 连 infra）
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

## 开发热更新（dev）

开发入口是 `dev`（独立 CLI，构建自 `cmd/dev`，运行时在 `internal/dev/`；air 的重建仍走 `dzb devbuild`），一套实现覆盖 Windows / WSL / macOS：

- **local**：一切跑在当前宿主机——postgres/redis 用 Docker（Linux/WSL 用 docker engine；Windows 自动选择 Docker Desktop 命名管道或 WSL 内引擎，见下文），Go 服务由 air 热重载（`.go`/`.sql` 改动 3–5 秒重编译重启），Vite 提供 admin 热更新；`admin-api` 5280、`jobs-runner` 5890、Vite 5279 并把 `/api` 代理到 5280。

常用命令（完整说明见 system 文档 `docs/deploy/local-dev.md` 的“`dev` 命令参考”）：

```bash
dev                           # 交互面板（TTY 下进入 TUI：↑↓ 选择 · s 启动 · x 停止 · r 重启 · o 打开前端 · enter 刷新 · q 退出）
dev help                      # 输出全部子命令简版用法

# 启动 / 停止
dev up                        # 默认启动全部服务（admin-api/jobs-runner/admin-web；不碰 infra，postgres 未起或配置未渲染会报错并提示 up infra）
dev up all                    # infra + 迁移 + 启用插件 + 渲染配置 + 全部服务（--plugin a,b / --no-migrate / --foreground）
dev up infra                  # 只起 postgres/redis + 迁移（不起服务）
dev up pg                     # 只确保 postgres（up redis 同理）
dev up admin-api              # 只起单个服务（admin-api / jobs-runner / admin-web）
dev down                      # 默认只停全部服务（infra 保持运行）
dev down all                  # 服务 + infra 一起停（数据卷保留）
dev down infra                # 先停服务再停 infra，并清理 system/server/.dev-local/ 渲染配置
dev down pg                   # 只停 postgres（redis 同理）/ down admin-api 只停单个服务

# 状态与日志
dev status [--json]           # postgres/redis 与服务状态、端口、PID、插件列表；--json 输出机器可读结果
dev logs [targets...] [-f]    # 查看日志（默认 admin-api jobs-runner admin-web，可加 pg/postgres/redis）；-f/--follow 跟踪，--tail N 取最后 N 行

# 数据与基础设施
dev pg restart                # 单独重启 postgres；pg|redis 均支持 install|init|start|restart|stop|status
dev pg migrate [--status]     # 执行迁移 / --status 只查看已应用与待执行迁移
dev pg backup [--out FILE]    # 备份 pg 到 build/.dev/backups/pg/（默认按时间戳命名）
dev pg import FILE [--yes]    # 用备份覆盖当前数据库；破坏性操作非交互环境需 --yes
dev pg reset --yes            # 删除并重建数据库后重跑全量迁移
dev redis backup|import|reset # redis 数据操作（backup 默认写 build/.dev/backups/pg/redis-<时间戳>.rdb）
dev docker [host|wsl|auto] [-probe]  # 查看/持久化 docker 后端；-probe 强制重新探测
```

- **插件装配（zero-copy）**：devgen 生成阶段把 `system` 与选中的插件（默认全部已发现插件，可用 `--plugin a,b` 指定且不持久化）生成到 `.dev/state/.gen/<16位hex>/`（规范化插件列表的 FNV-1a 哈希）；air 的重建通过 `dzb devbuild` 完成，每次重建前自动刷新生成树。host 配置渲染为 `system/server/.dev-local/{admin-api,jobs-runner}.yaml`（DSN 指向 `127.0.0.1:${DB_PORT}` / `127.0.0.1:${REDIS_PORT}`）；Vite 经 `DEV_VITE_PLUGIN`/`DEV_VITE_CONFIG` 读取生成的 page-map/registry/locales 与插件页面目录。
- **迁移**：与生产 `migrate.sh` 同一台账（`schema_migration`，checksum = 文件 sha256），已应用文件被改动会报漂移；`dev pg reset --yes` 重建库并全量迁移。
- **数据管理**：`pg backup/import/reset`、`redis backup/import/reset`（破坏性操作需 `--yes`，备份落在 `.dev/backups/pg/`）。
- **前提**：docker 可用；`go`、`air`（`go install github.com/air-verse/air@v1.61.7`）、`node`/`pnpm` 在 PATH 中；缺失时启动报错并给出一行安装提示（不做自动安装）。
- **停止**：`dev down` 默认只停服务，infra 保持运行；`down all` / `down infra` 连基础设施一起停（数据卷保留）；TUI 退出不会停服务。

### Windows：docker 后端自动选择

Windows 上 pg/redis 始终是容器，dev 只需选中一个 docker daemon，两个服务（含数据卷）落在同一处：

- **探测顺序**：`DZB_DOCKER_BACKEND` 环境变量 → `.dev/app.conf` 的 `docker_backend` 覆盖（`dev docker host|wsl` 持久化）→ 环境里的 `DOCKER_HOST`（原样使用）→ `host` 后端：自动探测 Docker Desktop 命名管道 → WSL 中继 `tcp://127.0.0.1:2375` → `wsl` 后端：WSL 内 docker CLI（经 `wsl.exe` 执行 docker/compose，无需 Windows docker CLI 在 PATH）。
- **自动探测结果**缓存进 `app.conf`（`docker_backend_detected`），下次先探已知可用端点，失败再走全量探测。
- **覆盖开关**：`dev docker host|wsl|auto`（持久化进 `app.conf`）或 `DZB_DOCKER_BACKEND=host|wsl` 环境变量；`dev docker [-probe]` 查看当前后端与端点（`-probe` 强制重新探测并刷新缓存）；`dev status` 显示后端类型。
- **路径翻译**：`wsl` 后端与 `host` 后端的 relay 端点自动把 bind-mount 源路径经 wslpath 映射为 `/mnt/c/...`；其余 `host` 端点（Docker Desktop）直传 Windows 路径。
- **切换后端**：镜像与数据卷不跨 daemon 共享。先 `dev pg backup` / `redis backup`，切换后用 `import` 迁移数据。

## Kubernetes（k3s）

`deploy/k8s/` 提供一套面向单节点 k3s 的清单：应用跑在集群里，PostgreSQL / Redis 仍在宿主机（通过无选择器 Service + 手动 Endpoints 暴露），Ingress 直接把 `/api` 路由到 admin-api（不经 nginx）。首次部署、发布与回滚步骤见 `deploy/k8s/README.md`，要点：

- 镜像与 compose 生产一致：`admin-api:<TAG>` 同时用于 admin-api 与 jobs-runner（`command:` 选择二进制），`admin-web:<TAG>` 用于前端；`imagePullSecrets: hub-registry`。
- 环境变量来自 ConfigMap `dragz-app-env` + Secret `dragz-app-secrets`；`secret.yaml` 不入库，`deploy.sh` 也不管理集群，发布前先跑 `migrate.sh --prod`（admin-api 启动时也会按 `schema_migration` 台账补齐核心/插件迁移，jobs-runner 不执行 DDL），再用 `kubectl -n dragz-prod set image` 更新三个 Deployment（jobs-runner 的容器名是 `jobs-runner`，但镜像与 admin-api 同为 `admin-api:<TAG>`）。
- uploads 用 hostPath `/data/dragz/uploads`（`DirectoryOrCreate`，属主需为 uid 1000）；TLS 由 cert-manager + alidns DNS-01 签发，域名/`COOKIE_DOMAIN` 需与 `ingress.yaml`、`configmap.yaml` 保持一致。

部署包（`bundle/pack.sh`）包含 `deploy/`、`.dockerignore`、`server/migrations/` 以及 `dzb` 二进制——不含 `deploy/.env`、`deploy/k8s/secret.yaml`、回滚状态与备份。
