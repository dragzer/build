#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub(crate) enum Lang {
    Zh,
    En,
}

impl Lang {
    pub fn toggle(self) -> Self {
        match self {
            Lang::Zh => Lang::En,
            Lang::En => Lang::Zh,
        }
    }

    pub fn strings(self) -> &'static Strings {
        match self {
            Lang::Zh => &ZH,
            Lang::En => &EN,
        }
    }
}

pub(crate) struct Strings {
    pub title: &'static str,
    pub configuration: &'static str,
    pub skip_migrations: &'static str,
    pub zero_copy: &'static str,
    pub plugins: &'static str,
    pub required_plugin: &'static str,
    pub start: &'static str,
    pub stop: &'static str,
    pub starting: &'static str,
    pub stopping: &'static str,
    pub refresh: &'static str,
    pub refresh_tip: &'static str,
    pub open_frontend: &'static str,
    pub filter_logs: &'static str,
    pub clear_logs: &'static str,
    pub auto_scroll: &'static str,
    pub auto_wrap: &'static str,
    pub copy_logs: &'static str,
    pub startup_checking: &'static str,
    pub uptime: &'static str,
    pub close_title: &'static str,
    pub close_warn: &'static str,
    pub cancel: &'static str,
    pub close_anyway: &'static str,
    pub notice_title: &'static str,
    pub ok: &'static str,
    pub lang: &'static str,
    pub theme_dark: &'static str,
    pub theme_light: &'static str,
}

const ZH: Strings = Strings {
    title: "知序开发者控制台",
    configuration: "配置",
    skip_migrations: "跳过迁移 (--no-migrate)",
    zero_copy: "零拷贝 (免 staging 同步)",
    plugins: "插件",
    required_plugin: "内置核心插件，必选且不可取消",
    start: "▶ 启动",
    stop: "■ 停止",
    starting: "⟳ 启动中",
    stopping: "⟳ 停止中",
    refresh: "↻",
    refresh_tip: "刷新状态",
    open_frontend: "↗ 打开前端",
    filter_logs: "过滤日志...",
    clear_logs: "清空日志",
    auto_scroll: "自动滚动",
    auto_wrap: "自动换行",
    copy_logs: "复制日志",
    startup_checking: "正在检测开发环境...",
    uptime: "运行时间",
    close_title: "确认关闭",
    close_warn:
        "服务仍在运行。\n关闭控制台不会停止这些服务，它们将继续在后台运行。\n\n确定要关闭吗？",
    cancel: "取消",
    close_anyway: "仍要关闭",
    notice_title: "提示",
    ok: "确定",
    lang: "中文",
    theme_dark: "深色",
    theme_light: "浅色",
};

const EN: Strings = Strings {
    title: "Dragz Dev Console",
    configuration: "Configuration",
    skip_migrations: "Skip migrations (--no-migrate)",
    zero_copy: "Zero-copy (no staging sync)",
    plugins: "Plugins:",
    required_plugin: "Built-in core plugin, required and cannot be disabled",
    start: "▶ Start",
    stop: "■ Stop",
    starting: "⟳ Starting",
    stopping: "⟳ Stopping",
    refresh: "↻",
    refresh_tip: "Refresh status",
    open_frontend: "↗ Open Frontend",
    filter_logs: "Filter Logs...",
    clear_logs: "Clear Logs",
    auto_scroll: "Auto-scroll",
    auto_wrap: "Auto-wrap",
    copy_logs: "Copy Logs",
    startup_checking: "Checking development environment...",
    uptime: "Uptime",
    close_title: "Confirm Close",
    close_warn: "Services are still running.\nClosing the console will NOT stop them; they will keep running in the background.\n\nClose anyway?",
    cancel: "Cancel",
    close_anyway: "Close Anyway",
    notice_title: "Notice",
    ok: "OK",
    lang: "EN",
    theme_dark: "Dark",
    theme_light: "Light",
};
