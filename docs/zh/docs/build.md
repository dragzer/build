# 构建发行版

[English](../../en/docs/build.md) | **中文**

1. **准备（stage）** 一份干净的 system 源码树（切勿直接在开发检出目录上装配）：

   ```bash
   dzb staging -system ../system -ref <system-sha> -workspace /tmp/staging -force
   ```

2. **按发行版顺序装配** 插件。测试任务传入 `-include-tests`；生产/发布装配不传该参数。

   ```bash
   dzb assemble -workspace /tmp/staging -repo dragzer/notice -ref <sha> -force
   dzb assemble -workspace /tmp/staging -dir ../member -include-tests -force
   ```

   每次构建都使用全新的 staging 目录，可避免上一次 `-force` 运行后残留的已删除页面或语言键形成孤儿文件。

   `-repo` 支持跨组织与跨 Git 站点的完整 URL（例如 `https://gitlab.com/acme/notice@v1.0.0`）；GitHub / GitLab / Gitee（公开）/ Gitea / Codeberg 走原生归档下载，其它自建 Git 服务使用本地 `git` 浅拉取，私有仓库可通过 `-token` 或 `DZB_TOKEN` 认证。详见 [插件仓库契约](contracts.md)。

3. 在 `staging/server` 中**运行系统检查**：

   ```bash
   bash scripts/check-imports.sh
   bash scripts/check-migrations.sh
   bash scripts/check_fail_i18n.sh
   go build ./... && go vet ./... && go test -race ./...
   ```

4. **前端**：`cd staging/admin && pnpm install --frozen-lockfile`，然后执行 `pnpm run typecheck`、测试与 `pnpm build`。

5. **OpenAPI**：`dzb gen-openapi -workspace /tmp/staging -edition <name> -golden-dir website/openapi`。切勿将装配后的源码树与 `system/api/openapi/openapi.json` 比较。

6. **二进制 / 镜像**：`deploy/docker/Dockerfile.server` 从同一份 staging 树一次构建 `admin-api` 与 `jobs-runner`（两者共用一个镜像，由 compose 的 `command:` 选择），`deploy/docker/Dockerfile.admin` 在镜像内构建 SPA 并连同 `nginx.conf` 打成 nginx 镜像；手工构建等价于 `bash deploy/scripts/deploy.sh --build-only`（`docker build -f deploy/docker/<Dockerfile> "$WORKSPACE_DIR"`）。

## 依赖

`dzb lock` 是唯一会写入 `release.lock.json` 的命令：它在锁定的 ref 上装配，运行 `go get`，再通过与 `dzb settle -workspace <staging>` 相同的 `SettleDeps` 路径稳定 staging 树（`go mod tidy` + `pnpm install --lockfile-only`），并记录生成的 `go.mod`/`go.sum`/`pnpm-lock.yaml` 的 SHA-256 哈希。

发布构建绝不改写锁文件。它们按锁定的 ref 装配，执行一次 `dzb settle -workspace <staging>`，然后用 `dzb doctor -lock release.lock.json -workspace <staging>` 对任何漂移报错。
