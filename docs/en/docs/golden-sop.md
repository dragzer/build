# Edition OpenAPI golden SOP

[中文](../../zh/docs/golden-sop.md) | **English**

Golden files live in `golden/openapi/<edition>.json` and are the source of
truth for the assembled API surface of each edition.

- `system` CI checks only the pure core tree (`make gen-api-check`).
- The assembled staging tree contains plugin routes too, so it must never be
  compared with `system/backend/api/openapi/openapi.json`.
- Update flow for any route/handler/`page-map.json` change:
  1. Assemble the candidate code (plugin PR head / system PR head + lock refs).
  2. Run `dzb gen-openapi -workspace <staging> -edition <name>
     -golden-dir golden/openapi -update-golden`.
  3. Open a build-repo PR containing only the golden update (reference the
     source commits and diff summary). Label it `do-not-release` if it lands
     before the code PR; integration on `main` is expected to be briefly red
     until the code PR merges.
  4. Sync the docs-site copy in the `dragzer/system` repository:
     `website/openapi/<edition>.json` (and `website/openapi/core.json` from
     `backend/api/openapi/openapi.json` when core changed), so the published
     API reference matches the golden. This is a docs-only follow-up PR.
  5. Merge the golden PR first, then the code PR.
- Release CI never auto-updates goldens; it fails on drift.
