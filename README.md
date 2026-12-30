# dragzer/build

[English](docs/en/README.md) | **中文**

面向 dragzer 仓库家族（`dragzer/system`、`dragzer/notice`、`dragzer/member`、`dragzer/social`）的独立构建、装配与发布工具。它是一个独立的 Go 模块（`github.com/dragzer/build`），从不 import 宿主模块：只通过文件与 system 检出交互（`server/contracts/*.json`、`server/plugins/all/all.go`、`admin/src/router/page-map.tsx` 等）。

## 目录结构

```
cmd/dzb/      CLI：staging / assemble / validate / pack / new-plugin /
                        doctor / version-check / lock / settle / gen-openapi
internal/pluginpkg/     纯文件操作实现与测试
schemas/                system/server/contracts/*.json 的缓存副本
editions.yaml           core / standard / full 插件集声明
website/openapi/        各 edition 的 OpenAPI 基线（同时也是文档站 API 参考）
deploy/                 docker/（Dockerfile.server / Dockerfile.admin / nginx.conf）
                        + compose/（compose.yaml / compose.prod.yaml）
                        + config/（postgres RLS 初始化、server 配置模板）
                        + dev/（Windows 原生 air 配置：后端热更新）
                        + scripts/（deploy / dev / migrate / backup / restore / rollback / healthcheck）
                        + k8s/（k3s 清单：Deployment / Service / Ingress / TLS，见 k8s/README.md）
bundle/                 deploy-bundle.tar.gz 与 BOM/SBOM 脚本
scripts/                第 4 阶段 compose 冒烟测试（生命周期、升级、共享库）
docs/                   中英文文档：docs/zh/ 与 docs/en/（构建、发布、部署、
                        golden SOP、密钥、运维手册）
website/                官方文档站 Docusaurus 3 外壳（正文与截图来自同级 ../system 检出）
.github/workflows/      plugin-ci.yml（可复用）、integration.yml、release.yml、docs.yml（Pages）
```

## 快速开始

```bash
# 从 system 检出构建干净的 staging 目录树
dzb staging -system ../system -workspace /tmp/staging -force

# 从本地目录装配插件（测试模式保留 *_test.go）
dzb assemble -workspace /tmp/staging -dir ../notice -include-tests -force

# 从固定到 commit SHA 的 GitHub 仓库装配
dzb assemble -workspace /tmp/staging -repo dragzer/notice -ref <sha> -force

# 按目标 system 契约预检独立插件仓库
dzb validate -dir ../member -system ../system

# 检查契约、edition/lock 完整性与依赖关系
dzb doctor -system ../system -edition full -lock release.lock.json

# 将引用解析为 commit SHA 并写入 release.lock.json（独立预解析）
dzb lock -edition full -system-dir ../system -out release.lock.json -update

# 规范化已装配工作区的 go.mod/go.sum/pnpm-lock.yaml（发布 CI 也会执行）
dzb settle -workspace /tmp/staging

# 将生成的 OpenAPI 与 website/openapi 下的基线比对
dzb gen-openapi -workspace /tmp/staging -edition full -golden-dir website/openapi
```

## 关键契约

- **Manifest**：插件仓根目录的 `manifest.json`，按目标 system 的 `server/contracts/plugin-manifest.schema.json` 与 `engine.json` 校验（绝不按 CLI 常量校验），拒绝未知字段；名称与说明必须中英文齐全（`name`/`nameEn`、`description`/`descriptionEn`），`dzb assemble` 会写入宿主后端 locale 的 `plugin.<id>.name` / `plugin.<id>.desc`。
- **前端布局**：`admin/pages/...`、`admin/shared/...`、`admin/locales/{zh,en}.json`、`admin/page-map.json`（旧单目标）或 `admin/` 下的同名路径；`admin/shared` 会复制到 `admin/src/plugins/<id>/shared/`。
- **Staging 清单**：每次装配都会写入/更新 `<staging>/.dragz-assemble-manifest.json`，记录各插件写入的文件。
- **Docker 上下文**：每个业务镜像都以装配后的 staging 根目录为构建上下文；Dockerfile 在 `deploy/docker/`，配置模板与 `nginx.conf` 由 `dzb staging/assemble -build-dir` 复制到 `<staging>/.build-assets/deploy/`，根 `.dockerignore` 复制为 `<staging>/.dockerignore`。
- **部署入口**：`deploy/scripts/*.sh` 与根 `Makefile`（`make help`）：`make up` 构建并启动全栈，`make migrate` / `backup` / `restore` / `rollback`，`make deploy TAG=v1.2.0` 走 `compose.prod.yaml` 拉镜像仓库预构建镜像上线。开发热更新用 `build/bin/dev-gui.exe`（源码 `deploy/dev-gui/`，`bash deploy/dev-gui/build.sh` 构建）：默认自动发现同级所有带 `manifest.json` 的插件仓库，重新装配 staging、启动 devsync 实时同步原始 `system`/`notice`/`member` 的 server 源码改动，并在 GUI 内启动与展示 Windows 本机 air 与 Vite 日志，WSL Docker 只起 postgres/redis；支持「仅系统 (Raw)」、手动勾选插件与 `editions.yaml` 版本模式，「停止」会一并停止基础设施；基础设施编排（WSL Docker、迁移、插件启用与 host 配置渲染）已内联在 `deploy/dev-gui/src/infra.rs`，也支持 `build/bin/dev-gui.exe --infra-up` / `--infra-down` 无界面调用；k3s 部署见 `deploy/k8s/` 与其中的 `README.md`。
- **锁文件**：`release.lock.json` 仅由 `dzb lock` 生成（引用解析为完整 commit SHA，并记录合并后的 go.mod/go.sum/pnpm-lock.yaml 哈希）。构建时校验哈希，从不改写锁文件。

构建、发布、部署、golden SOP 与密钥管理详见 [docs/zh/docs/](docs/zh/docs/)（英文见 [docs/en/docs/](docs/en/docs/)）。
