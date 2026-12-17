//! 快速提问小窗：全局快捷键唤起的置顶小窗，加载服务器的 `/quick` 页面，连到新的全局助手对话。
//!
//! 两段式：先是一条输入条（高度随页面上报），发送后原地展开成固定尺寸的聊天小窗。窗口在主页面握手
//! （`host_ready`，bridge ≥ 19）后预热建好、一直隐藏，唤起只是摆位置与显示。页面没就绪、服务器太旧
//! 或建窗失败时，快捷键退回「显示主窗口」。

use std::sync::{Arc, Mutex, MutexGuard};
use std::time::{Duration, Instant};

use serde::Deserialize;
use serde_json::json;
use tauri::utils::config::BackgroundThrottlingPolicy;
use tauri::webview::{NewWindowResponse, PageLoadEvent};
use tauri::{
    AppHandle, Manager, PhysicalPosition, PhysicalSize, State, Url, WebviewUrl, WebviewWindow,
    WebviewWindowBuilder,
};
use tauri_plugin_opener::OpenerExt;

use crate::config::{QuickAnchor, DEFAULT_QUICK_ANCHOR};
use crate::floating::{self, Dismiss, Level, QUICK};
use crate::host::{self, Desktop};
use crate::{eventlog, webview};

/// 失焦收起后这么久内的快捷键视为「收起」：X11 上快捷键的按键抓取先让小窗失焦收起，紧接着才派发快捷键，
/// 不挡住就会立刻又弹出来（托盘面板同理，见 `traypanel::REOPEN_GUARD`）。
const REOPEN_GUARD: Duration = Duration::from_millis(250);

/// 输入条宽度与高度范围（逻辑像素）。
pub const BAR_W: f64 = 400.0;
pub const BAR_MIN_H: f64 = 44.0;
pub const BAR_MAX_H: f64 = 560.0;
/// 聊天小窗尺寸（逻辑像素，固定）。
pub const CHAT_W: f64 = 440.0;
pub const CHAT_H: f64 = 640.0;
/// 页面外框的圆角：单行输入条（44 高）正好是胶囊。
pub const RADIUS: f64 = 22.0;
/// 页面至少要这个 bridge 才有 `/quick`。
pub const PAGE_BRIDGE: u32 = 19;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Mode {
    #[default]
    Bar,
    Chat,
}

impl Mode {
    fn as_str(self) -> &'static str {
        match self {
            Mode::Bar => "bar",
            Mode::Chat => "chat",
        }
    }
}

/// `host_quick` 的参数。
#[derive(Debug, Deserialize)]
#[serde(
    tag = "kind",
    rename_all = "camelCase",
    rename_all_fields = "camelCase"
)]
pub enum QuickAction {
    /// 页面已能接住唤起（登录态已确认）。
    Ready,
    /// 页面形态与输入条高度（聊天段时高度忽略）。
    Layout {
        mode: Mode,
        height: f64,
    },
    /// 页面要求收起（输入条 Esc、标题栏按钮、Ctrl/⌘+W）。
    Hide,
    /// 打开系统文件选择框之类会让窗口失焦的操作期间，失焦不收起。
    Hold {
        on: bool,
    },
    StartDrag,
    /// 在主窗口打开站内路径（小窗里的站内跳转、「在主窗口打开」）。
    OpenMain {
        path: String,
        hide: bool,
    },
}

struct QuickState {
    page_bridge: u32,
    ready: bool,
    shown: bool,
    building: bool,
    mode: Mode,
    bar_h: f64,
    hold: bool,
    anchor: Option<QuickAnchor>,
    /// 最近一次由壳摆放（或拖动后量到）的窗口矩形 `(x, y, w, h)`，物理像素。改形态时以它的底边中点为锚：
    /// 刚摆放后窗口管理器可能还没挪好窗口，这时读到的 `outer_position` 是旧值，不能拿来当锚。
    placed: Option<(i32, i32, u32, u32)>,
    /// 页面发起过拖动（`StartDrag`）：下一次改形态或收起时量实际位置，记成新锚点。
    /// 无边框窗口只能经页面拖动，所以不靠比较坐标猜（那会把窗口管理器还没处理完的挪动当成拖动）。
    dragged: bool,
    /// 最近一次因失焦收起的时刻。
    blurred_at: Option<Instant>,
    reset_minutes: u32,
}

