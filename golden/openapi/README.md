# Edition OpenAPI goldens

`<edition>.json` files are generated from an assembled staging tree:

```bash
dragzer-build gen-openapi -workspace <staging> -edition <edition> \
  -golden-dir golden/openapi -update-golden
```

See `docs/golden-sop.md` for the review/merge order. Golden files are populated
from the first locked release baseline.
