# Kubernetes（k3s）清单

集群里只跑三个应用：`admin-api`、`jobs-runner`、`admin-web`；PostgreSQL 与 Redis 留在宿主机
（compose 栈），通过 `external-db.yaml.tpl` 里的 selector-less Service + Endpoints 访问，集群重建不动数据。

镜像由 `deploy/scripts/deploy.sh --prod`（或 release.yml）推送到 `${REGISTRY}`：
`admin-api:<TAG>`（admin-api 与 jobs-runner 共用）与 `admin-web:<TAG>`。
配置模板已烘焙在镜像的 `/app/etc/`，所有 `${VAR}` 由 `ConfigMap dragz-app-env` + `Secret dragz-app-secrets` 提供。

## 清单

| 文件 | 内容 |
|---|---|
| `namespace.yaml` | 命名空间 `dragz-prod` |
| `external-db.yaml.tpl` | 宿主机 postgres / redis 的 Service + Endpoints（`__NODE_IP__` 占位） |
| `configmap.yaml` | 非敏感环境变量（`ALLOW_DEV_SECRETS=false`、`COOKIE_*`、`REDIS_ADDR` 等） |
| `secret.example.yaml` | 复制为 `secret.yaml`（已 gitignore）并替换 `CHANGE_ME` |
| `admin-api.yaml` | Deployment（单副本、Recreate）+ Service 5280 |
| `jobs-runner.yaml` | Deployment（2 副本、滚动更新、优雅停机 330s，就绪探针校验迁移台账）+ Service 8890 |
| `admin-web.yaml` | Deployment + Service 80（只托管 SPA 与 `/healthz`） |
| `tls.yaml` | cert-manager `ClusterIssuer letsencrypt-prod` + `Certificate dragz-tls` |
| `ingress.yaml` | Traefik：`/` → admin-web，`/api` → admin-api |

## 首次部署

```bash
# 1. 宿主机起 postgres + redis（不要起应用容器，避免和集群里的重复）
bash deploy/scripts/deploy.sh --prod --down
docker compose -p dragz --env-file deploy/.env \
  -f deploy/compose/compose.yaml -f deploy/compose/compose.prod.yaml up -d postgres redis
bash deploy/scripts/migrate.sh --prod      # 建角色、重设密码、跑迁移

# 2. 集群基础资源
kubectl apply -f deploy/k8s/namespace.yaml
sed "s/__NODE_IP__/$(hostname -I | awk '{print $1}')/" deploy/k8s/external-db.yaml.tpl | kubectl apply -f -
kubectl apply -f deploy/k8s/configmap.yaml

# 3. 密钥：填好后 apply（secret.yaml 不入库）
cp deploy/k8s/secret.example.yaml deploy/k8s/secret.yaml   # 替换所有 CHANGE_ME
kubectl apply -f deploy/k8s/secret.yaml

# 4. 镜像拉取凭据（私有仓库）
kubectl -n dragz-prod create secret docker-registry hub-registry \
  --docker-server=hub.cszqq.top --docker-username=<user> --docker-password=<pass>

# 5. 应用与入口
mkdir -p /data/dragz/uploads && chown 1000:1000 /data/dragz/uploads   # 容器内 uid 1000 写 uploads
kubectl apply -f deploy/k8s/admin-api.yaml -f deploy/k8s/jobs-runner.yaml -f deploy/k8s/admin-web.yaml
kubectl apply -f deploy/k8s/tls.yaml          # 需已装 cert-manager + alidns webhook
kubectl apply -f deploy/k8s/ingress.yaml

kubectl -n dragz-prod rollout status deploy/admin-api --timeout=240s
kubectl -n dragz-prod rollout status deploy/jobs-runner --timeout=240s
kubectl -n dragz-prod rollout status deploy/admin-web --timeout=240s
```

## 发布新版本 / 回滚

```bash
TAG=v1.2.0
# 先迁移（设置/重设角色密码并提前补齐迁移；admin-api 启动时也会按台账补齐）
bash deploy/scripts/migrate.sh --prod
kubectl -n dragz-prod set image deploy/admin-api admin-api=hub.cszqq.top/dragz/admin-api:$TAG
kubectl -n dragz-prod set image deploy/jobs-runner jobs-runner=hub.cszqq.top/dragz/admin-api:$TAG
kubectl -n dragz-prod set image deploy/admin-web admin-web=hub.cszqq.top/dragz/admin-web:$TAG
kubectl -n dragz-prod rollout status deploy/admin-api --timeout=240s
kubectl -n dragz-prod rollout status deploy/jobs-runner --timeout=240s

kubectl -n dragz-prod rollout undo deploy/admin-api    # 回滚到上一个 ReplicaSet（只回代码，不回库）
```

注意：迁移只进不退，由 `migrate.sh` 以 `dragz_migrate` 身份按 `schema_migration` 台账（已应用文件被改动会报错）
在发布前执行，`admin-api` 启动时也会按同一台账补齐核心/插件迁移；`jobs-runner` 不执行 DDL，它的 `/api/ready`
会检查二进制内嵌的核心迁移是否都已记录，未迁移则保持 not_ready。因此 `admin-api` 保持单副本 + Recreate
（不会有两个 Pod 同时执行迁移，滚动期间旧 Pod 先退出再起新 Pod），`jobs-runner` 可以多副本滚动。

## 说明

- 集群里 `/api` 由 Ingress 直接转给 `admin-api` Service，不经过 `admin-web`；`admin-web` 镜像里的
  `nginx.conf` 反代上游按 Docker 内置 DNS（`127.0.0.11`）解析，只用于 compose 栈。
- `configmap.yaml` 里的 `COOKIE_DOMAIN` 与 `ingress.yaml` 的域名（`diy.cszqq.top`）换成自己的域名时，
  `tls.yaml` 的 `dnsNames` / `commonName` 也要一起改。
- 宿主机 `deploy/.env` 中 `APP_DB_PASSWORD` / `MIGRATE_DB_PASSWORD` / `PLATFORM_DB_PASSWORD` / `REDIS_PASSWORD`
  要与 `secret.yaml` 里的 DSN / 密码保持一致。
