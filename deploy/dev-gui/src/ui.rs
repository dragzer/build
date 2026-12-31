use crate::config::is_required_plugin;
use crate::orchestrate::{self, Phase, Tab};
use crate::theme::{Palette, ThemeChoice};
use crate::{DevGuiApp, READY_LABELS};
use eframe::egui::{
    self, Align2, Color32, FontId, Frame, Margin, RichText, Rounding, ScrollArea, Stroke,
    TextFormat, TextWrapMode,
};

/// Matches the eframe/egui dependency version.
const EGUI_VERSION: &str = "0.29.1";

pub fn render(app: &mut DevGuiApp, ctx: &egui::Context) {
    let s = app.lang.strings();
    let p = app.theme.palette();
    // Window title only shows the localized application name.
    let title = s.title;
    if title != app.last_title {
        app.last_title = title.to_string();
        ctx.send_viewport_cmd(egui::ViewportCommand::Title(title.to_string()));
    }

    draw_dialogs(app, ctx);

    egui::CentralPanel::default()
        .frame(
            Frame::none()
                .fill(p.bg)
                .inner_margin(Margin::symmetric(10.0, 7.0)),
        )
        .show(ctx, |ui| {
            ui.spacing_mut().item_spacing.y = 4.0;
            ui.spacing_mut().button_padding = egui::vec2(6.0, 2.0);
            draw_header(app, ui, ctx);
            ui.add_space(5.0);
            draw_configuration(app, ui);
            ui.add_space(5.0);
            draw_status(app, ui);
            ui.add_space(4.0);
            draw_tabs(app, ui);
            ui.add_space(3.0);
            draw_terminal(app, ui, ctx);
        });

    if app.startup_checking() {
        draw_startup_overlay(app, ctx);
    }
}

fn draw_header(app: &mut DevGuiApp, ui: &mut egui::Ui, ctx: &egui::Context) {
    let s = app.lang.strings();
    let p = app.theme.palette();
    ui.horizontal(|ui| {
        // Leftmost area of the language/theme bar: uptime + egui version
        // (replaces the removed bottom status bar).
        let uptime = app.started_at.map(|t| t.elapsed().as_secs()).unwrap_or(0);
        let h = uptime / 3600;
        let m = (uptime % 3600) / 60;
        let sec = uptime % 60;
        ui.label(
            RichText::new(format!(
                "{}: {h:02}:{m:02}:{sec:02}  ·  EGui v{}",
                s.uptime, EGUI_VERSION
            ))
            .size(12.0)
            .color(p.muted),
        );
        ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
            ui.spacing_mut().item_spacing.x = 5.0;
            if ui
                .add(
                    egui::Button::new(RichText::new(s.refresh).size(11.5))
                        .fill(p.chip)
                        .stroke(Stroke::new(1.0_f32, p.border))
                        .rounding(5.0),
                )
                .on_hover_text(s.refresh_tip)
                .clicked()
            {
                refresh_status_async(app.rt.clone(), app.paths.clone(), ctx.clone());
            }
            let theme_text = if app.theme == ThemeChoice::Dark {
                s.theme_dark
            } else {
                s.theme_light
            };
            if ui
                .add(
                    egui::Button::new(RichText::new(theme_text).size(11.5))
                        .fill(p.chip)
                        .stroke(Stroke::new(1.0_f32, p.border))
                        .rounding(5.0),
                )
                .clicked()
            {
                app.theme = app.theme.toggle();
                app.theme.apply(ctx);
                app.save_config();
            }
            if ui
                .add(
                    egui::Button::new(RichText::new(s.lang).size(11.5))
                        .fill(p.chip)
                        .stroke(Stroke::new(1.0_f32, p.border))
                        .rounding(5.0),
                )
                .clicked()
            {
                app.lang = app.lang.toggle();
                app.save_config();
            }
        });
    });
}

fn panel_card(ui: &mut egui::Ui, p: &Palette, content: impl FnOnce(&mut egui::Ui)) {
    Frame::none()
        .fill(p.card)
        .stroke(Stroke::new(1.0_f32, p.border))
        .rounding(Rounding::same(6.0))
        .inner_margin(Margin::symmetric(9.0, 6.0))
        .show(ui, |ui| {
            ui.set_width(ui.available_width());
            content(ui);
        });
}