impl Default for QuickState {
    fn default() -> Self {
        Self {
            page_bridge: 0,
            ready: false,
            shown: false,
            building: false,
            mode: Mode::Bar,
            bar_h: BAR_MIN_H,
            hold: false,
            anchor: None,
            placed: None,
            dragged: false,
            blurred_at: None,
            reset_minutes: crate::config::DEFAULT_QUICK_RESET_MINUTES,
        }
    }
}

/// 小窗状态（挂在 [`Desktop`] 上）。
#[derive(Default)]
pub struct Quick {
    s: Mutex<QuickState>,
}

impl Quick {
    fn lock(&self) -> MutexGuard<'_, QuickState> {
        self.s.lock().unwrap_or_else(|e| e.into_inner())
    }

    /// 启动时灌入配置里的位置与重置时间。
    pub fn init(&self, anchor: Option<QuickAnchor>, reset_minutes: u32) {
        let mut s = self.lock();
        s.anchor = anchor;
        s.reset_minutes = reset_minutes;
    }

    pub fn set_reset_minutes(&self, v: u32) {
        self.lock().reset_minutes = v;
    }
}

/// 只接受设置页给的几档：0（从不）/ 5 / 10 / 30 分钟。
pub fn reset_minutes(v: u32) -> Option<u32> {
    matches!(v, 0 | 5 | 10 | 30).then_some(v)
}

fn window(app: &AppHandle) -> Option<WebviewWindow> {
    app.get_webview_window(QUICK)
}

/// 窗口在某个工作区上应有的物理尺寸。
fn physical(size: (f64, f64), scale: f64) -> (u32, u32) {
    (
        (size.0 * scale).round() as u32,
        (size.1 * scale).round() as u32,
    )
}

fn logical_size(s: &QuickState) -> (f64, f64) {
    match s.mode {
        Mode::Bar => (BAR_W, s.bar_h),
        Mode::Chat => (CHAT_W, CHAT_H),
    }
}

/// 主页面握手：记下页面 bridge；新页面且小窗还没建时预热建窗。
pub fn page_ready(app: &AppHandle, d: &Arc<Desktop>, bridge: u32) {
    {
        let mut s = d.quick.lock();
        s.page_bridge = bridge;
        if bridge < PAGE_BRIDGE || s.building || window(app).is_some() {
            return;
        }
        s.building = true;
    }
    let server = d.nav().server.clone();
    let result = match server {
        Some(server) => build(app, &server).map(|_| ()),
        None => Err("not connected".to_string()),
    };
    d.quick.lock().building = false;
    match result {
        Ok(()) => eventlog::log("quick.prewarm", json!({})),
        Err(e) => eventlog::log("quick.prewarm", json!({"error": e})),
    }
}

fn quick_url(server: &str) -> Result<Url, String> {
    Url::parse(&format!("{server}/quick")).map_err(|e| e.to_string())
}

fn build(app: &AppHandle, server: &str) -> Result<WebviewWindow, String> {
    let url = quick_url(server)?;
    let surface = floating::surface(RADIUS);
    let version = app.package_info().version.to_string();
    let loader = app.clone();
    let home = url.clone();
    let opener = app.clone();
    let builder = WebviewWindowBuilder::new(app, QUICK, WebviewUrl::External(url))
        // 不能叫 Oryn：验收脚本按 `^Oryn$` 找主窗口
        .title("Oryn Quick")
        .initialization_script(webview::quick_init_script(&version, &surface))
        .enable_clipboard_access()
        .disable_drag_drop_handler()
        .background_throttling(BackgroundThrottlingPolicy::Disabled)
        .on_download(crate::download::handler(app.clone()))
        .on_new_window(move |url, _features| {
            if let Some(ext) = crate::mobile_logic::external_url(url.as_str()) {
                let _ = opener.opener().open_url(&ext, None::<&str>);
                eventlog::log("browser.open", json!({"url": eventlog::redact_url(&ext)}));
            }
            NewWindowResponse::Deny
        })
        .on_page_load(move |w, payload| {
            if payload.event() != PageLoadEvent::Started {
                return;
            }
            if let Some(d) = host::desktop(&loader) {
                d.quick.lock().ready = false;
            }
            // 小窗只该停在服务器自己的页面上：被带走（302、拖进来的链接）就拉回 /quick
            if !webview::same_origin(payload.url(), &home) {
                eventlog::log(
                    "quick.escape",
                    json!({"url": eventlog::redact_url(payload.url().as_str())}),
                );
                let (w, home) = (w.clone(), home.clone());
                tauri::async_runtime::spawn(async move {
                    let _ = w.navigate(home);
                });
            }
        })
        .inner_size(BAR_W, BAR_MIN_H);
    let w = floating::decorate(builder, surface, app)
        .build()
        .map_err(|e| e.to_string())?;
    floating::finish(&w, Level::Floating, surface, on_dismiss);
    Ok(w)
}

