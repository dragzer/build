# dev-cli

Local development CLI scripts, sitting alongside `deploy/dev-gui`. All bash
scripts are Linux/WSL2 only; `admin.bat` / `admin.ps1` run natively on Windows.

Paths are resolved from the checkout layout, so scripts work from any cwd:

- `CLI_DIR` / `BUILD_DEPLOY_DIR` / `BUILD_DIR`: this directory and its parents in
  `dragzer/build`.
- `ROOT_DIR`: the source tree with `server/` and `admin/`, resolved in order
  `STACK_ROOT` → `DRAGZ_SYSTEM_DIR` → sibling `../system` → this build tree.
- Compose stack: `build/deploy/compose/compose.yaml` with `build/deploy/.env`
  (same stack as `dev-gui` and `deploy/scripts/*.sh`).

| Script | Purpose |
| --- | --- |
| `infra.sh` | Start/stop only postgres + redis (`--stop` stops the compose stack, volumes kept) |
| `server.sh` | Rebuild and restart `admin-api` / `jobs-runner` on the host |
| `admin.sh` | Restart the admin-ui Vite dev server (Linux) |
| `admin.bat` / `admin.ps1` | Restart the admin-ui Vite dev server (Windows native) |
| `server.bat` | Call `server.sh` inside WSL2 |
| `plugin-run.sh` | Assemble a plugin with `dzb` and start the stack (replaces plugin `deploy/run.sh`) |

Examples:

```bash
bash deploy/dev-cli/infra.sh
bash deploy/dev-cli/server.sh admin-api
bash deploy/dev-cli/admin.sh
bash deploy/dev-cli/plugin-run.sh member --no-build
```

`plugin-run.sh` accepts a plugin id (resolved to sibling `../<id>`) or an
explicit plugin directory; remaining arguments go to
`deploy/scripts/deploy.sh`.
