//! 托盘面板（Windows / macOS）：右键托盘图标弹出的自绘面板，加载内置本地页 `tray.html`。
//!
//! 页面只经 `tray_state` 读状态、经 `tray_action` 发一组固定操作（能力见 `capabilities/tray-panel.json`）；
//! 状态变化时壳推 `{type: "tray", state}` 事件。面板建不出来时托盘挂回原生菜单（见 [`crate::tray`]）。

use std::sync::{Arc, Mutex, MutexGuard};
use std::time::{Duration, Instant};

use serde::{Deserialize, Serialize};
use serde_json::json;
use tauri::{
    AppHandle, Manager, PhysicalPosition, PhysicalSize, State, Url, WebviewUrl,
    WebviewWindowBuilder,
};

use crate::floating::{self, Level, TRAY};
use crate::host::{self, Desktop, PanelStatus, StatusItem};
use crate::shortcut::Slot;
use crate::{eventlog, webview};

/// 面板宽度与高度范围（逻辑像素）。
pub const W: f64 = 360.0;
pub const MIN_H: f64 = 160.0;
pub const MAX_H: f64 = 600.0;
/// 页面外框的圆角。
pub const RADIUS: f64 = 14.0;
/// 页面还没上报高度时的初始高度。
const DEFAULT_H: f64 = 420.0;
/// 失焦收起后这么久之内再点托盘图标不重新弹出：那一下点击正是让它失焦的点击。
const REOPEN_GUARD: Duration = Duration::from_millis(250);

struct PanelState {
    height: f64,
    /// 最近一次弹出时托盘图标的矩形（物理像素）与点击点，重新定高时沿用。
    icon: Option<(f64, f64, f64, f64)>,
    point: Option<(f64, f64)>,
    dismissed_at: Option<Instant>,
}

impl Default for PanelState {
    fn default() -> Self {
        Self {
            height: DEFAULT_H,
            icon: None,
            point: None,
            dismissed_at: None,
        }
    }
}

/// 面板状态（挂在 [`Desktop`] 上）。
#[derive(Default)]
pub struct TrayPanel {
    s: Mutex<PanelState>,
}

impl TrayPanel {
    fn lock(&self) -> MutexGuard<'_, PanelState> {
        self.s.lock().unwrap_or_else(|e| e.into_inner())
    }
}

/// 交给面板页面的状态。
#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct TrayPanelState {
    pub lang: &'static str,
    pub version: String,
    /// 主窗口里的 Oryn 页面已握手。
    pub connected: bool,
    /// 已配对服务器的主机名。
    pub server: Option<String>,
    pub awaiting: u32,
    pub unread: u32,
    /// 旧页面（bridge < 19）只给这些：面板据此拼出待处理与未读两组。
    pub items: Vec<StatusItem>,
    pub panel: Option<PanelStatus>,
    /// 已下载、待重启安装的版本。
    pub update: Option<String>,
    pub quick_shortcut: Option<String>,
    pub surface: floating::Surface,
}

/// `tray_action` 的参数。
#[derive(Debug, Deserialize)]
#[serde(
    tag = "kind",
    rename_all = "camelCase",
    rename_all_fields = "camelCase"
)]
pub enum TrayAction {
    OpenThread { thread_id: String },
    Quick,
    NewThread,
    OpenMain,
    Settings,
    Update,
    ChangeServer,
    Quit,
    Dismiss,
    Resize { height: f64 },
}

fn state(d: &Desktop) -> TrayPanelState {
    let (connected, server) = {
        let nav = d.nav();
        let server = nav
            .server
            .as_deref()
            .and_then(|s| Url::parse(s).ok())
            .and_then(|u| u.host_str().map(str::to_string));
        (nav.web_ready, server)
    };
    let status = d.status();
    TrayPanelState {
        lang: d.lang().as_str(),
        version: d.version.clone(),
        connected,
        server,
        awaiting: status.awaiting,
        unread: status.unread,
        items: status.items,
        panel: status.panel,
        update: d.updater.ready_version(),
        quick_shortcut: d.shortcut.accelerator(Slot::Quick),
        surface: floating::surface(RADIUS),
    }
}

/// 建面板窗口（setup 时，托盘建好之后）；平时隐藏。
pub fn create(app: &AppHandle) -> tauri::Result<()> {
    let surface = floating::surface(RADIUS);
    let (width, height) = surface.outer((W, DEFAULT_H));
    let builder = WebviewWindowBuilder::new(app, TRAY, WebviewUrl::App("tray.html".into()))
        .title("Oryn Tray")
        .inner_size(width, height);
    let w = floating::decorate(builder, surface).build()?;
    floating::finish(&w, Level::Popup, surface, |app, _| dismiss(app));
    Ok(())
}