/// Configuration toggles, plugin chips and the global start/stop + open
/// frontend buttons share a single horizontal row.
fn draw_configuration(app: &mut DevGuiApp, ui: &mut egui::Ui) {
    let s = app.lang.strings();
    let p = app.theme.palette();
    panel_card(ui, p, |ui| {
        ui.horizontal(|ui| {
            ui.spacing_mut().item_spacing.x = 6.0;
            ui.label(RichText::new(s.configuration).size(11.5).color(p.muted));
            ui.add_space(2.0);
            mode_pill(ui, s.skip_migrations, app.no_migrate, p, |_ui| {
                app.no_migrate = !app.no_migrate;
                app.save_config();
            });
            mode_pill(ui, s.zero_copy, app.zero_copy, p, |_ui| {
                app.zero_copy = !app.zero_copy;
                app.save_config();
            });
            ui.add_space(4.0);
            ui.label(RichText::new(s.plugins).size(11.5).color(p.muted));
            let entries: Vec<(String, bool)> = app.plugin_checks.clone();
            let mut changed = false;
            for (name, checked) in entries {
                if is_required_plugin(&name) {
                    Frame::none()
                        .fill(p.accent_bg)
                        .stroke(Stroke::new(1.0_f32, p.accent.gamma_multiply(0.7_f32)))
                        .rounding(4.0)
                        .inner_margin(Margin::symmetric(6.0, 2.0))
                        .show(ui, |ui| {
                            ui.label(RichText::new(&name).size(11.5).color(p.text))
                                .on_hover_text(s.required_plugin);
                        });
                    continue;
                }
                let chip = egui::Button::new(
                    RichText::new(if checked {
                        format!("{name}  ×")
                    } else {
                        format!("{name}  +")
                    })
                    .size(11.5)
                    .color(if checked { p.text } else { p.muted }),
                )
                .fill(if checked { p.accent_bg } else { p.chip })
                .stroke(Stroke::new(
                    1.0_f32,
                    if checked {
                        p.accent.gamma_multiply(0.7_f32)
                    } else {
                        p.border
                    },
                ))
                .rounding(4.0);
                if ui.add(chip).clicked() {
                    if let Some((_, c)) = app.plugin_checks.iter_mut().find(|(n, _)| n == &name) {
                        *c = !*c;
                        changed = true;
                    }
                }
            }
            if changed {
                app.save_config();
            }
            ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                ui.spacing_mut().item_spacing.x = 6.0;
                draw_global_buttons(app, ui);
            });
        });
    });
}

/// Shared visual state for the global (start/stop all) and per-service
/// (start/stop one) action buttons. Both in-progress states share the same amber
/// colour so "启动中" and "停止中" are visually unified.
#[derive(Clone, Copy, PartialEq, Eq)]
enum ActionState {
    Start,
    Stop,
    Starting,
    Stopping,
}

impl ActionState {
    fn busy(self) -> bool {
        matches!(self, Self::Starting | Self::Stopping)
    }

    fn color(self, p: &Palette) -> Color32 {
        match self {
            Self::Start => p.green,
            Self::Stop => p.red,
            Self::Starting | Self::Stopping => p.amber,
        }
    }

    fn glyph(self) -> &'static str {
        match self {
            Self::Start => "▶",
            Self::Stop => "■",
            Self::Starting | Self::Stopping => "⟳",
        }
    }

    fn label(self, s: &crate::i18n::Strings) -> String {
        match self {
            Self::Start => s.start.to_string(),
            Self::Stop => s.stop.to_string(),
            Self::Starting => s.starting.to_string(),
            Self::Stopping => s.stopping.to_string(),
        }
    }
}

fn busy_state(phase: Phase) -> Option<ActionState> {
    match phase {
        Phase::Starting => Some(ActionState::Starting),
        Phase::Stopping => Some(ActionState::Stopping),
        Phase::Idle | Phase::Running => None,
    }
}

/// Big button: start/stop the whole stack. Outside a global operation its
/// state follows the live service state, so individual toggles also keep it
/// accurate.
fn global_state(rt: &orchestrate::Runtime) -> ActionState {
    match rt.phase() {
        Phase::Starting => ActionState::Starting,
        Phase::Stopping => ActionState::Stopping,
        _ => {
            if rt.all_stopped() {
                ActionState::Start
            } else {
                ActionState::Stop
            }
        }
    }
}

/// Small button: start/stop a single service; mirrors the global busy state so
/// all buttons update together when starting/stopping everything.
fn service_state(app: &DevGuiApp, name: &str, phase: Phase) -> ActionState {
    if let Some(op) = app.rt.service_busy(name).and_then(busy_state) {
        return op;
    }
    if let Some(op) = busy_state(phase) {
        return op;
    }
    if app.rt.service_port_alive(name) {
        ActionState::Stop
    } else {
        ActionState::Start
    }
}

