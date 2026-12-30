# Edition OpenAPI baselines

[中文](../../../zh/golden/openapi/README.md) | **English**

`website/openapi/<edition>.json` files are generated from an assembled staging
tree and serve as both the CI contract baseline and the docs-site API reference:

```bash
dzb gen-openapi -workspace <staging> -edition <edition> \
  -golden-dir website/openapi -update-golden
```

See `docs/golden-sop.md` for the review/merge order. Baselines are populated
from the first locked release baseline.
