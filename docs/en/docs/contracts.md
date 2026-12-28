# Plugin repository contract (summary)

[中文](../../zh/docs/contracts.md) | **English**

```
plugin-repo/
├─ manifest.json            # manifestSchemaVersion, id, name, version, dependsOn,
│                           # engineRange, components, frontends, goRequires, npmDependencies
├─ backend/                 # package <id>; no go.mod/go.sum/package.json/lockfiles
│  ├─ plugin.go             # Meta.Version must equal manifest.version
│  ├─ queries/ sqlc/ sqlc.yaml core-schema.sql   # plugin-owned sqlc (optional)
│  └─ migrations/NNN_*.sql
├─ frontend/
│  ├─ pages/...             # admin pages (or frontend/admin/pages/...)
│  ├─ shared/...            # copied to shell src/plugins/<id>/shared/
│  ├─ locales/{zh,en}.json  # pages.<id>* fragments
│  └─ page-map.json
├─ deploy/run.sh            # local workspace assembly + deploy bundle
└─ .github/workflows/ci.yml # calls dragzer/build/.github/workflows/plugin-ci.yml@<sha>
```

Rules enforced by `dzb validate`:

- manifest strict JSON (unknown fields rejected) + schema version + engine
  range against the target system's `engine.json`;
- `components` and `frontends.admin.components` must agree when both present;
- at least one declared target has components; target paths cannot escape
  (`..`, backslashes, drive letters, absolute paths for non-admin targets);
- backend imports must stay within `allowedImportPrefixes` from
  `engine.json`; third-party Go imports must be declared in `goRequires`;
- forbidden nested module/project files (`go.mod`, `go.sum`, `go.work`,
  `package.json`, lockfiles) anywhere in the plugin tree;
- symlinks must not escape the plugin directory; admin pages must exist for
  every declared component; `Meta.Version` must match `manifest.version`.

Dependency resolution: `dependsOn` lists plugin IDs (never `jobs`); release
builds require every dependency to be pinned to a commit SHA in the lock.