/// The single button style used by both big and small start/stop buttons.
fn action_button(
    state: ActionState,
    text: impl Into<String>,
    p: &Palette,
    min_size: Option<egui::Vec2>,
) -> egui::Button<'static> {
    let color = state.color(p);
    let mut btn = egui::Button::new(
        RichText::new(text.into())
            .size(12.0)
            .strong()
            .color(Color32::WHITE),
    )
    .fill(color)
    .stroke(Stroke::new(1.0_f32, color))
    .rounding(5.0);
    if let Some(min_size) = min_size {
        btn = btn.min_size(min_size);
    }
    btn
}

/// Re-probe ports and processes off the UI thread, then repaint so button
/// states and status text colours refresh immediately.
fn refresh_status_async(rt: orchestrate::Runtime, paths: crate::config::Paths, ctx: egui::Context) {
    std::thread::spawn(move || {
        orchestrate::refresh_status(&rt, &paths);
        ctx.request_repaint();
    });
}

/// Global stack toggle and frontend shortcut, placed on the configuration row.
fn draw_global_buttons(app: &mut DevGuiApp, ui: &mut egui::Ui) {
    let s = app.lang.strings();
    let p = app.theme.palette();
    // right_to_left: Open Frontend is added first so it appears rightmost.
    if ui
        .add(
            egui::Button::new(RichText::new(s.open_frontend).size(12.0))
                .fill(p.chip)
                .stroke(Stroke::new(1.0_f32, p.border))
                .rounding(5.0),
        )
        .clicked()
    {
        let _ = std::process::Command::new("explorer.exe")
            .arg("http://127.0.0.1:5279")
            .spawn();
    }
    let state = global_state(&app.rt);
    let btn = action_button(state, state.label(s), p, None);
    // Render busy states with the real colour instead of egui's disabled grey.
    if ui.add(btn).on_hover_text(state.label(s)).clicked() && !state.busy() {
        match state {
            ActionState::Start => {
                let sel = app.selection();
                app.rt.set_phase(Phase::Starting);
                orchestrate::start_async(app.rt.clone(), app.paths.clone(), sel);
            }
            ActionState::Stop => {
                app.rt.set_phase(Phase::Stopping);
                orchestrate::stop_async(app.rt.clone(), app.paths.clone());
            }
            ActionState::Starting | ActionState::Stopping => {}
        }
    }
}

fn mode_pill(
    ui: &mut egui::Ui,
    label: &str,
    active: bool,
    p: &Palette,
    on_click: impl FnOnce(&mut egui::Ui),
) {
    let dot = if active { "●" } else { "○" };
    let resp = ui.add(
        egui::Button::new(
            RichText::new(format!("{dot} {label}"))
                .size(12.5)
                .color(if active { Color32::WHITE } else { p.muted }),
        )
        .fill(if active { p.accent } else { p.chip })
        .stroke(Stroke::new(
            1.0_f32,
            if active { p.accent } else { p.border },
        ))
        .rounding(5.0),
    );
    if resp.clicked() {
        on_click(ui);
    }
}

/// Status pills and per-service toggles; global buttons live on the config row.
fn draw_status(app: &mut DevGuiApp, ui: &mut egui::Ui) {
    let p = app.theme.palette();
    let phase = app.rt.phase();
    let ready = app.rt.ready();
    panel_card(ui, p, |ui| {
        ui.horizontal(|ui| {
            ui.spacing_mut().item_spacing.x = 6.0;
            // Infra: status display only, framed like the other groups.
            infra_card(ui, READY_LABELS[0], ready[0], phase, p);
            infra_card(ui, READY_LABELS[1], ready[1], phase, p);
            ui.add_space(4.0);
            // Three toggleable services share the row with their icon inside the same border.
            service_card(
                app,
                ui,
                "admin-api",
                READY_LABELS[2],
                ready[2],
                Tab::AdminApi,
                phase,
                p,
            );
            service_card(
                app,
                ui,
                "jobs-runner",
                READY_LABELS[3],
                ready[3],
                Tab::JobsRunner,
                phase,
                p,
            );
            service_card(
                app,
                ui,
                "vite",
                READY_LABELS[4],
                ready[4],
                Tab::AdminWeb,
                phase,
                p,
            );
        });
    });
}

