//! 托盘常驻：图标、待处理与未读分组、固定菜单项。菜单只建一次，之后只改内容（Linux 上菜单不能替换）。
//! Windows / macOS 平时不挂原生菜单：右键弹托盘面板（`traypanel.rs`），面板建不出来时才挂回菜单兜底。

use std::sync::Mutex;

use serde_json::json;
use tauri::image::Image;
use tauri::menu::{Menu, MenuEvent, MenuItem, MenuItemKind, PredefinedMenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIcon, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Manager, Wry};

use crate::host::{self, HostStatus, StatusKind};
use crate::i18n::{self, Key, Lang};
use crate::{eventlog, notify};

/// 线程项标题的最大字符数。
pub const TITLE_MAX: usize = 40;
/// 线程项最多条数。
pub const ITEMS_MAX: usize = 5;
const THREAD_PREFIX: &str = "thread:";

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum IconKind {
    Normal,
    Attention,
}

impl IconKind {
    pub fn as_str(self) -> &'static str {
        match self {
            IconKind::Normal => "normal",
            IconKind::Attention => "attention",
        }
    }
}

/// 托盘菜单里的一个分组：禁用的标题项（「待你处理 · 2」）与它的线程项。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct TraySection {
    pub kind: StatusKind,
    pub header: String,
    /// `(threadId, 菜单文字)`。
    pub items: Vec<(String, String)>,
}

/// 托盘的纯数据视图。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct TrayModel {
    pub icon: IconKind,
    /// 只给 tooltip（「N 个待你处理 · M 个未读」），不再进菜单；都为 0 时 `None`。
    pub tooltip: Option<String>,
    /// 待你处理、未读，各自非空才有。
    pub sections: Vec<TraySection>,
    pub quick: String,
    pub new_thread: String,
    pub open: String,
    pub settings: String,
    /// 「检查更新…」或「重启以更新到 v…」。
    pub update: String,
    pub change_server: String,
    pub quit: String,
    /// macOS 菜单栏标题（待处理数，0 时 `None`）。
    pub title: Option<String>,
    /// 角标（待处理 + 未读，0 时 `None`）。
    pub badge: Option<i64>,
}

/// `update` = 已下载、待重启安装的版本；`quick_shortcut` = 已注册的快速提问快捷键。
pub fn model(
    status: &HostStatus,
    lang: Lang,
    update: Option<&str>,
    quick_shortcut: Option<&str>,
) -> TrayModel {
    let total = status.awaiting.saturating_add(status.unread);
    let mut sections: Vec<TraySection> = Vec::new();
    for i in status
        .items
        .iter()
        .filter(|i| !i.thread_id.is_empty())
        .take(ITEMS_MAX)
    {
        let title = i.title.trim();
        let title = if title.is_empty() {
            i18n::t(lang, Key::UntitledThread)
        } else {
            title
        };
        let entry = (i.thread_id.clone(), notify::truncate(title, TITLE_MAX));
        match sections.iter_mut().find(|s| s.kind == i.kind) {
            Some(s) => s.items.push(entry),
            None => {
                let n = match i.kind {
                    StatusKind::Awaiting => status.awaiting,
                    StatusKind::Unread => status.unread,
                };
                sections.push(TraySection {
                    kind: i.kind,
                    header: i18n::section_header(lang, i.kind, n),
                    items: vec![entry],
                });
            }
        }
    }
    // 待你处理永远在未读之前
    sections.sort_by_key(|s| match s.kind {
        StatusKind::Awaiting => 0,
        StatusKind::Unread => 1,
    });
    TrayModel {
        icon: if total > 0 {
            IconKind::Attention
        } else {
            IconKind::Normal
        },
        tooltip: i18n::status_line(lang, status.awaiting, status.unread),
        sections,
        quick: i18n::quick_ask(lang, quick_shortcut),
        new_thread: i18n::t(lang, Key::NewThread).into(),
        open: i18n::t(lang, Key::OpenOryn).into(),
        settings: i18n::t(lang, Key::Settings).into(),
        update: match update {
            Some(v) => i18n::restart_to_update(lang, v),
            None => i18n::t(lang, Key::CheckUpdates).into(),
        },
        change_server: i18n::t(lang, Key::ChangeServer).into(),
        quit: i18n::t(lang, Key::Quit).into(),
        title: (status.awaiting > 0).then(|| status.awaiting.to_string()),
        badge: (total > 0).then_some(i64::from(total)),
    }
}

