use crate::config::{self, Paths};
use chrono::Local;
use std::collections::HashMap;
use std::ffi::OsStr;
use std::fs;
use std::io::{BufRead, BufReader, Read};
use std::net::{SocketAddr, TcpStream};
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::mpsc::{self, Receiver, Sender};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::Duration;

#[cfg(windows)]
use std::os::windows::process::CommandExt;

const CREATE_NO_WINDOW: u32 = 0x0800_0000;
const SERVICE_NAMES: [&str; 4] = ["devsync", "admin-api", "jobs-runner", "vite"];

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum Tab {
    Deploy,
    Devsync,
    AdminApi,
    JobsRunner,
    Vite,
}

impl Tab {
    pub const ALL: [Tab; 5] = [
        Tab::Deploy,
        Tab::Devsync,
        Tab::AdminApi,
        Tab::JobsRunner,
        Tab::Vite,
    ];

    pub fn label(self) -> &'static str {
        match self {
            Tab::Deploy => "deploy",
            Tab::Devsync => "devsync",
            Tab::AdminApi => "admin-api",
            Tab::JobsRunner => "jobs-runner",
            Tab::Vite => "vite",
        }
    }
}

#[derive(Clone, Debug)]
pub struct LogMsg {
    pub tab: Tab,
    pub line: String,
    /// true for orchestrator messages (prepend `[HH:mm:ss] `), false for process output.
    pub stamped: bool,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Phase {
    Idle,
    Starting,
    Running,
    Stopping,
}

impl Phase {
    pub fn is_active(self) -> bool {
        !matches!(self, Phase::Idle)
    }
}

#[derive(Clone, Debug)]
pub enum Mode {
    Auto,
    Raw,
    Manual(Vec<String>),
    Edition(String),
}

#[derive(Clone, Debug)]
pub struct Selection {
    pub mode: Mode,
    pub no_migrate: bool,
}

/// Services that can be started/stopped individually from the status bar.
pub const TOGGLEABLE: [&str; 3] = ["admin-api", "jobs-runner", "vite"];

/// Shared state between the UI thread and the orchestration/monitor threads.
#[derive(Clone)]
pub struct Runtime {
    pub phase: Arc<Mutex<Phase>>,
    pub ready: Arc<Mutex<[bool; 5]>>, // postgres, redis, admin-api, jobs-runner, vite
    procs: Arc<Mutex<HashMap<String, Child>>>,
    /// Stack root resolved by the last full start (staging dir or system checkout).
    stack: Arc<Mutex<Option<PathBuf>>>,
    /// `air` executable resolved by the last full start.
    air: Arc<Mutex<Option<String>>>,
    tx: Sender<LogMsg>,
    monitor: Arc<AtomicBool>,
}

impl Runtime {
    pub fn new(paths: &Paths, monitor: bool) -> (Self, Receiver<LogMsg>) {
        let (tx, rx) = mpsc::channel();
        let rt = Self {
            phase: Arc::new(Mutex::new(Phase::Idle)),
            ready: Arc::new(Mutex::new([false; 5])),
            procs: Arc::new(Mutex::new(HashMap::new())),
            stack: Arc::new(Mutex::new(None)),
            air: Arc::new(Mutex::new(None)),
            tx,
            monitor: Arc::new(AtomicBool::new(monitor)),
        };
        if monitor {
            start_monitor(
                &rt,
                config::pg_port(&paths.deploy),
                config::redis_port(&paths.deploy),
            );
        }
        (rt, rx)
    }

    pub fn phase(&self) -> Phase {
        *self.phase.lock().unwrap_or_else(|e| e.into_inner())
    }

    pub fn set_phase(&self, phase: Phase) {
        *self.phase.lock().unwrap_or_else(|e| e.into_inner()) = phase;
    }

    pub fn ready(&self) -> [bool; 5] {
        *self.ready.lock().unwrap_or_else(|e| e.into_inner())
    }

    /// Whether the tracked child for `name` is still alive; reaps it if exited.
    pub fn service_running(&self, name: &str) -> bool {
        let mut procs = self.procs.lock().unwrap_or_else(|e| e.into_inner());
        match procs.get_mut(name) {
            Some(child) => match child.try_wait() {
                Ok(None) => true,
                _ => {
                    procs.remove(name);
                    false
                }
            },
            None => false,
        }
    }

