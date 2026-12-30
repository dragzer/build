use eframe::egui::{self, Color32, Rounding, Stroke, Visuals};

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub(crate) enum ThemeChoice {
    Dark,
    Light,
}

impl ThemeChoice {
    pub fn toggle(self) -> Self {
        match self {
            ThemeChoice::Dark => ThemeChoice::Light,
            ThemeChoice::Light => ThemeChoice::Dark,
        }
    }

    pub fn palette(self) -> &'static Palette {
        match self {
            ThemeChoice::Dark => &DARK,
            ThemeChoice::Light => &LIGHT,
        }
    }

    pub fn apply(self, ctx: &egui::Context) {
        let p = self.palette();
        let pref = match self {
            ThemeChoice::Dark => egui::ThemePreference::Dark,
            ThemeChoice::Light => egui::ThemePreference::Light,
        };
        let system = match self {
            ThemeChoice::Dark => egui::SystemTheme::Dark,
            ThemeChoice::Light => egui::SystemTheme::Light,
        };
        ctx.set_theme(pref);
        ctx.send_viewport_cmd(egui::ViewportCommand::SetTheme(system));

        let mut visuals = match self {
            ThemeChoice::Dark => Visuals::dark(),
            ThemeChoice::Light => Visuals::light(),
        };
        visuals.window_fill = p.bg;
        visuals.panel_fill = p.bg;
        visuals.extreme_bg_color = p.terminal_bg;
        visuals.override_text_color = Some(p.text);
        visuals.selection.bg_fill = p.accent_bg;
        visuals.selection.stroke = Stroke::new(1.0_f32, p.accent);
        visuals.widgets.noninteractive.bg_fill = p.chip;
        visuals.widgets.noninteractive.weak_bg_fill = p.chip;
        visuals.widgets.noninteractive.bg_stroke = Stroke::new(1.0_f32, p.border);
        visuals.widgets.noninteractive.fg_stroke = Stroke::new(1.0_f32, p.muted);
        visuals.widgets.inactive.bg_fill = p.chip;
        visuals.widgets.inactive.weak_bg_fill = p.chip;
        visuals.widgets.inactive.bg_stroke = Stroke::new(1.0_f32, p.border);
        visuals.widgets.inactive.fg_stroke = Stroke::new(1.0_f32, p.text);
        visuals.widgets.hovered.bg_fill = p.hover;
        visuals.widgets.hovered.weak_bg_fill = p.hover;
        visuals.widgets.hovered.bg_stroke = Stroke::new(1.0_f32, p.accent);
        visuals.widgets.hovered.fg_stroke = Stroke::new(1.0_f32, p.text);
        visuals.widgets.active.bg_fill = p.accent_bg;
        visuals.widgets.active.weak_bg_fill = p.accent_bg;
        visuals.widgets.active.bg_stroke = Stroke::new(1.0_f32, p.accent);
        visuals.widgets.active.fg_stroke = Stroke::new(1.0_f32, p.text);
        for w in [
            &mut visuals.widgets.noninteractive,
            &mut visuals.widgets.inactive,
            &mut visuals.widgets.hovered,
            &mut visuals.widgets.active,
        ] {
            w.rounding = Rounding::same(6.0);
        }
        ctx.all_styles_mut(|style| style.visuals = visuals.clone());
    }
}

pub(crate) struct Palette {
    pub bg: Color32,
    pub card: Color32,
    pub border: Color32,
    pub chip: Color32,
    pub hover: Color32,
    pub text: Color32,
    pub log_text: Color32,
    pub muted: Color32,
    pub accent: Color32,
    pub accent_bg: Color32,
    pub green: Color32,
    pub green_bg: Color32,
    pub amber: Color32,
    pub amber_bg: Color32,
    pub red: Color32,
    pub terminal_bg: Color32,
}

const DARK: Palette = Palette {
    bg: Color32::from_rgb(14, 17, 22),
    card: Color32::from_rgb(22, 27, 34),
    border: Color32::from_rgb(38, 45, 56),
    chip: Color32::from_rgb(33, 40, 50),
    hover: Color32::from_rgb(44, 53, 66),
    text: Color32::from_rgb(230, 237, 243),
    log_text: Color32::from_rgb(212, 220, 228),
    muted: Color32::from_rgb(139, 148, 158),
    accent: Color32::from_rgb(47, 129, 247),
    accent_bg: Color32::from_rgb(26, 62, 112),
    green: Color32::from_rgb(34, 197, 94),
    green_bg: Color32::from_rgb(18, 53, 36),
    amber: Color32::from_rgb(245, 158, 11),
    amber_bg: Color32::from_rgb(58, 42, 18),
    red: Color32::from_rgb(239, 68, 68),
    terminal_bg: Color32::from_rgb(11, 14, 19),
};

const LIGHT: Palette = Palette {
    bg: Color32::from_rgb(243, 245, 248),
    card: Color32::from_rgb(255, 255, 255),
    border: Color32::from_rgb(214, 220, 229),
    chip: Color32::from_rgb(233, 237, 243),
    hover: Color32::from_rgb(221, 228, 238),
    text: Color32::from_rgb(31, 41, 55),
    log_text: Color32::from_rgb(38, 50, 62),
    muted: Color32::from_rgb(100, 116, 139),
    accent: Color32::from_rgb(37, 99, 235),
    accent_bg: Color32::from_rgb(219, 234, 254),
    green: Color32::from_rgb(22, 163, 74),
    green_bg: Color32::from_rgb(220, 252, 231),
    amber: Color32::from_rgb(217, 119, 6),
    amber_bg: Color32::from_rgb(254, 243, 199),
    red: Color32::from_rgb(220, 38, 38),
    terminal_bg: Color32::from_rgb(248, 250, 252),
};
