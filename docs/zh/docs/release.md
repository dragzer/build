# 发布流程

[English](../../en/docs/release.md) | **中文**

1. 确定目标版本（如 `full`）的插件与 ref：仓库不再附带 `editions.yaml`，`dzb lock` 默认从现有 `release.lock.json` 继承插件集（可用 `-plugin-dir` / `-plugin-ref` 覆盖单个插件的 ref），也可显式传入 `-edition-file <manifest>` 或 `-edition <manifest.yaml>` 指定清单。
2. 运行 `dzb lock -edition <edition> -system-dir <system> -out release.lock.json -update`，并将 `release.lock.json` 随 tag 一起提交。
3. 提交 `release.lock.json` 并推送 `v*` tag。Release 工作流也可以针对已推送的 `v*` tag 手动触发（`tag`、`edition`、`lock` 输入）；检出、版本与 GitHub Release 都使用该 tag，而不是触发 dispatch 时所在的分支。
4. `release.yml`：
   - 校验锁文件中每个 ref 都是完整的提交 SHA 且与发行版匹配；
   - 在锁定提交上 stage `system`，装配锁定的插件，运行 `dzb settle`，校验依赖哈希，执行测试与发行版 OpenAPI golden 检查；
   - 从同一份 staging 树构建 `admin-api`/`jobs-runner`，构建镜像并记录镜像引用/摘要（`dist/artifacts/images.json`），构建管理后台 SPA。仅当仓库密钥 `REGISTRY_USERNAME` / `REGISTRY_PASSWORD` 已配置时才会推送镜像（可选变量 `REGISTRY_SERVER` 覆盖 `hub.cszqq.top`）；否则打印警告并保留本地构建的镜像 ID，保证 BOM 真实；
   - 运行 `bundle/pack.sh`（linux/amd64、linux/arm64、windows/amd64、darwin/arm64 的 CLI 二进制 + `deploy-bundle.tar.gz` + `SHA256SUMS`）；
   - 从已校验通过的 `website/openapi/<edition>.json` 与 `website/openapi/core.json` 复制发布产物 `openapi-<edition>.json` 与 `openapi-core.json`；
   - 运行 `bundle/release.sh` 生成 `release.json`（BOM，包含插件 ref、依赖哈希与镜像列表）、`sbom.spdx.json` 和 `release-SHA256SUMS`（覆盖 BOM、SBOM 与 OpenAPI 文件），然后发布 GitHub Release。发布包特意携带两个校验文件：`SHA256SUMS` 覆盖 CLI 二进制与 `deploy-bundle.tar.gz`（由 `plugin-ci.yml` 下载），`release-SHA256SUMS` 覆盖 BOM/SBOM/OpenAPI 产物。

打完发布 tag 后，将插件仓库的可复用工作流升级到新 tag（`uses: dragzer/build/.github/workflows/plugin-ci.yml@vX.Y.Z` 以及 `build_version: vX.Y.Z`），并更新其 `deploy/run.sh` 中默认的 `DRAGZ_BUILD_REF`。下一次 `Integration` 的 `Upgrade` 任务会使用上一个发布 tag 的 `release.lock.json`（`workflow_dispatch` 输入 `previous_release`，默认 `v0.2.0`）来验证数据库原地升级。

锁文件是构建的**输入**：发布构建绝不改写它。OpenAPI 基线仅通过经过评审的拉取请求更新（见 `docs/golden-sop.md`）。