    fn set_stack(&self, path: &Path) {
        *self.stack.lock().unwrap_or_else(|e| e.into_inner()) = Some(path.to_path_buf());
    }

    fn stack_path(&self) -> Option<PathBuf> {
        self.stack.lock().unwrap_or_else(|e| e.into_inner()).clone()
    }

    fn set_air(&self, path: &str) {
        *self.air.lock().unwrap_or_else(|e| e.into_inner()) = Some(path.to_string());
    }

    fn air_path(&self) -> Option<String> {
        self.air.lock().unwrap_or_else(|e| e.into_inner()).clone()
    }

    fn log(&self, tab: Tab, msg: impl Into<String>) {
        log_to(&self.tx, tab, msg);
    }
}

impl Drop for Runtime {
    fn drop(&mut self) {
        self.monitor.store(false, Ordering::Relaxed);
    }
}

fn log_to(tx: &Sender<LogMsg>, tab: Tab, msg: impl Into<String>) {
    let _ = tx.send(LogMsg {
        tab,
        line: msg.into(),
        stamped: true,
    });
}

fn make_cmd(
    exe: impl AsRef<OsStr>,
    args: &[String],
    cwd: &Path,
    env: &[(&str, String)],
) -> Command {
    let mut cmd = Command::new(exe);
    cmd.args(args)
        .current_dir(cwd)
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    for (k, v) in env {
        cmd.env(k, v);
    }
    #[cfg(windows)]
    cmd.creation_flags(CREATE_NO_WINDOW);
    cmd
}

/// Base environment for spawned steps: Go bin dir prepended to PATH.
fn base_env() -> Vec<(&'static str, String)> {
    let go_bin = std::env::var_os("USERPROFILE")
        .map(|home| PathBuf::from(home).join("go").join("bin"))
        .unwrap_or_else(|| PathBuf::from(r"C:\go\bin"));
    let path = format!(
        "{};{}",
        go_bin.display(),
        std::env::var("PATH").unwrap_or_default()
    );
    vec![("PATH", path)]
}

fn spawn_reader<R: Read + Send + 'static>(
    reader: R,
    tab: Tab,
    prefix: &'static str,
    tx: Sender<LogMsg>,
) {
    thread::spawn(move || {
        let mut buf = BufReader::new(reader);
        let mut line = String::new();
        loop {
            line.clear();
            match buf.read_line(&mut line) {
                Ok(0) | Err(_) => break,
                Ok(_) => {
                    let text = line.trim_end_matches(['\r', '\n']);
                    let text = if prefix.is_empty() {
                        text.to_string()
                    } else {
                        format!("{prefix}{text}")
                    };
                    if tx
                        .send(LogMsg {
                            tab,
                            line: text,
                            stamped: false,
                        })
                        .is_err()
                    {
                        break;
                    }
                }
            }
        }
    });
}

fn watch_outputs(child: &mut Child, tab: Tab, tx: &Sender<LogMsg>) {
    if let Some(out) = child.stdout.take() {
        spawn_reader(out, tab, "", tx.clone());
    }
    if let Some(err) = child.stderr.take() {
        spawn_reader(err, tab, "err: ", tx.clone());
    }
}

fn spawn_process(
    rt: &Runtime,
    name: &str,
    tab: Tab,
    exe: impl AsRef<OsStr>,
    args: &[String],
    cwd: &Path,
    env: &[(&str, String)],
    track: bool,
) -> Result<(), String> {
    let mut child = make_cmd(exe, args, cwd, env)
        .spawn()
        .map_err(|e| format!("spawn {name}: {e}"))?;
    watch_outputs(&mut child, tab, &rt.tx);
    if track {
        rt.procs
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .insert(name.to_string(), child);
    }
    Ok(())
}

fn wait_child(mut child: Child, title: &str) -> Result<(), String> {
    let status = child.wait().map_err(|e| format!("{title}: {e}"))?;
    if !status.success() {
        return Err(format!(
            "{title} failed (exit {})",
            status.code().unwrap_or(-1)
        ));
    }
    Ok(())
}

fn run_step(
    rt: &Runtime,
    title: &str,
    exe: impl AsRef<OsStr>,
    args: &[String],
    cwd: &Path,
    env: &[(&str, String)],
) -> Result<(), String> {
    rt.log(Tab::Deploy, format!("==> {title}"));
    let mut child = make_cmd(exe, args, cwd, env)
        .spawn()
        .map_err(|e| format!("spawn {title}: {e}"))?;
    watch_outputs(&mut child, Tab::Deploy, &rt.tx);
    wait_child(child, title)
}

