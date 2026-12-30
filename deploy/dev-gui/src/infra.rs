//! Windows-host dev infrastructure orchestration.
//!
//! Every step runs as a Windows host process; only the postgres/redis containers
//! and the docker CLI that manages them stay in WSL, because the Docker Engine
//! lives there. All SQL reaches psql through a copied file (`docker cp` +
//! `psql -f`), never as an inline command-line argument, because `wsl.exe`
//! hands its argv to the default shell.

use crate::orchestrate::{make_cmd, Runtime, Tab};
use std::collections::HashMap;
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Output;
use std::sync::atomic::{AtomicU64, Ordering};
use std::thread;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

#[derive(Clone, Debug)]
pub struct InfraOptions {
    pub down: bool,
    pub no_migrate: bool,
    pub enable_plugins: Vec<String>,
    pub stack: PathBuf,
}

/// Run the dev infrastructure step (up or down) and stream its output into the
/// GUI's global log sink (broadcast to every service tab), or stdout for the
/// `--infra-up` / `--infra-down` CLI.
pub fn run(rt: &Runtime, deploy: &Path, opts: &InfraOptions) -> Result<(), String> {
    let infra = Infra::new(deploy, &opts.stack)?;
    if opts.down {
        infra.down(rt)
    } else {
        infra.up(rt, opts.no_migrate, &opts.enable_plugins)
    }
}

struct Infra {
    deploy: PathBuf,
    stack: PathBuf,
    env_file: PathBuf,
    compose_file: PathBuf,
    file_env: HashMap<String, String>,
    proc_env: Vec<(&'static str, String)>,
}

impl Infra {
    fn new(deploy: &Path, stack: &Path) -> Result<Self, String> {
        if !stack.join("server").is_dir() {
            return Err(format!(
                "STACK_ROOT={} has no server/ directory",
                stack.display()
            ));
        }
        Ok(Self {
            deploy: deploy.to_path_buf(),
            stack: stack.to_path_buf(),
            env_file: deploy.join(".env"),
            compose_file: deploy.join("compose").join("compose.yaml"),
            file_env: read_env_file(&deploy.join(".env")),
            proc_env: crate::orchestrate::base_env(),
        })
    }

    fn env(&self, key: &str, default: &str) -> String {
        self.file_env
            .get(key)
            .cloned()
            .unwrap_or_else(|| default.to_string())
    }

    fn log(&self, rt: &Runtime, line: impl Into<String>) {
        rt.log(Tab::Global, line);
    }

    fn ok(&self, rt: &Runtime, line: impl Into<String>) {
        self.log(rt, format!("  ok {}", line.into()));
    }

    fn note(&self, rt: &Runtime, line: impl Into<String>) {
        self.log(rt, format!("     {}", line.into()));
    }

    // ---- WSL / docker / psql ----

    fn wsl(
        &self,
        rt: &Runtime,
        args: &[String],
        capture: bool,
        allow_fail: bool,
    ) -> Result<Output, String> {
        let mut cmd = make_cmd("wsl.exe", args, &self.deploy, &self.proc_env);
        if capture {
            let out = cmd.output().map_err(|e| format!("spawn wsl.exe: {e}"))?;
            for line in String::from_utf8_lossy(&out.stderr).lines() {
                if !line.trim().is_empty() {
                    self.log(rt, format!("  !! wsl: {line}"));
                }
            }
            if !allow_fail && !out.status.success() {
                return Err(format!(
                    "wsl {} failed (exit {})",
                    args.join(" "),
                    out.status.code().unwrap_or(-1)
                ));
            }
            Ok(out)
        } else {
            let mut child = cmd.spawn().map_err(|e| format!("spawn wsl.exe: {e}"))?;
            rt.watch(&mut child, Tab::Global);
            let status = child.wait().map_err(|e| format!("wsl.exe: {e}"))?;
            if !allow_fail && !status.success() {
                return Err(format!(
                    "wsl {} failed (exit {})",
                    args.join(" "),
                    status.code().unwrap_or(-1)
                ));
            }
            Ok(Output {
                status,
                stdout: Vec::new(),
                stderr: Vec::new(),
            })
        }
    }

