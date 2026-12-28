# 发行版 OpenAPI golden SOP

[English](../../en/docs/golden-sop.md) | **中文**

golden 文件位于 `golden/openapi/<edition>.json`，是每个发行版装配后 API 表面的唯一权威来源。

- `system` 的 CI 只检查纯核心树（`make gen-api-check`）。
- 装配后的 staging 树还包含插件路由，因此绝不能与 `system/server/api/openapi/openapi.json` 比较。
- 任何路由/handler/`page-map.json` 变更的更新流程：
  1. 装配候选代码（插件 PR 头 / system PR 头 + 锁文件 ref）。
  2. 运行 `dzb gen-openapi -workspace <staging> -edition <name> -golden-dir golden/openapi -update-golden`。
  3. 提交一个只包含 golden 更新的 build 仓库 PR（注明来源提交与 diff 摘要）。若它早于代码 PR 合入，请打 `do-not-release` 标签；`main` 上的集成检查在代码 PR 合并前短暂变红属预期。
  4. 同步本仓库文档站的 API 参考副本：`website/openapi/<edition>.json`（核心变更时还包括由 `server/api/openapi/openapi.json` 生成的 `website/openapi/core.json`），确保发布的 API 参考与 golden 一致。这是一个仅文档的后续 PR。
  5. 先合并 golden PR，再合并代码 PR。
- 发布 CI 绝不自动更新 golden；出现漂移即失败。
