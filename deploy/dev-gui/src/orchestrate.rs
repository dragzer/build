use crate::config::{self, is_required_plugin, Paths};
use crate::console;
use crate::filesync;
use crate::i18n::Lang;
use crate::infra::{self, InfraOptions};
use crate::procs;
use chrono::Local;
use std::collections::HashMap;
use std::ffi::OsStr;
use std::fs::{self, OpenOptions};
use std::io::{BufRead, BufReader, Read, Seek, SeekFrom, Write};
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

pub(crate) const CREATE_NO_WINDOW: u32 = 0x0800_0000;
const SERVICE_NAMES: [&str; 4] = ["file-sync", "admin-api", "jobs-runner", "vite"];

/// Staging trees live under `build/bin/.dev-staging` so everything generated
/// at dev time stays inside the already-ignored `bin` directory.
pub(crate) fn staging_root(paths: &Paths) -> PathBuf {
    paths.build.join("bin").join(".dev-staging")
}

/// External plugins to assemble/enable. `system` is the built-in host passed
/// via `dzb staging -system`, never via `dzb assemble -plugin`.
fn external_plugins(plugins: &[String]) -> Vec<String> {
    plugins
        .iter()
        .filter(|p| !is_required_plugin(p))
        .cloned()
        .collect()
}

/// Plugin list in canonical order: sorted, deduplicated, `system` first.
fn canonical_plugins(plugins: &[String]) -> Vec<String> {
    let mut ids: Vec<String> = plugins
        .iter()
        .map(|s| s.trim())
        .filter(|s| !s.is_empty())
        .map(str::to_string)
        .collect();
    ids.sort();
    ids.dedup();
    if let Some(pos) = ids.iter().position(|s| is_required_plugin(s)) {
        let required = ids.remove(pos);
        ids.insert(0, required);
    }
    ids
}

/// 64-bit FNV-1a: stable across runs and Rust versions, no external crate.
fn fnv1a_hash(text: &str) -> u64 {
    let mut hash: u64 = 0xcbf2_9ce4_8422_2325;
    for b in text.bytes() {
        hash ^= u64::from(b);
        hash = hash.wrapping_mul(0x0100_0000_01b3);
    }
    hash
}

/// Every staging directory is a fixed-length 16-hex FNV-1a hash of the
/// canonical plugin list, so Windows path/filename limits never depend on
/// how many plugins are selected. The hash -> plugin list mapping is kept in
/// `app.conf` for human inspection.
fn staging_dir_name(plugins: &[String]) -> String {
    let joined = canonical_plugins(plugins).join("-");
    format!("{:016x}", fnv1a_hash(&joined))
}

/// Record `<hash>=<plugin1,plugin2,...>` in `app.conf`, preserving other
/// config entries and previously recorded mappings so old staging trees
/// remain identifiable.
fn record_staging_map(paths: &Paths, plugins: &[String]) {
    let ids = canonical_plugins(plugins);
    let hash = staging_dir_name(&ids);
    let mut entries = config::staging_map_entries(paths);
    entries.retain(|(k, _)| k != &hash);
    entries.push((hash, ids.join(",")));
    entries.sort_by(|a, b| a.0.cmp(&b.0));
    config::replace_staging_map(paths, &entries);
}

/// Console destinations. `Global` and `Console` are internal sinks for
/// orchestration / infra and file-sync output; neither is rendered as a tab —
/// their messages are broadcast into every visible service tab.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum Tab {
    Global,
    Console,
    AdminApi,
    JobsRunner,
    AdminWeb,
}

impl Tab {
    /// Visible console tabs (excludes the internal `Global` and `Console` sinks).
    pub const ALL: [Tab; 3] = [Tab::AdminApi, Tab::JobsRunner, Tab::AdminWeb];

    /// Stable internal key, also used for log file names and process matching.
    pub fn label(self) -> &'static str {
        match self {
            Tab::Global => "global",
            Tab::Console => "console",
            Tab::AdminApi => "admin-api",
            Tab::JobsRunner => "jobs-runner",
            Tab::AdminWeb => "admin-web",
        }
    }

    /// Name shown in the console tab strip. All tabs use their stable key.
    pub fn display(self, _lang: Lang) -> &'static str {
        self.label()
    }

    /// Internal sinks whose messages appear in all visible tabs.
    pub fn broadcasts_to_all_tabs(self) -> bool {
        matches!(self, Tab::Global | Tab::Console)
    }
}

/// Console tab for a toggleable service. The internal service key stays `vite`
/// (pnpm/vite process matching) / `file-sync` (watcher exe and process
/// matching), while the UI calls this tab `console`.
pub fn tab_for_service(name: &str) -> Tab {
    match name {
        "file-sync" => Tab::Console,
        "admin-api" => Tab::AdminApi,
        "jobs-runner" => Tab::JobsRunner,
        "vite" => Tab::AdminWeb,
        _ => Tab::Global,
    }
}

#[derive(Clone, Debug)]
pub struct LogMsg {
    pub tab: Tab,
    pub line: String,
    /// true for orchestrator messages (prepend `[HH:mm:ss] `), false for process output.
    pub stamped: bool,
}

