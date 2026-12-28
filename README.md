# dragzer/build

[English](docs/en/README.md) | **中文**

面向 dragzer 仓库家族（`dragzer/system`、`dragzer/notice`、`dragzer/member`）的独立构建、装配与发布工具。它是一个独立的 Go 模块（`github.com/dragzer/build`），从不 import 宿主模块：只通过文件与 system 检出交互（`server/contracts/*.json`、`server/plugins/all/all.go`、`admin/src/router/page-map.tsx` 等）。

## 目录结构

```
cmd/dzb/      CLI：staging / assemble / validate / pack / new-plugin /
                        doctor / version-check / lock / settle / gen-openapi
internal/pluginpkg/     纯文件操作实现与测试
schemas/                system/server/contracts/*.json 的缓存副本
editions/               core.yaml / standard.yaml / full.yaml 插件集
golden/openapi/         各 edition 的 OpenAPI golden 文件
targets/                server/admin-api、server/jobs-runner、admin-web、
                        postgres 的 Dockerfile 与 build.sh（及未来应用目标）
deploy/                 lib/（公共脚本）+ local/（compose / 生命周期 / dev 入口）+ prod/（compose / config / k3s / scripts）+ db/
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
dzb doctor -system ../system -edition editions/full.yaml -lock release.lock.json

# 将引用解析为 commit SHA 并写入 release.lock.json（独立预解析）
dzb lock -edition editions/full.yaml -system-dir ../system -out release.lock.json -update

# 规范化已装配工作区的 go.mod/go.sum/pnpm-lock.yaml（发布 CI 也会执行）
dzb settle -workspace /tmp/staging

# 将生成的 OpenAPI 与 golden 文件比对
dzb gen-openapi -workspace /tmp/staging -edition full -golden-dir golden/openapi
```

## 关键契约

- **Manifest**：插件仓根目录的 `manifest.json`，按目标 system 的 `server/contracts/plugin-manifest.schema.json` 与 `engine.json` 校验（绝不按 CLI 常量校验），拒绝未知字段。
- **前端布局**：`admin/pages/...`、`admin/shared/...`、`admin/locales/{zh,en}.json`、`admin/page-map.json`（旧单目标）或 `admin/` 下的同名路径；`admin/shared` 会复制到 `admin/src/plugins/<id>/shared/`。
- **Staging 清单**：每次装配都会写入/更新 `<staging>/.dragz-assemble-manifest.json`，记录各插件写入的文件。
- **Docker 上下文**：每个业务镜像都以装配后的 staging 根目录为构建上下文；Dockerfile 位于 `targets/`，非源码资源复制到 `<staging>/.build-assets/<target>/`。
- **锁文件**：`release.lock.json` 仅由 `dzb lock` 生成（引用解析为完整 commit SHA，并记录合并后的 go.mod/go.sum/pnpm-lock.yaml 哈希）。构建时校验哈希，从不改写锁文件。

构建、发布、部署、golden SOP 与密钥管理详见 [docs/zh/docs/](docs/zh/docs/)（英文见 [docs/en/docs/](docs/en/docs/)）。
