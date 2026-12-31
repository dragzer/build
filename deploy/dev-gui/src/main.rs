#![windows_subsystem = "windows"]

mod config;
mod console;
mod filesync;
mod i18n;
mod infra;
mod orchestrate;
mod procs;
mod theme;
mod ui;

use crate::config::{discover_plugins, is_required_plugin, Paths, SavedConfig};
use crate::i18n::Lang;
use crate::infra::InfraOptions;
use crate::orchestrate::{stamp, LogMsg, Phase, Runtime, Selection, Tab};
use crate::theme::ThemeChoice;
use eframe::egui;
use std::env;
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{mpsc::Receiver, Arc};
use std::thread;
use std::time::{Duration, Instant};

pub(crate) const READY_LABELS: [&str; 5] = [
    "postgres",
    "redis",
    "admin-api :5280",
    "jobs-runner :5890",
    "admin-web :5279",
];
const MAX_LOG_LINES: usize = 3000;
const FAVICON_PNG: &[u8] = include_bytes!("../assets/favicon.png");

pub(crate) struct DevGuiApp {
    pub(crate) paths: Paths,
    pub(crate) rt: Runtime,
    pub(crate) rx: Receiver<LogMsg>,
    pub(crate) logs: [Vec<String>; 3],
    pub(crate) active_tab: Tab,
    pub(crate) plugin_checks: Vec<(String, bool)>,
    pub(crate) no_migrate: bool,
    pub(crate) zero_copy: bool,
    pub(crate) warning: Option<String>,
    pub(crate) confirm_close: bool,
    pub(crate) allow_close: bool,
    pub(crate) filter: String,
    pub(crate) auto_scroll: bool,
    pub(crate) auto_wrap: bool,
    pub(crate) lang: Lang,
    pub(crate) theme: ThemeChoice,
    pub(crate) started_at: Option<Instant>,
    pub(crate) last_title: String,
    /// True while the startup environment probe is running under the overlay.
    pub(crate) startup_checking: Arc<AtomicBool>,
}

impl DevGuiApp {
    fn new(paths: Paths, saved: SavedConfig) -> Self {
        let (rt, rx) = Runtime::new(&paths, true);
        let plugin_checks: Vec<(String, bool)> = discover_plugins(&paths.root)
            .into_iter()
            .map(|name| {
                let checked = is_required_plugin(&name)
                    || match &saved.plugins {
                        Some(names) => names.iter().any(|n| n == &name),
                        None => true,
                    };
                (name, checked)
            })
            .collect();
        let rt = {
            let initial: Vec<String> = plugin_checks
                .iter()
                .filter(|(_, checked)| *checked)
                .map(|(name, _)| name.clone())
                .collect();
            rt.set_sync_plugins(initial.clone());
            orchestrate::resume_zero_copy_watch(&rt, &paths, &initial);
            rt
        };
        let startup_checking = Arc::new(AtomicBool::new(true));
        start_startup_check(paths.clone(), rt.clone(), startup_checking.clone());
        Self {
            paths,
            rt,
            rx,
            logs: std::array::from_fn(|_| Vec::new()),
            active_tab: Tab::ALL[0],
            plugin_checks,
            no_migrate: saved.no_migrate,
            zero_copy: saved.zero_copy,
            warning: None,
            confirm_close: false,
            allow_close: false,
            filter: String::new(),
            auto_scroll: saved.auto_scroll,
            auto_wrap: saved.auto_wrap,
            lang: if saved.lang_zh { Lang::Zh } else { Lang::En },
            theme: if saved.theme_dark {
                ThemeChoice::Dark
            } else {
                ThemeChoice::Light
            },
            started_at: None,
            last_title: String::new(),
            startup_checking,
        }
    }

    fn drain_logs(&mut self) {
        while let Ok(msg) = self.rx.try_recv() {
            route_log(&mut self.logs, msg);
        }
    }

    fn startup_checking(&self) -> bool {
        self.startup_checking.load(Ordering::Relaxed)
    }

    /// Checked plugin IDs, always including the mandatory `system` core.
    fn checked_plugins(&self) -> Vec<String> {
        self.plugin_checks
            .iter()
            .filter(|(_, checked)| *checked)
            .map(|(name, _)| name.clone())
            .collect()
    }

    pub(crate) fn selection(&self) -> Selection {
        Selection {
            plugins: self.checked_plugins(),
            no_migrate: self.no_migrate,
            zero_copy: self.zero_copy,
        }
    }

