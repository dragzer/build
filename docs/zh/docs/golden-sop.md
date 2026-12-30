# 发行版 OpenAPI 基线 SOP

[English](../../en/docs/golden-sop.md) | **中文**

基线文件位于 `website/openapi/<edition>.json`，是每个发行版装配后 API 表面的唯一权威来源；同一份文件也是文档站 API 参考的数据源，无需再维护第二份副本。

- `system` 的 CI 只检查纯核心树（`make gen-api-check`）。
- 装配后的 staging 树还包含插件路由，因此绝不能与 `system/server/api/openapi/openapi.json` 比较；`core` 基线同样由装配后的 staging 生成。
- 任何路由/handler/`page-map.json` 变更的更新流程：
  1. 装配候选代码（插件 PR 头 / system PR 头 + 锁文件 ref）。
  2. 运行 `dzb gen-openapi -workspace <staging> -edition <name> -golden-dir website/openapi -update-golden`。
  3. 提交一个只包含 `website/openapi/<edition>.json` 更新的 build 仓库 PR（注明来源提交与 diff 摘要）。若它早于代码 PR 合入，请打 `do-not-release` 标签；`main` 上的集成检查在代码 PR 合并前短暂变红属预期。
  4. 先合并基线 PR，再合并代码 PR。文档站构建时会自动把 `website/openapi` 同步为静态资源，无需额外的文档 PR。
- 发布 CI 绝不自动更新基线；出现漂移即失败。发布产物 `openapi-<edition>.json` 与 `openapi-core.json` 直接取自已校验通过的 `website/openapi`。
