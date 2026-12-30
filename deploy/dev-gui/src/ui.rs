use crate::orchestrate::{Phase, Tab, TOGGLEABLE};
use crate::theme::{Palette, ThemeChoice};
use crate::{DevGuiApp, ModeChoice, READY_LABELS};
use eframe::egui::{
    self, Color32, FontId, Frame, Margin, RichText, Rounding, ScrollArea, Stroke, TextFormat,
    TextWrapMode,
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
                .inner_margin(Margin::symmetric(14.0, 10.0)),
        )
        .show(ctx, |ui| {
            draw_header(app, ui, ctx);
            ui.add_space(10.0);
            draw_configuration(app, ui);
            ui.add_space(8.0);
            draw_actions(app, ui);
            ui.add_space(8.0);
            draw_tabs(app, ui);
            ui.add_space(6.0);
            draw_terminal(app, ui, ctx);
        });
}

fn draw_header(app: &mut DevGuiApp, ui: &mut egui::Ui, ctx: &egui::Context) {
    let s = app.lang.strings();
    let p = app.theme.palette();
    ui.horizontal(|ui| {
        ui.add(egui::Image::from_texture(&app.icon).fit_to_exact_size(egui::vec2(26.0, 26.0)));
        ui.add_space(8.0);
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
            .size(13.0)
            .color(p.muted),
        );
        ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
            ui.spacing_mut().item_spacing.x = 6.0;
            let theme_text = if app.theme == ThemeChoice::Dark {
                s.theme_dark
            } else {
                s.theme_light
            };
            if ui
                .add(
                    egui::Button::new(RichText::new(theme_text).size(12.0))
                        .fill(p.chip)
                        .stroke(Stroke::new(1.0_f32, p.border))
                        .rounding(6.0),
                )
                .clicked()
            {
                app.theme = app.theme.toggle();
                app.theme.apply(ctx);
            }
            if ui
                .add(
                    egui::Button::new(RichText::new(s.lang).size(12.0))
                        .fill(p.chip)
                        .stroke(Stroke::new(1.0_f32, p.border))
                        .rounding(6.0),
                )
                .clicked()
            {
                app.lang = app.lang.toggle();
            }
        });
    });
}

fn card(ui: &mut egui::Ui, p: &Palette, title: &str, content: impl FnOnce(&mut egui::Ui)) {
    Frame::none()
        .fill(p.card)
        .stroke(Stroke::new(1.0_f32, p.border))
        .rounding(Rounding::same(8.0))
        .inner_margin(Margin::symmetric(12.0, 9.0))
        .show(ui, |ui| {
            ui.set_width(ui.available_width());
            ui.label(RichText::new(title).size(12.0).color(p.muted));
            ui.add_space(5.0);
            content(ui);
        });
}