    fn compose(
        &self,
        rt: &Runtime,
        args: &[String],
        capture: bool,
        allow_fail: bool,
    ) -> Result<Output, String> {
        let mut wsl_args = vec![
            "env".into(),
            format!("STACK_ROOT={}", to_wsl_path(&self.stack)?),
            format!("DEPLOY_DIR={}", to_wsl_path(&self.deploy)?),
            "docker".into(),
            "compose".into(),
            "-p".into(),
            self.env("COMPOSE_PROJECT_NAME", "dragz"),
        ];
        if self.env_file.is_file() {
            wsl_args.push("--env-file".into());
            wsl_args.push(to_wsl_path(&self.env_file)?);
        }
        wsl_args.push("-f".into());
        wsl_args.push(to_wsl_path(&self.compose_file)?);
        wsl_args.extend_from_slice(args);
        self.wsl(rt, &wsl_args, capture, allow_fail)
    }

    fn postgres_cid(&self, rt: &Runtime) -> Result<String, String> {
        let out = self.compose(
            rt,
            &["ps".into(), "-q".into(), "postgres".into()],
            true,
            false,
        )?;
        String::from_utf8_lossy(&out.stdout)
            .lines()
            .map(str::trim)
            .find(|l| !l.is_empty())
            .map(str::to_string)
            .ok_or_else(|| "postgres container not found".to_string())
    }

    fn psql_file(
        &self,
        rt: &Runtime,
        user: &str,
        path: &Path,
        tuples: bool,
        capture: bool,
    ) -> Result<String, String> {
        let cid = self.postgres_cid(rt)?;
        let in_container = format!("/tmp/dragz-dev-{}.sql", unique_tag());
        let cp_args = vec![
            "docker".into(),
            "cp".into(),
            to_wsl_path(path)?,
            format!("{cid}:{in_container}"),
        ];
        self.wsl(rt, &cp_args, true, false)?;
        let mut exec_args = vec![
            "docker".into(),
            "exec".into(),
            cid.clone(),
            "psql".into(),
            "-q".into(),
        ];
        if tuples {
            exec_args.push("-tA".into());
        }
        exec_args.extend([
            "-v".into(),
            "ON_ERROR_STOP=1".into(),
            "-U".into(),
            user.into(),
            "-d".into(),
            self.env("PG_DATABASE", "dragz_admin"),
            "-f".into(),
            in_container.clone(),
        ]);
        let result = self.wsl(rt, &exec_args, capture, false);
        let rm_args = vec![
            "docker".into(),
            "exec".into(),
            cid,
            "rm".into(),
            "-f".into(),
            in_container,
        ];
        let _ = self.wsl(rt, &rm_args, true, true);
        result.map(|out| String::from_utf8_lossy(&out.stdout).into_owned())
    }

    fn psql_sql(
        &self,
        rt: &Runtime,
        user: &str,
        sql: &str,
        tuples: bool,
        capture: bool,
    ) -> Result<String, String> {
        let tmp = std::env::temp_dir().join(format!("devpsql_{}.sql", unique_tag()));
        fs::write(&tmp, format!("{};\n", sql.trim_end()))
            .map_err(|e| format!("write temp sql: {e}"))?;
        let result = self.psql_file(rt, user, &tmp, tuples, capture);
        let _ = fs::remove_file(&tmp);
        result
    }

    fn wait_postgres(&self, rt: &Runtime, limit_secs: u64) -> Result<(), String> {
        self.log(rt, "    waiting for postgres");
        let mut waited = 0;
        while waited < limit_secs {
            let out = self.compose(
                rt,
                &[
                    "exec".into(),
                    "-T".into(),
                    "postgres".into(),
                    "pg_isready".into(),
                    "-q".into(),
                    "-U".into(),
                    self.env("PG_USER", "dragz_admin"),
                    "-d".into(),
                    self.env("PG_DATABASE", "dragz_admin"),
                ],
                true,
                true,
            )?;
            if out.status.success() {
                self.log(rt, "    postgres ready");
                return Ok(());
            }
            thread::sleep(Duration::from_secs(2));
            waited += 2;
        }
        Err("postgres did not become ready".into())
    }