fn kill_tracked(rt: &Runtime, names: &[&str]) {
    let mut procs = rt.procs.lock().unwrap_or_else(|e| e.into_inner());
    for name in names {
        if let Some(mut child) = procs.remove(*name) {
            let _ = child.kill();
            let _ = child.wait();
        }
    }
}

/// `where.exe <exe>` -> first match, with the supplied environment.
fn which(exe: &str, cwd: &Path, env: &[(&str, String)]) -> Option<String> {
    let output = make_cmd("where.exe", &[exe.to_string()], cwd, env)
        .output()
        .ok()?;
    if !output.status.success() {
        return None;
    }
    let text = String::from_utf8_lossy(&output.stdout);
    text.lines()
        .map(str::trim)
        .find(|l| !l.is_empty())
        .map(str::to_string)
}

/// Kill leftover dev processes from earlier runs or a crashed GUI.
fn stop_sweep(paths: &Paths, env: &[(&str, String)]) {
    for exe in ["devsync.exe", "admin-api.exe", "jobs-runner.exe"] {
        let args = vec!["/IM".to_string(), exe.to_string(), "/F".to_string()];
        let _ = make_cmd("taskkill", &args, &paths.build, env).output();
    }

    let air_filter = "*air*win*toml*";
    let node_filter = "*vite*";
    let admin_pattern = format!("*{}*", paths.root.join("system").join("admin").display());
    let staging_pattern = format!("*{}*", paths.build.join(".dev-staging").display());
    let ps = format!(
        "Get-CimInstance Win32_Process | Where-Object {{ ($_.Name -eq 'air.exe' -and $_.CommandLine -like '{air_filter}') -or ($_.Name -eq 'node.exe' -and $_.CommandLine -like '{node_filter}' -and ($_.CommandLine -like '{admin_pattern}' -or $_.CommandLine -like '{staging_pattern}')) }} | ForEach-Object {{ Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }}"
    );
    let args = vec!["-NoProfile".to_string(), "-Command".to_string(), ps];
    let _ = make_cmd("powershell.exe", &args, &paths.build, env).output();

    // Kill whatever is still listening on the frontend port (5279).
    kill_port(paths, env, ":5279");
}

/// taskkill whatever PID is LISTENING on `port` (e.g. ":5279").
fn kill_port(paths: &Paths, env: &[(&str, String)], port: &str) {
    if let Ok(out) = make_cmd("netstat", &["-ano".to_string()], &paths.build, env).output() {
        let text = String::from_utf8_lossy(&out.stdout);
        let mut pids = Vec::new();
        for line in text.lines() {
            if line.contains(port) && line.contains("LISTENING") {
                if let Some(pid) = line
                    .split_whitespace()
                    .last()
                    .and_then(|s| s.parse::<u32>().ok())
                {
                    if pid != std::process::id() && !pids.contains(&pid) {
                        pids.push(pid);
                    }
                }
            }
        }
        for pid in pids {
            let args = vec!["/PID".to_string(), pid.to_string(), "/F".to_string()];
            let _ = make_cmd("taskkill", &args, &paths.build, env).output();
        }
    }
}

fn resolve_plugins(sel: &Selection, paths: &Paths) -> Result<Vec<String>, String> {
    match &sel.mode {
        Mode::Auto => Ok(config::discover_plugins(&paths.root)),
        Mode::Raw => Ok(Vec::new()),
        Mode::Manual(plugins) => Ok(plugins.clone()),
        Mode::Edition(edition) => config::parse_edition_plugins(&paths.build, edition),
    }
}

