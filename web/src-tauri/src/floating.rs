//! 浮窗（快速提问小窗 `quick`、托盘面板 `tray`）的共用部分：材质、建窗选项、macOS 非激活面板、
//! 显示 / 收起与放置算法。主窗口的代码全部写死 `main`，浮窗不走那一套。

use std::sync::{Arc, LazyLock};

use serde::Serialize;
use tauri::{AppHandle, Manager, WebviewWindow, WebviewWindowBuilder, WindowEvent, Wry};

use crate::config::QuickAnchor;

/// 快速提问小窗的标签。
pub const QUICK: &str = "quick";
/// 托盘面板的标签。
pub const TRAY: &str = "tray";
/// 浮窗离工作区边缘（与托盘图标）至少留的逻辑像素。
const MARGIN: f64 = 8.0;
/// Windows 透明浮窗四周给阴影留的透明边（逻辑像素）：阴影由页面画在这圈边里（见 [`Surface::inset`]）。
#[cfg(target_os = "windows")]
const SHADOW_INSET: f64 = 24.0;

/// 浮窗材质：macOS 毛玻璃、Windows 11 合成层模糊（`acrylic`）、有合成器的 Linux 半透明玻璃（合成器支持时模糊背后），其余实色。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "lowercase")]
#[allow(dead_code)] // 各平台只用到其中几种
pub enum Material {
    Vibrancy,
    Acrylic,
    Glass,
    Solid,
}

/// 页面要按它画外框：`radius` 为 0 时由系统画圆角（Windows 11 22H2 以前）或干脆直角。
/// Linux 没有合成器时窗口不能透明，圆角由壳把窗口形状裁成圆角矩形（X11 Shape），页面照样按 `radius` 画。
/// Windows 的模糊层由壳按同一个圆弧裁（见 [`win`]），页面那边须是圆弧（不是超椭圆）才对得齐。
#[derive(Debug, Clone, Copy, PartialEq, Serialize)]
pub struct Surface {
    pub material: Material,
    pub radius: f64,
    /// 窗口四周留给阴影的透明边（逻辑像素）：面板画在内缩这么多的位置，外面一圈由页面画阴影。
    /// 只有 Windows 透明浮窗不为 0——DWM 阴影按矩形窗口画、圆角固定约 8px，配不上大圆角（见 [`decorate`]）。
    pub inset: f64,
}

impl Surface {
    /// 面板尺寸（逻辑像素）加上四周阴影边，即窗口尺寸。
    pub fn outer(self, (w, h): (f64, f64)) -> (f64, f64) {
        (w + 2.0 * self.inset, h + 2.0 * self.inset)
    }
}

/// 工作区（物理像素）与缩放。
#[derive(Debug, Clone, Copy, PartialEq)]
pub struct Area {
    pub x: i32,
    pub y: i32,
    pub w: u32,
    pub h: u32,
    pub scale: f64,
}

/// 浮在什么层：小窗与普通浮动面板同层，托盘面板与弹出菜单同层。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
#[cfg_attr(not(target_os = "macos"), allow(dead_code))]
pub enum Level {
    Floating,
    Popup,
}

/// 浮窗为什么要收起。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Dismiss {
    /// 失去焦点（macOS 上为不再是 key window）。
    Blur,
    /// 系统要关掉它（Alt+F4 之类）：一律拦下改为收起。
    Close,
}

/// 收起回调（失焦、系统关窗）。
type OnDismiss = Arc<dyn Fn(&AppHandle, Dismiss) + Send + Sync>;

/// 平台能力：材质与能不能画圆角。setup 时在主线程上先求一次值（Linux 要问 GTK，只能在主线程上）。
static PLATFORM: LazyLock<(Material, bool)> = LazyLock::new(detect);

/// 在主线程上探测平台能力（setup 调用）。
pub fn init() {
    LazyLock::force(&PLATFORM);
}

#[cfg(target_os = "macos")]
fn detect() -> (Material, bool) {
    (Material::Vibrancy, true)
}

/// Windows 11 22H2（build 22621）起：窗口透明，背后的模糊由合成层画并按页面的圆角裁——系统 Acrylic 只能配 DWM
/// 固定约 8px 的圆角，也没法调透明度。更早的版本实色，圆角由 DWM 画（Windows 10 直角）。
#[cfg(target_os = "windows")]
fn detect() -> (Material, bool) {
    let build = windows_version::OsVersion::current().build;
    if build >= 22621 {
        (Material::Acrylic, true)
    } else {
        (Material::Solid, false)
    }
}