fn draw_configuration(app: &mut DevGuiApp, ui: &mut egui::Ui) {
    let s = app.lang.strings();
    let p = app.theme.palette();
    card(ui, p, s.configuration, |ui| {
        ui.horizontal(|ui| {
            ui.spacing_mut().item_spacing.x = 8.0;
            mode_pill(
                ui,
                s.auto_discover,
                app.mode == ModeChoice::Auto,
                p,
                |_ui| {
                    app.mode = ModeChoice::Auto;
                },
            );
            mode_pill(ui, s.raw, app.mode == ModeChoice::Raw, p, |_ui| {
                app.mode = ModeChoice::Raw;
            });
            mode_pill(ui, s.skip_migrations, app.no_migrate, p, |_ui| {
                app.no_migrate = !app.no_migrate;
            });

            ui.add_space(4.0);
            ui.label(RichText::new(s.edition).size(12.0).color(p.muted));
            let selected = app.selected_edition.clone();
            let edition_resp = egui::ComboBox::from_id_salt("edition")
                .selected_text(selected.as_deref().unwrap_or(s.select))
                .width(110.0)
                .show_ui(ui, |ui| {
                    for name in &app.edition_names {
                        if ui
                            .selectable_value(&mut app.selected_edition, Some(name.clone()), name)
                            .clicked()
                        {
                            app.mode = ModeChoice::Edition;
                        }
                    }
                });
            if edition_resp.inner.is_some() && app.selected_edition.is_some() {
                app.mode = ModeChoice::Edition;
            }
        });

        ui.add_space(4.0);
        ui.horizontal_wrapped(|ui| {
            ui.spacing_mut().item_spacing.x = 6.0;
            ui.label(RichText::new(s.plugins).size(12.0).color(p.muted));
            let auto_mode = app.mode == ModeChoice::Auto;
            let entries: Vec<(String, bool)> = app.plugin_checks.clone();
            for (name, checked) in entries {
                let active = auto_mode || checked;
                let chip = egui::Button::new(
                    RichText::new(if active {
                        format!("{name}  ×")
                    } else {
                        format!("{name}  +")
                    })
                    .size(12.0)
                    .color(if active { p.text } else { p.muted }),
                )
                .fill(if active { p.accent_bg } else { p.chip })
                .stroke(Stroke::new(
                    1.0_f32,
                    if active {
                        p.accent.gamma_multiply(0.7_f32)
                    } else {
                        p.border
                    },
                ))
                .rounding(5.0);
                if ui.add(chip).clicked() {
                    if auto_mode {
                        app.mode = ModeChoice::Manual;
                        for (n, c) in &mut app.plugin_checks {
                            *c = n != &name;
                        }
                    } else {
                        if let Some((_, c)) = app.plugin_checks.iter_mut().find(|(n, _)| n == &name)
                        {
                            *c = !*c;
                        }
                        app.mode = ModeChoice::Manual;
                    }
                }
            }
        });
    });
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
        .rounding(6.0),
    );
    if resp.clicked() {
        on_click(ui);
    }
}

fn draw_actions(app: &mut DevGuiApp, ui: &mut egui::Ui) {
    let s = app.lang.strings();
    let p = app.theme.palette();
    card(ui, p, s.actions_status, |ui| {
        ui.horizontal_wrapped(|ui| {
            ui.spacing_mut().item_spacing.x = 6.0;
            let phase = app.rt.phase();
            let any_running = TOGGLEABLE.iter().any(|n| app.rt.service_running(n));
            let start = egui::Button::new(
                RichText::new(s.start)
                    .size(13.0)
                    .strong()
                    .color(Color32::WHITE),
            )
            .fill(p.green)
            .stroke(Stroke::new(1.0_f32, p.green))
            .rounding(6.0);
            if ui.add_enabled(phase == Phase::Idle, start).clicked() {
                if let Some(sel) = app.selection() {
                    app.rt.set_phase(Phase::Starting);
                    crate::orchestrate::start_async(app.rt.clone(), app.paths.clone(), sel);
                }
            }
            let stop = egui::Button::new(
                RichText::new(s.stop)
                    .size(13.0)
                    .strong()
                    .color(Color32::WHITE),
            )
            .fill(p.red)
            .stroke(Stroke::new(1.0_f32, p.red))
            .rounding(6.0);
            if ui
                .add_enabled(phase == Phase::Running || any_running, stop)
                .clicked()
            {
                app.rt.set_phase(Phase::Stopping);
                crate::orchestrate::stop_async(app.rt.clone(), app.paths.clone());
            }
            if ui
                .add(
                    egui::Button::new(RichText::new(s.open_frontend).size(13.0))
                        .fill(p.chip)
                        .stroke(Stroke::new(1.0_f32, p.border))
                        .rounding(6.0),
                )
                .clicked()
            {
                let _ = std::process::Command::new("explorer.exe")
                    .arg("http://127.0.0.1:5279")
                    .spawn();
            }
        });

        ui.add_space(6.0);
        ui.horizontal_wrapped(|ui| {
            ui.spacing_mut().item_spacing.x = 6.0;
            let phase = app.rt.phase();
            let ready = app.rt.ready();
            // Infra: status display only, no operations.
            status_pill(ui, READY_LABELS[0], ready[0], phase, p);
            status_pill(ui, READY_LABELS[1], ready[1], phase, p);
            ui.add_space(8.0);
            // The three services can be started/stopped individually.
            service_toggle(
                app,
                ui,
                "admin-api",
                READY_LABELS[2],
                ready[2],
                Tab::AdminApi,
                phase,
                p,
            );
            service_toggle(
                app,
                ui,
                "jobs-runner",
                READY_LABELS[3],
                ready[3],
                Tab::JobsRunner,
                phase,
                p,
            );
            service_toggle(app, ui, "vite", READY_LABELS[4], ready[4], Tab::Vite, phase, p);
        });
    });
}

