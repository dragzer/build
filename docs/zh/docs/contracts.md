# 插件仓库契约（摘要）

[English](../../en/docs/contracts.md) | **中文**

```
plugin-repo/
├─ manifest.json            # manifestSchemaVersion, id, name, version, dependsOn,
│                           # engineRange, components, frontends, goRequires, npmDependencies
├─ backend/                 # package <id>；不得含 go.mod/go.sum/package.json/lockfile
│  ├─ plugin.go             # Meta.Version 必须等于 manifest.version
│  ├─ queries/ sqlc/ sqlc.yaml core-schema.sql   # 插件自有 sqlc（可选）
│  └─ migrations/NNN_*.sql
├─ frontend/
│  ├─ pages/...             # 管理后台页面（或 frontend/admin/pages/...）
│  ├─ shared/...            # 复制到 shell 的 src/plugins/<id>/shared/
│  ├─ locales/{zh,en}.json  # pages.<id>* 片段
│  └─ page-map.json
├─ deploy/run.sh            # 本地工作区装配 + 部署包
└─ .github/workflows/ci.yml # 调用 dragzer/build/.github/workflows/plugin-ci.yml@<sha>
```

由 `dzb validate` 强制执行的规则：

- manifest 为严格 JSON（拒绝未知字段）+ schema 版本 + 引擎范围与目标 system 的 `engine.json` 匹配；
- 当 `components` 与 `frontends.admin.components` 同时存在时，两者必须一致；
- 至少一个声明的目标包含 components；目标路径不得越界（`..`、反斜杠、盘符，非 admin 目标不得使用绝对路径）；
- 后端 import 必须位于 `engine.json` 的 `allowedImportPrefixes` 范围内；第三方 Go import 必须在 `goRequires` 中声明；
- 插件树中任何位置都不得出现嵌套的模块/工程文件（`go.mod`、`go.sum`、`go.work`、`package.json`、lockfile）；
- 符号链接不得越出插件目录；每个声明的 component 都必须存在对应的 admin 页面；`Meta.Version` 必须与 `manifest.version` 一致。

依赖解析：`dependsOn` 只列出插件 ID（绝不写 `jobs`）；发布构建要求每个依赖都在锁文件中锁定到提交 SHA。