/// 有合成器才能透明（玻璃）；没有时实色，圆角靠裁窗口形状，所以两种都要圆角。
#[cfg(target_os = "linux")]
fn detect() -> (Material, bool) {
    let composited = gtk::gdk::Screen::default().is_some_and(|s| s.is_composited());
    let material = if composited {
        Material::Glass
    } else {
        Material::Solid
    };
    (material, true)
}

/// 本平台的浮窗外观；`radius` 是页面想要的圆角。
pub fn surface(radius: f64) -> Surface {
    let (material, rounded) = *PLATFORM;
    #[cfg(target_os = "windows")]
    let inset = if material == Material::Acrylic {
        SHADOW_INSET
    } else {
        0.0
    };
    #[cfg(not(target_os = "windows"))]
    let inset = 0.0;
    Surface {
        material,
        radius: if rounded { radius } else { 0.0 },
        inset,
    }
}

/// 浮窗共用的建窗选项：无边框、不进任务栏、置顶、建好先不显示；有材质时窗口透明（实色窗口不透明，
/// 没有合成器时透明区域会画成黑色）。
/// Linux 上不设「不可调尺寸」：GTK 让不可调尺寸的窗口至少有子控件的自然尺寸，WebKitWebView 的自然尺寸是
/// 200×200，输入条就缩不到 200 以下；无边框窗口本来也没有可拖的边。
/// Windows 透明浮窗不要 DWM 阴影：它按矩形窗口画（带约 8px 圆角与 1px 边线），会在大圆角外露出一圈方框；
/// 改由页面在窗口四周的透明边（`Surface::inset`）里按面板的圆角画阴影。
pub fn decorate<'a>(
    b: WebviewWindowBuilder<'a, Wry, AppHandle>,
    s: Surface,
) -> WebviewWindowBuilder<'a, Wry, AppHandle> {
    let shadow = !cfg!(target_os = "windows") || s.material == Material::Solid;
    let b = b
        .decorations(false)
        .resizable(cfg!(target_os = "linux"))
        .skip_taskbar(true)
        .always_on_top(true)
        .shadow(shadow)
        .visible(false)
        .transparent(s.material != Material::Solid);
    #[cfg(target_os = "macos")]
    let b = {
        use tauri::window::{Effect, EffectState, EffectsBuilder};
        b.effects(
            EffectsBuilder::new()
                .effect(Effect::HudWindow)
                .state(EffectState::Active)
                .radius(s.radius)
                .build(),
        )
    };
    b
}

/// 建好之后：macOS 转成非激活 NSPanel 并挂失焦回调；其它平台在窗口事件里处理失焦与关闭（关闭一律拦下）。
/// Linux：玻璃窗口请合成器模糊背后，实色窗口按 `surface.radius` 把形状裁成圆角矩形（尺寸变了重裁）。
/// Windows：透明窗口挂上按 `surface.radius` 裁圆角、四周内缩 `surface.inset` 的模糊层（尺寸变了重裁）。
pub fn finish(
    window: &WebviewWindow,
    level: Level,
    surface: Surface,
    on_dismiss: impl Fn(&AppHandle, Dismiss) + Send + Sync + 'static,
) {
    let on_dismiss: OnDismiss = Arc::new(on_dismiss);
    #[cfg(target_os = "macos")]
    mac::convert(window, level, on_dismiss.clone());
    #[cfg(not(target_os = "macos"))]
    let _ = level;
    #[cfg(target_os = "linux")]
    let clip = surface.material == Material::Solid && surface.radius > 0.0;
    #[cfg(target_os = "linux")]
    {
        if surface.material == Material::Glass {
            linux::blur_behind(window);
        }
        if clip {
            linux::clip(window, surface.radius);
        }
    }
    #[cfg(target_os = "windows")]
    let backed = surface.material == Material::Acrylic;
    #[cfg(target_os = "windows")]
    if backed {
        win::backdrop(window, surface.radius, surface.inset);
    }
    #[cfg(target_os = "macos")]
    let _ = surface;
    let app = window.app_handle().clone();
    #[cfg(not(target_os = "macos"))]
    let shaped = window.clone();
    window.on_window_event(move |event| match event {
        // macOS 上不靠 Tauri 的焦点事件：面板的事件处理器可能顶掉 tao 的窗口代理，由 resign key 回调代替
        #[cfg(not(target_os = "macos"))]
        WindowEvent::Focused(false) => on_dismiss(&app, Dismiss::Blur),
        WindowEvent::CloseRequested { api, .. } => {
            api.prevent_close();
            on_dismiss(&app, Dismiss::Close);
        }
        #[cfg(target_os = "linux")]
        WindowEvent::Resized(_) if clip => linux::clip(&shaped, surface.radius),
        #[cfg(target_os = "windows")]
        WindowEvent::Resized(_) if backed => win::fit(&shaped, None),
        _ => {}
    });
}