fn start_stack(rt: &Runtime, paths: &Paths, sel: &Selection) -> Result<(), String> {
    let env: Vec<(&str, String)> = base_env();

    rt.log(Tab::Deploy, "==> stopping previous services (if any)");
    kill_tracked(rt, &SERVICE_NAMES);
    stop_sweep(paths, &env);

    let plugins = resolve_plugins(sel, paths)?;
    if !plugins.is_empty() {
        rt.log(Tab::Deploy, format!("plugins: {}", plugins.join(", ")));
    } else {
        rt.log(Tab::Deploy, "mode: raw (system checkout only, no staging)");
    }

    // ---- assemble the staging tree ----
    let mut stack = paths.root.join("system");
    let mut devsync_plugins = String::new();
    if !plugins.is_empty() {
        let stage_name = plugins.join("-");
        let staging = paths.build.join(".dev-staging").join(&stage_name);
        let dzb = paths.build.join("bin").join("dzb.exe");
        if !dzb.is_file() {
            let args = vec![
                "build".into(),
                "-o".into(),
                dzb.display().to_string(),
                "./cmd/dzb".into(),
            ];
            run_step(
                rt,
                "building dzb",
                "go",
                &args,
                &paths.build,
                &[("CGO_ENABLED", "0".into())],
            )?;
            if !dzb.is_file() {
                return Err("dzb build failed".into());
            }
        }
        let args = vec![
            "staging".into(),
            "-system".into(),
            paths.root.join("system").display().to_string(),
            "-workspace".into(),
            staging.display().to_string(),
            "-build-dir".into(),
            paths.build.display().to_string(),
            "-force".into(),
        ];
        run_step(
            rt,
            &format!("staging -> {}", staging.display()),
            &dzb,
            &args,
            &paths.build,
            &[],
        )?;

        for pl in &plugins {
            let repo_dir = paths.root.join(pl);
            let mut args = vec![
                "assemble".into(),
                "-workspace".into(),
                staging.display().to_string(),
            ];
            if repo_dir.is_dir() {
                args.extend(["-dir".into(), repo_dir.display().to_string()]);
                run_step(
                    rt,
                    &format!("assemble {pl}"),
                    &dzb,
                    &args,
                    &paths.build,
                    &[],
                )?;
            } else {
                args.extend(["-repo".into(), format!("dragzer/{pl}")]);
                run_step(
                    rt,
                    &format!("assemble {pl} (repo)"),
                    &dzb,
                    &args,
                    &paths.build,
                    &[],
                )?;
            }
        }
        let args = vec![
            "settle".into(),
            "-workspace".into(),
            staging.display().to_string(),
        ];
        run_step(rt, "settle", &dzb, &args, &paths.build, &[])?;
        stack = staging;
        devsync_plugins = plugins.join(",");
    }

    // ---- infra: postgres/redis, migrations, config rendering (dev.ps1) ----
    rt.log(
        Tab::Deploy,
        "==> infra: postgres/redis, migrations, config rendering (dev.ps1)",
    );
    let mut args = vec![
        "-NoProfile".into(),
        "-ExecutionPolicy".into(),
        "Bypass".into(),
        "-File".into(),
        paths
            .deploy
            .join("scripts")
            .join("dev.ps1")
            .display()
            .to_string(),
    ];
    if sel.no_migrate {
        args.push("--no-migrate".into());
    }
    if !devsync_plugins.is_empty() {
        args.push("--enable-plugins".into());
        args.push(devsync_plugins.clone());
    }
    let mut stack_env = env.clone();
    stack_env.push(("STACK_ROOT", stack.display().to_string()));
    let mut child = make_cmd("powershell.exe", &args, &paths.deploy, &stack_env)
        .spawn()
        .map_err(|e| format!("spawn dev.ps1: {e}"))?;
    watch_outputs(&mut child, Tab::Deploy, &rt.tx);
    wait_child(child, "dev.ps1")?;

    // ---- air ----
    let air = match which("air", &paths.build, &env) {
        Some(a) => a,
        None => {
            run_step(
                rt,
                "installing air v1.61.7",
                "go",
                &["install".into(), "github.com/air-verse/air@v1.61.7".into()],
                &paths.build,
                &[],
            )?;
            which("air", &paths.build, &env).ok_or("air install failed")?
        }
    };
    // Remember the resolved stack/air so single-service restarts reuse them.
    rt.set_stack(&stack);
    rt.set_air(&air);

    // ---- devsync ----
    let devsync = if !devsync_plugins.is_empty() {
        let exe = paths.build.join("bin").join("devsync.exe");
        if !exe.is_file() {
            let args = vec![
                "build".into(),
                "-o".into(),
                exe.display().to_string(),
                "./cmd/devsync".into(),
            ];
            run_step(
                rt,
                "building devsync",
                "go",
                &args,
                &paths.build,
                &[("CGO_ENABLED", "0".into())],
            )?;
            if !exe.is_file() {
                return Err("devsync build failed".into());
            }
        }
        Some(exe)
    } else {
        None
    };

    // ---- vite bootstrap ----
    let admin_dir = stack.join("admin");
    if which("pnpm", &admin_dir, &env).is_none() {
        run_step(
            rt,
            "installing pnpm 12 (corepack)",
            "cmd.exe",
            &[
                "/c".into(),
                "corepack enable && corepack prepare pnpm@12 --activate".into(),
            ],
            &admin_dir,
            &[],
        )?;
        if which("pnpm", &admin_dir, &env).is_none() {
            return Err("pnpm unavailable after corepack".into());
        }
    }
    if !admin_dir.join("node_modules").is_dir() {
        run_step(
            rt,
            "pnpm install",
            "cmd.exe",
            &["/c".into(), "pnpm install --frozen-lockfile".into()],
            &admin_dir,
            &[],
        )?;
    }

    // ---- spawn services ----
    rt.log(Tab::Deploy, "==> starting services");
    if let Some(exe) = devsync {
        let args = vec![
            "-root".into(),
            paths.root.display().to_string(),
            "-staging".into(),
            stack.display().to_string(),
            "-plugins".into(),
            devsync_plugins.clone(),
        ];
        spawn_process(
            rt,
            "devsync",
            Tab::Devsync,
            exe,
            &args,
            &paths.build,
            &env,
            true,
        )?;
    }
    let air_admin = paths.air_config("admin-api.toml");
    spawn_process(
        rt,
        "admin-api",
        Tab::AdminApi,
        &air,
        &["-c".into(), air_admin.display().to_string()],
        &stack.join("server"),
        &env,
        true,
    )?;
    let air_jobs = paths.air_config("jobs-runner.toml");
    spawn_process(
        rt,
        "jobs-runner",
        Tab::JobsRunner,
        &air,
        &["-c".into(), air_jobs.display().to_string()],
        &stack.join("server"),
        &env,
        true,
    )?;
    let comspec = std::env::var("ComSpec").unwrap_or_else(|_| "cmd.exe".into());
    spawn_process(
        rt,
        "vite",
        Tab::Vite,
        comspec,
        &["/c".into(), "pnpm dev".into()],
        &admin_dir,
        &env,
        true,
    )?;

    rt.log(Tab::Deploy, format!("stack root -> {}", stack.display()));
    rt.log(
        Tab::Deploy,
        "admin-api   -> http://127.0.0.1:5280/api/ready",
    );
    rt.log(
        Tab::Deploy,
        "jobs-runner -> http://127.0.0.1:8890/api/ready",
    );
    rt.log(
        Tab::Deploy,
        "frontend    -> http://127.0.0.1:5279  (api proxied to 5280)",
    );
    rt.log(Tab::Deploy, "==> all services started");
    Ok(())
}