fn fallback(app: &AppHandle, reason: &str) {
    eventlog::log("quick.fallback", json!({"reason": reason}));
    host::show_main(app);
}

/// 快捷键、托盘、`--quick`：没就绪时退回显示主窗口；显示且聚焦时收起；否则摆好位置显示并聚焦。
pub fn toggle(app: &AppHandle) {
    let Some(d) = host::desktop(app) else { return };
    let Some(w) = window(app) else {
        return fallback(app, "missing");
    };
    let (bridge, ready, just_blurred) = {
        let mut s = d.quick.lock();
        let just_blurred = s
            .blurred_at
            .take()
            .is_some_and(|t| t.elapsed() < REOPEN_GUARD);
        (s.page_bridge, s.ready, just_blurred)
    };
    if bridge < PAGE_BRIDGE {
        return fallback(app, "bridge");
    }
    if !ready {
        return fallback(app, "loading");
    }
    if just_blurred {
        return;
    }
    if floating::is_shown(app, QUICK) && floating::is_focused(app, QUICK) {
        hide(app, &d, "toggle");
    } else {
        show(app, &d, &w);
    }
}

fn show(app: &AppHandle, d: &Desktop, w: &WebviewWindow) {
    let (mode, reset) = {
        let mut s = d.quick.lock();
        let size = logical_size(&s);
        if let Some(area) = floating::cursor_area(app) {
            let (x, y) =
                floating::place_anchored(s.anchor.unwrap_or(DEFAULT_QUICK_ANCHOR), size, area);
            let (pw, ph) = physical(size, area.scale);
            let _ = w.set_size(PhysicalSize::new(pw, ph));
            let _ = w.set_position(PhysicalPosition::new(x, y));
            s.placed = Some((x, y, pw, ph));
        }
        s.dragged = false;
        s.shown = true;
        s.hold = false;
        (s.mode, s.reset_minutes)
    };
    floating::show(app, QUICK);
    let _ = w.eval(webview::event_script(
        &json!({"type": "quick", "event": "show", "resetMinutes": reset}),
    ));
    eventlog::log("quick.show", json!({"mode": mode.as_str()}));
}

/// 用户拖过就把实际位置记成锚点（内存与配置）；之后的摆放以它为准。
fn note_drag(app: &AppHandle, d: &Desktop, w: &WebviewWindow) {
    if !std::mem::take(&mut d.quick.lock().dragged) {
        return;
    }
    let (Ok(pos), Ok(size)) = (w.outer_position(), w.outer_size()) else {
        return;
    };
    let mut s = d.quick.lock();
    let cx = f64::from(pos.x) + f64::from(size.width) / 2.0;
    let cy = f64::from(pos.y) + f64::from(size.height) / 2.0;
    let Some(area) = floating::area_at(app, cx, cy) else {
        return;
    };
    let anchor = floating::anchor_of((pos.x, pos.y), (size.width, size.height), area);
    s.anchor = Some(anchor);
    s.placed = Some((pos.x, pos.y, size.width, size.height));
    drop(s);
    eventlog::log(
        "quick.moved",
        json!({"x": anchor.x, "bottom": anchor.bottom}),
    );
    let Some(d) = host::desktop(app) else { return };
    tauri::async_runtime::spawn(async move {
        d.core
            .lock()
            .await
            .update_config(|c| c.quick_anchor = Some(anchor));
    });
}

fn hide(app: &AppHandle, d: &Desktop, reason: &str) {
    if let Some(w) = window(app) {
        note_drag(app, d, &w);
        floating::hide(app, QUICK);
        let _ = w.eval(webview::event_script(
            &json!({"type": "quick", "event": "hide"}),
        ));
    }
    {
        let mut s = d.quick.lock();
        s.shown = false;
        s.hold = false;
        s.blurred_at = (reason == "blur").then(Instant::now);
    }
    eventlog::log("quick.hide", json!({"reason": reason}));
}

/// 失焦只收起输入条（展开成聊天后不随失焦收起）；系统要关窗时一律收起。
fn on_dismiss(app: &AppHandle, why: Dismiss) {
    let Some(d) = host::desktop(app) else { return };
    let collapse = {
        let s = d.quick.lock();
        match why {
            Dismiss::Blur => s.shown && s.mode == Mode::Bar && !s.hold,
            Dismiss::Close => s.shown,
        }
    };
    if collapse {
        hide(
            app,
            &d,
            match why {
                Dismiss::Blur => "blur",
                Dismiss::Close => "close",
            },
        );
    }
}