/// 页面换了外框圆角（CSS px，如小窗输入条与聊天段）：Windows 的模糊层、macOS 的毛玻璃跟着改；Linux 的形状不随之变。
/// macOS 的 `radius` 不能超过窗口半高：AppKit 不像 CSS 那样等比缩小，上下圆弧会相交，两端成尖角。
#[cfg_attr(target_os = "linux", allow(dead_code))]
pub fn set_corner(window: &WebviewWindow, radius: f64) {
    #[cfg(target_os = "windows")]
    win::fit(window, Some(radius));
    #[cfg(target_os = "macos")]
    mac::set_corner(window, radius);
    #[cfg(target_os = "linux")]
    let _ = (window, radius);
}

/// 显示并聚焦（macOS 上成为 key window 但不激活应用）。
pub fn show(app: &AppHandle, label: &str) {
    #[cfg(target_os = "macos")]
    if mac::show(app, label) {
        return;
    }
    if let Some(w) = app.get_webview_window(label) {
        let _ = w.show();
        let _ = w.set_focus();
    }
}

pub fn hide(app: &AppHandle, label: &str) {
    #[cfg(target_os = "macos")]
    if mac::hide(app, label) {
        return;
    }
    if let Some(w) = app.get_webview_window(label) {
        let _ = w.hide();
    }
}

/// 直接销毁（不触发 `CloseRequested`）：主窗口关闭即退出时，隐藏的浮窗不能把进程留住。
pub fn destroy(app: &AppHandle, label: &str) {
    #[cfg(target_os = "macos")]
    mac::forget(app, label);
    if let Some(w) = app.get_webview_window(label) {
        let _ = w.destroy();
    }
}

pub fn is_shown(app: &AppHandle, label: &str) -> bool {
    app.get_webview_window(label)
        .is_some_and(|w| w.is_visible().unwrap_or(false))
}

pub fn is_focused(app: &AppHandle, label: &str) -> bool {
    app.get_webview_window(label)
        .is_some_and(|w| w.is_focused().unwrap_or(false))
}

/// 某一点所在显示器的工作区；取不到时用主显示器。
pub fn area_at(app: &AppHandle, x: f64, y: f64) -> Option<Area> {
    let m = app
        .monitor_from_point(x, y)
        .ok()
        .flatten()
        .or_else(|| app.primary_monitor().ok().flatten())?;
    let wa = m.work_area();
    Some(Area {
        x: wa.position.x,
        y: wa.position.y,
        w: wa.size.width,
        h: wa.size.height,
        scale: m.scale_factor(),
    })
}

/// 鼠标所在显示器的工作区。
pub fn cursor_area(app: &AppHandle) -> Option<Area> {
    let p = app.cursor_position().ok();
    match p {
        Some(p) => area_at(app, p.x, p.y),
        None => area_at(app, 0.0, 0.0),
    }
}

/// 把 `v` 夹进 `[lo, hi]`；放不下（`hi < lo`）时贴着 `lo`。
fn clamp(v: f64, lo: f64, hi: f64) -> f64 {
    v.min(hi).max(lo)
}

/// 按锚点放置：`size` 是逻辑尺寸，返回窗口左上角的物理坐标，整窗夹进工作区（四周留 [`MARGIN`]）。
pub fn place_anchored(anchor: QuickAnchor, size: (f64, f64), area: Area) -> (i32, i32) {
    let s = area.scale;
    let (w, h) = (size.0 * s, size.1 * s);
    let m = MARGIN * s;
    let (ax, ay, aw, ah) = (area.x as f64, area.y as f64, area.w as f64, area.h as f64);
    let cx = ax + aw * f64::from(anchor.x.min(1000)) / 1000.0;
    let bottom = ay + ah - f64::from(anchor.bottom) * s;
    let x = clamp(cx - w / 2.0, ax + m, ax + aw - w - m);
    let y = clamp(bottom - h, ay + m, ay + ah - h - m);
    (x.round() as i32, y.round() as i32)
}