fn stop_stack(rt: &Runtime, paths: &Paths) -> Result<(), String> {
    rt.log(Tab::Deploy, "==> stopping dev stack");
    let mut env: Vec<(&str, String)> = Vec::new();
    if let Ok(path) = std::env::var("PATH") {
        env.push(("PATH", path));
    }
    kill_tracked(rt, &SERVICE_NAMES);
    stop_sweep(paths, &env);

    let mut cands = vec![paths.root.join("system").join("server").join(".dev-local")];
    if let Ok(entries) = fs::read_dir(paths.build.join(".dev-staging")) {
        for entry in entries.flatten() {
            cands.push(entry.path().join("server").join(".dev-local"));
        }
    }
    for c in cands {
        if c.exists() {
            let _ = fs::remove_dir_all(&c);
        }
    }

    rt.log(Tab::Deploy, "==> dev.ps1 --down (stop infra)");
    let args = vec![
        "-NoProfile".into(),
        "-ExecutionPolicy".into(),
        "Bypass".into(),
        "-File".into(),
        paths
            .deploy
            .join("scripts")
            .join("dev.ps1")
            .display()
            .to_string(),
        "--down".into(),
    ];
    let mut child = make_cmd("powershell.exe", &args, &paths.deploy, &env)
        .spawn()
        .map_err(|e| format!("spawn dev.ps1 --down: {e}"))?;
    watch_outputs(&mut child, Tab::Deploy, &rt.tx);
    let status = child.wait().map_err(|e| format!("dev.ps1 --down: {e}"))?;
    let code = status.code().unwrap_or(-1);
    rt.log(
        Tab::Deploy,
        format!("==> dev stack stopped (dev.ps1 exit {code})"),
    );
    Ok(())
}

