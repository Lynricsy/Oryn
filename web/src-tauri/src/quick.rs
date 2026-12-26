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
/// 输入坞的超椭圆折合约 22px 圆弧，加 12px 间距和 1px 描边。单行时按半高收角。
pub const RADIUS: f64 = 35.0;
/// 输入条外框圆角（与页面 `[data-quick-bar]` 的圆角一致，多行时也不再变大）。
/// macOS 是圆角矩形：15.4px 圆弧恰好包住 22px 超椭圆（`squircle-geometry.ts` 的 `ROUND_SCALE`）。
const BAR_RADIUS: f64 = if cfg!(target_os = "macos") {
    15.4
} else {
    22.0
};
const EXPAND_MS: f64 = 360.0;
type Frame = (i32, i32, u32, u32);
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

    /// 页面外框的圆角（CSS px）。
    #[cfg_attr(target_os = "linux", allow(dead_code))]
    fn radius(self) -> f64 {
        match self {
            Mode::Bar => BAR_RADIUS,
            Mode::Chat => RADIUS,
        }
    }

    /// 窗口高 `height`（逻辑像素）时页面实际画出的圆角：展开途中窗口还矮，CSS 把圆角缩到半高。
    #[cfg(any(target_os = "macos", test))]
    fn radius_at(self, height: f64) -> f64 {
        self.radius().min(height / 2.0)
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
        #[serde(default)]
        animate: bool,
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
    placed: Option<Frame>,
    /// 隐藏、重新唤起或改布局时作废上一段动画，防止迟到的帧挪动新窗口。
    generation: u64,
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
            generation: 0,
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

/// 窗口的逻辑尺寸：当前形态的面板尺寸加四周阴影边（Windows 透明浮窗）。
fn logical_size(s: &QuickState) -> (f64, f64) {
    floating::surface(RADIUS).outer(match s.mode {
        Mode::Bar => (BAR_W, s.bar_h),
        Mode::Chat => (CHAT_W, CHAT_H),
    })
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
    let (width, height) = surface.outer((BAR_W, BAR_MIN_H));
    let version = app.package_info().version.to_string();
    let loader = app.clone();
    let home = url.clone();
    let opener = app.clone();
    let downloads = crate::download::Downloads::default();
    let builder = WebviewWindowBuilder::new(app, QUICK, WebviewUrl::External(url))
        // 不能叫 Oryn：验收脚本按 `^Oryn$` 找主窗口
        .title("Oryn Quick")
        .initialization_script(webview::quick_init_script(&version, &surface))
        .enable_clipboard_access()
        .disable_drag_drop_handler()
        .background_throttling(BackgroundThrottlingPolicy::Disabled)
        .on_download(downloads.handler(app.clone()))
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
        .inner_size(width, height);
    let w = floating::decorate(builder, surface)
        .build()
        .map_err(|e| e.to_string())?;
    downloads.watch(&w);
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
        // 首次唤起，或隐藏期间换过形态。按目标高度算：上面的 set_size 在 macOS 上是异步的
        #[cfg(target_os = "macos")]
        floating::set_corner(w, s.mode.radius_at(size.1));
        s.generation += 1;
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
        s.generation += 1;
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

/// 按底边插值，避免高度取整让底边上下跳动。起步柔和、收尾减速，不越过工作区。
fn expansion_frame(from: Frame, to: Frame, elapsed: Duration) -> Frame {
    let t = (elapsed.as_secs_f64() * 1000.0 / EXPAND_MS).min(1.0);
    let progress = 1.0 - (1.0 - t).powi(4) * (1.0 + 4.0 * t);
    let mix = |a: i32, b: i32| (f64::from(a) + f64::from(b - a) * progress).round() as i32;
    let h = mix(from.3 as i32, to.3 as i32);
    (
        mix(from.0, to.0),
        mix(from.1 + from.3 as i32, to.1 + to.3 as i32) - h,
        mix(from.2 as i32, to.2 as i32) as u32,
        h as u32,
    )
}

/// 形态变了：以窗口现在的底边中点为锚（用户拖过就跟着走）重新定尺寸与位置。
async fn relayout(app: &AppHandle, d: &Desktop, w: &WebviewWindow, generation: u64, animate: bool) {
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
    let (mode, (pw, ph)) = {
        let s = d.quick.lock();
        (s.mode, physical(logical_size(&s), area.scale))
    };
    let from = (x, y, width, height);
    let m = 8.0 * area.scale;
    let (ax, ay) = (f64::from(area.x), f64::from(area.y));
    let (aw, ah) = (f64::from(area.w), f64::from(area.h));
    let x = (cx - f64::from(pw) / 2.0)
        .min(ax + aw - f64::from(pw) - m)
        .max(ax + m);
    let y = (bottom - f64::from(ph))
        .min(ay + ah - f64::from(ph) - m)
        .max(ay + m);
    let target = (x.round() as i32, y.round() as i32, pw, ph);
    let start = Instant::now();
    let mut previous = from;
    loop {
        let next = if animate {
            expansion_frame(from, target, start.elapsed())
        } else {
            target
        };
        if next != previous || !animate {
            let mut s = d.quick.lock();
            if !s.shown || s.generation != generation {
                return;
            }
            s.placed = Some(next);
            drop(s);
            apply_frame(w, mode, previous, next);
            previous = next;
        }
        if next == target {
            break;
        }
        tokio::time::sleep(Duration::from_millis(15)).await;
    }
}

fn apply_frame(w: &WebviewWindow, mode: Mode, previous: Frame, next: Frame) {
    let window = w.clone();
    let _ = w.run_on_main_thread(move || {
        // AppKit 分开改尺寸和位置会先向下长一帧。以原生坐标的左下角为基准，一次提交整个矩形。
        #[cfg(target_os = "macos")]
        if let Ok(ptr) = window.ns_window() {
            // SAFETY: Tauri 的 NSWindow 在主线程回调期间存活，借用不离开回调。
            let panel = unsafe { &*ptr.cast::<objc2_app_kit::NSWindow>() };
            let scale = panel.backingScaleFactor();
            let mut frame = panel.frame();
            frame.origin.x += f64::from(next.0 - previous.0) / scale;
            frame.origin.y +=
                f64::from(previous.1 + previous.3 as i32 - next.1 - next.3 as i32) / scale;
            frame.size.width = f64::from(next.2) / scale;
            frame.size.height = f64::from(next.3) / scale;
            floating::set_corner(&window, mode.radius_at(frame.size.height));
            panel.setFrame_display(frame, true);
            return;
        }
        #[cfg(not(target_os = "macos"))]
        let _ = (mode, previous);
        #[cfg(target_os = "linux")]
        {
            use gtk::prelude::*;
            if let Some(native) = window.gtk_window().ok().and_then(|w| w.window()) {
                // GTK 分两次提交时，窗口管理器会短暂显示新位置与旧高度的组合。
                let scale = native.scale_factor();
                native.move_resize(
                    next.0 / scale,
                    next.1 / scale,
                    next.2 as i32 / scale,
                    next.3 as i32 / scale,
                );
                return;
            }
        }
        let _ = window.set_size(PhysicalSize::new(next.2, next.3));
        let _ = window.set_position(PhysicalPosition::new(next.0, next.1));
    });
}

/// 非激活面板不会让应用成为前台。wry 的文件选择器走独立的 runModal，需在选择期间激活应用。
#[cfg(target_os = "macos")]
fn prepare_file_dialog(w: &WebviewWindow) {
    use objc2::MainThreadMarker;
    use objc2_app_kit::{NSApplication, NSWindow, NSWindowCollectionBehavior as Behavior};

    let window = w.clone();
    let _ = w.run_on_main_thread(move || {
        let Some(mtm) = MainThreadMarker::new() else {
            return;
        };
        let Ok(ptr) = window.ns_window() else { return };
        // SAFETY: 主线程上只在持有对应 WebviewWindow 的回调里借用其 NSWindow。
        let panel = unsafe { &*ptr.cast::<NSWindow>() };
        if !panel.isVisible() {
            return;
        }
        let app = NSApplication::sharedApplication(mtm);
        // 兼容 macOS 12、13，activate 自 14 起可用。
        #[allow(deprecated)]
        app.activateIgnoringOtherApps(true);
        // IPC 可能在 runModal 的嵌套事件循环里才到。将已出现的选择器带到小窗所在的空间。
        if let Some(dialog) = app.modalWindow() {
            let mut behavior = dialog.collectionBehavior();
            behavior.remove(
                Behavior::CanJoinAllSpaces | Behavior::FullScreenPrimary | Behavior::FullScreenNone,
            );
            dialog.setCollectionBehavior(
                behavior | Behavior::MoveToActiveSpace | Behavior::FullScreenAuxiliary,
            );
            dialog.setLevel(dialog.level().max(panel.level() + 1));
            dialog.makeKeyAndOrderFront(None);
        } else {
            panel.makeKeyAndOrderFront(None);
        }
    });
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
        QuickAction::Layout {
            mode,
            height,
            animate,
        } => {
            // macOS 的圆角受窗口高度限制，随每一帧尺寸一起改（apply_frame），隐藏时留到 show
            #[cfg(target_os = "windows")]
            floating::set_corner(&window, mode.radius());
            let generation = {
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
                s.generation += 1;
                s.shown.then_some(s.generation)
            };
            if let Some(generation) = generation {
                relayout(&app, &d, &window, generation, animate && mode == Mode::Chat).await;
            }
            eventlog::log(
                "quick.layout",
                json!({"mode": mode.as_str(), "height": height}),
            );
        }
        QuickAction::Hide => hide(&app, &d, "page"),
        QuickAction::Hold { on } => {
            let mut s = d.quick.lock();
            if !s.shown || s.hold == on {
                return Ok(());
            }
            s.hold = on;
            drop(s);
            if on {
                #[cfg(target_os = "macos")]
                prepare_file_dialog(&window);
            } else if !floating::is_focused(&app, QUICK) {
                // 窗口管理器不一定在选择器关闭后把焦点交还给小窗。
                window.set_focus().map_err(|e| e.to_string())?;
            }
        }
        QuickAction::StartDrag => {
            let mut s = d.quick.lock();
            s.generation += 1;
            s.dragged = true;
            let placed = s.placed;
            let size = logical_size(&s);
            drop(s);
            if let Some((_, _, width, height)) = placed {
                let scale = window.scale_factor().map_err(|e| e.to_string())?;
                if physical(size, scale) != (width, height) {
                    window
                        .set_size(tauri::LogicalSize::new(size.0, size.1))
                        .map_err(|e| e.to_string())?;
                }
            }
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
            QuickAction::Layout { mode: Mode::Bar, height, animate: false } if height == 64.0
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
    fn expansion_keeps_bottom_and_reaches_clamped_frame() {
        let from = (120, 700, 400, 44);
        let to = (100, 104, 440, 640);
        assert_eq!(expansion_frame(from, to, Duration::ZERO), from);
        let mut last = from;
        for ms in (16..400).step_by(16) {
            let frame = expansion_frame(from, to, Duration::from_millis(ms));
            assert_eq!(frame.1 + frame.3 as i32, 744);
            assert!(frame.3 >= last.3 && frame.3 <= 640);
            assert!((frame.0 * 2 + frame.2 as i32 - 640).abs() <= 1);
            last = frame;
        }
        assert_eq!(last, to);
        let clamped = (8, 8, 440, 640);
        assert_eq!(
            expansion_frame((0, 40, 400, 128), clamped, Duration::from_secs(1)),
            clamped
        );
    }

    /// 圆角超过半高时 macOS 毛玻璃的上下圆弧相交，输入条两端成尖角。
    #[test]
    fn corner_never_exceeds_half_height() {
        assert_eq!(Mode::Bar.radius_at(BAR_MIN_H), BAR_RADIUS);
        assert_eq!(Mode::Bar.radius_at(BAR_MAX_H), BAR_RADIUS);
        assert_eq!(Mode::Chat.radius_at(BAR_MIN_H), BAR_MIN_H / 2.0);
        assert_eq!(Mode::Chat.radius_at(CHAT_H), RADIUS);
    }

    #[test]
    fn reset_choices() {
        assert_eq!(reset_minutes(7), None);
        assert_eq!(reset_minutes(0), Some(0));
        assert_eq!(reset_minutes(30), Some(30));
    }
}