fn service_toggle(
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
    status_pill(ui, label, ready, phase, p);
    let running = app.rt.service_running(name);
    let color = if running { p.red } else { p.green };
    let icon = if running { "■" } else { "▶" };
    let btn = egui::Button::new(RichText::new(icon).size(11.0).strong().color(Color32::WHITE))
        .fill(color)
        .stroke(Stroke::new(1.0_f32, color))
        .rounding(4.0);
    let enabled = matches!(phase, Phase::Idle | Phase::Running);
    let resp = ui
        .add_enabled(enabled, btn)
        .on_hover_text(if running { s.stop } else { s.start });
    if resp.clicked() {
        // Jump straight to the service console; orchestration also mirrors
        // the start/stop messages into the deploy console.
        app.active_tab = tab;
        if running {
            crate::orchestrate::stop_service_async(app.rt.clone(), app.paths.clone(), name);
        } else {
            crate::orchestrate::start_service_async(app.rt.clone(), app.paths.clone(), name);
        }
    }
}

fn status_pill(ui: &mut egui::Ui, label: &str, ready: bool, phase: Phase, p: &Palette) {
    let (fg, bg) = if ready {
        (p.green, p.green_bg)
    } else if phase.is_active() {
        (p.amber, p.amber_bg)
    } else {
        (p.muted, p.chip)
    };
    Frame::none()
        .fill(bg)
        .stroke(Stroke::new(1.0_f32, fg.gamma_multiply(0.45)))
        .rounding(Rounding::same(12.0))
        .inner_margin(Margin::symmetric(7.0, 3.0))
        .show(ui, |ui| {
            ui.label(RichText::new(format!("● {label}")).size(12.0).color(fg));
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
                RichText::new(tab.label()).size(13.0).color(if active {
                    p.accent
                } else {
                    p.muted
                }),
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
        ui.spacing_mut().item_spacing.x = 8.0;
        ui.add(
            egui::TextEdit::singleline(&mut app.filter)
                .hint_text(s.filter_logs)
                .desired_width(220.0)
                .font(FontId::proportional(12.0)),
        );
        if ui.small_button(s.clear).clicked() {
            app.logs[tab_index(app.active_tab)].clear();
        }
        ui.checkbox(&mut app.auto_scroll, s.auto_scroll);
        ui.checkbox(&mut app.auto_wrap, s.auto_wrap);
        if ui.small_button(s.copy_logs).clicked() {
            let text = app.logs[tab_index(app.active_tab)].join("\n");
            ctx.output_mut(|o| o.copied_text = text);
        }
    });
    ui.add_space(4.0);

    let term_h = (total_h - 34.0).max(120.0);
    Frame::none()
        .fill(p.terminal_bg)
        .stroke(Stroke::new(1.0_f32, p.border))
        .rounding(Rounding::same(6.0))
        .inner_margin(Margin::symmetric(8.0, 6.0))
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
    let font = FontId::monospace(12.0);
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
    if let Some(msg) = app.warning.clone() {
        egui::Window::new(s.title)
            .collapsible(false)
            .resizable(false)
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .show(ctx, |ui| {
                ui.label(msg);
                if ui.button(s.ok).clicked() {
                    app.warning = None;
                }
            });
    }
    if app.confirm_close {
        egui::Window::new(s.title)
            .collapsible(false)
            .resizable(false)
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .show(ctx, |ui| {
                ui.label(s.close_warn);
                ui.horizontal(|ui| {
                    if ui.button(s.yes).clicked() {
                        app.confirm_close = false;
                        app.allow_close = true;
                        ctx.send_viewport_cmd(egui::ViewportCommand::Close);
                    }
                    if ui.button(s.no).clicked() {
                        app.confirm_close = false;
                    }
                });
            });
    }
}

fn tab_index(tab: Tab) -> usize {
    Tab::ALL.iter().position(|t| *t == tab).unwrap_or(0)
}
