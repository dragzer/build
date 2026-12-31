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

/// Built-in `system` core plugin: always shown and cannot be unchecked.
pub const REQUIRED_PLUGIN: &str = "system";

pub fn is_required_plugin(name: &str) -> bool {
    name.eq_ignore_ascii_case(REQUIRED_PLUGIN)
}

/// Plugin chips: mandatory `system` first, followed by sibling plugin repos
/// (directories with `manifest.json`, excluding system/build).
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
    names.insert(0, REQUIRED_PLUGIN.to_string());
    names
}

const APP_CONFIG_NAME: &str = "app.conf";
const LEGACY_CONFIG_NAME: &str = ".dev-gui.conf";
const LEGACY_STAGING_MAP_NAME: &str = "staging-map.conf";
const STAGING_MAP_COMMENT: &str = "# staging dir (16-hex FNV-1a) -> plugin list";

/// Unified dev-gui config (UI prefs + staging hash map), stored in the
/// runtime directory (`build/bin/dev-gui/app.conf`, gitignored).
pub fn app_config_file(paths: &Paths) -> PathBuf {
    paths
        .build
        .join("bin")
        .join("dev-gui")
        .join(APP_CONFIG_NAME)
}

/// Previous prefs location, migrated on first load/save.
fn legacy_config_file(paths: &Paths) -> PathBuf {
    paths
        .build
        .join("bin")
        .join("dev-gui")
        .join(LEGACY_CONFIG_NAME)
}

/// Previous staging map location, merged into `app.conf` on first load/save.
fn legacy_staging_map_file(paths: &Paths) -> PathBuf {
    paths
        .build
        .join("bin")
        .join("dev-gui")
        .join(LEGACY_STAGING_MAP_NAME)
}

fn parse_pair(line: &str) -> Option<(&str, &str)> {
    let line = line.trim();
    if line.is_empty() || line.starts_with('#') {
        return None;
    }
    let (key, val) = line.split_once('=')?;
    Some((key.trim(), val.trim()))
}

/// Lines of `app.conf`, falling back to legacy `.dev-gui.conf` and
/// `staging-map.conf` on first run after the merge/rename.
fn config_lines(paths: &Paths) -> Vec<String> {
    let file = app_config_file(paths);
    if let Ok(text) = fs::read_to_string(&file) {
        return text
            .lines()
            .map(|l| l.trim_end_matches('\r').to_string())
            .collect();
    }
    let mut lines = Vec::new();
    for legacy in [legacy_config_file(paths), legacy_staging_map_file(paths)] {
        if let Ok(text) = fs::read_to_string(&legacy) {
            lines.extend(text.lines().map(|l| l.trim_end_matches('\r').to_string()));
        }
    }
    lines
}

fn write_config_lines(paths: &Paths, lines: &[String]) {
    let file = app_config_file(paths);
    if let Some(parent) = file.parent() {
        let _ = fs::create_dir_all(parent);
    }
    let mut text = lines.join("\n");
    if !text.is_empty() {
        text.push('\n');
    }
    let _ = fs::write(file, text);
    let _ = fs::remove_file(legacy_config_file(paths));
    let _ = fs::remove_file(legacy_staging_map_file(paths));
}

/// Update `key=value` entries in `app.conf`, preserving other lines (comments,
/// staging map mappings, etc.). `None` removes the key.
pub fn update_app_config(paths: &Paths, updates: &[(&str, Option<&str>)]) {
    let mut seen = vec![false; updates.len()];
    let mut lines: Vec<String> = Vec::new();
    for line in config_lines(paths) {
        if let Some((key, _)) = parse_pair(&line) {
            if let Some(idx) = updates.iter().position(|(k, _)| *k == key) {
                if !seen[idx] {
                    seen[idx] = true;
                    if let Some(val) = updates[idx].1 {
                        lines.push(format!("{key}={val}"));
                    }
                }
                continue;
            }
        }
        lines.push(line);
    }
    for (idx, (key, val)) in updates.iter().enumerate() {
        if !seen[idx] {
            if let Some(val) = val {
                lines.push(format!("{key}={val}"));
            }
        }
    }
    write_config_lines(paths, &lines);
}

/// True for `<16-hex>=<plugins>` staging map keys stored in `app.conf`.
pub fn is_staging_map_key(key: &str) -> bool {
    key.len() == 16 && key.bytes().all(|b| b.is_ascii_hexdigit())
}

/// All `<hash>=<plugin list>` entries from `app.conf` (merging legacy
/// `staging-map.conf` on first run), deduplicated and sorted by hash.
pub fn staging_map_entries(paths: &Paths) -> Vec<(String, String)> {
    let mut entries: Vec<(String, String)> = Vec::new();
    for line in config_lines(paths) {
        if let Some((key, val)) = parse_pair(&line) {
            if is_staging_map_key(key) {
                let key = key.to_ascii_lowercase();
                if !entries.iter().any(|(ek, _)| *ek == key) {
                    entries.push((key, val.to_string()));
                }
            }
        }
    }
    entries.sort_by(|a, b| a.0.cmp(&b.0));
    entries
}