    // ---- down / up ----

    fn down(&self, rt: &Runtime) -> Result<(), String> {
        self.log(rt, "==> stopping dev infra");
        self.compose(rt, &["down".into()], false, false)?;
        let dev_local = self.stack.join("server").join(".dev-local");
        if dev_local.exists() {
            fs::remove_dir_all(&dev_local)
                .map_err(|e| format!("remove {}: {e}", dev_local.display()))?;
        }
        self.ok(rt, "dev infra stopped (volumes kept)");
        Ok(())
    }

    fn up(&self, rt: &Runtime, no_migrate: bool, enable_plugins: &[String]) -> Result<(), String> {
        let info = self.wsl(rt, &["docker".into(), "info".into()], true, true)?;
        if !info.status.success() {
            return Err("docker daemon is not running in WSL - start it and retry".into());
        }
        let version = self.wsl(
            rt,
            &["docker".into(), "compose".into(), "version".into()],
            true,
            true,
        )?;
        if !version.status.success() {
            return Err("docker compose plugin not found in WSL".into());
        }

        self.log(rt, "==> starting postgres and redis (WSL docker)");
        self.compose(
            rt,
            &["up".into(), "-d".into(), "postgres".into(), "redis".into()],
            false,
            false,
        )?;
        self.wait_postgres(rt, 90)?;

        if !no_migrate {
            self.migrate(rt)?;
        }
        self.enable_plugins(rt, enable_plugins)?;
        self.render_host_configs(rt)?;

        self.ok(rt, "dev infra is ready");
        self.note(rt, format!("stack root -> {}", self.stack.display()));
        self.note(
            rt,
            format!(
                "postgres -> 127.0.0.1:{}   redis -> 127.0.0.1:{}",
                self.env("DB_PORT", "5432"),
                self.env("REDIS_PORT", "6379")
            ),
        );
        Ok(())
    }