/// OS process discovered by listening port, shown in the log toolbar.
#[derive(Clone, Debug)]
pub(crate) struct AttachedProc {
    pub pid: u32,
    pub name: String,
    pub port: u16,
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
pub struct Selection {
    pub plugins: Vec<String>,
    pub no_migrate: bool,
}

/// Services that can be started/stopped individually from the status bar.
pub const TOGGLEABLE: [&str; 4] = ["file-sync", "admin-api", "jobs-runner", "vite"];

/// Shared state between the UI thread and the orchestration/monitor threads.
#[derive(Clone)]
pub struct Runtime {
    pub phase: Arc<Mutex<Phase>>,
    /// In-progress phase of individually started/stopped services (`Phase::Starting`
    /// or `Phase::Stopping`), so their small buttons share the global busy colour.
    busy: Arc<Mutex<HashMap<String, Phase>>>,
    pub ready: Arc<Mutex<[bool; 5]>>, // postgres, redis, admin-api, jobs-runner, vite
    /// Currently checked plugins, used when file-sync starts on its own.
    sync_plugins: Arc<Mutex<Vec<String>>>,
    procs: Arc<Mutex<HashMap<String, Child>>>,
    /// OS PIDs associated with each service, including processes from earlier
    /// GUI runs or spawned indirectly (air -> go binary, pnpm -> node vite).
    pids: Arc<Mutex<HashMap<String, Vec<u32>>>>,
    /// Stack root resolved by the last full start (staging dir or system checkout).
    stack: Arc<Mutex<Option<PathBuf>>>,
    /// `air` executable resolved by the last full start.
    air: Arc<Mutex<Option<String>>>,
    /// Stop flag for the in-process file-sync watcher.
    filesync: Arc<Mutex<Option<Arc<AtomicBool>>>>,
    /// Process currently owning each service port (found via netstat).
    attached: Arc<Mutex<HashMap<Tab, AttachedProc>>>,
    /// Persistent per-service stdout/stderr log files for replay after a GUI restart.
    logs_dir: PathBuf,
    tx: Sender<LogMsg>,
    monitor: Arc<AtomicBool>,
}

impl Runtime {
    pub fn new(paths: &Paths, monitor: bool) -> (Self, Receiver<LogMsg>) {
        let (tx, rx) = mpsc::channel();
        let rt = Self {
            phase: Arc::new(Mutex::new(Phase::Idle)),
            busy: Arc::new(Mutex::new(HashMap::new())),
            ready: Arc::new(Mutex::new([false; 5])),
            sync_plugins: Arc::new(Mutex::new(Vec::new())),
            procs: Arc::new(Mutex::new(HashMap::new())),
            pids: Arc::new(Mutex::new(HashMap::new())),
            stack: Arc::new(Mutex::new(None)),
            air: Arc::new(Mutex::new(None)),
            filesync: Arc::new(Mutex::new(None)),
            attached: Arc::new(Mutex::new(HashMap::new())),
            logs_dir: paths.build.join("bin").join("dev-gui").join("logs"),
            tx,
            monitor: Arc::new(AtomicBool::new(monitor)),
        };
        if monitor {
            // Link to services left running by an earlier GUI so single-service
            // restarts reuse the same staging tree and air executable.
            let snap = procs::snapshot();
            if let Some(stack) = procs::service_stack(&snap) {
                rt.set_stack(&stack);
            }
            if let Some(air) = procs::air_exe(&snap) {
                rt.set_air(&air);
            }
            start_monitor(
                &rt,
                config::pg_port(&paths.deploy),
                config::redis_port(&paths.deploy),
            );
            start_output_attacher(&rt);
        }
        (rt, rx)
    }

    pub fn phase(&self) -> Phase {
        *self.phase.lock().unwrap_or_else(|e| e.into_inner())
    }

    pub fn set_phase(&self, phase: Phase) {
        *self.phase.lock().unwrap_or_else(|e| e.into_inner()) = phase;
    }

    /// Mark a single service as starting/stopping so its button shares the
    /// in-progress colour of the global start/stop button.
    pub(crate) fn set_service_busy(&self, name: &str, phase: Option<Phase>) {
        let mut busy = self.busy.lock().unwrap_or_else(|e| e.into_inner());
        match phase {
            Some(p) => {
                busy.insert(name.to_string(), p);
            }
            None => {
                busy.remove(name);
            }
        }
    }

    pub(crate) fn service_busy(&self, name: &str) -> Option<Phase> {
        self.busy
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .get(name)
            .copied()
    }

    pub(crate) fn clear_service_busy(&self) {
        self.busy.lock().unwrap_or_else(|e| e.into_inner()).clear();
    }

    /// Probe ports immediately so button states and status text colours refresh
    /// right when a global start/stop finishes, instead of waiting for the
    /// monitor's next tick.
    pub(crate) fn refresh_ready(&self, pg_port: u16, redis_port: u16) {
        *self.ready.lock().unwrap_or_else(|e| e.into_inner()) = [
            port_open(pg_port),
            port_open(redis_port),
            port_open(5280),
            port_open(5890),
            port_open(5279),
        ];
    }

    pub fn ready(&self) -> [bool; 5] {
        *self.ready.lock().unwrap_or_else(|e| e.into_inner())
    }

    /// Update the checked plugin set; returns true when it changed.
    pub(crate) fn set_sync_plugins(&self, plugins: Vec<String>) -> bool {
        let mut guard = self.sync_plugins.lock().unwrap_or_else(|e| e.into_inner());
        if *guard == plugins {
            false
        } else {
            *guard = plugins;
            true
        }
    }

    pub(crate) fn sync_plugins(&self) -> Vec<String> {
        self.sync_plugins
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .clone()
    }