/// [`place_anchored`] 的逆运算：窗口左上角与物理尺寸 → 锚点。
pub fn anchor_of(pos: (i32, i32), size: (u32, u32), area: Area) -> QuickAnchor {
    let cx = f64::from(pos.0) + f64::from(size.0) / 2.0;
    let x = ((cx - f64::from(area.x)) / f64::from(area.w.max(1)) * 1000.0).round();
    let bottom_edge = f64::from(pos.1) + f64::from(size.1);
    let bottom = ((f64::from(area.y) + f64::from(area.h) - bottom_edge) / area.scale).round();
    QuickAnchor {
        x: x.clamp(0.0, 1000.0) as u16,
        bottom: bottom.max(0.0) as u32,
    }
}

/// 贴着托盘图标放置：`icon` = `(x, y, w, h)` 物理像素，`size` 是逻辑尺寸。
/// 水平以图标中心对齐；图标在工作区下半部分（任务栏在底部）时放在图标上方，否则放在下方（macOS 菜单栏、顶部面板）。
#[cfg_attr(target_os = "linux", allow(dead_code))]
pub fn place_by_icon(icon: (f64, f64, f64, f64), size: (f64, f64), area: Area) -> (i32, i32) {
    let s = area.scale;
    let (w, h) = (size.0 * s, size.1 * s);
    let m = MARGIN * s;
    let (ax, ay, aw, ah) = (area.x as f64, area.y as f64, area.w as f64, area.h as f64);
    let (ix, iy, iw, ih) = icon;
    let x = clamp(ix + iw / 2.0 - w / 2.0, ax + m, ax + aw - w - m);
    let y = if iy + ih / 2.0 > ay + ah / 2.0 {
        iy.min(ay + ah) - m - h
    } else {
        (iy + ih).max(ay) + m
    };
    let y = clamp(y, ay + m, ay + ah - h - m);
    (x.round() as i32, y.round() as i32)
}

#[cfg(target_os = "macos")]
mod mac {
    #![allow(clippy::unused_unit)]

    use objc2_app_kit::NSVisualEffectView;
    use serde_json::json;
    use tauri::{AppHandle, WebviewWindow};
    use tauri_nspanel::{
        tauri_panel, CollectionBehavior, ManagerExt, Panel, PanelLevel, StyleMask, WebviewWindowExt,
    };

    use super::{Dismiss, Level, OnDismiss};
    use crate::eventlog;

    tauri_panel! {
        panel!(FloatPanel {
            config: {
                can_become_key_window: true,
                is_floating_panel: true
            }
        })

        panel_event!(FloatPanelEvents {
            window_did_resign_key(notification: &NSNotification) -> ()
        })
    }

    /// 在主线程上把窗口转成非激活面板：盖在全屏 App 上、所有 Space 可见、唤起时不激活应用。
    pub fn convert(window: &WebviewWindow, level: Level, on_dismiss: OnDismiss) {
        let w = window.clone();
        let _ = window.run_on_main_thread(move || {
            let label = w.label().to_string();
            let panel = match w.to_panel::<FloatPanel>() {
                Ok(p) => p,
                Err(e) => {
                    eventlog::log(
                        "floating.panel",
                        json!({"label": label, "error": e.to_string()}),
                    );
                    return;
                }
            };
            if let Err(e) = panel.add_style_mask(StyleMask::empty().nonactivating_panel().into()) {
                eventlog::log(
                    "floating.panel",
                    json!({"label": label, "error": e.to_string()}),
                );
            }
            let level = match level {
                Level::Floating => PanelLevel::Floating,
                Level::Popup => PanelLevel::PopUpMenu,
            };
            panel.set_level(level.into());
            panel.set_collection_behavior(
                CollectionBehavior::new()
                    .can_join_all_spaces()
                    .full_screen_auxiliary()
                    .into(),
            );
            panel.set_hides_on_deactivate(false);
            let handler = FloatPanelEvents::new();
            let app = tauri::Manager::app_handle(&w).clone();
            handler.window_did_resign_key(move |_| on_dismiss(&app, Dismiss::Blur));
            panel.set_event_handler(Some(handler.as_ref()));
        });
    }