    /// Persist the checked configuration and view preferences after every toggle.
    pub(crate) fn save_config(&self) {
        let plugins = self.checked_plugins();
        let changed = self.rt.set_sync_plugins(plugins.clone());
        if changed && !matches!(self.rt.phase(), Phase::Starting | Phase::Stopping) {
            orchestrate::restart_file_sync_async(
                self.rt.clone(),
                self.paths.clone(),
                plugins.clone(),
            );
        }
        SavedConfig {
            plugins: Some(plugins),
            no_migrate: self.no_migrate,
            zero_copy: self.zero_copy,
            auto_scroll: self.auto_scroll,
            auto_wrap: self.auto_wrap,
            lang_zh: self.lang == Lang::Zh,
            theme_dark: self.theme == ThemeChoice::Dark,
        }
        .save(&self.paths);
    }
}

impl eframe::App for DevGuiApp {
    fn update(&mut self, ctx: &egui::Context, _frame: &mut eframe::Frame) {
        self.drain_logs();
        let phase = self.rt.phase();
        if self.startup_checking() {
            ctx.request_repaint();
        } else {
            // Repaint fast while services are starting/running so logs and
            // lamps stay live; idle GUI only needs the once-a-second tick for
            // the uptime label and external state changes.
            let busy = phase.is_active() || !self.rt.all_stopped();
            let delay = if busy { 150 } else { 750 };
            ctx.request_repaint_after(Duration::from_millis(delay));
        }

        match phase {
            Phase::Running => {
                if self.started_at.is_none() {
                    self.started_at = Some(Instant::now());
                }
            }
            Phase::Idle => self.started_at = None,
            _ => {}
        }

        let services_alive = phase.is_active() || !self.rt.all_stopped();
        if ctx.input(|i| i.viewport().close_requested()) && services_alive && !self.allow_close {
            ctx.send_viewport_cmd(egui::ViewportCommand::CancelClose);
            self.confirm_close = true;
        }

        ui::render(self, ctx);
    }
}

fn tab_index(tab: Tab) -> usize {
    Tab::ALL.iter().position(|t| *t == tab).unwrap_or(0)
}

/// Probe the local dev environment while the startup overlay animates, then
/// signal the UI to hide it. Keeps the animation visible for a short minimum.
fn start_startup_check(paths: Paths, rt: Runtime, checking: Arc<AtomicBool>) {
    thread::spawn(move || {
        let started = Instant::now();
        let env_ok = paths.deploy.join(".env").is_file();
        let pg = config::pg_port(&paths.deploy);
        let redis = config::redis_port(&paths.deploy);
        let snap = crate::procs::snapshot();
        let _ = snap.len();
        let pg_up = !crate::procs::port_listening_pids(pg).is_empty();
        let redis_up = !crate::procs::port_listening_pids(redis).is_empty();
        rt.log(
            Tab::Global,
            format!(
                "==> startup check: .env={}, postgres :{pg}={}, redis :{redis}={}",
                if env_ok { "ok" } else { "missing" },
                if pg_up { "up" } else { "down" },
                if redis_up { "up" } else { "down" }
            ),
        );
        if let Some(remain) = Duration::from_millis(900).checked_sub(started.elapsed()) {
            thread::sleep(remain);
        }
        checking.store(false, Ordering::Relaxed);
    });
}

/// Route a log message: global orchestration/infra and file-sync messages are
/// broadcast into every visible service tab (there is no console tab), while
/// service output goes only to its own tab.
fn route_log(logs: &mut [Vec<String>; 3], msg: LogMsg) {
    let text = if msg.stamped {
        stamp(&msg.line)
    } else {
        msg.line
    };
    if msg.tab.broadcasts_to_all_tabs() {
        for lines in logs.iter_mut() {
            push_log(lines, text.clone());
        }
    } else {
        push_log(&mut logs[tab_index(msg.tab)], text);
    }
}

fn push_log(lines: &mut Vec<String>, line: String) {
    lines.push(line);
    if lines.len() > MAX_LOG_LINES {
        lines.drain(..lines.len() - MAX_LOG_LINES);
    }
}