/// 形态变了：以窗口现在的底边中点为锚（用户拖过就跟着走）重新定尺寸与位置。
fn relayout(app: &AppHandle, d: &Desktop, w: &WebviewWindow) {
    note_drag(app, d, w);
    let placed = d.quick.lock().placed;
    let (x, y, width, height) = match placed {
        Some(p) => p,
        None => {
            let (Ok(pos), Ok(cur)) = (w.outer_position(), w.outer_size()) else {
                return;
            };
            (pos.x, pos.y, cur.width, cur.height)
        }
    };
    let cx = f64::from(x) + f64::from(width) / 2.0;
    let bottom = f64::from(y) + f64::from(height);
    let Some(area) = floating::area_at(app, cx, bottom - 1.0) else {
        return;
    };
    let mut s = d.quick.lock();
    let (pw, ph) = physical(logical_size(&s), area.scale);
    let m = 8.0 * area.scale;
    let (ax, ay) = (f64::from(area.x), f64::from(area.y));
    let (aw, ah) = (f64::from(area.w), f64::from(area.h));
    let x = (cx - f64::from(pw) / 2.0)
        .min(ax + aw - f64::from(pw) - m)
        .max(ax + m);
    let y = (bottom - f64::from(ph))
        .min(ay + ah - f64::from(ph) - m)
        .max(ay + m);
    let (x, y) = (x.round() as i32, y.round() as i32);
    let _ = w.set_size(PhysicalSize::new(pw, ph));
    let _ = w.set_position(PhysicalPosition::new(x, y));
    s.placed = Some((x, y, pw, ph));
}

/// 小窗页面的操作；只认 quick 窗口自己调用。
#[tauri::command]
pub async fn host_quick(
    app: AppHandle,
    window: WebviewWindow,
    action: QuickAction,
    d: State<'_, Arc<Desktop>>,
) -> Result<(), String> {
    if window.label() != QUICK {
        return Err("host_quick is only for the quick window".into());
    }
    match action {
        QuickAction::Ready => {
            d.quick.lock().ready = true;
            eventlog::log("quick.ready", json!({}));
        }
        QuickAction::Layout { mode, height } => {
            let shown = {
                let mut s = d.quick.lock();
                let changed = s.mode != mode
                    || (mode == Mode::Bar
                        && (s.bar_h - height.clamp(BAR_MIN_H, BAR_MAX_H)).abs() >= 0.5);
                s.mode = mode;
                if mode == Mode::Bar {
                    s.bar_h = height.clamp(BAR_MIN_H, BAR_MAX_H);
                }
                if !changed {
                    return Ok(());
                }
                s.shown
            };
            if shown {
                relayout(&app, &d, &window);
            }
            eventlog::log(
                "quick.layout",
                json!({"mode": mode.as_str(), "height": height}),
            );
        }
        QuickAction::Hide => hide(&app, &d, "page"),
        QuickAction::Hold { on } => d.quick.lock().hold = on,
        QuickAction::StartDrag => {
            d.quick.lock().dragged = true;
            window.start_dragging().map_err(|e| e.to_string())?
        }
        QuickAction::OpenMain {
            path,
            hide: then_hide,
        } => {
            host::open_path(&app, &path);
            if then_hide {
                hide(&app, &d, "openMain");
            }
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn actions_parse() {
        let a: QuickAction =
            serde_json::from_value(json!({"kind": "layout", "mode": "bar", "height": 64})).unwrap();
        assert!(matches!(
            a,
            QuickAction::Layout { mode: Mode::Bar, height } if height == 64.0
        ));
        let a: QuickAction =
            serde_json::from_value(json!({"kind": "openMain", "path": "/t/x", "hide": true}))
                .unwrap();
        assert!(matches!(a, QuickAction::OpenMain { ref path, hide: true } if path == "/t/x"));
        let a: QuickAction = serde_json::from_value(json!({"kind": "startDrag"})).unwrap();
        assert!(matches!(a, QuickAction::StartDrag));
        assert!(serde_json::from_value::<QuickAction>(json!({"kind": "quit"})).is_err());
    }

    #[test]
    fn reset_choices() {
        assert_eq!(reset_minutes(7), None);
        assert_eq!(reset_minutes(0), Some(0));
        assert_eq!(reset_minutes(30), Some(30));
    }
}
