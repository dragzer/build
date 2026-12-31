# 插件仓库契约（摘要）

[English](../../en/docs/contracts.md) | **中文**

```
plugin-repo/
├─ manifest.json            # manifestSchemaVersion, id, name/nameEn, description/descriptionEn,
│                           # version, dependsOn, engineRange, components, frontends, goRequires, npmDependencies
├─ server/                 # package <id>；不得含 go.mod/go.sum/package.json/lockfile
│  ├─ plugin.go             # Meta.Version 必须等于 manifest.version
│  ├─ queries/ sqlc/ sqlc.yaml core-schema.sql   # 插件自有 sqlc（可选）
│  └─ migrations/NNN_*.sql
├─ admin/
│  ├─ pages/...             # 管理后台页面（或 admin/pages/...）
│  ├─ shared/...            # 复制到 shell 的 src/plugins/<id>/shared/
│  ├─ locales/{zh,en}.json  # pages.<id>* 片段
│  └─ page-map.json
├─ deploy/run.sh            # 本地工作区装配 + 部署包
└─ .github/workflows/ci.yml # 调用 dragzer/build/.github/workflows/plugin-ci.yml@<sha>
```

由 `dzb validate` 强制执行的规则：

- manifest 为严格 JSON（拒绝未知字段）+ schema 版本 + 引擎范围与目标 system 的 `engine.json` 匹配；
- 插件名称与说明必须中英文齐全：`name`/`description` 为中文，`nameEn`/`descriptionEn` 为英文，四项均不能为空；`dzb assemble` 会把它们写入宿主后端 locale 的 `plugin.<id>.name` / `plugin.<id>.desc`，插件中心按当前语言显示；
- 当 `components` 与 `frontends.admin.components` 同时存在时，两者必须一致；
- 至少一个声明的目标包含 components；目标路径不得越界（`..`、反斜杠、盘符，非 admin 目标不得使用绝对路径）；
- 后端 import 必须位于 `engine.json` 的 `allowedImportPrefixes` 范围内；第三方 Go import 必须在 `goRequires` 中声明；
- 插件树中任何位置都不得出现嵌套的模块/工程文件（`go.mod`、`go.sum`、`go.work`、`package.json`、lockfile）；
- 符号链接不得越出插件目录；每个声明的 component 都必须存在对应的 admin 页面；`Meta.Version` 必须与 `manifest.version` 一致。

依赖解析：`dependsOn` 只列出插件 ID（绝不写 `jobs`）；发布构建要求每个依赖都在锁文件中锁定到提交 SHA。

## 仓库地址（多组织 / 多站点）

`dzb` 版本清单（`-edition-file` 指定的 YAML）中的 `repo`、`release.lock.json` 的 `repo`、`manifest.json` 的 `dependsOnRepos` 与 `dzb assemble -repo` 均可指向不同组织或不同 Git 托管网站，支持以下写法：

| 写法 | 示例 |
| --- | --- |
| GitHub `owner/repo` 简写 | `dragzer/notice` |
| 完整 HTTPS URL | `https://github.com/acme/notice`、`https://gitlab.com/acme/notice`、`https://gitee.com/acme/notice` |
| 省略协议的 host/owner/repo | `gitlab.com/acme/notice`、`git.example.com/acme/notice` |
| SSH remote | `git@gitlab.com:acme/notice.git` |
| 嵌套群组（非 GitHub） | `https://gitlab.com/acme/plugins/notice/-/tree/v1.0.0` |
| 带 ref（分支/标签/提交） | `https://gitlab.com/acme/notice/-/tree/v1.0.0`、`https://github.com/acme/notice/releases/tag/v1.0.0`、`acme/notice@v1.0.0` |
| 子目录（monorepo） | `https://gitlab.com/acme/notice#plugins/notice` |

归档下载按主机自动选择：GitHub 使用 `/archive/<ref>.zip`（带 token 时改为 API `/zipball/<ref>`），GitLab 使用 `/api/v4/projects/<path>/repository/archive.zip?sha=<ref>`，Gitee（`https://gitee.com/acme/notice/repository/archive/<ref>.zip`）与 Gitea / Forgejo / Codeberg（`/archive/<ref>.zip`）使用各自的原生归档地址；其它自建 Git 服务，以及需要 token 的 Gitee 仓库，使用 `git` 浅拉取指定 ref（分支、标签或提交 SHA）后打包，因此运行 `dzb` 的机器需要安装 `git`。私有仓库通过 `-token` 或环境变量 `DZB_TOKEN`（兼容 `GITHUB_TOKEN`、`GH_TOKEN`）认证；不要再在 URL 中内嵌用户名密码。CI 中可通过 `vars.DRAGZ_SYSTEM_REPO` / `vars.DRAGZ_BUILD_REPO`、`secrets.DZB_TOKEN` 以及 `plugin-ci.yml` 的 `system_repo` / `build_repo` / `build_release_base` 输入切换仓库地址与 CLI 下载源。
