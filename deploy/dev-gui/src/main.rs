#![windows_subsystem = "windows"]

mod config;
mod i18n;
mod infra;
mod orchestrate;
mod theme;
mod ui;

use crate::config::{discover_editions, discover_plugins, Paths};
use crate::i18n::Lang;
use crate::infra::InfraOptions;
use crate::orchestrate::{stamp, LogMsg, Mode, Phase, Runtime, Selection, Tab};
use crate::theme::ThemeChoice;
use eframe::egui;
use std::env;
use std::path::PathBuf;
use std::sync::mpsc::Receiver;
use std::time::{Duration, Instant};

pub(crate) const READY_LABELS: [&str; 5] = [
    "postgres",
    "redis",
    "admin-api :5280",
    "jobs-runner :8890",
    "vite :5279",
];
const MAX_LOG_LINES: usize = 3000;
const FAVICON_PNG: &[u8] = include_bytes!("../assets/favicon.png");

#[derive(Clone, Copy, PartialEq, Eq)]
pub(crate) enum ModeChoice {
    Auto,
    Raw,
    Manual,
    Edition,
}

pub(crate) struct DevGuiApp {
    pub(crate) paths: Paths,
    pub(crate) rt: Runtime,
    pub(crate) rx: Receiver<LogMsg>,
    pub(crate) logs: [Vec<String>; 5],
    pub(crate) active_tab: Tab,
    pub(crate) mode: ModeChoice,
    pub(crate) plugin_checks: Vec<(String, bool)>,
    pub(crate) edition_names: Vec<String>,
    pub(crate) selected_edition: Option<String>,
    pub(crate) no_migrate: bool,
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
    pub(crate) icon: egui::TextureHandle,
}

impl DevGuiApp {
    fn new(paths: Paths, ctx: &egui::Context) -> Self {
        let (rt, rx) = Runtime::new(&paths, true);
        let plugin_checks = discover_plugins(&paths.root)
            .into_iter()
            .map(|name| (name, false))
            .collect();
        let edition_names = discover_editions(&paths.build);
        let icon_data =
            eframe::icon_data::from_png_bytes(FAVICON_PNG).expect("invalid favicon.png");
        let color_image = egui::ColorImage::from_rgba_unmultiplied(
            [icon_data.width as usize, icon_data.height as usize],
            &icon_data.rgba,
        );
        let icon = ctx.load_texture("favicon", color_image, egui::TextureOptions::LINEAR);
        Self {
            paths,
            rt,
            rx,
            logs: std::array::from_fn(|_| Vec::new()),
            active_tab: Tab::Deploy,
            mode: ModeChoice::Auto,
            plugin_checks,
            edition_names,
            selected_edition: None,
            no_migrate: false,
            warning: None,
            confirm_close: false,
            allow_close: false,
            filter: String::new(),
            auto_scroll: false,
            auto_wrap: true,
            lang: Lang::Zh,
            theme: ThemeChoice::Dark,
            started_at: None,
            last_title: String::new(),
            icon,
        }
    }

    fn drain_logs(&mut self) {
        while let Ok(msg) = self.rx.try_recv() {
            let lines = &mut self.logs[tab_index(msg.tab)];
            let text = if msg.stamped {
                stamp(&msg.line)
            } else {
                msg.line
            };
            lines.push(text);
            if lines.len() > MAX_LOG_LINES {
                lines.drain(..lines.len() - MAX_LOG_LINES);
            }
        }
    }

    pub(crate) fn selection(&mut self) -> Option<Selection> {
        let mode = match self.mode {
            ModeChoice::Auto => Mode::Auto,
            ModeChoice::Raw => Mode::Raw,
            ModeChoice::Manual => {
                let plugins: Vec<String> = self
                    .plugin_checks
                    .iter()
                    .filter(|(_, checked)| *checked)
                    .map(|(name, _)| name.clone())
                    .collect();
                if plugins.is_empty() {
                    self.warning = Some(self.lang.strings().warn_no_plugin.into());
                    return None;
                }
                Mode::Manual(plugins)
            }
            ModeChoice::Edition => match &self.selected_edition {
                Some(edition) => Mode::Edition(edition.clone()),
                None => {
                    self.warning = Some(self.lang.strings().warn_no_edition.into());
                    return None;
                }
            },
        };
        Some(Selection {
            mode,
            no_migrate: self.no_migrate,
        })
    }
}

impl eframe::App for DevGuiApp {
    fn update(&mut self, ctx: &egui::Context, _frame: &mut eframe::Frame) {
        self.drain_logs();
        ctx.request_repaint_after(Duration::from_millis(150));

        let phase = self.rt.phase();
        match phase {
            Phase::Running => {
                if self.started_at.is_none() {
                    self.started_at = Some(Instant::now());
                }
            }
            Phase::Idle => self.started_at = None,
            _ => {}
        }

        if ctx.input(|i| i.viewport().close_requested()) && phase.is_active() && !self.allow_close {
            ctx.send_viewport_cmd(egui::ViewportCommand::CancelClose);
            self.confirm_close = true;
        }

        ui::render(self, ctx);
    }
}

fn tab_index(tab: Tab) -> usize {
    Tab::ALL.iter().position(|t| *t == tab).unwrap_or(0)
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
        println!(
            "UI OK ({} plugins, {} editions)",
            discover_plugins(&paths.root).len(),
            discover_editions(&paths.build).len()
        );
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
    let native_options = eframe::NativeOptions {
        viewport: egui::ViewportBuilder::default()
            .with_inner_size([1060.0, 720.0])
            .with_min_inner_size([820.0, 560.0])
            .with_icon(std::sync::Arc::new(icon)),
        ..Default::default()
    };
    eframe::run_native(
        Lang::Zh.strings().title,
        native_options,
        Box::new(move |cc| {
            install_fonts(&cc.egui_ctx);
            ThemeChoice::Dark.apply(&cc.egui_ctx);
            Ok(Box::new(DevGuiApp::new(paths, &cc.egui_ctx)))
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