    /// 改毛玻璃的圆角，并让系统按新形状重算窗口阴影。
    pub fn set_corner(window: &WebviewWindow, radius: f64) {
        let w = window.clone();
        let _ = window.run_on_main_thread(move || {
            let Ok(ptr) = w.ns_window() else { return };
            // SAFETY: Tauri 的 NSWindow 在主线程回调期间存活，借用不离开回调。
            let panel = unsafe { &*ptr.cast::<objc2_app_kit::NSWindow>() };
            // 毛玻璃由 window-vibrancy 直接加在 contentView 下（见 `decorate`）
            let glass = panel.contentView().and_then(|v| {
                v.subviews()
                    .iter()
                    .find_map(|s| s.downcast::<NSVisualEffectView>().ok())
            });
            let Some(glass) = glass else { return };
            // SAFETY: 与 window-vibrancy 建视图时设圆角用的是同一个方法，参数是 CGFloat，无返回值
            let () = unsafe { objc2::msg_send![&*glass, setCornerRadius: radius] };
            panel.invalidateShadow();
        });
    }

    /// 是面板就在主线程上显示并成为 key window；不是面板（转换失败）返回 false，走普通窗口。
    pub fn show(app: &AppHandle, label: &str) -> bool {
        let Ok(panel) = app.get_webview_panel(label) else {
            return false;
        };
        let _ = app.run_on_main_thread(move || panel.show_and_make_key());
        true
    }

    pub fn hide(app: &AppHandle, label: &str) -> bool {
        let Ok(panel) = app.get_webview_panel(label) else {
            return false;
        };
        let _ = app.run_on_main_thread(move || panel.hide());
        true
    }

    /// 销毁前从面板表里移除，并把窗口还原成 Tauri 能管理的 NSWindow。
    pub fn forget(app: &AppHandle, label: &str) {
        if let Some(panel) = app.remove_webview_panel(label) {
            let _ = panel.to_window();
        }
    }
}

/// Linux（GTK）：玻璃的模糊请求与无合成器时的圆角形状。GTK 只能在主线程上动。
#[cfg(target_os = "linux")]
mod linux {
    use gtk::prelude::*;
    use gtk::{cairo, gdk};
    use tauri::WebviewWindow;

    /// 请合成器模糊窗口背后（KWin 认 `_KDE_NET_WM_BLUR_BEHIND_REGION`，空区域 = 整个窗口）。只在 X11 上设；
    /// 不支持的合成器（GNOME Mutter）忽略它，窗口仍是半透明玻璃。
    pub fn blur_behind(window: &WebviewWindow) {
        let w = window.clone();
        let _ = window.run_on_main_thread(move || {
            let Ok(gw) = w.gtk_window() else { return };
            gw.realize();
            let Some(win) = gw.window() else { return };
            if win.display().type_().name() != "GdkX11Display" {
                return;
            }
            gdk::property_change(
                &win,
                &gdk::Atom::intern("_KDE_NET_WM_BLUR_BEHIND_REGION"),
                &gdk::Atom::intern("CARDINAL"),
                32,
                gdk::PropMode::Replace,
                gdk::ChangeData::ULongs(&[]),
            );
        });
    }

    /// 把窗口形状裁成圆角矩形（逻辑像素，GTK 按缩放换算）。
    pub fn clip(window: &WebviewWindow, radius: f64) {
        let w = window.clone();
        let _ = window.run_on_main_thread(move || {
            let Ok(gw) = w.gtk_window() else { return };
            let (width, height) = gw.size();
            let rects = super::rounded_rows(width, height, radius.round() as i32)
                .into_iter()
                .map(|(x, y, w, h)| cairo::RectangleInt::new(x, y, w, h))
                .collect::<Vec<_>>();
            gw.shape_combine_region(Some(&cairo::Region::create_rectangles(&rects)));
        });
    }
}

/// Windows：透明浮窗背后的模糊。合成层（Windows.UI.Composition）在 WebView 下面挂一块 HostBackdrop 画刷
/// （系统已模糊好的窗口背后内容），用抗锯齿的圆角矩形裁剪，页面的半透明底色与描边画在它上面。
/// 合成对象只在主线程上建与改（主线程需有 DispatcherQueue）。
#[cfg(target_os = "windows")]
mod win {
    use std::cell::{Cell, OnceCell, RefCell};
    use std::collections::HashMap;
    use std::ffi::c_void;