/// 已建好的托盘。
pub struct Tray {
    icon: TrayIcon,
    menu: Menu<Wry>,
    dynamic: Mutex<Vec<MenuItemKind<Wry>>>,
    quick: MenuItem<Wry>,
    new_thread: MenuItem<Wry>,
    open: MenuItem<Wry>,
    settings: MenuItem<Wry>,
    update: MenuItem<Wry>,
    change_server: MenuItem<Wry>,
    quit: MenuItem<Wry>,
    last: Mutex<Option<TrayModel>>,
}

fn icon_image(kind: IconKind) -> Image<'static> {
    #[cfg(target_os = "macos")]
    {
        match kind {
            IconKind::Normal => tauri::include_image!("icons/tray-template.png"),
            IconKind::Attention => tauri::include_image!("icons/tray-attention-template.png"),
        }
    }
    #[cfg(not(target_os = "macos"))]
    {
        match kind {
            IconKind::Normal => tauri::include_image!("icons/tray.png"),
            IconKind::Attention => tauri::include_image!("icons/tray-attention.png"),
        }
    }
}

/// 建托盘；失败（含 Linux 缺 `libayatana-appindicator` 时的 panic）返回 `None`。
pub fn build(app: &AppHandle, lang: Lang) -> Option<Tray> {
    let app = app.clone();
    let result = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| try_build(&app, lang)));
    match result {
        Ok(Ok(tray)) => {
            eventlog::log("tray", json!({"icon": "normal"}));
            Some(tray)
        }
        Ok(Err(e)) => {
            eventlog::log(
                "tray",
                json!({"icon": "unavailable", "error": e.to_string()}),
            );
            None
        }
        Err(_) => {
            eventlog::log("tray", json!({"icon": "unavailable", "error": "panic"}));
            None
        }
    }
}

/// 菜单总是建好（Linux 一直用它；Windows / macOS 只在托盘面板建不出来时挂上兜底）。
fn try_build(app: &AppHandle, lang: Lang) -> tauri::Result<Tray> {
    let m = model(&HostStatus::default(), lang, None, None);
    let quick = MenuItem::with_id(app, "quick", &m.quick, true, None::<&str>)?;
    let new_thread = MenuItem::with_id(app, "new", &m.new_thread, true, None::<&str>)?;
    let open = MenuItem::with_id(app, "open", &m.open, true, None::<&str>)?;
    let settings = MenuItem::with_id(app, "settings", &m.settings, true, None::<&str>)?;
    let update = MenuItem::with_id(app, "update", &m.update, true, None::<&str>)?;
    let change_server = MenuItem::with_id(app, "change", &m.change_server, true, None::<&str>)?;
    let quit = MenuItem::with_id(app, "quit", &m.quit, true, None::<&str>)?;
    let menu = Menu::with_items(
        app,
        &[
            &quick,
            &new_thread,
            &open,
            &PredefinedMenuItem::separator(app)?,
            &settings,
            &update,
            &change_server,
            &PredefinedMenuItem::separator(app)?,
            &quit,
        ],
    )?;
    let mut builder = TrayIconBuilder::with_id("main")
        .icon(icon_image(IconKind::Normal))
        .show_menu_on_left_click(false)
        .on_menu_event(on_menu)
        .on_tray_icon_event(on_icon);
    // Windows / macOS 右键弹自绘的托盘面板（traypanel.rs），不挂原生菜单
    #[cfg(target_os = "linux")]
    {
        builder = builder.menu(&menu);
    }
    #[cfg(target_os = "macos")]
    {
        builder = builder.icon_as_template(true);
    }
    builder = builder.tooltip("Oryn");
    let icon = builder.build(app)?;
    Ok(Tray {
        icon,
        menu,
        dynamic: Mutex::new(Vec::new()),
        quick,
        new_thread,
        open,
        settings,
        update,
        change_server,
        quit,
        last: Mutex::new(Some(m)),
    })
}

impl Tray {
    /// 托盘面板建不出来时（Windows / macOS）挂回原生菜单兜底。
    #[cfg_attr(target_os = "linux", allow(dead_code))]
    pub fn attach_native_menu(&self) {
        let _ = self.icon.set_menu(Some(self.menu.clone()));
        let _ = self.icon.set_show_menu_on_left_click(false);
    }