    /// Whether this GUI instance still owns a live stdout/stderr pipe for `name`.
    fn has_live_child(&self, name: &str) -> bool {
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

    /// Whether `name` has an alive tracked child or associated OS process
    /// (including services started before this GUI instance). For the icon and
    /// global start/stop state, use `service_port_alive` instead.
    pub fn service_running(&self, name: &str) -> bool {
        if name == "file-sync" && self.filesync_active() {
            return true;
        }
        if self.has_live_child(name) {
            return true;
        }
        self.pids
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .get(name)
            .is_some_and(|v| !v.is_empty())
    }

    pub(crate) fn filesync_active(&self) -> bool {
        self.filesync
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .as_ref()
            .is_some_and(|flag| !flag.load(Ordering::Relaxed))
    }

    fn set_filesync(&self, flag: Option<Arc<AtomicBool>>) {
        *self.filesync.lock().unwrap_or_else(|e| e.into_inner()) = flag;
    }

    fn clear_filesync(&self, flag: &Arc<AtomicBool>) {
        let mut guard = self.filesync.lock().unwrap_or_else(|e| e.into_inner());
        if guard.as_ref().is_some_and(|cur| Arc::ptr_eq(cur, flag)) {
            *guard = None;
        }
    }

    fn take_filesync(&self) -> Option<Arc<AtomicBool>> {
        self.filesync
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .take()
    }

    /// OS process currently found on the service's listening port.
    pub(crate) fn attached(&self, tab: Tab) -> Option<AttachedProc> {
        self.attached
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .get(&tab)
            .cloned()
    }

    fn set_attached(&self, tab: Tab, proc: Option<AttachedProc>) {
        let mut map = self.attached.lock().unwrap_or_else(|e| e.into_inner());
        match proc {
            Some(p) => {
                map.insert(tab, p);
            }
            None => {
                map.remove(&tab);
            }
        }
    }

    fn log_path(&self, tab: Tab) -> PathBuf {
        self.logs_dir.join(format!("{}.log", tab.label()))
    }

    /// Whether the service's port has a listening process. Drives the start/stop
    /// icon: when the port has no listener, show Start even if a parent process
    /// (air / cmd / pnpm) is still around.
    pub fn service_port_alive(&self, name: &str) -> bool {
        match name {
            "admin-api" => self.ready()[2],
            "jobs-runner" => self.ready()[3],
            "vite" => self.ready()[4],
            _ => self.service_running(name),
        }
    }

    /// Whether every individually toggleable service is stopped.
    pub fn all_stopped(&self) -> bool {
        TOGGLEABLE.iter().all(|name| !self.service_port_alive(name))
    }

    pub(crate) fn register_pid(&self, name: &str, pid: u32) {
        let mut pids = self.pids.lock().unwrap_or_else(|e| e.into_inner());
        let entry = pids.entry(name.to_string()).or_default();
        if !entry.contains(&pid) {
            entry.push(pid);
        }
    }

    pub(crate) fn take_pids(&self, name: &str) -> Vec<u32> {
        self.pids
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .remove(name)
            .unwrap_or_default()
    }

    pub(crate) fn clear_pids(&self) {
        self.pids.lock().unwrap_or_else(|e| e.into_inner()).clear();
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

    pub(crate) fn log(&self, tab: Tab, msg: impl Into<String>) {
        log_to(&self.tx, tab, msg);
    }

    pub(crate) fn log_raw(&self, tab: Tab, msg: impl Into<String>) {
        let _ = self.tx.send(LogMsg {
            tab,
            line: msg.into(),
            stamped: false,
        });
    }

    pub(crate) fn watch(&self, child: &mut Child, tab: Tab) {
        watch_outputs(child, tab, &self.tx, None);
    }
}

fn log_to(tx: &Sender<LogMsg>, tab: Tab, msg: impl Into<String>) {
    let _ = tx.send(LogMsg {
        tab,
        line: msg.into(),
        stamped: true,
    });
}

pub(crate) fn make_cmd(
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
pub(crate) fn base_env() -> Vec<(&'static str, String)> {
    let go_bin = std::env::var_os("USERPROFILE")
        .map(|home| PathBuf::from(home).join("go").join("bin"))
        .unwrap_or_else(|| PathBuf::from(r"C:\go\bin"));
    let path = format!(
        "{};{}",
        go_bin.display(),
        std::env::var("PATH").unwrap_or_default()
    );
    vec![("PATH", path), ("NO_COLOR", "1".into())]
}

/// Decode raw process output: UTF-8 first (Node/pnpm/vite), falling back to the
/// Windows ANSI codepage (GBK) for cmd.exe / Go messages on Chinese Windows.
fn decode_output(bytes: &[u8]) -> String {
    #[cfg(windows)]
    {
        match std::str::from_utf8(bytes) {
            Ok(s) => s.to_string(),
            Err(_) => decode_ansi(bytes),
        }
    }
    #[cfg(not(windows))]
    {
        String::from_utf8_lossy(bytes).into_owned()
    }
}

#[cfg(windows)]
fn decode_ansi(bytes: &[u8]) -> String {
    use std::ffi::OsString;
    use std::os::windows::ffi::OsStringExt;
    extern "system" {
        fn MultiByteToWideChar(
            code_page: u32,
            flags: u32,
            multi_byte_str: *const u8,
            cb_multi_byte: i32,
            wide_char_str: *mut u16,
            cch_wide_char: i32,
        ) -> i32;
    }
    const CP_ACP: u32 = 0;
    unsafe {
        let len = MultiByteToWideChar(
            CP_ACP,
            0,
            bytes.as_ptr(),
            bytes.len() as i32,
            std::ptr::null_mut(),
            0,
        );
        if len <= 0 {
            return String::from_utf8_lossy(bytes).into_owned();
        }
        let mut buf = vec![0u16; len as usize];
        let n = MultiByteToWideChar(
            CP_ACP,
            0,
            bytes.as_ptr(),
            bytes.len() as i32,
            buf.as_mut_ptr(),
            len,
        );
        if n <= 0 {
            return String::from_utf8_lossy(bytes).into_owned();
        }
        buf.truncate(n as usize);
        OsString::from_wide(&buf).to_string_lossy().into_owned()
    }
}

/// Strip ANSI terminal escape sequences (vite/pnpm color codes) and normalize
/// symbols that are missing from the CJK fallback font used by egui.
pub(crate) fn clean_log_line(raw: &str) -> String {
    let bytes = raw.as_bytes();
    let mut out = String::with_capacity(raw.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == 0x1b {
            i += 1;
            if i >= bytes.len() {
                break;
            }
            match bytes[i] {
                b'[' => {
                    // CSI sequence: parameters/intermediates then final 0x40..=0x7E
                    i += 1;
                    while i < bytes.len() && !(0x40..=0x7e).contains(&bytes[i]) {
                        i += 1;
                    }
                    i = (i + 1).min(bytes.len());
                }
                b']' => {
                    // OSC sequence: terminated by BEL or ST (ESC \)
                    i += 1;
                    while i < bytes.len() {
                        if bytes[i] == 0x07 {
                            i += 1;
                            break;
                        }
                        if bytes[i] == 0x1b && bytes.get(i + 1) == Some(&b'\\') {
                            i += 2;
                            break;
                        }
                        i += 1;
                    }
                }
                b'(' | b')' => i = (i + 2).min(bytes.len()),
                _ => i += 1,
            }
            continue;
        }
        let Some(ch) = raw[i..].chars().next() else {
            break;
        };
        i += ch.len_utf8();
        match ch {
            '➜' => out.push('→'),
            '✔' => out.push('✓'),
            '✖' => out.push('✗'),
            c if c.is_control() && !matches!(c, '\t' | '\n' | '\r') => {}
            c => out.push(c),
        }
    }
    out
}

/// Mirror process output to disk so a restarted GUI can replay the output of
/// services that are still listening on their ports.
struct LogFile {
    file: Option<fs::File>,
    bytes: u64,
}

impl LogFile {
    fn new(path: Option<PathBuf>) -> Self {
        let file = path.and_then(|p| {
            if let Some(parent) = p.parent() {
                let _ = fs::create_dir_all(parent);
            }
            OpenOptions::new().create(true).append(true).open(p).ok()
        });
        Self { file, bytes: 0 }
    }

    fn append(&mut self, text: &str) {
        const MAX_BYTES: u64 = 8 * 1024 * 1024;
        if self.bytes > MAX_BYTES {
            return;
        }
        if let Some(f) = self.file.as_mut() {
            let line = format!("{text}\n");
            if f.write_all(line.as_bytes()).is_ok() {
                self.bytes += line.len() as u64;
            }
        }
    }
}

fn spawn_reader<R: Read + Send + 'static>(
    reader: R,
    tab: Tab,
    prefix: &'static str,
    tx: Sender<LogMsg>,
    log_file: Option<PathBuf>,
) {
    thread::spawn(move || {
        let mut reader = BufReader::new(reader);
        let mut sink = LogFile::new(log_file);
        let mut buf: Vec<u8> = Vec::new();
        loop {
            buf.clear();
            match reader.read_until(b'\n', &mut buf) {
                Ok(0) | Err(_) => break,
                Ok(_) => {
                    while matches!(buf.last(), Some(b'\n' | b'\r')) {
                        buf.pop();
                    }
                    let decoded = clean_log_line(&decode_output(&buf));
                    let text = if prefix.is_empty() {
                        decoded
                    } else {
                        format!("{prefix}{decoded}")
                    };
                    sink.append(&text);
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

fn watch_outputs(child: &mut Child, tab: Tab, tx: &Sender<LogMsg>, log_file: Option<PathBuf>) {
    if let Some(out) = child.stdout.take() {
        spawn_reader(out, tab, "", tx.clone(), log_file.clone());
    }
    if let Some(err) = child.stderr.take() {
        spawn_reader(err, tab, "err: ", tx.clone(), log_file);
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
    // A new process generation starts a fresh persisted log for this service.
    let log_file = (tab != Tab::Global).then(|| rt.log_path(tab));
    if let Some(path) = &log_file {
        if let Some(parent) = path.parent() {
            let _ = fs::create_dir_all(parent);
        }
        let _ = fs::write(path, "");
    }
    let mut child = make_cmd(exe, args, cwd, env)
        .spawn()
        .map_err(|e| format!("spawn {name}: {e}"))?;
    watch_outputs(&mut child, tab, &rt.tx, log_file);
    if track {
        rt.register_pid(name, child.id());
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
    rt.log(Tab::Global, format!("==> {title}"));
    let mut child = make_cmd(exe, args, cwd, env)
        .spawn()
        .map_err(|e| format!("spawn {title}: {e}"))?;
    watch_outputs(&mut child, Tab::Global, &rt.tx, None);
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
    // `devsync.exe` is kept only to clean up leftovers from older dev-gui runs.
    for exe in ["devsync.exe", "air.exe", "admin-api.exe", "jobs-runner.exe"] {
        let args = vec!["/IM".to_string(), exe.to_string(), "/F".to_string()];
        let _ = make_cmd("taskkill", &args, &paths.build, env).output();
    }

    let air_filter = "*air*win*toml*";
    let node_filter = "*vite*";
    let admin_pattern = format!("*{}*", paths.root.join("system").join("admin").display());
    let staging_pattern = format!("*{}*", staging_root(paths).display());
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

/// air is launched with cwd `<stack>/server` and `-f .dev-local/<svc>.yaml`.
/// Check the rendered config before spawning so a deleted or unrendered
/// `.dev-local` produces an actionable error instead of an air rebuild failure.
fn ensure_host_config(stack: &Path, service: &str) -> Result<(), String> {
    let cfg = stack
        .join("server")
        .join(".dev-local")
        .join(format!("{service}.yaml"));
    if !cfg.is_file() {
        return Err(format!(
            "missing {}; start the full stack to render host configs",
            cfg.display()
        ));
    }
    Ok(())
}

fn start_stack(rt: &Runtime, paths: &Paths, sel: &Selection) -> Result<(), String> {
    let env: Vec<(&str, String)> = base_env();

    rt.log(Tab::Global, "==> stopping previous services (if any)");
    kill_tracked(rt, &SERVICE_NAMES);
    stop_sweep(paths, &env);
    rt.clear_pids();

    let plugins = &sel.plugins;
    rt.set_sync_plugins(plugins.clone());
    if !plugins.is_empty() {
        rt.log(Tab::Global, format!("plugins: {}", plugins.join(", ")));
    } else {
        rt.log(Tab::Global, "mode: raw (system checkout only, no staging)");
    }

    // ---- assemble the staging tree ----
    let mut stack = paths.root.join("system");
    let mut staging_plugins = String::new();
    if !plugins.is_empty() {
        let stage_name = staging_dir_name(plugins);
        record_staging_map(paths, plugins);
        let staging = staging_root(paths).join(&stage_name);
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

        for pl in external_plugins(plugins) {
            let repo_dir = paths.root.join(&pl);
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
        staging_plugins = external_plugins(plugins).join(",");
    }

    // ---- infra: postgres/redis, migrations, config rendering ----
    rt.log(
        Tab::Global,
        "==> infra: postgres/redis, migrations, config rendering",
    );
    infra::run(
        rt,
        &paths.deploy,
        &InfraOptions {
            down: false,
            no_migrate: sel.no_migrate,
            enable_plugins: staging_plugins
                .split(',')
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .map(str::to_string)
                .collect(),
            stack: stack.clone(),
        },
    )?;

    // air runs with cwd `<stack>/server` and `-f .dev-local/<svc>.yaml`;
    // fail early instead of letting air rebuild into a missing config error.
    for svc in ["admin-api", "jobs-runner"] {
        ensure_host_config(&stack, svc)?;
    }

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

    // ---- file-sync (in-process) ----
    if !staging_plugins.is_empty() {
        // Remove legacy binary/log so no stale watcher remains.
        let _ = fs::remove_file(paths.build.join("bin").join("devsync.exe"));
        let _ = fs::remove_file(paths.build.join("bin").join("file-sync.exe"));
        let _ = fs::remove_file(
            paths
                .build
                .join("bin")
                .join("dev-gui")
                .join("logs")
                .join("devsync.log"),
        );
        let plugins = filesync::split_ids(&staging_plugins);
        start_file_sync(rt, paths, plugins)?;
    }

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
    rt.log(Tab::Global, "==> starting services");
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
        Tab::AdminWeb,
        comspec,
        &["/c".into(), "pnpm dev".into()],
        &admin_dir,
        &env,
        true,
    )?;

    rt.log(Tab::Global, format!("stack root -> {}", stack.display()));
    rt.log(
        Tab::Global,
        "admin-api   -> http://127.0.0.1:5280/api/ready",
    );
    rt.log(
        Tab::Global,
        "jobs-runner -> http://127.0.0.1:5890/api/ready",
    );
    rt.log(
        Tab::Global,
        "frontend    -> http://127.0.0.1:5279  (api proxied to 5280)",
    );
    rt.log(Tab::Global, "==> all services started");
    Ok(())
}

fn stop_stack(rt: &Runtime, paths: &Paths) -> Result<(), String> {
    rt.log(Tab::Global, "==> stopping dev stack");
    let mut env: Vec<(&str, String)> = Vec::new();
    if let Ok(path) = std::env::var("PATH") {
        env.push(("PATH", path));
    }
    kill_tracked(rt, &SERVICE_NAMES);
    stop_file_sync(rt);
    stop_sweep(paths, &env);
    rt.clear_pids();

    let mut cands = vec![paths.root.join("system").join("server").join(".dev-local")];
    if let Ok(entries) = fs::read_dir(staging_root(paths)) {
        for entry in entries.flatten() {
            cands.push(entry.path().join("server").join(".dev-local"));
        }
    }
    for c in cands {
        if c.exists() {
            let _ = fs::remove_dir_all(&c);
        }
    }

    infra::run(
        rt,
        &paths.deploy,
        &InfraOptions {
            down: true,
            no_migrate: false,
            enable_plugins: Vec::new(),
            stack: rt.stack_path().unwrap_or_else(|| paths.root.join("system")),
        },
    )?;
    rt.log(Tab::Global, "==> dev stack stopped");
    Ok(())
}

pub fn start_async(rt: Runtime, paths: Paths, sel: Selection) {
    thread::spawn(move || {
        rt.clear_service_busy();
        rt.set_phase(Phase::Starting);
        let pg = config::pg_port(&paths.deploy);
        let redis = config::redis_port(&paths.deploy);
        if let Err(e) = start_stack(&rt, &paths, &sel) {
            rt.log(Tab::Global, format!("xx start failed: {e}"));
            kill_tracked(&rt, &SERVICE_NAMES);
            rt.refresh_ready(pg, redis);
            rt.set_phase(Phase::Idle);
        } else {
            rt.refresh_ready(pg, redis);
            rt.set_phase(Phase::Running);
        }
    });
}

pub fn stop_async(rt: Runtime, paths: Paths) {
    thread::spawn(move || {
        rt.clear_service_busy();
        rt.set_phase(Phase::Stopping);
        let pg = config::pg_port(&paths.deploy);
        let redis = config::redis_port(&paths.deploy);
        if let Err(e) = stop_stack(&rt, &paths) {
            rt.log(Tab::Global, format!("xx stop error: {e}"));
        }
        rt.refresh_ready(pg, redis);
        rt.set_phase(Phase::Idle);
    });
}

/// Keeps a single service's busy marker set for the whole async operation,
/// clearing it even if the worker exits early or panics.
struct ServiceBusyGuard {
    rt: Runtime,
    name: &'static str,
}

impl ServiceBusyGuard {
    fn new(rt: Runtime, name: &'static str, phase: Phase) -> Self {
        rt.set_service_busy(name, Some(phase));
        Self { rt, name }
    }
}

impl Drop for ServiceBusyGuard {
    fn drop(&mut self) {
        self.rt.set_service_busy(self.name, None);
    }
}

/// Write single-service orchestration messages into that service's console
/// tab, so clicking its icon shows immediate feedback in the activated tab.
fn log_service(rt: &Runtime, name: &str, msg: impl Into<String>) {
    rt.log(tab_for_service(name), msg);
}

/// Start the in-process file-sync watcher, mirroring source trees into the
/// staging directory resolved by the last full start.
fn start_file_sync(rt: &Runtime, paths: &Paths, plugins: Vec<String>) -> Result<(), String> {
    if rt.filesync_active() {
        return Ok(());
    }
    let staging = rt
        .stack_path()
        .filter(|p| p != &paths.root.join("system"))
        .ok_or("staging tree unavailable; start the dev stack first")?;
    // Validate mappings synchronously so an invalid setup fails before spawning.
    filesync::validate(&paths.root, &staging, &plugins)?;
    let root = paths.root.clone();
    let stop = Arc::new(AtomicBool::new(false));
    rt.set_filesync(Some(stop.clone()));
    let rt_thread = rt.clone();
    thread::spawn(move || {
        filesync::run(&root, &staging, &plugins, &stop, |line| {
            rt_thread.log_raw(Tab::Console, line);
        });
        rt_thread.clear_filesync(&stop);
    });
    Ok(())
}

/// Signal the in-process file-sync watcher to stop.
fn stop_file_sync(rt: &Runtime) -> bool {
    if let Some(flag) = rt.take_filesync() {
        flag.store(true, Ordering::Relaxed);
        true
    } else {
        false
    }
}

/// Start one of the toggleable services on its own, reusing the stack root and
/// air config resolved by the last full start. `file-sync` uses the currently
/// checked plugins so starting it after changing the selection watches every
/// required source tree.
fn start_single_service(rt: &Runtime, paths: &Paths, name: &str) -> Result<(), String> {
    if rt.service_port_alive(name) {
        return Ok(());
    }
    log_service(rt, name, format!("==> starting {name}"));
    let env = base_env();
    let stack = rt.stack_path().unwrap_or_else(|| paths.root.join("system"));
    match name {
        "file-sync" => {
            let plugins = external_plugins(&rt.sync_plugins());
            if plugins.is_empty() || stack == paths.root.join("system") {
                log_service(rt, name, "==> file-sync skipped: raw mode (select plugins)");
                return Ok(());
            }
            start_file_sync(rt, paths, plugins)?;
        }
        "admin-api" | "jobs-runner" => {
            ensure_host_config(&stack, name)?;
            let air = rt
                .air_path()
                .or_else(|| which("air", &paths.build, &env))
                .ok_or("air not found; run 启动 first")?;
            let cfg = paths.air_config(&format!("{name}.toml"));
            let args = vec!["-c".into(), cfg.display().to_string()];
            spawn_process(
                rt,
                name,
                tab_for_service(name),
                air,
                &args,
                &stack.join("server"),
                &env,
                true,
            )?;
        }
        "vite" => {
            let comspec = std::env::var("ComSpec").unwrap_or_else(|_| "cmd.exe".into());
            let args = vec!["/c".into(), "pnpm dev".into()];
            spawn_process(
                rt,
                name,
                Tab::AdminWeb,
                comspec,
                &args,
                &stack.join("admin"),
                &env,
                true,
            )?;
        }
        other => return Err(format!("unknown service: {other}")),
    }
    log_service(rt, name, format!("==> {name} started"));
    Ok(())
}

pub fn start_service_async(rt: Runtime, paths: Paths, name: &'static str) {
    thread::spawn(move || {
        let _busy = ServiceBusyGuard::new(rt.clone(), name, Phase::Starting);
        if let Err(e) = start_single_service(&rt, &paths, name) {
            log_service(&rt, name, format!("xx start {name} failed: {e}"));
        }
    });
}

/// Restart the watcher when the checked plugin set changes while it is
/// running, so newly selected sources are mirrored immediately.
pub fn restart_file_sync_async(rt: Runtime, paths: Paths, plugins: Vec<String>) {
    thread::spawn(move || {
        let _busy = ServiceBusyGuard::new(rt.clone(), "file-sync", Phase::Starting);
        rt.set_sync_plugins(plugins);
        if !rt.service_running("file-sync") {
            return;
        }
        log_service(
            &rt,
            "file-sync",
            "==> restarting file-sync for mapping selection",
        );
        kill_tracked(&rt, &["file-sync"]);
        stop_file_sync(&rt);
        let extra = rt.take_pids("file-sync");
        let env = base_env();
        let _ = procs::kill_service("file-sync", &extra, &env);
        if let Err(e) = start_single_service(&rt, &paths, "file-sync") {
            log_service(
                &rt,
                "file-sync",
                format!("xx restart file-sync failed: {e}"),
            );
        }
    });
}

pub fn stop_service_async(rt: Runtime, paths: Paths, name: &'static str) {
    thread::spawn(move || {
        let _busy = ServiceBusyGuard::new(rt.clone(), name, Phase::Stopping);
        log_service(&rt, name, format!("==> stopping {name}"));
        kill_tracked(&rt, &[name]);
        if name == "file-sync" {
            stop_file_sync(&rt);
        }
        let extra = rt.take_pids(name);
        let env = base_env();
        // Stop the associated process tree first; fall back to image/port
        // sweep only when no associated process could be found.
        if !procs::kill_service(name, &extra, &env) {
            match name {
                "admin-api" | "jobs-runner" | "devsync" => {
                    let args = vec!["/IM".to_string(), format!("{name}.exe"), "/F".to_string()];
                    let _ = make_cmd("taskkill", &args, &paths.build, &env).output();
                }
                "vite" => kill_port(&paths, &env, ":5279"),
                _ => {}
            }
        }
        log_service(&rt, name, format!("==> {name} stopped"));
    });
}

fn port_open(port: u16) -> bool {
    let addr = SocketAddr::from(([127, 0, 0, 1], port));
    TcpStream::connect_timeout(&addr, Duration::from_millis(1500)).is_ok()
}

/// Keep the readiness lamps in sync with the actual listening ports.
/// Runs separately from the slower process-tree snapshot so the start/stop
/// icons flip within ~200ms of a service coming up or going down.
fn start_monitor(rt: &Runtime, pg_port: u16, redis_port: u16) {
    let ready = rt.ready.clone();
    let monitor = rt.monitor.clone();
    thread::spawn(move || {
        while monitor.load(Ordering::Relaxed) {
            *ready.lock().unwrap_or_else(|e| e.into_inner()) = [
                port_open(pg_port),
                port_open(redis_port),
                port_open(5280),
                port_open(5890),
                port_open(5279),
            ];
            for _ in 0..2 {
                if !monitor.load(Ordering::Relaxed) {
                    break;
                }
                thread::sleep(Duration::from_millis(100));
            }
        }
    });

    // Refresh associated OS PIDs every ~2s so a restarted GUI immediately sees
    // services started by earlier runs or spawned indirectly (air -> go binary,
    // pnpm -> node vite).
    let pid_rt = rt.clone();
    let pid_monitor = rt.monitor.clone();
    thread::spawn(move || {
        while pid_monitor.load(Ordering::Relaxed) {
            refresh_pids(&pid_rt);
            for _ in 0..20 {
                if !pid_monitor.load(Ordering::Relaxed) {
                    break;
                }
                thread::sleep(Duration::from_millis(100));
            }
        }
    });
}

/// Probe ports and process ownership on demand, keeping button states and
/// status text colours in sync with the real OS state.
pub fn refresh_status(rt: &Runtime, paths: &Paths) {
    rt.refresh_ready(
        config::pg_port(&paths.deploy),
        config::redis_port(&paths.deploy),
    );
    refresh_pids(rt);
}

fn refresh_pids(rt: &Runtime) {
    let snap = procs::snapshot();
    if rt.stack.lock().unwrap_or_else(|e| e.into_inner()).is_none() {
        if let Some(stack) = procs::service_stack(&snap) {
            *rt.stack.lock().unwrap_or_else(|e| e.into_inner()) = Some(stack);
        }
    }
    if rt.air.lock().unwrap_or_else(|e| e.into_inner()).is_none() {
        if let Some(air) = procs::air_exe(&snap) {
            *rt.air.lock().unwrap_or_else(|e| e.into_inner()) = Some(air);
        }
    }
    let mut map: HashMap<String, Vec<u32>> = HashMap::new();
    for name in ["admin-api", "jobs-runner", "vite", "file-sync", "devsync"] {
        map.insert(name.to_string(), procs::service_pids(&snap, name));
    }
    let mut dead = Vec::new();
    {
        let mut children = rt.procs.lock().unwrap_or_else(|e| e.into_inner());
        for (name, child) in children.iter_mut() {
            match child.try_wait() {
                Ok(None) => {
                    let entry = map.entry(name.clone()).or_default();
                    if !entry.contains(&child.id()) {
                        entry.push(child.id());
                    }
                }
                _ => dead.push(name.clone()),
            }
        }
        for name in dead {
            children.remove(&name);
        }
    }
    *rt.pids.lock().unwrap_or_else(|e| e.into_inner()) = map;
}

/// Incremental state for one service's port-based output echo.
#[derive(Default)]
struct AttachState {
    pid: Option<u32>,
    log_offset: u64,
    console_tail: Vec<String>,
    announced: bool,
}

/// Read lines appended to a mirrored service log since `offset`, returning the
/// new byte offset. Skips a partial first line if the offset lands mid-line.
fn read_log_tail(path: &Path, offset: u64) -> (Vec<String>, u64) {
    let Ok(meta) = fs::metadata(path) else {
        return (Vec::new(), offset);
    };
    let len = meta.len();
    let offset = if len < offset { 0 } else { offset };
    if len == offset {
        return (Vec::new(), offset);
    }
    let Ok(mut file) = fs::File::open(path) else {
        return (Vec::new(), offset);
    };
    // If the offset is mid-line, discard the partial remainder first.
    let mut aligned = true;
    if offset > 0 {
        let mut prev = [0u8; 1];
        aligned = file
            .seek(SeekFrom::Start(offset - 1))
            .and_then(|_| file.read_exact(&mut prev))
            .is_ok()
            && prev[0] == b'\n';
    }
    if file.seek(SeekFrom::Start(offset)).is_err() {
        return (Vec::new(), offset);
    }
    let mut bytes = Vec::new();
    if file.read_to_end(&mut bytes).is_err() {
        return (Vec::new(), offset);
    }
    let text = String::from_utf8_lossy(&bytes);
    let start = if aligned {
        0
    } else {
        match text.find('\n') {
            Some(i) => i + 1,
            None => return (Vec::new(), offset),
        }
    };
    let lines = text[start..]
        .lines()
        .map(clean_log_line)
        .filter(|l| !l.is_empty())
        .collect();
    (lines, len)
}

/// Given the previous console snapshot and the new one, return only the newly
/// appended lines (the console buffer is a ring and drops its oldest rows).
fn new_suffix_lines(prev: &[String], next: &[String]) -> Vec<String> {
    let max = prev.len().min(next.len()).min(400);
    for k in (1..=max).rev() {
        if prev[prev.len() - k..] == next[..k] {
            return next[k..].to_vec();
        }
    }
    if prev.is_empty() {
        return next
            .iter()
            .rev()
            .take(200)
            .cloned()
            .collect::<Vec<_>>()
            .into_iter()
            .rev()
            .collect();
    }
    // Buffer was cleared or replaced: show the most recent lines once.
    next.iter()
        .rev()
        .take(50)
        .cloned()
        .collect::<Vec<_>>()
        .into_iter()
        .rev()
        .collect()
}

/// Find the process listening on each service port and echo its output into the
/// matching log tab. Two sources are merged without duplication:
///   1. Per-service persistent log files (dev-gui-spawned services, including
///      processes left running after a GUI restart).
///   2. The live process's Windows console screen buffer (services started from
///      an external terminal whose stdout is not redirected).
/// While this GUI owns the service's stdout pipe, that pipe already streams
/// output into the tab, so the attacher only watches external / orphaned services.
fn attach_once(rt: &Runtime, states: &mut HashMap<Tab, AttachState>, tx: &Sender<LogMsg>) {
    for (name, port) in procs::SERVICE_PORTS {
        let tab = tab_for_service(name);
        let owned = rt.has_live_child(name);
        let pid = procs::port_listening_pids(port).first().copied();
        let Some(pid) = pid else {
            states.remove(&tab);
            rt.set_attached(tab, None);
            continue;
        };
        let st = states.entry(tab).or_default();
        if st.pid != Some(pid) {
            st.pid = Some(pid);
            st.log_offset = 0;
            st.console_tail.clear();
            st.announced = false;
        }
        let proc_name = if !st.announced {
            procs::process_name(&procs::snapshot(), pid)
        } else {
            None
        };
        rt.set_attached(
            tab,
            Some(AttachedProc {
                pid,
                name: proc_name.clone().unwrap_or_else(|| "process".into()),
                port,
            }),
        );

        let (file_lines, offset) = read_log_tail(&rt.log_path(tab), st.log_offset);
        st.log_offset = offset;
        if owned {
            // The GUI's own stdout pipe is already streaming this service;
            // keep the file offset current without echoing it.
            st.announced = true;
            st.console_tail.clear();
            continue;
        }
        let mut batch: Vec<LogMsg> = Vec::new();
        if !st.announced {
            let label = proc_name.unwrap_or_else(|| "process".into());
            batch.push(LogMsg {
                tab,
                line: format!("==> attached :{port} {label} (PID {pid})"),
                stamped: true,
            });
        }
        for line in file_lines {
            batch.push(LogMsg {
                tab,
                line,
                stamped: false,
            });
        }

        let console_lines = console::read_console_lines(pid);
        if !console_lines.is_empty() {
            let new_lines = if st.console_tail.is_empty() {
                let len = console_lines.len();
                console_lines[len.saturating_sub(200)..].to_vec()
            } else {
                new_suffix_lines(&st.console_tail, &console_lines)
            };
            st.console_tail = console_lines.into_iter().take(400).collect();
            for line in new_lines {
                batch.push(LogMsg {
                    tab,
                    line,
                    stamped: false,
                });
            }
        }

        let emitted = batch.len() > usize::from(!st.announced);
        if !st.announced && !emitted {
            batch.push(LogMsg {
                tab,
                line: "xx no output captured (stdout is redirected to another reader)".into(),
                stamped: true,
            });
        }
        st.announced = true;
        for msg in batch {
            let _ = tx.send(msg);
        }
    }
}

fn start_output_attacher(rt: &Runtime) {
    let monitor = rt.monitor.clone();
    let rt = rt.clone();
    thread::spawn(move || {
        let mut states: HashMap<Tab, AttachState> = HashMap::new();
        while monitor.load(Ordering::Relaxed) {
            attach_once(&rt, &mut states, &rt.tx);
            thread::sleep(Duration::from_millis(500));
        }
    });
}

/// Headless diagnostic: run one port->process output attachment cycle and print
/// the messages that would be sent to the log tabs.
pub fn attach_check(paths: &Paths) {
    let (rt, rx) = Runtime::new(paths, false);
    let mut states = HashMap::new();
    attach_once(&rt, &mut states, &rt.tx);
    drop(rt);
    for msg in rx.try_iter() {
        println!("[{}] {}", msg.tab.label(), msg.line);
    }
}

pub fn stamp(line: &str) -> String {
    format!("[{}] {}", Local::now().format("%H:%M:%S"), line)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn staging_root_lives_under_build_bin() {
        let root = PathBuf::from("C:/repo");
        let paths = Paths {
            deploy: root.join("build/deploy"),
            build: root.join("build"),
            root: root.clone(),
            config_dir: root.join("build/deploy/dev-gui/air"),
        };
        assert_eq!(staging_root(&paths), root.join("build/bin/.dev-staging"));
    }

    #[test]
    fn staging_dir_name_is_16_hex_hash_and_deterministic() {
        let short: Vec<String> = ["system", "member", "notice"]
            .iter()
            .map(|s| s.to_string())
            .collect();
        let mut reversed = short.clone();
        reversed.reverse();
        let name = staging_dir_name(&short);
        assert_eq!(name.len(), 16);
        assert!(name.chars().all(|c| c.is_ascii_hexdigit()));
        assert_eq!(name, staging_dir_name(&reversed));
        assert_ne!(name, staging_dir_name(&["system".into()]));

        let mut long: Vec<String> = vec!["system".into()];
        for i in 0..12 {
            long.push(format!("plugin-with-long-identifier-{i:02}"));
        }
        let long_name = staging_dir_name(&long);
        assert_eq!(long_name.len(), 16);
        assert!(long_name.chars().all(|c| c.is_ascii_hexdigit()));
    }

    #[test]
    fn record_staging_map_persists_hash_to_plugin_list() {
        let dir = std::env::temp_dir().join(format!("dev-gui-map-{}-{}", std::process::id(), "a"));
        let paths = Paths {
            deploy: dir.join("deploy"),
            build: dir.join("build"),
            root: dir.clone(),
            config_dir: dir.join("air"),
        };
        let _ = fs::remove_dir_all(&dir);
        let first: Vec<String> = ["notice", "system", "member"]
            .iter()
            .map(|s| s.to_string())
            .collect();
        let second: Vec<String> = vec!["system".into(), "social".into()];
        record_staging_map(&paths, &first);
        record_staging_map(&paths, &second);
        record_staging_map(&paths, &first); // repeated selection must not duplicate
        let text = fs::read_to_string(config::app_config_file(&paths)).unwrap();
        assert_eq!(
            text.lines()
                .filter(|l| l.starts_with(&staging_dir_name(&first)))
                .count(),
            1
        );
        assert!(text.contains(&format!(
            "{}=system,member,notice",
            staging_dir_name(&first)
        )));
        assert!(text.contains(&format!("{}=system,social", staging_dir_name(&second))));
        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn external_plugins_excludes_builtin_system() {
        let sel: Vec<String> = ["system", "member", "social"]
            .iter()
            .map(|s| s.to_string())
            .collect();
        assert_eq!(external_plugins(&sel), vec!["member", "social"]);
    }

    #[test]
    fn clean_log_line_strips_vite_ansi_and_normalizes_glyphs() {
        let raw = "  \x1b[32m\x1b[1mVITE\x1b[22m v8.2.2\x1b[39m  \x1b[2mready in \x1b[0m\x1b[1m763\x1b[22m\x1b[2m\x1b[0m ms\x1b[22m\n\x1b[32m➜\x1b[39m  \x1b[1mLocal\x1b[22m:   \x1b[36mhttp://localhost:5279/\x1b[39m";
        assert_eq!(
            clean_log_line(raw),
            "  VITE v8.2.2  ready in 763 ms\n→  Local:   http://localhost:5279/"
        );
    }

    #[test]
    fn clean_log_line_handles_osc_and_control_chars() {
        assert_eq!(
            clean_log_line("\x1b]0;vite\x07hello\r\x00 world"),
            "hello\r world"
        );
    }

    #[test]
    fn single_service_maps_to_its_console_tab() {
        assert_eq!(tab_for_service("file-sync"), Tab::Console);
        assert_eq!(tab_for_service("admin-api"), Tab::AdminApi);
        assert_eq!(tab_for_service("jobs-runner"), Tab::JobsRunner);
        assert_eq!(tab_for_service("vite"), Tab::AdminWeb);
        assert_eq!(Tab::AdminWeb.label(), "admin-web");
        assert_eq!(tab_for_service("unknown"), Tab::Global);
    }

    #[test]
    fn host_config_check_requires_rendered_yaml() {
        let dir = std::env::temp_dir().join(format!(
            "dev-gui-host-cfg-{}-{}",
            std::process::id(),
            Tab::AdminApi.label()
        ));
        let server = dir.join("server");
        let _ = fs::remove_dir_all(&dir);
        assert!(ensure_host_config(&dir, "admin-api").is_err());
        fs::create_dir_all(server.join(".dev-local")).unwrap();
        fs::write(server.join(".dev-local").join("admin-api.yaml"), "ok").unwrap();
        assert!(ensure_host_config(&dir, "admin-api").is_ok());
        assert!(ensure_host_config(&dir, "jobs-runner").is_err());
        let _ = fs::remove_dir_all(&dir);
    }

    #[test]
    fn global_log_sink_is_not_a_visible_tab() {
        assert_eq!(Tab::ALL.len(), 3);
        assert!(!Tab::ALL.contains(&Tab::Global));
        assert!(!Tab::ALL.contains(&Tab::Console));
        assert_eq!(Tab::ALL[0], Tab::AdminApi);
        assert!(Tab::Global.broadcasts_to_all_tabs());
        assert!(Tab::Console.broadcasts_to_all_tabs());
        assert!(!Tab::AdminApi.broadcasts_to_all_tabs());
    }

    #[test]
    fn console_tab_key_is_stable() {
        assert_eq!(Tab::Console.label(), "console");
        assert_eq!(Tab::Console.display(Lang::Zh), "console");
        assert_eq!(Tab::Console.display(Lang::En), "console");
        assert_eq!(Tab::AdminWeb.display(Lang::Zh), "admin-web");
        assert_eq!(Tab::AdminApi.display(Lang::En), "admin-api");
    }

    #[test]
    fn port_listener_and_file_sync_drive_global_state() {
        let (rt, _rx) = Runtime::new(&Paths::resolve(), false);
        assert!(rt.all_stopped());
        assert!(!rt.service_port_alive("jobs-runner"));
        rt.ready.lock().unwrap()[3] = true;
        assert!(rt.service_port_alive("jobs-runner"));
        assert!(!rt.all_stopped());
        rt.ready.lock().unwrap()[3] = false;
        assert!(rt.all_stopped());

        rt.register_pid("file-sync", 4242);
        assert!(rt.service_port_alive("file-sync"));
        assert!(!rt.all_stopped());
        assert_eq!(rt.take_pids("file-sync"), vec![4242]);
        assert!(rt.all_stopped());
    }

    #[test]
    fn dropping_runtime_clone_keeps_background_monitors_alive() {
        let (rt, _rx) = Runtime::new(&Paths::resolve(), true);
        let clone = rt.clone();
        drop(clone);
        assert!(rt.monitor.load(Ordering::Relaxed));
        rt.monitor.store(false, Ordering::Relaxed);
    }

    #[test]
    fn sync_plugin_selection_updates_only_on_change() {
        let (rt, _rx) = Runtime::new(&Paths::resolve(), false);
        assert!(rt.set_sync_plugins(vec!["member".into()]));
        assert!(!rt.set_sync_plugins(vec!["member".into()]));
        assert!(rt.set_sync_plugins(vec!["member".into(), "social".into()]));
        assert_eq!(rt.sync_plugins(), vec!["member", "social"]);
        assert!(!rt.set_sync_plugins(vec!["member".into(), "social".into()]));
    }

    #[test]
    fn new_suffix_lines_emits_only_appended_console_rows() {
        let prev = vec!["a".into(), "b".into()];
        assert_eq!(
            new_suffix_lines(&prev, &["a".into(), "b".into(), "c".into()]),
            vec!["c"]
        );
        assert_eq!(
            new_suffix_lines(&prev, &["b".into(), "c".into()]),
            vec!["c"]
        );
        assert_eq!(new_suffix_lines(&prev, &prev), Vec::<String>::new());
        assert_eq!(new_suffix_lines(&prev, &["x".into()]), vec!["x"]);
    }

    #[test]
    fn read_log_tail_is_incremental_and_handles_partial_lines() {
        let dir = std::env::temp_dir().join(format!("dev-gui-tail-{}", std::process::id()));
        let _ = fs::create_dir_all(&dir);
        let path = dir.join("svc.log");
        fs::write(&path, "line1\nline2\n").unwrap();
        let (lines, off1) = read_log_tail(&path, 0);
        assert_eq!(lines, vec!["line1", "line2"]);
        assert_eq!(off1, 12);
        assert_eq!(read_log_tail(&path, off1).0, Vec::<String>::new());

        let mut f = OpenOptions::new().append(true).open(&path).unwrap();
        f.write_all(b"line3\n").unwrap();
        drop(f);
        let (lines, off2) = read_log_tail(&path, off1);
        assert_eq!(lines, vec!["line3"]);
        assert_eq!(off2, 18);

        // Simulate a mid-line offset: skip the partial remainder.
        let (lines, _) = read_log_tail(&path, off1 + 2);
        assert_eq!(lines, Vec::<String>::new());
        fs::write(&path, "fresh\n").unwrap();
        let (lines, _) = read_log_tail(&path, off2);
        assert_eq!(lines, vec!["fresh"]);
        let _ = fs::remove_dir_all(&dir);
    }
}