/// Replace staging map entries in `app.conf` while preserving UI prefs.
pub fn replace_staging_map(paths: &Paths, entries: &[(String, String)]) {
    let mut lines: Vec<String> = config_lines(paths)
        .into_iter()
        .filter(|line| {
            line.trim() != STAGING_MAP_COMMENT
                && parse_pair(line).map_or(true, |(key, _)| !is_staging_map_key(key))
        })
        .collect();
    if !entries.is_empty() {
        lines.push(STAGING_MAP_COMMENT.to_string());
        for (key, val) in entries {
            lines.push(format!("{key}={val}"));
        }
    }
    write_config_lines(paths, &lines);
}

/// Last deploy mode used by the running services (`zero-copy` | `staging` |
/// `raw`). Read back on GUI start so single-service restarts reuse the same
/// generated air configs and Vite plugin env after a GUI restart.
pub fn last_deploy_mode(paths: &Paths) -> Option<String> {
    config_lines(paths).into_iter().find_map(|line| {
        let (key, val) = parse_pair(&line)?;
        (key == "last_deploy_mode").then(|| val.to_string())
    })
}

pub fn set_last_deploy_mode(paths: &Paths, mode: Option<&str>) {
    update_app_config(paths, &[("last_deploy_mode", mode)]);
}

/// Persisted dev-gui selections, stored in `app.conf` alongside the staging
/// map and rewritten whenever a checked option changes in the UI.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SavedConfig {
    /// `None` means "no saved file yet" -> check every discovered plugin.
    pub plugins: Option<Vec<String>>,
    pub no_migrate: bool,
    /// Zero-copy dev mode (default): air/Vite read the source checkouts
    /// directly; false falls back to the staged copy under `.dev-staging`.
    pub zero_copy: bool,
    pub auto_scroll: bool,
    pub auto_wrap: bool,
    pub lang_zh: bool,
    pub theme_dark: bool,
}

impl Default for SavedConfig {
    fn default() -> Self {
        Self {
            plugins: None,
            no_migrate: false,
            zero_copy: true,
            auto_scroll: true,
            auto_wrap: true,
            lang_zh: true,
            theme_dark: true,
        }
    }
}

impl SavedConfig {
    pub fn load(paths: &Paths) -> Self {
        let mut cfg = Self::default();
        for line in config_lines(paths) {
            let Some((key, val)) = parse_pair(&line) else {
                continue;
            };
            match key {
                "plugins" => {
                    cfg.plugins = Some(
                        val.split(',')
                            .map(str::trim)
                            .filter(|s| !s.is_empty())
                            .map(str::to_string)
                            .collect(),
                    );
                }
                "no_migrate" => cfg.no_migrate = parse_bool(val, cfg.no_migrate),
                "zero_copy" => cfg.zero_copy = parse_bool(val, cfg.zero_copy),
                "auto_scroll" => cfg.auto_scroll = parse_bool(val, cfg.auto_scroll),
                "auto_wrap" => cfg.auto_wrap = parse_bool(val, cfg.auto_wrap),
                "lang" => cfg.lang_zh = val != "en",
                "theme" => cfg.theme_dark = val != "light",
                _ => {}
            }
        }
        cfg
    }

    pub fn save(&self, paths: &Paths) {
        let plugins = self
            .plugins
            .as_ref()
            .map(|p| p.join(","))
            .unwrap_or_default();
        let lang = if self.lang_zh { "zh" } else { "en" };
        let theme = if self.theme_dark { "dark" } else { "light" };
        update_app_config(
            paths,
            &[
                ("no_migrate", Some(&self.no_migrate.to_string())),
                ("zero_copy", Some(&self.zero_copy.to_string())),
                ("auto_scroll", Some(&self.auto_scroll.to_string())),
                ("auto_wrap", Some(&self.auto_wrap.to_string())),
                ("lang", Some(lang)),
                ("theme", Some(theme)),
                ("plugins", Some(&plugins)),
            ],
        );
    }
}

