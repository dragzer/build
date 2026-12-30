# Edition OpenAPI baseline SOP

[中文](../../zh/docs/golden-sop.md) | **English**

Baselines live in `website/openapi/<edition>.json` and are the single source of
truth for the assembled API surface of each edition. The same files also feed
the docs-site API reference, so no second copy is maintained.

- `system` CI checks only the pure core tree (`make gen-api-check`).
- The assembled staging tree contains plugin routes too, so it must never be
  compared with `system/server/api/openapi/openapi.json`; the `core` baseline is
  generated from the assembled staging tree as well.
- Update flow for any route/handler/`page-map.json` change:
  1. Assemble the candidate code (plugin PR head / system PR head + lock refs).
  2. Run `dzb gen-openapi -workspace <staging> -edition <name>
     -golden-dir website/openapi -update-golden`.
  3. Open a build-repo PR containing only the `website/openapi/<edition>.json`
     update (reference the source commits and diff summary). Label it
     `do-not-release` if it lands before the code PR; integration on `main` is
     expected to be briefly red until the code PR merges.
  4. Merge the baseline PR first, then the code PR. Docs Pages builds sync
     `website/openapi` into static assets automatically, so no follow-up docs
     PR is needed.
- Release CI never auto-updates baselines; it fails on drift. Release artifacts
  `openapi-<edition>.json` and `openapi-core.json` are copied directly from the
  verified `website/openapi`.