    fn migrate(&self, rt: &Runtime) -> Result<(), String> {
        let migrations_dir = self.stack.join("server").join("migrations");
        let init_sql = self
            .deploy
            .join("config")
            .join("postgres")
            .join("postgres-init.sql");
        if !migrations_dir.is_dir() {
            return Err(format!(
                "no migrations directory at {}",
                migrations_dir.display()
            ));
        }
        if !init_sql.is_file() {
            return Err(format!("missing {}", init_sql.display()));
        }
        let pg_user = self.env("PG_USER", "dragz_admin");
        let migrate_user = self.env("MIGRATE_DB_USER", "dragz_migrate");

        self.log(rt, "==> ensuring RLS roles and grants (postgres-init.sql)");
        self.psql_file(rt, &pg_user, &init_sql, false, false)?;

        self.log(rt, "==> setting role passwords from deploy/.env");
        let alter_roles = format!(
            "ALTER ROLE {} WITH PASSWORD '{}'; ALTER ROLE {} WITH PASSWORD '{}'; ALTER ROLE {} WITH PASSWORD '{}'",
            self.env("APP_DB_USER", "dragz_app"),
            quote_sql(&self.env("APP_DB_PASSWORD", "dragz_app")),
            self.env("MIGRATE_DB_USER", "dragz_migrate"),
            quote_sql(&self.env("MIGRATE_DB_PASSWORD", "dragz_migrate")),
            self.env("PLATFORM_DB_USER", "dragz_platform"),
            quote_sql(&self.env("PLATFORM_DB_PASSWORD", "dragz_platform")),
        );
        self.psql_sql(rt, &pg_user, &alter_roles, false, false)?;

        self.log(rt, "==> ensuring the migration ledger");
        self.psql_sql(
            rt,
            &migrate_user,
            "CREATE TABLE IF NOT EXISTS schema_migration (version VARCHAR(128) PRIMARY KEY, checksum CHAR(64) NOT NULL, applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW())",
            false,
            false,
        )?;
        let ledger_out = self.psql_sql(
            rt,
            &pg_user,
            "SELECT version, checksum FROM schema_migration",
            true,
            true,
        )?;
        let mut ledger = HashMap::new();
        for line in ledger_out.lines() {
            let mut parts = line.trim().split('|');
            if let (Some(version), Some(checksum)) = (parts.next(), parts.next()) {
                ledger.insert(version.trim().to_string(), checksum.trim().to_string());
            }
        }

        let mut entries = Vec::new();
        for entry in fs::read_dir(&migrations_dir).map_err(|e| format!("{e}"))? {
            let entry = entry.map_err(|e| format!("{e}"))?;
            let path = entry.path();
            if !path.is_file() {
                continue;
            }
            let name = entry.file_name().to_string_lossy().into_owned();
            if !name.ends_with(".sql") {
                continue;
            }
            let version = migration_version(&name).ok_or_else(|| {
                format!("invalid migration filename: {name} (expected NNN_snake_name.sql)")
            })?;
            entries.push((version, name, path));
        }
        entries.sort_by(|a, b| a.1.cmp(&b.1));
        if entries.is_empty() {
            return Err(format!(
                "no migration files in {}",
                migrations_dir.display()
            ));
        }

        let mut applied = 0usize;
        let mut newly = 0usize;
        for (version, _name, path) in entries {
            let bytes = fs::read(&path).map_err(|e| format!("read {}: {e}", path.display()))?;
            let sum = sha256_hex(&bytes);
            if let Some(prev) = ledger.get(&version) {
                if prev.trim() != sum {
                    return Err(format!(
                        "migration {version} was edited after it was applied (applied {}, current {}) - restore the file or add a new NNN_ file",
                        &prev[..prev.len().min(12)],
                        &sum[..12]
                    ));
                }
                applied += 1;
                continue;
            }
            self.log(rt, format!("==> applying {version}"));
            self.psql_file(rt, &migrate_user, &path, false, false)?;
            self.psql_sql(
                rt,
                &migrate_user,
                &format!("INSERT INTO schema_migration (version, checksum) VALUES ('{version}', '{sum}')"),
                false,
                false,
            )?;
            applied += 1;
            newly += 1;
        }
        self.ok(
            rt,
            format!("migrations up to date ({applied} applied, {newly} new)"),
        );
        Ok(())
    }

    fn enable_plugins(&self, rt: &Runtime, plugins: &[String]) -> Result<(), String> {
        let ids: Vec<&str> = plugins
            .iter()
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
            .collect();
        for id in &ids {
            if !valid_plugin_id(id) {
                return Err(format!("invalid plugin id: {id}"));
            }
        }
        if ids.is_empty() {
            return Ok(());
        }
        self.log(
            rt,
            format!("==> enabling plugins in sys_plugin: {}", ids.join(", ")),
        );
        let sql = ids
            .iter()
            .map(|id| {
                format!(
                    "INSERT INTO sys_plugin (plugin_id, name, version, description, is_builtin, enabled) VALUES ('{id}', '{id}', '0.0.0', '', false, true) ON CONFLICT (plugin_id) DO UPDATE SET enabled = true, updated_at = NOW();"
                )
            })
            .collect::<Vec<_>>()
            .join(" ");
        self.psql_sql(rt, &self.env("PG_USER", "dragz_admin"), &sql, false, false)?;
        self.ok(rt, format!("plugins enabled: {}", ids.join(", ")));
        Ok(())
    }