fn parse_bool(val: &str, fallback: bool) -> bool {
    match val.to_ascii_lowercase().as_str() {
        "true" | "1" | "yes" => true,
        "false" | "0" | "no" => false,
        _ => fallback,
    }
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

#[cfg(test)]
mod tests {
    use super::*;

    fn test_paths(tag: &str) -> Paths {
        let dir = std::env::temp_dir().join(format!("dev-gui-cfg-{tag}-{}", std::process::id()));
        let paths = Paths {
            deploy: dir.join("deploy"),
            build: dir.join("build"),
            root: dir.clone(),
            config_dir: dir.join("air"),
        };
        let _ = fs::remove_dir_all(&dir);
        paths
    }

    #[test]
    fn discover_plugins_puts_required_system_first() {
        let paths = test_paths("discover");
        fs::create_dir_all(paths.root.join("system")).unwrap();
        fs::create_dir_all(paths.root.join("build")).unwrap();
        for name in ["member", "notice", "social"] {
            let dir = paths.root.join(name);
            fs::create_dir_all(&dir).unwrap();
            fs::write(dir.join("manifest.json"), "{}").unwrap();
        }
        fs::create_dir_all(paths.root.join("not-a-plugin")).unwrap();
        assert_eq!(
            discover_plugins(&paths.root),
            vec!["system", "member", "notice", "social"]
        );
        assert!(is_required_plugin("system"));
        assert!(is_required_plugin("SYSTEM"));
        assert!(!is_required_plugin("member"));
        let _ = fs::remove_dir_all(&paths.root);
    }

    #[test]
    fn defaults_enable_auto_scroll_and_all_plugins() {
        let paths = test_paths("defaults");
        let cfg = SavedConfig::load(&paths);
        assert!(cfg.auto_scroll);
        assert!(cfg.auto_wrap);
        assert!(cfg.lang_zh);
        assert!(cfg.theme_dark);
        assert!(!cfg.no_migrate);
        assert!(cfg.zero_copy);
        assert_eq!(cfg.plugins, None);
        let _ = fs::remove_dir_all(&paths.root);
    }

    #[test]
    fn saved_config_roundtrip() {
        let paths = test_paths("roundtrip");
        let cfg = SavedConfig {
            plugins: Some(vec!["member".into(), "social".into()]),
            no_migrate: true,
            zero_copy: false,
            auto_scroll: false,
            auto_wrap: false,
            lang_zh: false,
            theme_dark: false,
        };
        cfg.save(&paths);
        assert_eq!(SavedConfig::load(&paths), cfg);
        let empty = SavedConfig {
            plugins: Some(Vec::new()),
            ..cfg
        };
        empty.save(&paths);
        assert_eq!(SavedConfig::load(&paths), empty);
        let _ = fs::remove_dir_all(&paths.root);
    }

    #[test]
    fn config_lives_in_app_conf_and_migrates_legacy() {
        let paths = test_paths("location");
        assert!(app_config_file(&paths).ends_with("bin/dev-gui/app.conf"));
        let legacy = legacy_config_file(&paths);
        let legacy_map = legacy_staging_map_file(&paths);
        fs::create_dir_all(legacy.parent().unwrap()).unwrap();
        fs::write(&legacy, "auto_scroll=false\nplugins=member\n").unwrap();
        fs::write(&legacy_map, "763fc8734c5e8f10=system,member\n").unwrap();
        let cfg = SavedConfig::load(&paths);
        assert!(!cfg.auto_scroll);
        assert_eq!(cfg.plugins, Some(vec!["member".into()]));
        assert_eq!(
            staging_map_entries(&paths),
            vec![("763fc8734c5e8f10".into(), "system,member".into())]
        );
        cfg.save(&paths);
        assert!(app_config_file(&paths).is_file());
        assert!(!legacy.exists());
        assert!(!legacy_map.exists());
        let text = fs::read_to_string(app_config_file(&paths)).unwrap();
        assert!(text.contains("auto_scroll=false"));
        assert!(text.contains("763fc8734c5e8f10=system,member"));
        let _ = fs::remove_dir_all(&paths.root);
    }

    #[test]
    fn app_config_updates_preserve_other_entries() {
        let paths = test_paths("merge");
        replace_staging_map(
            &paths,
            &[("763fc8734c5e8f10".into(), "system,member".into())],
        );
        let cfg = SavedConfig {
            plugins: Some(vec!["system".into(), "member".into()]),
            ..Default::default()
        };
        cfg.save(&paths);
        replace_staging_map(
            &paths,
            &[
                ("1111111111111111".into(), "system".into()),
                ("763fc8734c5e8f10".into(), "system,member".into()),
            ],
        );
        assert_eq!(SavedConfig::load(&paths), cfg);
        assert_eq!(
            staging_map_entries(&paths),
            vec![
                ("1111111111111111".into(), "system".into()),
                ("763fc8734c5e8f10".into(), "system,member".into()),
            ]
        );
        let text = fs::read_to_string(app_config_file(&paths)).unwrap();
        assert_eq!(text.matches("plugins=system,member").count(), 1);
        assert_eq!(text.matches(STAGING_MAP_COMMENT).count(), 1);
        let _ = fs::remove_dir_all(&paths.root);
    }
}
