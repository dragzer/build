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
    pub auto_discover: &'static str,
    pub raw: &'static str,
    pub skip_migrations: &'static str,
    pub edition: &'static str,
    pub select: &'static str,
    pub plugins: &'static str,
    pub actions_status: &'static str,
    pub start: &'static str,
    pub stop: &'static str,
    pub open_frontend: &'static str,
    pub filter_logs: &'static str,
    pub clear: &'static str,
    pub auto_scroll: &'static str,
    pub auto_wrap: &'static str,
    pub copy_logs: &'static str,
    pub uptime: &'static str,
    pub warn_no_plugin: &'static str,
    pub warn_no_edition: &'static str,
    pub close_warn: &'static str,
    pub yes: &'static str,
    pub no: &'static str,
    pub ok: &'static str,
    pub lang: &'static str,
    pub theme_dark: &'static str,
    pub theme_light: &'static str,
}

const ZH: Strings = Strings {
    title: "知序开发控制台",
    configuration: "配置",
    auto_discover: "自动发现插件",
    raw: "仅系统 (Raw)",
    skip_migrations: "跳过迁移 (--no-migrate)",
    edition: "版本：",
    select: "选择",
    plugins: "插件：",
    actions_status: "操作与状态",
    start: "▶ 启动",
    stop: "■ 停止",
    open_frontend: "↗ 打开前端",
    filter_logs: "过滤日志...",
    clear: "清空",
    auto_scroll: "自动滚动",
    auto_wrap: "自动换行",
    copy_logs: "复制日志",
    uptime: "运行时间",
    warn_no_plugin: "请至少勾选一个插件。",
    warn_no_edition: "请选择一个版本。",
    close_warn: "服务仍在运行。关闭 GUI 不会停止它们。仍要关闭吗？",
    yes: "是",
    no: "否",
    ok: "确定",
    lang: "中文",
    theme_dark: "深色",
    theme_light: "浅色",
};

const EN: Strings = Strings {
    title: "Dragz Dev Console",
    configuration: "Configuration",
    auto_discover: "Auto-discover plugins",
    raw: "Raw (system only)",
    skip_migrations: "Skip migrations (--no-migrate)",
    edition: "Edition:",
    select: "Select",
    plugins: "Plugins:",
    actions_status: "Actions & Status",
    start: "▶ Start",
    stop: "■ Stop",
    open_frontend: "↗ Open Frontend",
    filter_logs: "Filter Logs...",
    clear: "Clear",
    auto_scroll: "Auto-scroll",
    auto_wrap: "Auto-wrap",
    copy_logs: "Copy Logs",
    uptime: "Uptime",
    warn_no_plugin: "Please check at least one plugin.",
    warn_no_edition: "Please pick an edition.",
    close_warn: "Services are still running. Closing the GUI will NOT stop them. Close anyway?",
    yes: "Yes",
    no: "No",
    ok: "OK",
    lang: "EN",
    theme_dark: "Dark",
    theme_light: "Light",
};
