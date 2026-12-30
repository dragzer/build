use std::env;
use std::fs;
use std::path::{Path, PathBuf};

#[derive(Clone, Debug)]
pub struct Paths {
    pub deploy: PathBuf,
    pub build: PathBuf,
    pub root: PathBuf,
    /// Directory holding the `air/{win,mac}/*.toml` configs copied next to the exe.
    pub config_dir: PathBuf,
}

impl Paths {
    /// Env vars override the paths; otherwise locate the `build` directory by
    /// walking up from the exe until `deploy/dev-gui/build.sh` is found. Works
    /// from `build/bin/dev-gui.exe` or the cargo target.
    pub fn resolve() -> Self {
        let (deploy, build, root, config_dir) = match (
            env::var_os("DRAGZ_DEPLOY_DIR"),
            env::var_os("DRAGZ_BUILD_DIR"),
            env::var_os("DRAGZ_ROOT_DIR"),
        ) {
            (Some(d), Some(b), Some(r)) => {
                let (d, b, r) = (PathBuf::from(d), PathBuf::from(b), PathBuf::from(r));
                let cfg = d.join("dev-gui").join("air");
                (d, b, r, cfg)
            }
            _ => match env::current_exe().ok().and_then(|exe| {
                let exe_dir = exe.parent()?.to_path_buf();
                let build = find_build_dir(&exe_dir)?;
                let deploy = build.join("deploy");
                let root = build.parent()?.to_path_buf();
                // Prefer configs copied alongside the exe in build/bin/dev-gui/air/.
                let config_dir = if exe_dir == build.join("bin") {
                    exe_dir.join("dev-gui").join("air")
                } else {
                    deploy.join("dev-gui").join("air")
                };
                Some((deploy, build, root, config_dir))
            }) {
                Some(quad) => quad,
                None => {
                    let mut deploy = env::current_dir().unwrap_or_else(|_| PathBuf::from("."));
                    if deploy.file_name().and_then(|s| s.to_str()) == Some("dev-gui") {
                        deploy = deploy.parent().unwrap_or(&deploy).to_path_buf();
                    }
                    let build = deploy.parent().unwrap_or(&deploy).to_path_buf();
                    let root = build.parent().unwrap_or(&build).to_path_buf();
                    let config_dir = deploy.join("dev-gui").join("air");
                    (deploy, build, root, config_dir)
                }
            },
        };
        Self {
            deploy,
            build,
            root,
            config_dir,
        }
    }

    /// Platform-specific air config (`air/win/<name>` on Windows, `air/mac/<name>`
    /// on macOS), preferring the copy next to the exe with a deploy fallback.
    pub fn air_config(&self, name: &str) -> PathBuf {
        let platform = if cfg!(windows) { "win" } else { "mac" };
        let local = self.config_dir.join(platform).join(name);
        if local.is_file() {
            local
        } else {
            self.deploy
                .join("dev-gui")
                .join("air")
                .join(platform)
                .join(name)
        }
    }
}

fn find_build_dir(start: &Path) -> Option<PathBuf> {
    let mut cur = Some(start);
    while let Some(p) = cur {
        if p.join("deploy").join("dev-gui").join("build.sh").is_file() {
            return Some(p.to_path_buf());
        }
        cur = p.parent();
    }
    None
}

/// Sibling plugin repos: directories with `manifest.json`, excluding system/build.
pub fn discover_plugins(root: &Path) -> Vec<String> {
    let mut names = Vec::new();
    if let Ok(entries) = fs::read_dir(root) {
        for entry in entries.flatten() {
            let name = entry.file_name().to_string_lossy().into_owned();
            if name.eq_ignore_ascii_case("system") || name.eq_ignore_ascii_case("build") {
                continue;
            }
            if entry.path().is_dir() && entry.path().join("manifest.json").is_file() {
                names.push(name);
            }
        }
    }
    names.sort();
    names
}

/// Read edition names from the single-file manifest `build/editions.yaml`.
pub fn discover_editions(build: &Path) -> Vec<String> {
    let mut names = Vec::new();
    let text = match fs::read_to_string(build.join("editions.yaml")) {
        Ok(t) => t,
        Err(_) => return names,
    };
    let mut in_editions = false;
    for line in text.lines() {
        if line.starts_with("editions:") {
            in_editions = true;
            continue;
        }
        if !in_editions {
            continue;
        }
        if !line.starts_with(' ') && !line.trim().is_empty() && !line.trim_start().starts_with('#')
        {
            break;
        }
        if line.starts_with("  ") && !line.starts_with("   ") {
            if let Some((name, _)) = line.trim().split_once(':') {
                let name = name.trim();
                if !name.is_empty() && !name.starts_with('#') {
                    names.push(name.to_string());
                }
            }
        }
    }
    names.sort();
    names
}

/// Read `- id: <plugin>` lines within `<edition>:` in `build/editions.yaml`.
pub fn parse_edition_plugins(build: &Path, edition: &str) -> Result<Vec<String>, String> {
    let yaml = build.join("editions.yaml");
    let text = fs::read_to_string(&yaml).map_err(|_| format!("unknown edition: {edition}"))?;
    let mut plugins = Vec::new();
    let mut in_editions = false;
    let mut in_target = false;
    let mut found = false;
    for line in text.lines() {
        if line.starts_with("editions:") {
            in_editions = true;
            continue;
        }
        if !in_editions {
            continue;
        }
        if !line.starts_with(' ') && !line.trim().is_empty() && !line.trim_start().starts_with('#')
        {
            break;
        }
        if line.starts_with("  ") && !line.starts_with("   ") {
            if let Some((name, _)) = line.trim().split_once(':') {
                in_target = name.trim() == edition;
                found |= in_target;
                continue;
            }
        }
        if !in_target {
            continue;
        }
        let line = line.trim_start();
        let rest = match line.strip_prefix('-') {
            Some(r) => r.trim_start(),
            None => continue,
        };
        if let Some(val) = rest.strip_prefix("id:") {
            if let Some(id) = val.split_whitespace().next() {
                plugins.push(id.trim_matches(|c| c == '"' || c == '\'').to_string());
            }
        }
    }
    if !found {
        return Err(format!("unknown edition: {edition}"));
    }
    Ok(plugins)
}

/// First `KEY=value` from deploy/.env.
fn env_value(deploy: &Path, key: &str) -> Option<String> {
    let text = fs::read_to_string(deploy.join(".env")).ok()?;
    for line in text.lines() {
        let trimmed = line.trim_start();
        if let Some(rest) = trimmed.strip_prefix(key) {
            if let Some(val) = rest.strip_prefix('=') {
                let val = val.trim().trim_matches(|c| c == '"' || c == '\'');
                if !val.is_empty() {
                    return Some(val.to_string());
                }
            }
        }
    }
    None
}

/// `DB_PORT` from deploy/.env (default 5432), used only for readiness probing.
pub fn pg_port(deploy: &Path) -> u16 {
    env_value(deploy, "DB_PORT")
        .and_then(|v| v.parse().ok())
        .unwrap_or(5432)
}

/// `REDIS_PORT` from deploy/.env (default 6379), used only for readiness probing.
pub fn redis_port(deploy: &Path) -> u16 {
    env_value(deploy, "REDIS_PORT")
        .and_then(|v| v.parse().ok())
        .unwrap_or(6379)
}