    use serde_json::json;
    use tauri::WebviewWindow;
    use windows::core::{Interface, Result, BOOL};
    use windows::System::{DispatcherQueue, DispatcherQueueController};
    use windows::Win32::Foundation::{HWND, RECT};
    use windows::Win32::Graphics::Dwm::{
        DwmSetWindowAttribute, DWMWA_USE_HOSTBACKDROPBRUSH, DWMWA_WINDOW_CORNER_PREFERENCE,
        DWMWCP_DONOTROUND, DWM_WINDOW_CORNER_PREFERENCE,
    };
    use windows::Win32::System::WinRT::Composition::ICompositorDesktopInterop;
    use windows::Win32::System::WinRT::{
        CreateDispatcherQueueController, DispatcherQueueOptions, DQTAT_COM_NONE,
        DQTYPE_THREAD_CURRENT,
    };
    use windows::Win32::UI::HiDpi::GetDpiForWindow;
    use windows::Win32::UI::WindowsAndMessaging::GetClientRect;
    use windows::UI::Composition::Desktop::DesktopWindowTarget;
    use windows::UI::Composition::{CompositionRoundedRectangleGeometry, Compositor};
    use windows_numerics::Vector2;

    /// 一个浮窗的模糊层：目标要留着（释放即从窗口上摘掉），裁剪形状随窗口尺寸与页面圆角（CSS px）改，
    /// 四周内缩阴影边（CSS px）。
    struct Backdrop {
        _target: DesktopWindowTarget,
        shape: CompositionRoundedRectangleGeometry,
        radius: Cell<f64>,
        inset: f64,
    }

    thread_local! {
        /// 主线程的合成器；线程原本没有 DispatcherQueue 时由这里建的控制器要一直留着。
        static COMPOSITOR: OnceCell<(Option<DispatcherQueueController>, Compositor)> =
            const { OnceCell::new() };
        static BACKDROPS: RefCell<HashMap<isize, Backdrop>> = RefCell::new(HashMap::new());
    }

    fn compositor() -> Result<Compositor> {
        COMPOSITOR.with(|cell| {
            if let Some((_, c)) = cell.get() {
                return Ok(c.clone());
            }
            let queue = if DispatcherQueue::GetForCurrentThread().is_ok() {
                None
            } else {
                let options = DispatcherQueueOptions {
                    dwSize: size_of::<DispatcherQueueOptions>() as u32,
                    threadType: DQTYPE_THREAD_CURRENT,
                    apartmentType: DQTAT_COM_NONE,
                };
                // SAFETY: 在主线程（窗口所在的消息循环线程）上调用，参数按文档填好尺寸
                Some(unsafe { CreateDispatcherQueueController(options)? })
            };
            let c = Compositor::new()?;
            let _ = cell.set((queue, c.clone()));
            Ok(c)
        })
    }

    fn hwnd_of(window: &WebviewWindow) -> Option<isize> {
        window.hwnd().ok().map(|h| h.0 as isize)
    }

    /// 给窗口挂上按 `radius`（CSS px）裁圆角、四周内缩 `inset` 的模糊层；失败只记日志，窗口仍是透明的半透明底色。
    pub fn backdrop(window: &WebviewWindow, radius: f64, inset: f64) {
        let Some(hwnd) = hwnd_of(window) else { return };
        let _ = window.run_on_main_thread(move || {
            if let Err(e) = attach(HWND(hwnd as *mut c_void), radius, inset) {
                crate::eventlog::log("float.backdrop", json!({"error": e.to_string()}));
            }
        });
    }

    /// 重裁：窗口尺寸变了（`radius` 为 None），或页面换了圆角。
    pub fn fit(window: &WebviewWindow, radius: Option<f64>) {
        let Some(hwnd) = hwnd_of(window) else { return };
        let _ = window.run_on_main_thread(move || {
            BACKDROPS.with(|m| {
                if let Some(b) = m.borrow().get(&hwnd) {
                    if let Some(r) = radius {
                        b.radius.set(r);
                    }
                    let _ = b.fit(HWND(hwnd as *mut c_void));
                }
            });
        });
    }