/// Keep postgres, redis and every service group at the exact same height.
const STATUS_MIN_HEIGHT: f32 = 20.0;

/// Shared border for status groups: no background fill, just the outline.
fn status_frame(p: &Palette) -> Frame {
    Frame::none()
        .stroke(Stroke::new(1.0_f32, p.border))
        .rounding(Rounding::same(5.0))
        .inner_margin(Margin::symmetric(4.0, 2.0))
}

fn status_text(label: &str, ready: bool, busy: bool, p: &Palette) -> RichText {
    let fg = if busy {
        p.amber
    } else if ready {
        p.green
    } else {
        p.muted
    };
    RichText::new(format!("● {label}")).size(11.5).color(fg)
}

/// Infra status group: same border and height, no operations.
fn infra_card(ui: &mut egui::Ui, label: &str, ready: bool, phase: Phase, p: &Palette) {
    status_frame(p).show(ui, |ui| {
        ui.set_min_height(STATUS_MIN_HEIGHT);
        ui.label(status_text(label, ready, busy_state(phase).is_some(), p));
    });
}

/// One toggleable service: status label and start/stop icon share one border.
fn service_card(
    app: &mut DevGuiApp,
    ui: &mut egui::Ui,
    name: &'static str,
    label: &str,
    ready: bool,
    tab: Tab,
    phase: Phase,
    p: &Palette,
) {
    let s = app.lang.strings();
    let state = service_state(app, name, phase);
    status_frame(p).show(ui, |ui| {
        ui.set_min_height(STATUS_MIN_HEIGHT);
        ui.spacing_mut().item_spacing.x = 4.0;
        ui.horizontal(|ui| {
            ui.label(status_text(label, ready, state.busy(), p));
            let btn = action_button(state, state.glyph(), p, Some(egui::vec2(20.0, 16.0)));
            let resp = ui.add(btn).on_hover_text(state.label(s));
            if resp.clicked() && !state.busy() {
                // Jump straight to the service console; orchestration also
                // mirrors start/stop messages into this service's tab.
                app.active_tab = tab;
                if state == ActionState::Stop {
                    orchestrate::stop_service_async(app.rt.clone(), app.paths.clone(), name);
                } else {
                    orchestrate::start_service_async(app.rt.clone(), app.paths.clone(), name);
                }
            }
        });
    });
}

fn draw_tabs(app: &mut DevGuiApp, ui: &mut egui::Ui) {
    let p = app.theme.palette();
    ui.horizontal(|ui| {
        ui.spacing_mut().item_spacing.x = 6.0;
        for tab in Tab::ALL {
            let active = app.active_tab == tab;
            let resp = ui.selectable_label(
                active,
                RichText::new(tab.display(app.lang))
                    .size(12.0)
                    .color(if active { p.accent } else { p.muted }),
            );
            if active {
                let r = resp.rect;
                ui.painter().line_segment(
                    [
                        egui::pos2(r.left(), r.bottom() + 2.0),
                        egui::pos2(r.right(), r.bottom() + 2.0),
                    ],
                    Stroke::new(2.0_f32, p.accent),
                );
            }
            if resp.clicked() {
                app.active_tab = tab;
            }
        }
    });
    ui.separator();
}

