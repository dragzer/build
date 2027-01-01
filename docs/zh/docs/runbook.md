# 跨仓库运维手册

[English](../../en/docs/runbook.md) | **中文**

## 必需的 CI 检查（`main` 分支保护）

为每个仓库配置以下必需的状态检查：

| 仓库 | 必需检查 |
| --- | --- |
| `dragzer/system` | `Backend (Go)`、`Tenant isolation (real PostgreSQL)`、`Frontend (admin)`、`Docs (Docusaurus)` |
| `dragzer/build` | `Edition core`、`Edition standard`、`Edition full`、`Lifecycle (full -> core -> full, plugin RLS)`、`Upgrade (previous release DB -> current)` |
| `dragzer/notice` / `dragzer/member` / `dragzer/social` | `Plugin <id> (reusable workflow)` |

保护 `main` 禁止强制推送，并要求先提交拉取请求再合并。只有在完整的 `Integration` 矩阵全绿之后，才从 `main` 推送发布 tag（`v*`）。

## 跨仓变更顺序

1. 代码 PR 中的契约/API 变更，以及对应的发行版 golden PR（见 `docs/golden-sop.md`）；若需要拆分，先合并 golden。
2. 当 `system` PR 触及插件契约时，合并前先以 `system_ref=<PR head SHA>` 触发 `Integration`。
3. 当插件 PR 触及路由或 `page-map.json` 时，以 `plugin_ref=<id>=<PR head SHA>` 触发 `Integration` 作为非阻塞预览。
4. 合并后，等待 `system` CI + 插件 CI（针对 `system@main`）+ build `Integration`（core、standard、full、lifecycle、upgrade）全部通过。

## 发布检查清单

1. 如有需要，更新插件 ref 并执行（插件集默认从现有 `release.lock.json` 继承，也可显式传 `-edition-file <manifest>`）：
   ```bash
   dzb lock -edition full -system-dir ../system \
     -plugin-dir notice=../notice -plugin-dir member=../member \
     -out release.lock.json -update
   ```
2. 在 `main` 上提交锁文件（及 golden 更新）；等待 `Integration` 全绿。
3. 打 tag 并推送 `vX.Y.Z`：
   ```bash
   git tag vX.Y.Z && git push origin vX.Y.Z
   ```
4. 观察 `Release` 工作流。确认 GitHub Release 包含：
   `deploy-bundle.tar.gz` + `SHA256SUMS` + CLI 二进制，
   `release.json` + `sbom.spdx.json` + `release-SHA256SUMS`，
   `openapi-<edition>.json` + `openapi-core.json`。
   若需要将镜像推送到镜像仓库，请在打 tag 前配置 `REGISTRY_USERNAME` / `REGISTRY_PASSWORD`；否则 BOM 会记录本地镜像 ID 及 `pushed: false`。
5. 将插件仓库升级到新 tag：
   - `.github/workflows/ci.yml`：`uses: dragzer/build/.github/workflows/plugin-ci.yml@vX.Y.Z`，`build_version: vX.Y.Z`；
   - `deploy/run.sh` + `deploy/README.md`：默认 `DRAGZ_BUILD_REF: vX.Y.Z`。
6. 若发行版基线有变更，确认 `website/openapi/{core,standard,full}.json` 已在基线 PR 中更新；文档站构建会自动同步这些文件，无需额外的文档 PR。
7. 当新版本成为升级基线后，更新 `Integration` 中的 `previous_release` 默认值（或在 dispatch 时显式传入）。当前默认值为 `v0.2.0`；需要验证更早版本时通过 `workflow_dispatch` 显式传入 `previous_release`（对应 tag 需存在）。

## 第 4 阶段冒烟覆盖

`Integration` 在每次 push/PR/dispatch 上运行：

- 各发行版的后端/前端测试、OpenAPI golden 检查、真实 PostgreSQL RLS 脚本（`server/scripts/verify-rls.sh`）、镜像构建与 compose 冒烟（`/api/ready`）；
- `Lifecycle`：在同一个数据库卷上执行 `full -> core -> full`，验证 `core` 中隐藏插件菜单/路由/插件残留、授权与菜单、任务行及插件表数据得以保留，且 member 插件的租户表对 `dragz_app` 强制 FORCE RLS；
- `Upgrade`：启动上一版本的完整栈，启用插件并写入种子数据，然后针对同一数据库替换为新版完整发行版二进制。

历史转发包装脚本（`assemble-plugin`、`pack-plugin`、`new-plugin`、旧的 `deploy/scripts/verify-rls.sh`）已从 `dragzer/system` 移除；插件仓库也不再引用它们。