/// 把最新状态推给面板页面。
pub fn push(app: &AppHandle, d: &Desktop) {
    if let Some(w) = app.get_webview_window(TRAY) {
        let detail = json!({"type": "tray", "state": state(d)});
        let _ = w.eval(webview::event_script(&detail));
    }
}

fn hide(app: &AppHandle, d: &Desktop) {
    floating::hide(app, TRAY);
    d.tray_panel.lock().dismissed_at = Some(Instant::now());
    eventlog::log("tray.panel", json!({"shown": false}));
}

/// 失焦或系统关窗：收起。
fn dismiss(app: &AppHandle) {
    let Some(d) = host::desktop(app) else { return };
    if floating::is_shown(app, TRAY) {
        hide(app, &d);
    }
}

/// 按记下的图标位置与当前高度摆放面板。
fn place(app: &AppHandle, d: &Desktop) {
    let Some(w) = app.get_webview_window(TRAY) else {
        return;
    };
    let (icon, point, height) = {
        let s = d.tray_panel.lock();
        (s.icon, s.point, s.height)
    };
    let (Some(icon), Some(point)) = (icon, point) else {
        return;
    };
    let Some(area) = floating::area_at(app, point.0, point.1) else {
        return;
    };
    // 按面板本身贴图标摆，再向四周扩出阴影边（Windows 透明浮窗），面板的位置与没有阴影边时一样
    let surface = floating::surface(RADIUS);
    let (x, y) = floating::place_by_icon(icon, (W, height), area);
    let pad = (surface.inset * area.scale).round() as i32;
    let (ow, oh) = surface.outer((W, height));
    let _ = w.set_size(PhysicalSize::new(
        (ow * area.scale).round() as u32,
        (oh * area.scale).round() as u32,
    ));
    let _ = w.set_position(PhysicalPosition::new(x - pad, y - pad));
}

/// 右键托盘图标：显示中 → 收起；刚失焦收起 → 忽略；否则贴着图标弹出。
pub fn toggle(app: &AppHandle, rect: tauri::Rect, position: PhysicalPosition<f64>) {
    let Some(d) = host::desktop(app) else { return };
    if app.get_webview_window(TRAY).is_none() {
        return;
    }
    if floating::is_shown(app, TRAY) {
        return hide(app, &d);
    }
    if d.tray_panel
        .lock()
        .dismissed_at
        .is_some_and(|t| t.elapsed() < REOPEN_GUARD)
    {
        return;
    }
    let Some(area) = floating::area_at(app, position.x, position.y) else {
        return;
    };
    let p = rect.position.to_physical::<f64>(area.scale);
    let s = rect.size.to_physical::<f64>(area.scale);
    {
        let mut st = d.tray_panel.lock();
        st.icon = Some((p.x, p.y, s.width, s.height));
        st.point = Some((position.x, position.y));
    }
    push(app, &d);
    place(app, &d);
    floating::show(app, TRAY);
    eventlog::log("tray.panel", json!({"shown": true}));
}

#[tauri::command]
pub async fn tray_state(d: State<'_, Arc<Desktop>>) -> Result<TrayPanelState, String> {
    Ok(state(&d))
}

#[tauri::command]
pub async fn tray_action(
    app: AppHandle,
    action: TrayAction,
    d: State<'_, Arc<Desktop>>,
) -> Result<(), String> {
    if let TrayAction::Resize { height } = action {
        d.tray_panel.lock().height = height.clamp(MIN_H, MAX_H);
        if floating::is_shown(&app, TRAY) {
            place(&app, &d);
        }
        return Ok(());
    }
    if floating::is_shown(&app, TRAY) {
        hide(&app, &d);
    }
    match action {
        TrayAction::OpenThread { thread_id } => host::open_path(&app, &format!("/t/{thread_id}")),
        TrayAction::Quick => crate::quick::toggle(&app),
        TrayAction::NewThread => host::open_path(&app, "/"),
        TrayAction::OpenMain => host::show_main(&app),
        TrayAction::Settings => host::open_path(&app, "/settings/desktop"),
        TrayAction::Update => host::tray_update(&app),
        TrayAction::ChangeServer => host::change_server(&app),
        TrayAction::Quit => host::quit(&app),
        TrayAction::Dismiss | TrayAction::Resize { .. } => {}
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn actions_parse() {
        let a: TrayAction =
            serde_json::from_value(json!({"kind": "openThread", "threadId": "T-1"})).unwrap();
        assert!(matches!(a, TrayAction::OpenThread { ref thread_id } if thread_id == "T-1"));
        let a: TrayAction =
            serde_json::from_value(json!({"kind": "resize", "height": 300.5})).unwrap();
        assert!(matches!(a, TrayAction::Resize { height } if height == 300.5));
        let a: TrayAction = serde_json::from_value(json!({"kind": "changeServer"})).unwrap();
        assert!(matches!(a, TrayAction::ChangeServer));
        assert!(serde_json::from_value::<TrayAction>(json!({"kind": "eval"})).is_err());
    }
}