    /// 把模型应用到托盘；只改有变化的部分。
    pub fn apply(&self, app: &AppHandle, m: TrayModel) {
        let mut last = self.last.lock().unwrap_or_else(|e| e.into_inner());
        let prev = last.take();
        let icon_changed = prev.as_ref().map(|p| p.icon) != Some(m.icon);
        if icon_changed {
            let _ = self.icon.set_icon(Some(icon_image(m.icon)));
            #[cfg(target_os = "macos")]
            let _ = self.icon.set_icon_as_template(true);
        }
        if prev.as_ref().map(|p| &p.sections) != Some(&m.sections) {
            self.rebuild_dynamic(app, &m);
        }
        let _ = self.quick.set_text(&m.quick);
        let _ = self.new_thread.set_text(&m.new_thread);
        let _ = self.open.set_text(&m.open);
        let _ = self.settings.set_text(&m.settings);
        let _ = self.update.set_text(&m.update);
        let _ = self.change_server.set_text(&m.change_server);
        let _ = self.quit.set_text(&m.quit);
        #[cfg(not(target_os = "linux"))]
        let _ = self
            .icon
            .set_tooltip(Some(m.tooltip.clone().unwrap_or_else(|| "Oryn".into())));
        #[cfg(target_os = "macos")]
        let _ = self.icon.set_title(m.title.as_deref());
        if let Some(w) = app.get_webview_window(host::MAIN) {
            let _ = w.set_badge_count(m.badge);
        }
        if icon_changed && prev.is_some() {
            eventlog::log("tray", json!({"icon": m.icon.as_str()}));
        }
        *last = Some(m);
    }

    /// 动态段（各分组的标题与线程项，末尾一条分隔）插在菜单最前。
    fn rebuild_dynamic(&self, app: &AppHandle, m: &TrayModel) {
        let mut dynamic = self.dynamic.lock().unwrap_or_else(|e| e.into_inner());
        for item in dynamic.drain(..) {
            let _ = self.menu.remove(&item);
        }
        let mut fresh: Vec<MenuItemKind<Wry>> = Vec::new();
        for section in &m.sections {
            let id = match section.kind {
                StatusKind::Awaiting => "section:awaiting",
                StatusKind::Unread => "section:unread",
            };
            if let Ok(item) = MenuItem::with_id(app, id, &section.header, false, None::<&str>) {
                fresh.push(MenuItemKind::MenuItem(item));
            }
            for (thread, text) in &section.items {
                if let Ok(item) = MenuItem::with_id(
                    app,
                    format!("{THREAD_PREFIX}{thread}"),
                    text,
                    true,
                    None::<&str>,
                ) {
                    fresh.push(MenuItemKind::MenuItem(item));
                }
            }
        }
        if !fresh.is_empty() {
            if let Ok(sep) = PredefinedMenuItem::separator(app) {
                fresh.push(MenuItemKind::Predefined(sep));
            }
        }
        for (pos, item) in fresh.iter().enumerate() {
            let _ = self.menu.insert(item, pos);
        }
        *dynamic = fresh;
    }
}

fn on_menu(app: &AppHandle, event: MenuEvent) {
    let id = event.id().as_ref();
    match id {
        "quick" => crate::quick::toggle(app),
        "new" => host::open_path(app, "/"),
        "open" => host::show_main(app),
        "settings" => host::open_path(app, "/settings/desktop"),
        "update" => host::tray_update(app),
        "change" => host::change_server(app),
        "quit" => host::quit(app),
        other => {
            if let Some(thread) = other.strip_prefix(THREAD_PREFIX) {
                host::open_path(app, &format!("/t/{thread}"));
            }
        }
    }
}

