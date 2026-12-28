# 发行版 OpenAPI 金样

[English](../../../en/golden/openapi/README.md) | **中文**

`<edition>.json` 文件由装配后的 staging 树生成：

```bash
dzb gen-openapi -workspace <staging> -edition <edition> \
  -golden-dir golden/openapi -update-golden
```

评审与合并顺序见 `docs/golden-sop.md`。金样文件以第一个锁定的发布基线填充。