    fn render_host_configs(&self, rt: &Runtime) -> Result<(), String> {
        let dev_local = self.stack.join("server").join(".dev-local");
        self.log(
            rt,
            format!(
                "==> rendering Windows host configs into {}",
                dev_local.display()
            ),
        );
        fs::create_dir_all(&dev_local)
            .map_err(|e| format!("create {}: {e}", dev_local.display()))?;
        let host_db = format!("127.0.0.1:{}", self.env("DB_PORT", "5432"));
        let host_redis = format!("127.0.0.1:{}", self.env("REDIS_PORT", "6379"));
        let mut values = HashMap::new();
        values.insert(
            "DB_DSN".to_string(),
            format!(
                "postgres://{}:{}@{}/{}?sslmode=disable",
                self.env("APP_DB_USER", "dragz_app"),
                self.env("APP_DB_PASSWORD", "dragz_app"),
                host_db,
                self.env("PG_DATABASE", "dragz_admin")
            ),
        );
        values.insert(
            "DB_MIGRATE_DSN".to_string(),
            format!(
                "postgres://{}:{}@{}/{}?sslmode=disable",
                self.env("MIGRATE_DB_USER", "dragz_migrate"),
                self.env("MIGRATE_DB_PASSWORD", "dragz_migrate"),
                host_db,
                self.env("PG_DATABASE", "dragz_admin")
            ),
        );
        values.insert(
            "DB_PLATFORM_DSN".to_string(),
            format!(
                "postgres://{}:{}@{}/{}?sslmode=disable",
                self.env("PLATFORM_DB_USER", "dragz_platform"),
                self.env("PLATFORM_DB_PASSWORD", "dragz_platform"),
                host_db,
                self.env("PG_DATABASE", "dragz_admin")
            ),
        );
        values.insert("REDIS_ADDR".to_string(), host_redis);
        for (key, default) in [
            ("ALLOW_DEV_SECRETS", "true"),
            ("LOG_LEVEL", "info"),
            ("REDIS_PASSWORD", "dragz_redis_dev"),
            ("TZ", "Asia/Shanghai"),
            (
                "ADMIN_AUTH_SECRET",
                "development-only-replace-before-production-123456",
            ),
            ("COOKIE_SECURE", "false"),
            ("COOKIE_DOMAIN", ""),
            ("BOOTSTRAP_ADMIN_USERNAME", "admin"),
            ("BOOTSTRAP_ADMIN_PASSWORD", "Dragz123"),
            (
                "CONFIG_MASTER_KEY",
                "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=",
            ),
            ("METRICS_ENABLED", "false"),
        ] {
            values.insert(key.to_string(), self.env(key, default));
        }
        for svc in ["admin-api", "jobs-runner"] {
            let src = self
                .deploy
                .join("config")
                .join("server")
                .join(format!("{svc}.yaml"));
            let txt =
                fs::read_to_string(&src).map_err(|e| format!("read {}: {e}", src.display()))?;
            let rendered = expand_vars(&txt, &values).replace("\r\n", "\n");
            let dst = dev_local.join(format!("{svc}.yaml"));
            fs::write(&dst, rendered).map_err(|e| format!("write {}: {e}", dst.display()))?;
        }
        Ok(())
    }
}

/// `C:\a\b` -> `/mnt/c/a/b`.
fn to_wsl_path(path: &Path) -> Result<String, String> {
    let s = path.to_string_lossy().replace('\\', "/");
    let bytes = s.as_bytes();
    if bytes.len() >= 2 && bytes[1] == b':' && bytes[0].is_ascii_alphabetic() {
        let drive = (bytes[0] as char).to_ascii_lowercase();
        let rest = s[2..].trim_start_matches('/');
        Ok(format!("/mnt/{drive}/{rest}"))
    } else {
        Err(format!("not a Windows absolute path: {}", path.display()))
    }
}

fn read_env_file(path: &Path) -> HashMap<String, String> {
    let mut map = HashMap::new();
    let Ok(text) = fs::read_to_string(path) else {
        return map;
    };
    for line in text.lines() {
        let t = line.trim();
        if t.is_empty() || t.starts_with('#') {
            continue;
        }
        let t = t.strip_prefix("export ").unwrap_or(t);
        if let Some((key, value)) = t.split_once('=') {
            let key = key.trim();
            if !key.is_empty() && key.chars().all(|c| c.is_ascii_alphanumeric() || c == '_') {
                let mut value = value.trim();
                if (value.starts_with('"') && value.ends_with('"') && value.len() >= 2)
                    || (value.starts_with('\'') && value.ends_with('\'') && value.len() >= 2)
                {
                    value = &value[1..value.len() - 1];
                }
                map.insert(key.to_string(), value.to_string());
            }
        }
    }
    map
}

fn quote_sql(v: &str) -> String {
    v.replace('\'', "''")
}

fn valid_plugin_id(id: &str) -> bool {
    let bytes = id.as_bytes();
    (3..=16).contains(&bytes.len())
        && bytes[0].is_ascii_lowercase()
        && bytes[1..]
            .iter()
            .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit())
}