fn on_icon(tray: &TrayIcon, event: TrayIconEvent) {
    // Windows / macOS：左键单击显示并聚焦主窗口，右键弹托盘面板（Linux 托盘没有点击事件）
    match event {
        TrayIconEvent::Click {
            button: MouseButton::Left,
            button_state: MouseButtonState::Up,
            ..
        } => host::show_main(tray.app_handle()),
        #[cfg(any(target_os = "windows", target_os = "macos"))]
        TrayIconEvent::Click {
            button: MouseButton::Right,
            button_state: MouseButtonState::Up,
            rect,
            position,
            ..
        } => crate::traypanel::toggle(tray.app_handle(), rect, position),
        _ => {}
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::host::StatusItem;

    fn item(id: &str, title: &str, kind: StatusKind) -> StatusItem {
        StatusItem {
            thread_id: id.into(),
            title: title.into(),
            kind,
        }
    }

    fn status(awaiting: u32, unread: u32, items: Vec<StatusItem>) -> HostStatus {
        HostStatus {
            awaiting,
            unread,
            items,
            panel: None,
        }
    }

    #[test]
    fn icon_and_tooltip() {
        let empty = model(&HostStatus::default(), Lang::ZhCn, None, None);
        assert_eq!(empty.icon, IconKind::Normal);
        assert_eq!(empty.tooltip, None);
        assert!(empty.sections.is_empty());
        assert_eq!(empty.badge, None);
        assert_eq!(empty.title, None);

        let s = status(1, 2, vec![]);
        let zh = model(&s, Lang::ZhCn, None, None);
        assert_eq!(zh.icon, IconKind::Attention);
        assert_eq!(zh.tooltip.as_deref(), Some("1 个待你处理 · 2 个未读"));
        assert_eq!(zh.badge, Some(3));
        assert_eq!(zh.title.as_deref(), Some("1"));
        let en = model(&s, Lang::En, None, None);
        assert_eq!(en.tooltip.as_deref(), Some("1 awaiting you · 2 unread"));
        assert_eq!(en.quit, "Quit Oryn");

        let unread_only = model(&status(0, 4, vec![]), Lang::En, None, None);
        assert_eq!(unread_only.icon, IconKind::Attention);
        assert_eq!(unread_only.title, None);
    }

    /// 1 待处理 + 2 未读 → 两个分组，待处理在前，标题带真实计数，线程文字不带前缀。
    #[test]
    fn sections() {
        let s = status(
            1,
            2,
            vec![
                item("T-2", "b", StatusKind::Unread),
                item("T-1", "a", StatusKind::Awaiting),
                item("T-3", "c", StatusKind::Unread),
            ],
        );
        let m = model(&s, Lang::ZhCn, None, None);
        assert_eq!(m.sections.len(), 2);
        assert_eq!(m.sections[0].header, "待你处理 · 1");
        assert_eq!(m.sections[0].items, [("T-1".into(), "a".into())]);
        assert_eq!(m.sections[1].header, "未读 · 2");
        assert_eq!(
            m.sections[1].items,
            [("T-2".into(), "b".into()), ("T-3".into(), "c".into())]
        );
        assert!(m
            .sections
            .iter()
            .flat_map(|s| &s.items)
            .all(|(_, t)| !t.contains('●')));
        let en = model(&s, Lang::En, None, None);
        assert_eq!(en.sections[0].header, "Awaiting you · 1");
        assert_eq!(en.sections[1].header, "Unread · 2");
    }

    #[test]
    fn items_limit_and_truncation() {
        let long = "x".repeat(60);
        let s = status(
            2,
            5,
            vec![
                item("T-1", &long, StatusKind::Awaiting),
                item("T-2", "  ", StatusKind::Unread),
                item("", "skipped", StatusKind::Unread),
                item("T-3", "c", StatusKind::Unread),
                item("T-4", "d", StatusKind::Unread),
                item("T-5", "e", StatusKind::Unread),
                item("T-6", "f", StatusKind::Unread),
            ],
        );
        let m = model(&s, Lang::ZhCn, None, None);
        let all: Vec<_> = m.sections.iter().flat_map(|s| &s.items).collect();
        assert_eq!(all.len(), ITEMS_MAX);
        assert_eq!(all[0].0, "T-1");
        assert_eq!(all[0].1.chars().count(), TITLE_MAX);
        assert_eq!(*all[1], ("T-2".into(), "未命名线程".into()));
        assert_eq!(all[4].0, "T-5");
        // 截断只影响列出的条目，分组标题仍是真实数量
        assert_eq!(m.sections[1].header, "未读 · 5");
    }

    #[test]
    fn static_item_text() {
        let s = HostStatus::default();
        assert_eq!(
            model(&s, Lang::ZhCn, Some("0.2.0"), None).update,
            "重启以更新到 v0.2.0"
        );
        assert_eq!(
            model(&s, Lang::En, Some("0.2.0"), None).update,
            "Restart to update to v0.2.0"
        );
        assert_eq!(model(&s, Lang::En, None, None).update, "Check for updates…");
        assert_eq!(
            model(&s, Lang::ZhCn, None, Some("Alt+Space")).quick,
            "快速提问（Alt+Space）"
        );
        assert_eq!(
            model(&s, Lang::En, None, Some("Alt+Space")).quick,
            "Quick ask (Alt+Space)"
        );
        assert_eq!(model(&s, Lang::ZhCn, None, None).quick, "快速提问");
        assert_eq!(model(&s, Lang::En, None, None).settings, "Settings…");
    }
}