fn draw_terminal(app: &mut DevGuiApp, ui: &mut egui::Ui, ctx: &egui::Context) {
    let s = app.lang.strings();
    let p = app.theme.palette();
    let total_h = ui.available_height();
    // Toolbar only: the panel title was moved to the window title bar.
    ui.horizontal(|ui| {
        ui.spacing_mut().item_spacing.x = 6.0;
        ui.add(
            egui::TextEdit::singleline(&mut app.filter)
                .hint_text(s.filter_logs)
                .desired_width(180.0)
                .font(FontId::proportional(11.5)),
        );
        if ui.small_button(s.clear_logs).clicked() {
            app.logs[tab_index(app.active_tab)].clear();
        }
        let before = (app.auto_scroll, app.auto_wrap);
        ui.checkbox(&mut app.auto_scroll, s.auto_scroll);
        ui.checkbox(&mut app.auto_wrap, s.auto_wrap);
        if (app.auto_scroll, app.auto_wrap) != before {
            app.save_config();
        }
        if ui.small_button(s.copy_logs).clicked() {
            let text = app.logs[tab_index(app.active_tab)].join("\n");
            ctx.output_mut(|o| o.copied_text = text);
        }
        if let Some(proc) = app.rt.attached(app.active_tab) {
            ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                ui.label(
                    RichText::new(format!(":{} · {} · PID {}", proc.port, proc.name, proc.pid))
                        .size(11.0)
                        .color(p.muted),
                );
            });
        }
    });
    ui.add_space(3.0);
    let term_h = (total_h - 28.0).max(100.0);
    Frame::none()
        .fill(p.terminal_bg)
        .stroke(Stroke::new(1.0_f32, p.border))
        .rounding(Rounding::same(5.0))
        .inner_margin(Margin::symmetric(6.0, 4.0))
        .show(ui, |ui| {
            ui.set_width(ui.available_width());
            ScrollArea::both()
                .max_height(term_h)
                .auto_shrink([false, false])
                .stick_to_bottom(app.auto_scroll)
                .show(ui, |ui| {
                    ui.with_layout(
                        egui::Layout::top_down(egui::Align::LEFT).with_main_align(egui::Align::Min),
                        |ui| {
                            let lines = &app.logs[tab_index(app.active_tab)];
                            let job = build_job(lines, &app.filter, p);
                            let wrap_mode = if app.auto_wrap {
                                TextWrapMode::Wrap
                            } else {
                                TextWrapMode::Extend
                            };
                            ui.add(
                                egui::Label::new(job)
                                    .selectable(true)
                                    .wrap_mode(wrap_mode)
                                    .halign(egui::Align::LEFT),
                            );
                        },
                    );
                });
        });
}

fn build_job(lines: &[String], filter: &str, p: &Palette) -> egui::text::LayoutJob {
    let mut job = egui::text::LayoutJob::default();
    job.halign = egui::Align::LEFT;
    let needle = filter.trim().to_lowercase();
    let font = FontId::monospace(11.5);
    for line in lines {
        if !needle.is_empty() && !line.to_lowercase().contains(&needle) {
            continue;
        }
        let (prefix, body) = match line.strip_prefix('[') {
            Some(rest) => match rest.find("] ") {
                Some(end) => (&line[..end + 2], &line[end + 2..]),
                None => ("", line.as_str()),
            },
            None => ("", line.as_str()),
        };
        let color = line_color(body, p);
        if !prefix.is_empty() {
            job.append(
                prefix,
                0.0,
                TextFormat {
                    font_id: font.clone(),
                    color: p.muted,
                    ..Default::default()
                },
            );
        }
        job.append(
            body,
            0.0,
            TextFormat {
                font_id: font.clone(),
                color,
                ..Default::default()
            },
        );
        job.append(
            "\n",
            0.0,
            TextFormat {
                font_id: font.clone(),
                ..Default::default()
            },
        );
    }
    job
}

fn line_color(line: &str, p: &Palette) -> Color32 {
    let lower = line.to_lowercase();
    if lower.contains("xx ")
        || line.starts_with("err: ")
        || lower.contains("failed")
        || lower.contains("error")
    {
        p.red
    } else if line.contains("==> ") {
        p.accent
    } else if lower.contains("all services started")
        || lower.contains("done in")
        || line.contains("-> http")
        || lower.contains("ready")
    {
        p.green
    } else {
        p.log_text
    }
}

fn draw_dialogs(app: &mut DevGuiApp, ctx: &egui::Context) {
    let s = app.lang.strings();
    let p = app.theme.palette();
    if let Some(msg) = app.warning.clone() {
        modal_backdrop(ctx);
        let mut dismiss = false;
        standard_dialog(ctx, p, s.notice_title, "!", p.accent, &msg, |ui| {
            if ui.add(dialog_button(s.ok, true, p)).clicked() {
                dismiss = true;
            }
        });
        if dismiss || ctx.input(|i| i.key_pressed(egui::Key::Escape)) {
            app.warning = None;
        }
    } else if app.confirm_close {
        modal_backdrop(ctx);
        let mut cancel = false;
        let mut confirm = false;
        standard_dialog(ctx, p, s.close_title, "!", p.amber, s.close_warn, |ui| {
            // right_to_left: primary (rightmost) added first.
            if ui.add(dialog_button(s.close_anyway, true, p)).clicked() {
                confirm = true;
            }
            if ui.add(dialog_button(s.cancel, false, p)).clicked() {
                cancel = true;
            }
        });
        if cancel || ctx.input(|i| i.key_pressed(egui::Key::Escape)) {
            app.confirm_close = false;
        } else if confirm {
            app.confirm_close = false;
            app.allow_close = true;
            ctx.send_viewport_cmd(egui::ViewportCommand::Close);
        }
    }
}