fn migration_version(name: &str) -> Option<String> {
    let stem = name.strip_suffix(".sql")?;
    let bytes = stem.as_bytes();
    if bytes.len() < 5 || !bytes[..3].iter().all(|b| b.is_ascii_digit()) || bytes[3] != b'_' {
        return None;
    }
    if !bytes[4..]
        .iter()
        .all(|b| b.is_ascii_alphanumeric() || *b == b'_')
    {
        return None;
    }
    Some(stem.to_string())
}

fn expand_vars(txt: &str, values: &HashMap<String, String>) -> String {
    let mut out = String::with_capacity(txt.len());
    let mut rest = txt;
    while let Some(start) = rest.find("${") {
        out.push_str(&rest[..start]);
        let after = &rest[start + 2..];
        if let Some(end) = after.find('}') {
            let key = &after[..end];
            if key
                .chars()
                .next()
                .is_some_and(|c| c.is_ascii_alphabetic() || c == '_')
                && key.chars().all(|c| c.is_ascii_alphanumeric() || c == '_')
            {
                if let Some(val) = values.get(key) {
                    out.push_str(val);
                } else {
                    out.push_str(&rest[start..start + 2 + end + 1]);
                }
                rest = &after[end + 1..];
                continue;
            }
        }
        out.push_str("${");
        rest = after;
    }
    out.push_str(rest);
    out
}

fn unique_tag() -> String {
    static COUNTER: AtomicU64 = AtomicU64::new(0);
    let n = COUNTER.fetch_add(1, Ordering::Relaxed);
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    format!("{:016x}{:08x}", nanos, n)
}