    fn attach(hwnd: HWND, radius: f64, inset: f64) -> Result<()> {
        let on = BOOL::from(true);
        // SAFETY: hwnd 是本进程刚建好的浮窗，属性值的指针与尺寸对应
        unsafe {
            // Win32 窗口要先声明才能用 HostBackdrop 画刷
            DwmSetWindowAttribute(
                hwnd,
                DWMWA_USE_HOSTBACKDROPBRUSH,
                (&raw const on).cast::<c_void>(),
                size_of::<BOOL>() as u32,
            )?;
            // 无边框窗口本来不被 DWM 圆角；显式关掉，免得哪个版本把 8px 圆角裁进自绘圆角
            let corner = DWMWCP_DONOTROUND;
            let _ = DwmSetWindowAttribute(
                hwnd,
                DWMWA_WINDOW_CORNER_PREFERENCE,
                (&raw const corner).cast::<c_void>(),
                size_of::<DWM_WINDOW_CORNER_PREFERENCE>() as u32,
            );
        }
        let c = compositor()?;
        let interop: ICompositorDesktopInterop = c.cast()?;
        // SAFETY: 同上；false = 合成树在窗口内容（WebView）下面
        let target = unsafe { interop.CreateDesktopWindowTarget(hwnd, false)? };
        let visual = c.CreateSpriteVisual()?;
        visual.SetRelativeSizeAdjustment(Vector2 { X: 1.0, Y: 1.0 })?;
        visual.SetBrush(&c.CreateHostBackdropBrush()?)?;
        let shape = c.CreateRoundedRectangleGeometry()?;
        visual.SetClip(&c.CreateGeometricClipWithGeometry(&shape)?)?;
        target.SetRoot(&visual)?;
        let b = Backdrop {
            _target: target,
            shape,
            radius: Cell::new(radius),
            inset,
        };
        b.fit(hwnd)?;
        BACKDROPS.with(|m| m.borrow_mut().insert(hwnd.0 as isize, b));
        Ok(())
    }

    impl Backdrop {
        /// 合成层按物理像素：圆角与阴影边按窗口 DPI 换算，圆角像 CSS 一样夹到短边一半（单行输入条两端是半圆）。
        fn fit(&self, hwnd: HWND) -> Result<()> {
            let mut rc = RECT::default();
            // SAFETY: hwnd 有效，rc 是本地变量
            unsafe { GetClientRect(hwnd, &mut rc)? };
            // SAFETY: 同上
            let scale = f64::from(unsafe { GetDpiForWindow(hwnd) }.max(96)) / 96.0;
            let inset = self.inset * scale;
            let w = (f64::from(rc.right - rc.left) - 2.0 * inset).max(0.0);
            let h = (f64::from(rc.bottom - rc.top) - 2.0 * inset).max(0.0);
            // 与 CSS 对放不下的统一圆角等比缩小的结果一致
            let r = (self.radius.get() * scale).min(w / 2.0).min(h / 2.0) as f32;
            self.shape.SetOffset(Vector2 {
                X: inset as f32,
                Y: inset as f32,
            })?;
            self.shape.SetSize(Vector2 {
                X: w as f32,
                Y: h as f32,
            })?;
            self.shape.SetCornerRadius(Vector2 { X: r, Y: r })
        }
    }
}