pub fn start_async(rt: Runtime, paths: Paths, sel: Selection) {
    thread::spawn(move || {
        rt.set_phase(Phase::Starting);
        if let Err(e) = start_stack(&rt, &paths, &sel) {
            rt.log(Tab::Deploy, format!("xx start failed: {e}"));
            kill_tracked(&rt, &SERVICE_NAMES);
            rt.set_phase(Phase::Idle);
        } else {
            rt.set_phase(Phase::Running);
        }
    });
}

pub fn stop_async(rt: Runtime, paths: Paths) {
    thread::spawn(move || {
        rt.set_phase(Phase::Stopping);
        if let Err(e) = stop_stack(&rt, &paths) {
            rt.log(Tab::Deploy, format!("xx stop error: {e}"));
        }
        rt.set_phase(Phase::Idle);
    });
}

/// Start one of the three toggleable services on its own, reusing the stack
/// root and air config resolved by the last full start.
fn start_single_service(rt: &Runtime, paths: &Paths, name: &str) -> Result<(), String> {
    if rt.service_running(name) {
        return Ok(());
    }
    rt.log(Tab::Deploy, format!("==> starting {name}"));
    let env = base_env();
    let stack = rt.stack_path().unwrap_or_else(|| paths.root.join("system"));
    match name {
        "admin-api" | "jobs-runner" => {
            let air = rt
                .air_path()
                .or_else(|| which("air", &paths.build, &env))
                .ok_or("air not found; run 启动 first")?;
            let cfg = paths.air_config(&format!("{name}.toml"));
            let tab = if name == "admin-api" {
                Tab::AdminApi
            } else {
                Tab::JobsRunner
            };
            let args = vec!["-c".into(), cfg.display().to_string()];
            spawn_process(rt, name, tab, air, &args, &stack.join("server"), &env, true)?;
        }
        "vite" => {
            let comspec = std::env::var("ComSpec").unwrap_or_else(|_| "cmd.exe".into());
            let args = vec!["/c".into(), "pnpm dev".into()];
            spawn_process(
                rt,
                name,
                Tab::Vite,
                comspec,
                &args,
                &stack.join("admin"),
                &env,
                true,
            )?;
        }
        other => return Err(format!("unknown service: {other}")),
    }
    rt.log(Tab::Deploy, format!("==> {name} started"));
    Ok(())
}

pub fn start_service_async(rt: Runtime, paths: Paths, name: &'static str) {
    thread::spawn(move || {
        if let Err(e) = start_single_service(&rt, &paths, name) {
            rt.log(Tab::Deploy, format!("xx start {name} failed: {e}"));
        }
    });
}

pub fn stop_service_async(rt: Runtime, paths: Paths, name: &'static str) {
    thread::spawn(move || {
        rt.log(Tab::Deploy, format!("==> stopping {name}"));
        kill_tracked(&rt, &[name]);
        let env = base_env();
        match name {
            "admin-api" | "jobs-runner" | "devsync" => {
                let args = vec![
                    "/IM".to_string(),
                    format!("{name}.exe"),
                    "/F".to_string(),
                ];
                let _ = make_cmd("taskkill", &args, &paths.build, &env).output();
            }
            "vite" => kill_port(&paths, &env, ":5279"),
            _ => {}
        }
        rt.log(Tab::Deploy, format!("==> {name} stopped"));
    });
}

fn port_open(port: u16) -> bool {
    let addr = SocketAddr::from(([127, 0, 0, 1], port));
    TcpStream::connect_timeout(&addr, Duration::from_millis(1500)).is_ok()
}

fn start_monitor(rt: &Runtime, pg_port: u16, redis_port: u16) {
    let ready = rt.ready.clone();
    let monitor = rt.monitor.clone();
    thread::spawn(move || {
        while monitor.load(Ordering::Relaxed) {
            let state = [
                port_open(pg_port),
                port_open(redis_port),
                port_open(5280),
                port_open(8890),
                port_open(5279),
            ];
            *ready.lock().unwrap_or_else(|e| e.into_inner()) = state;
            for _ in 0..30 {
                if !monitor.load(Ordering::Relaxed) {
                    break;
                }
                thread::sleep(Duration::from_millis(100));
            }
        }
    });
}

pub fn stamp(line: &str) -> String {
    format!("[{}] {}", Local::now().format("%H:%M:%S"), line)
}