/// Minimal dependency-free SHA-256 (FIPS 180-4) for migration checksums.
pub(crate) fn sha256_hex(data: &[u8]) -> String {
    const K: [u32; 64] = [
        0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4,
        0xab1c5ed5, 0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe,
        0x9bdc06a7, 0xc19bf174, 0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f,
        0x4a7484aa, 0x5cb0a9dc, 0x76f988da, 0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7,
        0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967, 0x27b70a85, 0x2e1b2138, 0x4d2c6dfc,
        0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85, 0xa2bfe8a1, 0xa81a664b,
        0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070, 0x19a4c116,
        0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
        0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7,
        0xc67178f2,
    ];
    let mut h: [u32; 8] = [
        0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab,
        0x5be0cd19,
    ];
    let bit_len = (data.len() as u64).wrapping_mul(8);
    let mut padded = data.to_vec();
    padded.push(0x80);
    while padded.len() % 64 != 56 {
        padded.push(0);
    }
    padded.extend_from_slice(&bit_len.to_be_bytes());
    for chunk in padded.chunks_exact(64) {
        let mut w = [0u32; 64];
        for (i, word) in w[..16].iter_mut().enumerate() {
            *word = u32::from_be_bytes([
                chunk[4 * i],
                chunk[4 * i + 1],
                chunk[4 * i + 2],
                chunk[4 * i + 3],
            ]);
        }
        for i in 16..64 {
            let s0 = w[i - 15].rotate_right(7) ^ w[i - 15].rotate_right(18) ^ (w[i - 15] >> 3);
            let s1 = w[i - 2].rotate_right(17) ^ w[i - 2].rotate_right(19) ^ (w[i - 2] >> 10);
            w[i] = w[i - 16]
                .wrapping_add(s0)
                .wrapping_add(w[i - 7])
                .wrapping_add(s1);
        }
        let [mut a, mut b, mut c, mut d, mut e, mut f, mut g, mut hh] = h;
        for i in 0..64 {
            let s1 = e.rotate_right(6) ^ e.rotate_right(11) ^ e.rotate_right(25);
            let ch = (e & f) ^ ((!e) & g);
            let t1 = hh
                .wrapping_add(s1)
                .wrapping_add(ch)
                .wrapping_add(K[i])
                .wrapping_add(w[i]);
            let s0 = a.rotate_right(2) ^ a.rotate_right(13) ^ a.rotate_right(22);
            let maj = (a & b) ^ (a & c) ^ (b & c);
            let t2 = s0.wrapping_add(maj);
            hh = g;
            g = f;
            f = e;
            e = d.wrapping_add(t1);
            d = c;
            c = b;
            b = a;
            a = t1.wrapping_add(t2);
        }
        h[0] = h[0].wrapping_add(a);
        h[1] = h[1].wrapping_add(b);
        h[2] = h[2].wrapping_add(c);
        h[3] = h[3].wrapping_add(d);
        h[4] = h[4].wrapping_add(e);
        h[5] = h[5].wrapping_add(f);
        h[6] = h[6].wrapping_add(g);
        h[7] = h[7].wrapping_add(hh);
    }
    let mut out = String::with_capacity(64);
    for word in h {
        out.push_str(&format!("{word:08x}"));
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn sha256_known_vectors() {
        assert_eq!(
            sha256_hex(b""),
            "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
        );
        assert_eq!(
            sha256_hex(b"abc"),
            "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
        );
    }

    #[test]
    fn wsl_path_conversion() {
        assert_eq!(
            to_wsl_path(Path::new(r"C:\Users\snail\dragzer\build")).unwrap(),
            "/mnt/c/Users/snail/dragzer/build"
        );
        assert!(to_wsl_path(Path::new("/mnt/c/foo")).is_err());
    }

    #[test]
    fn env_file_parsing() {
        let dir = std::env::temp_dir().join(format!("devgui_env_{}", unique_tag()));
        fs::create_dir_all(&dir).unwrap();
        let file = dir.join(".env");
        fs::write(
            &file,
            "# comment\nPG_DATABASE = dragz_admin\nexport DB_PORT=\"5433\"\nEMPTY=''\n",
        )
        .unwrap();
        let map = read_env_file(&file);
        assert_eq!(map.get("PG_DATABASE").unwrap(), "dragz_admin");
        assert_eq!(map.get("DB_PORT").unwrap(), "5433");
        assert_eq!(map.get("EMPTY").unwrap(), "");
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn template_expansion() {
        let mut values = HashMap::new();
        values.insert("DB_DSN".into(), "postgres://u:p@127.0.0.1:5432/db".into());
        values.insert("EMPTY".into(), "".into());
        let out = expand_vars(
            "dsn: ${DB_DSN}\nempty: ${EMPTY}\nkeep: ${UNKNOWN}\nnotvar: ${123}\n",
            &values,
        );
        assert_eq!(
            out,
            "dsn: postgres://u:p@127.0.0.1:5432/db\nempty: \nkeep: ${UNKNOWN}\nnotvar: ${123}\n"
        );
    }

    #[test]
    fn plugin_and_migration_names() {
        assert!(valid_plugin_id("notice"));
        assert!(!valid_plugin_id("a"));
        assert!(!valid_plugin_id("1bad"));
        assert!(!valid_plugin_id("UPPER"));
        assert_eq!(
            migration_version("001_init.sql").as_deref(),
            Some("001_init")
        );
        assert_eq!(migration_version("bad_init.sql"), None);
    }

    #[test]
    fn sql_quoting() {
        assert_eq!(quote_sql("a'b"), "a''b");
    }
}