/// 圆角矩形拆成的矩形 `(x, y, w, h)`：中段一整块，上下圆角各按行内缩。
#[cfg_attr(not(target_os = "linux"), allow(dead_code))]
fn rounded_rows(width: i32, height: i32, radius: i32) -> Vec<(i32, i32, i32, i32)> {
    if width <= 0 || height <= 0 {
        return Vec::new();
    }
    let r = radius.clamp(0, width.min(height) / 2);
    let mut rows = vec![(0, r, width, height - 2 * r)];
    let rf = f64::from(r);
    for y in 0..r {
        let dy = rf - f64::from(y) - 0.5;
        let inset = (rf - (rf * rf - dy * dy).max(0.0).sqrt()).round() as i32;
        rows.push((inset, y, width - 2 * inset, 1));
        rows.push((inset, height - 1 - y, width - 2 * inset, 1));
    }
    rows
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::config::DEFAULT_QUICK_ANCHOR;

    #[test]
    fn rounded_rows_cover_each_line_once_and_cut_corners() {
        // 半径超过短边一半时夹到一半（输入条 40 高、要 24 的圆角 -> 20）
        let rows = rounded_rows(100, 40, 24);
        let mut lines = vec![0; 40];
        for &(x, y, w, h) in &rows {
            assert!(x >= 0 && x + w <= 100, "{x} {w}");
            for line in y..y + h {
                lines[line as usize] += 1;
            }
        }
        assert!(lines.iter().all(|&n| n == 1), "{lines:?}");
        let inset = |y: i32| rows.iter().find(|r| r.1 == y && r.3 == 1).unwrap().0;
        // 最上一行缩得最多，越往下越少；上下对称；中段整宽
        assert!(inset(0) >= 12, "{}", inset(0));
        assert!(inset(0) > inset(10) && inset(10) > inset(19));
        assert_eq!(inset(0), inset(39));
        assert_eq!(rows[0], (0, 20, 100, 0));
        assert!(rounded_rows(0, 40, 8).is_empty());
        assert_eq!(rounded_rows(50, 30, 0), vec![(0, 0, 50, 30)]);
    }

    fn area(x: i32, y: i32, w: u32, h: u32, scale: f64) -> Area {
        Area { x, y, w, h, scale }
    }

    fn inside(p: (i32, i32), size: (f64, f64), a: Area) -> bool {
        let (w, h) = (size.0 * a.scale, size.1 * a.scale);
        p.0 >= a.x
            && p.1 >= a.y
            && f64::from(p.0) + w <= f64::from(a.x) + f64::from(a.w)
            && f64::from(p.1) + h <= f64::from(a.y) + f64::from(a.h)
    }

    #[test]
    fn anchored_default() {
        let a = area(0, 0, 1920, 1080, 1.0);
        assert_eq!(
            place_anchored(DEFAULT_QUICK_ANCHOR, (720.0, 56.0), a),
            (600, 928)
        );
        let hi = area(0, 0, 3840, 2160, 2.0);
        assert_eq!(
            place_anchored(DEFAULT_QUICK_ANCHOR, (720.0, 56.0), hi),
            (1200, 1856)
        );
        // 第二块屏（偏移的工作区）
        let off = area(1920, 30, 1920, 1050, 1.0);
        assert_eq!(
            place_anchored(DEFAULT_QUICK_ANCHOR, (720.0, 56.0), off),
            (1920 + 600, 30 + 1050 - 96 - 56)
        );
    }

    #[test]
    fn anchored_clamped() {
        let a = area(0, 0, 1280, 800, 1.0);
        for anchor in [
            QuickAnchor { x: 0, bottom: 0 },
            QuickAnchor {
                x: 1000,
                bottom: 5000,
            },
        ] {
            let p = place_anchored(anchor, (720.0, 640.0), a);
            assert!(inside(p, (720.0, 640.0), a), "{anchor:?} → {p:?}");
            assert!(p.0 >= 8 && p.1 >= 8, "{p:?}");
        }
    }

    #[test]
    fn anchor_roundtrip() {
        for (a, size) in [
            (area(0, 0, 1920, 1080, 1.0), (720.0, 56.0)),
            (area(0, 0, 3840, 2160, 2.0), (440.0, 640.0)),
            (area(-1440, 25, 1440, 875, 1.0), (720.0, 120.0)),
        ] {
            for anchor in [
                DEFAULT_QUICK_ANCHOR,
                QuickAnchor {
                    x: 300,
                    bottom: 200,
                },
            ] {
                let p = place_anchored(anchor, size, a);
                let phys = (
                    (size.0 * a.scale).round() as u32,
                    (size.1 * a.scale).round() as u32,
                );
                assert_eq!(anchor_of(p, phys, a), anchor, "{a:?} {size:?}");
            }
        }
    }

    #[test]
    fn by_icon() {
        let size = (360.0, 420.0);
        // Windows 底部任务栏：图标在工作区下方，面板贴在图标上方
        let a = area(0, 0, 1920, 1040, 1.0);
        let p = place_by_icon((1800.0, 1044.0, 24.0, 32.0), size, a);
        assert!(inside(p, size, a), "{p:?}");
        assert_eq!(p.1, 1040 - 8 - 420);
        assert_eq!(p.0, 1920 - 8 - 360);
        // macOS 顶部菜单栏：面板贴在图标下方，水平以图标为中心
        let a = area(0, 50, 2880, 1750, 2.0);
        let p = place_by_icon((2000.0, 0.0, 44.0, 48.0), size, a);
        assert!(inside(p, size, a), "{p:?}");
        assert_eq!(p.1, 50 + 16);
        assert_eq!(p.0, 2022 - 360);
        // 左侧任务栏：工作区从 x=48 开始，面板夹进工作区并贴着图标的高度
        let a = area(48, 0, 1872, 1080, 1.0);
        let p = place_by_icon((8.0, 1000.0, 32.0, 32.0), size, a);
        assert!(inside(p, size, a), "{p:?}");
        assert_eq!(p.0, 48 + 8);
        assert_eq!(p.1, 1000 - 8 - 420);
        // 任务栏溢出区的图标（在工作区内）：贴在图标上方
        let a = area(0, 0, 1920, 1040, 1.0);
        let p = place_by_icon((1700.0, 980.0, 32.0, 32.0), size, a);
        assert!(inside(p, size, a), "{p:?}");
        assert_eq!(p.1, 980 - 8 - 420);
    }
}
