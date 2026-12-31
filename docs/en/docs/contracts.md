# Plugin repository contract (summary)

[中文](../../zh/docs/contracts.md) | **English**

```
plugin-repo/
├─ manifest.json            # manifestSchemaVersion, id, name/nameEn, description/descriptionEn,
│                           # version, dependsOn, engineRange, components, frontends, goRequires, npmDependencies
├─ server/                 # package <id>; no go.mod/go.sum/package.json/lockfiles
│  ├─ plugin.go             # Meta.Version must equal manifest.version
│  ├─ queries/ sqlc/ sqlc.yaml core-schema.sql   # plugin-owned sqlc (optional)
│  └─ migrations/NNN_*.sql
├─ admin/
│  ├─ pages/...             # admin pages (or admin/pages/...)
│  ├─ shared/...            # copied to shell src/plugins/<id>/shared/
│  ├─ locales/{zh,en}.json  # pages.<id>* fragments
│  └─ page-map.json
├─ deploy/run.sh            # local workspace assembly + deploy bundle
└─ .github/workflows/ci.yml # calls dragzer/build/.github/workflows/plugin-ci.yml@<sha>
```

Rules enforced by `dzb validate`:

- manifest strict JSON (unknown fields rejected) + schema version + engine
  range against the target system's `engine.json`;
- plugin name and description must be bilingual: `name`/`description` in Chinese and
  `nameEn`/`descriptionEn` in English, all four non-empty; `dzb assemble` writes them
  into the host backend locale packs as `plugin.<id>.name` / `plugin.<id>.desc`, so the
  plugin center renders them in the active language;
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

## Repository addresses (multiple organisations / hosts)

`repo` in an explicit edition manifest (`-edition-file`) and `release.lock.json`, `dependsOnRepos`
in `manifest.json`, and `dzb assemble -repo` may all point to different
organisations or Git hosting sites:

| Form | Example |
| --- | --- |
| GitHub `owner/repo` shorthand | `dragzer/notice` |
| Full HTTPS URL | `https://github.com/acme/notice`, `https://gitlab.com/acme/notice`, `https://gitee.com/acme/notice` |
| Host/owner/repo without scheme | `gitlab.com/acme/notice`, `git.example.com/acme/notice` |
| SSH remote | `git@gitlab.com:acme/notice.git` |
| Nested group (non-GitHub) | `https://gitlab.com/acme/plugins/notice/-/tree/v1.0.0` |
| With a ref (branch/tag/commit) | `https://gitlab.com/acme/notice/-/tree/v1.0.0`, `https://github.com/acme/notice/releases/tag/v1.0.0`, `acme/notice@v1.0.0` |
| Monorepo subdirectory | `https://gitlab.com/acme/notice#plugins/notice` |

Archive downloads are selected per host: GitHub uses `/archive/<ref>.zip`
(or the API `/zipball/<ref>` with a token), GitLab uses
`/api/v4/projects/<path>/repository/archive.zip?sha=<ref>`, and Gitee / Gitea /
Forgejo / Codeberg use their native archive endpoints. Other self-hosted Git
servers, plus authenticated Gitee repositories, use a shallow `git` fetch of
the requested ref (branch, tag, or commit SHA) and re-package it as a zip, so
`git` must be installed on the machine running `dzb`. Private repositories
authenticate via `-token` or `DZB_TOKEN` (`GITHUB_TOKEN` / `GH_TOKEN` are also
accepted); do not embed credentials in the URL. In CI, override repository
addresses and CLI download source with `vars.DRAGZ_SYSTEM_REPO` /
`vars.DRAGZ_BUILD_REPO`, `secrets.DZB_TOKEN`, or the `system_repo` /
`build_repo` / `build_release_base` inputs of `plugin-ci.yml`.