/// Headless entrypoint for the dev infrastructure steps (no GUI window):
///   dev-gui.exe --infra-up [--no-migrate] [--enable-plugins a,b] [--stack-root <dir>]
///   dev-gui.exe --infra-down [--stack-root <dir>]
fn run_infra_cli(paths: &Paths, args: &[String]) -> eframe::Result {
    let down = args.iter().any(|a| a == "--infra-down");
    let mut no_migrate = false;
    let mut enable_plugins = String::new();
    let mut stack_root = None;
    let mut idx = 0;
    while idx < args.len() {
        match args[idx].as_str() {
            "--infra-up" | "--infra-down" => {}
            "--no-migrate" => no_migrate = true,
            "--enable-plugins" => {
                idx += 1;
                enable_plugins = args.get(idx).cloned().unwrap_or_default();
            }
            "--stack-root" => {
                idx += 1;
                stack_root = args.get(idx).map(PathBuf::from);
            }
            other if other.starts_with("--enable-plugins=") => {
                enable_plugins = other.trim_start_matches("--enable-plugins=").to_string();
            }
            other if other.starts_with("--stack-root=") => {
                stack_root = Some(PathBuf::from(other.trim_start_matches("--stack-root=")));
            }
            other => {
                eprintln!("unknown option: {other}");
                std::process::exit(2);
            }
        }
        idx += 1;
    }
    let stack = stack_root.unwrap_or_else(|| paths.root.join("system"));
    let (rt, rx) = Runtime::new(paths, false);
    let result = infra::run(
        &rt,
        &paths.deploy,
        &InfraOptions {
            down,
            no_migrate,
            enable_plugins: enable_plugins
                .split(',')
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .map(str::to_string)
                .collect(),
            stack,
        },
    );
    while let Ok(msg) = rx.try_recv() {
        let line = if msg.stamped {
            stamp(&msg.line)
        } else {
            msg.line
        };
        println!("{line}");
    }
    if let Err(e) = result {
        eprintln!("xx {e}");
        std::process::exit(1);
    }
    Ok(())
}

fn main() -> eframe::Result {
    let paths = Paths::resolve();
    let args: Vec<String> = env::args().skip(1).collect();
    if args.iter().any(|a| a == "--ui-check") {
        println!("UI OK ({} plugins)", discover_plugins(&paths.root).len());
        return Ok(());
    }
    if args.iter().any(|a| a == "--attach-check") {
        orchestrate::attach_check(&paths);
        return Ok(());
    }
    if args
        .iter()
        .any(|a| a == "--infra-up" || a == "--infra-down")
    {
        return run_infra_cli(&paths, &args);
    }

    // Rasterized from build/website/static/favicon.svg; also embedded into the
    // executable's Win32 icon resource by build.rs.
    let icon = eframe::icon_data::from_png_bytes(FAVICON_PNG).expect("invalid favicon.png");
    let saved = SavedConfig::load(&paths);
    if !config::app_config_file(&paths).exists() {
        saved.save(&paths);
    }
    let native_options = eframe::NativeOptions {
        viewport: egui::ViewportBuilder::default()
            .with_inner_size([1000.0, 660.0])
            .with_min_inner_size([780.0, 500.0])
            .with_icon(std::sync::Arc::new(icon)),
        ..Default::default()
    };
    eframe::run_native(
        Lang::Zh.strings().title,
        native_options,
        Box::new(move |cc| {
            install_fonts(&cc.egui_ctx);
            if saved.theme_dark {
                ThemeChoice::Dark.apply(&cc.egui_ctx);
            } else {
                ThemeChoice::Light.apply(&cc.egui_ctx);
            }
            Ok(Box::new(DevGuiApp::new(paths, saved)))
        }),
    )
}

/// egui's built-in fonts lack CJK glyphs; append a Windows Chinese TTF as fallback.
fn install_fonts(ctx: &egui::Context) {
    let mut fonts = egui::FontDefinitions::default();
    let candidates = [
        r"C:\Windows\Fonts\Deng.ttf",
        r"C:\Windows\Fonts\simhei.ttf",
        r"C:\Windows\Fonts\simsunb.ttf",
    ];
    for path in candidates {
        if let Ok(bytes) = std::fs::read(path) {
            fonts
                .font_data
                .insert("cjk".to_owned(), egui::FontData::from_owned(bytes));
            for family in [egui::FontFamily::Proportional, egui::FontFamily::Monospace] {
                if let Some(list) = fonts.families.get_mut(&family) {
                    list.push("cjk".to_owned());
                }
            }
            ctx.set_fonts(fonts);
            return;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn global_and_console_messages_broadcast_to_all_tabs() {
        let mut logs = std::array::from_fn(|_| Vec::new());
        route_log(
            &mut logs,
            LogMsg {
                tab: Tab::Global,
                line: "==> infra: postgres/redis".into(),
                stamped: false,
            },
        );
        route_log(
            &mut logs,
            LogMsg {
                tab: Tab::Console,
                line: "file-sync output".into(),
                stamped: false,
            },
        );
        for lines in &logs {
            assert_eq!(lines, &["==> infra: postgres/redis", "file-sync output"]);
        }
        route_log(
            &mut logs,
            LogMsg {
                tab: Tab::AdminApi,
                line: "api output".into(),
                stamped: false,
            },
        );
        assert_eq!(logs[tab_index(Tab::AdminApi)].len(), 3);
        assert_eq!(logs[tab_index(Tab::JobsRunner)].len(), 2);
        assert_eq!(logs[tab_index(Tab::AdminWeb)].len(), 2);
    }
}