/// Dim the main window and block pointer interaction while a modal dialog is up.
fn modal_backdrop(ctx: &egui::Context) {
    let rect = ctx.screen_rect();
    egui::Area::new(egui::Id::new("dev-gui-modal-backdrop"))
        .order(egui::Order::Middle)
        .fixed_pos(rect.min)
        .show(ctx, |ui| {
            ui.set_min_size(rect.size());
            let _ = ui.interact(rect, ui.id().with("dim"), egui::Sense::click_and_drag());
            ui.painter()
                .rect_filled(rect, 0.0, Color32::from_black_alpha(120));
        });
}

/// Full-window startup mask with a spinner, hidden once the probe completes.
fn draw_startup_overlay(app: &DevGuiApp, ctx: &egui::Context) {
    let s = app.lang.strings();
    let p = app.theme.palette();
    let rect = ctx.screen_rect();
    // Full-window dimming layer that blocks pointer input.
    egui::Area::new(egui::Id::new("dev-gui-startup-overlay"))
        .order(egui::Order::Foreground)
        .fixed_pos(rect.min)
        .show(ctx, |ui| {
            let resp = ui.allocate_response(rect.size(), egui::Sense::click_and_drag());
            ui.painter()
                .rect_filled(resp.rect, 0.0, Color32::from_black_alpha(150));
        });
    // Spinner + label anchored to the exact center of the viewport.
    egui::Area::new(egui::Id::new("dev-gui-startup-spinner"))
        .order(egui::Order::Foreground)
        .fixed_pos(rect.center())
        .anchor(Align2::CENTER_CENTER, egui::vec2(0.0, 0.0))
        .show(ctx, |ui| {
            ui.spacing_mut().item_spacing.x = 10.0;
            ui.horizontal(|ui| {
                ui.add(egui::Spinner::new().size(28.0).color(p.accent));
                ui.label(RichText::new(s.startup_checking).size(13.5).color(p.text));
            });
        });
}

/// Standard message box: title bar, severity icon, wrapped body, separator and
/// right-aligned action buttons.
fn standard_dialog(
    ctx: &egui::Context,
    p: &Palette,
    title: &str,
    icon: &str,
    icon_color: Color32,
    body: &str,
    buttons: impl FnOnce(&mut egui::Ui),
) {
    egui::Window::new(title)
        .order(egui::Order::Foreground)
        .collapsible(false)
        .resizable(false)
        .movable(false)
        .fixed_size(egui::vec2(440.0, 136.0))
        .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
        .frame(
            Frame::window(&ctx.style())
                .inner_margin(Margin::symmetric(16.0, 10.0))
                .rounding(Rounding::same(8.0))
                .stroke(Stroke::new(1.0_f32, p.border)),
        )
        .show(ctx, |ui| {
            ui.horizontal(|ui| {
                ui.spacing_mut().item_spacing.x = 12.0;
                // Circular severity icon: filled disc with centered glyph.
                let (rect, _) =
                    ui.allocate_exact_size(egui::vec2(34.0, 34.0), egui::Sense::hover());
                let center = rect.center();
                ui.painter().circle_filled(center, 17.0, icon_color);
                ui.painter().text(
                    center,
                    egui::Align2::CENTER_CENTER,
                    icon,
                    FontId::proportional(19.0),
                    Color32::WHITE,
                );
                ui.label(RichText::new(body).size(12.5).color(p.text));
            });
            ui.add_space(4.0);
            ui.separator();
            // Compact footer: vertical padding no larger than the title's.
            ui.add_space(4.0);
            // Align::Center is the cross (vertical) alignment here: egui's Button
            // uses the parent layout to center its label within the button rect.
            ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                ui.spacing_mut().item_spacing.x = 8.0;
                buttons(ui);
            });
        });
}

fn dialog_button<'a>(text: &'a str, primary: bool, p: &'static Palette) -> egui::Button<'a> {
    egui::Button::new(RichText::new(text).size(12.5).color(if primary {
        Color32::WHITE
    } else {
        p.text
    }))
    .fill(if primary { p.accent } else { p.chip })
    .stroke(Stroke::new(
        1.0_f32,
        if primary { p.accent } else { p.border },
    ))
    .rounding(5.0)
    .min_size(egui::vec2(78.0, 24.0))
}

fn tab_index(tab: Tab) -> usize {
    Tab::ALL.iter().position(|t| *t == tab).unwrap_or(0)
}
