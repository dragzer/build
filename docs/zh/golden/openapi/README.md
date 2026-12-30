# 发行版 OpenAPI 基线

[English](../../../en/golden/openapi/README.md) | **中文**

`website/openapi/<edition>.json` 文件由装配后的 staging 树生成，同时作为 CI 契约基线与文档站 API 参考的数据源：

```bash
dzb gen-openapi -workspace <staging> -edition <edition> \
  -golden-dir website/openapi -update-golden
```

评审与合并顺序见 `docs/golden-sop.md`。基线文件以第一个锁定的发布基线填充。
