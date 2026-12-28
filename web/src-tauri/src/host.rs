//! 宿主命令（连接页与远程页面调用的 IPC）与托盘 / 通知 / 深链接共用的窗口操作。
//!
//! 远程能力只含 `host_*`：它们可能被 portal iframe 里的任意页面调用（Linux / Android 上无法区分），
//! 所以没有任何返回令牌、读写任意文件或执行命令的命令；更换服务器只把窗口带回连接页由用户确认。
//! 唯一的例外是桌面端本机 Agent（`host_local_agent_set`）：它只把壳从已配对服务器取来、校验过摘要的 orbd
//! 连回同一台服务器，命令不接收页面给的路径或程序（见 [`crate::localagent`]）。
//! 唯一写盘的 `host_share_stage` 只写进私有缓存目录里壳自己生成的 token 目录（`share-out/<token>/`），
//! `host_share_sheet` 只接受当前批的 token，交给系统分享面板的路径全由壳决定（见 [`crate::share_sheet`]）。

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex, MutexGuard};

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use tauri::{AppHandle, Manager, State, WebviewWindow};
use tauri_plugin_opener::OpenerExt;

use crate::api::{Api, HttpApi};
use crate::config::TokenStoreKind;
use crate::eventlog;
use crate::i18n::Lang;
use crate::notify::{self, Bucket, HostNotification, Notifier};
use crate::session::{Core, LauncherState, Nav, Next, SharedNav};
use crate::webview::{self, TauriShell};
/// 主窗口标签。
pub const MAIN: &str = "main";
/// 宿主命令集版本：以后新增命令就加一（2 = M7 移动端命令，3 = 桌面自绘标题栏 `host_window` 与 `chrome`，
/// 4 = iOS 原生底栏 `host_tab_bar_*` 与 `tabbar` 事件，5 = iOS 原生页头 `host_header_*` 与 `header` 事件，
/// 6 = iOS 可替换图标 `host_app_icon_*`，7 = iOS 原生底栏改为系统 `UITabBar` 垫在 WebView 之下（spec 带 `bg`），
/// 8 = iOS 下沉侧栏改由 WKWebView 的根滚动驱动：`host_sink_set` / `host_sink_show`，原生按 `contentOffset` 跟随，
/// 底栏只收遮挡 `host_tab_bar_cover`（不再收卡片位置），`host_header_show` 只剩透明度；原生底栏改为浮在 WebView 之上、
/// 右缘随根滚动裁到卡片左缘（spec 不再带 `bg`）；原生页头 `title` 可为 null（首页只有侧栏钮）；`host_sink_set` 生效前
/// 非空的 `host_tab_bar_set` / `host_header_set` 一律 `unsupported`，9 = 官方推送网关（M28）：`host_push_enable` 可带
/// `transport: "default" | "unifiedpush"`，`MobileInfo.push` 增加 `alt`、`channel` 可为 `apns`、不再出现 `unsupported`，
/// 错误码增加 `gateway_*`，10 = 移动端全局助手头像原生共享缓存同步（`host_sync_assistant_avatar`），
/// 11 = 桌面端开放 `host_open_external`，全平台统一外链打开，
/// 12 = 桌面端开机自启与启动时隐藏：settings 带 autostart / startHidden，host_info 带 autostartError，
/// 13 = iPhone Duo 原生竖栏 `host_rail_set` 与 `railtap` 事件（iOS 27.1+），
/// 14 = 系统分享面板 `host_share_stage` / `host_share_sheet`（全平台注册；Linux 报 `unsupported`），
/// 15 = 分享进来先发元数据、按池导入（`host_share_import`）、落点同步（`host_intake_targets_set`），
/// `host_share_ack` 改在预填或放弃之后（移动端；页面 bridge < 15 时壳仍先上传再发旧形状），
/// 16 = Handoff `host_activity_set`（iOS、macOS；其它平台空操作），桌面也收分享进来（打开方式、拖到图标、
/// 「发送到」、macOS 服务菜单）并开放 `host_share_import` / `host_share_ack` / `host_intake_targets_set`，
/// 17 = 移动端清除已投递通知 `host_clear_notifications`（页面在线程已读时调用），
/// 18 = 桌面端本机 Agent：`host_local_agent` / `host_local_agent_set` / `host_pick_folder` 与 `localAgent` 事件，
/// 19 = quick 窗口（`host_quick`，只给 quick 窗口的能力）、settings 带 quickShortcut / quickResetMinutes、
/// `host_set_status` 带 panel、quick 与 tray 事件），
/// 20 = iOS 原生页头的名字胶囊（`title.pill`）与工具胶囊（`tools`，`header` 事件 `op: "tool"`）：Bot 主线页头改用原生 Liquid Glass，
/// 21 = iOS 原生页头的工具钮可画圆形头像（`avatar`）与右下角标（`badge`）：Bot 旁支对话页头的「回主线」头像钮，
/// 22 = 健康数据 `host_health_state` / `host_health_enable` / `host_health_disable` / `host_health_sync`（移动端注册，只有 iOS 可用）。
/// 23 = iOS 能下载：下完弹系统分享面板，`download` 事件多出 `ready`（下完，面板弹出）与 `dismissed`（关掉了面板，没有存），
/// 24 = 移动端请系统把屏幕横过来、竖回去 `host_orientation_set`（手机上放大桌面时用）。
pub const BRIDGE: u32 = 24;

/// `host_open_external` 的令牌桶：突发 3，每 2 秒补 1。
const OPEN_BURST: f64 = 3.0;
const OPEN_REFILL_MS: f64 = 2_000.0;
/// `host_share_sheet` 的令牌桶（与 `open_bucket` 分开）：突发 3，每 2 秒补 1。
const SHARE_BURST: f64 = 3.0;
const SHARE_REFILL_MS: f64 = 2_000.0;

pub type SessionCore = Core<HttpApi, TauriShell>;
/// 同步回调（窗口事件、托盘、通知）需要读的偏好，镜像自配置。
#[derive(Debug, Clone, Copy)]
pub struct Prefs {
    #[cfg(desktop)]
    pub close_to_tray: bool,
    #[cfg(desktop)]
    pub auto_update: bool,
    pub lang: Lang,
}

/// 进程级状态（`app.manage(Arc<Desktop>)`）。
pub struct Desktop {
    pub core: tokio::sync::Mutex<SessionCore>,
    nav: SharedNav,
    prefs: Mutex<Prefs>,
    launcher_ready: AtomicBool,
    /// `--smoke`：首次 `launcher_state` 后退出 0。
    pub smoke: bool,
    /// 应用版本：Tauri 配置的 `package_info().version`（可被 `--config` 覆盖，更新器比较的就是它）。
    pub version: String,
    pub notifier: Notifier,
    open_bucket: Mutex<Bucket>,
    /// 分享出去的暂存区（`<app_cache_dir>/share-out`，setup 时定下根目录并清空）。
    pub share_out: crate::share_sheet::Outbox,
    share_bucket: Mutex<Bucket>,
    nav_recovery: Mutex<crate::mobile_logic::NavRecovery>,
    /// 主 WebView 已建好（移动端会话启动前要等它，见 [`crate::mobile_logic::WebviewGate`]）。
    #[cfg(mobile)]
    pub webview_up: crate::mobile_logic::WebviewGate,
    #[cfg(desktop)]
    visible: AtomicBool,
    /// 托盘可用；不可用时本次运行关窗即退出。
    #[cfg(desktop)]
    tray_available: AtomicBool,
    #[cfg(desktop)]
    restored_logged: AtomicBool,
    #[cfg(desktop)]
    geometry_gen: std::sync::atomic::AtomicU64,
    #[cfg(desktop)]
    resize_gen: std::sync::atomic::AtomicU64,
    /// 上次推给页面的窗口状态（最大化 / 全屏 / 聚焦），变化时才再推。
    #[cfg(desktop)]
    window_flags: Mutex<Option<crate::chrome::WindowFlags>>,
    #[cfg(desktop)]
    status: Mutex<HostStatus>,
    #[cfg(desktop)]
    pub tray: std::sync::OnceLock<crate::tray::Tray>,
    #[cfg(desktop)]
    pub shortcut: crate::shortcut::Registration,
    #[cfg(desktop)]
    pub updater: crate::updater::Updater,
    /// 最近一次开启 / 关闭开机自启的失败；成功时清空。
    #[cfg(desktop)]
    autostart_error: Mutex<Option<String>>,
    /// 分享进来（桌面只记路径、没有旧流程）。
    #[cfg(desktop)]
    pub intake: crate::intake::Intake<crate::intake::InPlace, HttpApi>,
    /// 本机 Agent：托管的 orbd 子进程与状态。
    #[cfg(desktop)]
    pub local_agent: crate::localagent::Manager,
    /// 快速提问小窗。
    #[cfg(desktop)]
    pub quick: crate::quick::Quick,
    /// 托盘面板（Windows / macOS）。
    #[cfg(any(target_os = "windows", target_os = "macos"))]
    pub tray_panel: crate::traypanel::TrayPanel,
}

impl Desktop {
    pub fn new(core: SessionCore, nav: SharedNav, smoke: bool, version: String) -> Self {
        let cfg = core.config();
        #[cfg(desktop)]
        let intake = crate::intake::Intake::new(
            crate::intake::InPlace,
            core.api(),
            eventlog::handle(),
            false,
        );
        let prefs = Prefs {
            #[cfg(desktop)]
            close_to_tray: cfg.close_to_tray,
            #[cfg(desktop)]
            auto_update: cfg.auto_update,
            lang: cfg.lang(),
        };
        Self {
            core: tokio::sync::Mutex::new(core),
            nav,
            prefs: Mutex::new(prefs),
            launcher_ready: AtomicBool::new(false),
            smoke,
            version,
            notifier: Notifier::default(),
            open_bucket: Mutex::new(Bucket::new(OPEN_BURST, OPEN_REFILL_MS)),
            share_out: Default::default(),
            share_bucket: Mutex::new(Bucket::new(SHARE_BURST, SHARE_REFILL_MS)),
            nav_recovery: Mutex::new(crate::mobile_logic::NavRecovery::default()),
            #[cfg(mobile)]
            webview_up: Default::default(),
            #[cfg(desktop)]
            visible: AtomicBool::new(true),
            #[cfg(desktop)]
            tray_available: AtomicBool::new(false),
            #[cfg(desktop)]
            restored_logged: AtomicBool::new(false),
            #[cfg(desktop)]
            geometry_gen: Default::default(),
            #[cfg(desktop)]
            resize_gen: Default::default(),
            #[cfg(desktop)]
            window_flags: Mutex::new(None),
            #[cfg(desktop)]
            status: Mutex::new(HostStatus::default()),
            #[cfg(desktop)]
            tray: std::sync::OnceLock::new(),
            #[cfg(desktop)]
            shortcut: Default::default(),
            #[cfg(desktop)]
            updater: Default::default(),
            #[cfg(desktop)]
            autostart_error: Mutex::new(None),
            #[cfg(desktop)]
            intake,
            #[cfg(desktop)]
            local_agent: Default::default(),
            #[cfg(desktop)]
            quick: Default::default(),
            #[cfg(any(target_os = "windows", target_os = "macos"))]
            tray_panel: Default::default(),
        }
    }

    pub fn nav(&self) -> MutexGuard<'_, Nav> {
        self.nav.lock().unwrap_or_else(|e| e.into_inner())
    }

    pub fn prefs(&self) -> Prefs {
        *self.prefs.lock().unwrap_or_else(|e| e.into_inner())
    }

    fn set_prefs(&self, f: impl FnOnce(&mut Prefs)) {
        f(&mut self.prefs.lock().unwrap_or_else(|e| e.into_inner()));
    }

    #[cfg(desktop)]
    fn set_autostart_error(&self, e: Option<String>) {
        *self
            .autostart_error
            .lock()
            .unwrap_or_else(|e| e.into_inner()) = e;
    }

    #[cfg(desktop)]
    fn autostart_error(&self) -> Option<String> {
        self.autostart_error
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .clone()
    }

    pub fn lang(&self) -> Lang {
        self.prefs().lang
    }

    /// 申请一次系统浏览器打开配额（`host_open_external` 与主框架逃逸兜底共用同一令牌桶）。
    pub fn take_open_token(&self) -> bool {
        self.open_bucket
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .take(eventlog::now_ms())
    }

    /// 申请一次系统分享面板配额（`host_share_sheet` 独用）。
    fn take_share_token(&self) -> bool {
        self.share_bucket
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .take(eventlog::now_ms())
    }

    /// 记录 Oryn 页面已就绪的路由，并重置逃逸恢复状态。
    pub fn note_ready(&self, origin: &str, path: &str) {
        self.nav_recovery
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .note_ready(origin, path);
    }

    /// 主框架发生跨源逃逸：按恢复状态机决定恢复回上次就绪路由或直接退回连接页。
    pub fn on_nav_escape(&self, server: &str) -> crate::mobile_logic::RecoveryAction {
        self.nav_recovery
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .on_escape(server)
    }

    #[cfg(desktop)]
    /// 记录一次 `window.restored{width,height,x,y}`：尺寸取内容区（与窗口状态插件保存 / 恢复的值、
    /// `xdotool windowsize` 设定的值同一口径），位置取外框左上角。
    fn log_window_restored(&self, window: &WebviewWindow) {
        if self.restored_logged.load(Ordering::SeqCst) {
            return;
        }
        // 窗口映射前（GTK 收到 configure 之前）外框为 0×0：等到有实际尺寸再记
        let (Ok(size), Ok(pos)) = (window.inner_size(), window.outer_position()) else {
            return;
        };
        if size.width == 0 || size.height == 0 {
            return;
        }
        if !self.restored_logged.swap(true, Ordering::SeqCst) {
            eventlog::log(
                "window.restored",
                json!({"width": size.width, "height": size.height, "x": pos.x, "y": pos.y}),
            );
            #[cfg(not(target_os = "macos"))]
            heal_restored_geometry(window);
        }
    }

    /// 连接页已调用过 `launcher_state`（冒烟模式的判据）。
    #[cfg(desktop)]
    pub fn launcher_seen(&self) -> bool {
        self.launcher_ready.load(Ordering::SeqCst)
    }

    #[cfg(desktop)]
    pub fn set_tray_available(&self, ok: bool) {
        self.tray_available.store(ok, Ordering::SeqCst);
    }

    /// 页面最近一次上报的托盘状态。
    #[cfg(desktop)]
    pub fn status(&self) -> HostStatus {
        self.status
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .clone()
    }

    /// 关窗时是否藏到托盘（托盘不可用时为 false，避免「藏起来却没有入口」）。
    #[cfg(desktop)]
    pub fn close_to_tray(&self) -> bool {
        self.prefs().close_to_tray && self.tray_available.load(Ordering::SeqCst)
    }
}

/// 取进程级状态（`setup` 完成前为 `None`）。
pub fn desktop(app: &AppHandle) -> Option<Arc<Desktop>> {
    app.try_state::<Arc<Desktop>>().map(|s| s.inner().clone())
}

// ---------------------------------------------------------------- 托盘状态

#[cfg(desktop)]
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum StatusKind {
    Awaiting,
    Unread,
}

#[cfg(desktop)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct StatusItem {
    pub thread_id: String,
    #[serde(default)]
    pub title: String,
    pub kind: StatusKind,
}

/// 托盘面板里的一条线程（bridge 19 起页面才给）。
#[cfg(desktop)]
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PanelThread {
    pub thread_id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub project: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub activity: Option<String>,
    #[serde(default)]
    pub updated_at: i64,
}

/// 托盘面板的分组数据（bridge 19 起）：各组已按更新时间排好并截断，`working_count` 是截断前的数量。
#[cfg(desktop)]
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct PanelStatus {
    pub awaiting: Vec<PanelThread>,
    pub unread: Vec<PanelThread>,
    pub working: Vec<PanelThread>,
    pub recent: Vec<PanelThread>,
    pub working_count: u32,
    pub theme: String,
    pub accent: String,
}

/// `host_set_status` 的参数。
#[cfg(desktop)]
#[derive(Debug, Clone, Default, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct HostStatus {
    pub awaiting: u32,
    pub unread: u32,
    #[serde(default)]
    pub items: Vec<StatusItem>,
    /// 旧页面不给：托盘面板退回用 `items`。
    #[serde(default)]
    pub panel: Option<PanelStatus>,
}

// ---------------------------------------------------------------- 窗口操作

fn main_window(app: &AppHandle) -> Option<WebviewWindow> {
    app.get_webview_window(MAIN)
}

/// 向当前页面派发 `oryn:host` 事件。
pub fn emit(app: &AppHandle, detail: Value) {
    if let Some(w) = main_window(app) {
        let _ = w.eval(webview::event_script(&detail));
    }
}

/// `(visible, focused)`；`visible = is_visible && !is_minimized`。
#[cfg(desktop)]
pub fn main_window_flags(app: &AppHandle) -> (bool, bool) {
    let Some(w) = main_window(app) else {
        return (false, false);
    };
    let visible = w.is_visible().unwrap_or(false) && !w.is_minimized().unwrap_or(false);
    (visible, w.is_focused().unwrap_or(false))
}

/// 重新计算可见性；变化时记录 `window{visible}` 并通知页面（移动端不发：页面用 `visibilitychange`）。
/// Windows 上每次都把结果同步给 WebView2（见 [`sync_webview_visibility`]）。
#[cfg(desktop)]
pub fn refresh_visibility(app: &AppHandle) {
    let Some(d) = desktop(app) else { return };
    let (visible, _) = main_window_flags(app);
    #[cfg(windows)]
    sync_webview_visibility(app, visible);
    if d.visible.swap(visible, Ordering::SeqCst) != visible {
        eventlog::log("window", json!({"visible": visible}));
        emit(app, json!({"type": "visibility", "visible": visible}));
    }
}

/// Windows：WebView2 不随宿主窗口最小化 / 隐藏改变自身可见性（wry 在最小化时什么也不做），页面一直按「可见」
/// 渲染、跑动画、不节流。这里把窗口可见性同步到控制器的 `IsVisible`：不可见时 WebView2 停止渲染、页面转为
/// `hidden`（含 iframe），回到可见再恢复。每次都设而不比对上一次：控制器的初值由 wry 建窗时决定，这里不缓存它。
#[cfg(windows)]
fn sync_webview_visibility(app: &AppHandle, visible: bool) {
    let Some(w) = main_window(app) else { return };
    let _ = w.with_webview(move |wv| {
        // SAFETY: with_webview 在主线程回调，给的是主窗口仍存活的 WebView2 控制器，只在回调内使用
        let _ = unsafe { wv.controller().SetIsVisible(visible) };
    });
}

/// 启动时主窗口是否显示。只有「由开机自启拉起 + 开了启动时隐藏 + 已配对」才先不显示；未配对时连接页必须可见。
#[cfg(desktop)]
pub fn start_visible(autostart: bool, start_hidden: bool, paired: bool) -> bool {
    !(autostart && start_hidden && paired)
}

/// 显示并聚焦主窗口。
/// Linux：从隐藏中唤出前先撤掉 GTK 的全屏状态。WebKitGTK 的元素全屏直接让 GTK 窗口全屏，tao 不知道
/// （`is_fullscreen()` 仍为假），隐藏时网页退出了全屏，窗口却会按全屏重新映射。我们藏起的窗口唤出时不该是全屏。
pub fn show_main(app: &AppHandle) {
    if let Some(w) = main_window(app) {
        #[cfg(target_os = "linux")]
        if !w.is_visible().unwrap_or(true) {
            let g = w.clone();
            let _ = app.run_on_main_thread(move || {
                use gtk::prelude::GtkWindowExt;
                if let Ok(gw) = g.gtk_window() {
                    gw.unfullscreen();
                }
            });
        }
        let _ = w.show();
        #[cfg(desktop)]
        let _ = w.unminimize();
        let _ = w.set_focus();
    }
    #[cfg(desktop)]
    refresh_visibility(app);
}

/// 隐藏主窗口（先保存窗口状态，其间撤掉窗口全屏）。
/// Windows / Linux 上网页的元素全屏要一起退：运行时只有网页→窗口方向的同步（WebView 的全屏元素变化 → `set_fullscreen`），
/// 只撤窗口的话唤出后网页仍停在全屏布局、键盘锁也没放。没有全屏元素时这句什么也不做。
/// 撤窗口全屏是异步的（要等窗口管理器确认）：确认前就隐藏，再显示时窗口会按全屏重新映射，所以等它真正退出（至多 1 秒）再隐藏。
#[cfg(desktop)]
pub fn hide_main(app: &AppHandle) {
    save_window_state(app);
    let Some(w) = main_window(app) else {
        return refresh_visibility(app);
    };
    #[cfg(not(target_os = "macos"))]
    {
        let _ = w.eval("document.fullscreenElement&&document.exitFullscreen().catch(()=>{})");
        if w.is_fullscreen().unwrap_or(false) {
            let app = app.clone();
            tauri::async_runtime::spawn(async move {
                for _ in 0..50 {
                    if !w.is_fullscreen().unwrap_or(false) {
                        break;
                    }
                    tokio::time::sleep(std::time::Duration::from_millis(20)).await;
                }
                let _ = w.hide();
                refresh_visibility(&app);
            });
            return;
        }
    }
    let _ = w.hide();
    refresh_visibility(app);
}

/// 窗口状态插件保存 / 恢复的项：不记「可见」；也不记「装饰」——主窗口固定无系统标题栏（macOS 为 Overlay），
/// 旧版本存下的 `decorated: true` 不能把标题栏恢复回来。
/// Windows / Linux 也不记「全屏」：那里的全屏只来自网页元素全屏（WebView 把整个窗口带进全屏），重启后网页里没有全屏元素，
/// 恢复成全屏的窗口没有标题栏按钮、盖住任务栏，也没有任何退出入口。macOS 的全屏是系统的一等窗口状态（页面自绘红绿灯可退出），照旧恢复。
#[cfg(desktop)]
pub fn window_state_flags() -> tauri_plugin_window_state::StateFlags {
    use tauri_plugin_window_state::StateFlags;
    let flags = StateFlags::all() & !StateFlags::VISIBLE & !StateFlags::DECORATIONS;
    #[cfg(not(target_os = "macos"))]
    let flags = flags & !StateFlags::FULLSCREEN;
    flags
}

/// 保存窗口状态（见 [`window_state_flags`]）。调用方都是即将隐藏、退出或重启：Windows / Linux 上先撤掉窗口全屏再存。
/// 撤全屏是异步的（GTK 要等窗口管理器确认），这次保存可能仍是整块屏幕的尺寸（插件只在最大化 / 最小化时跳过尺寸），
/// 下次启动由 [`heal_restored_geometry`] 改为最大化。
#[cfg(desktop)]
pub fn save_window_state(app: &AppHandle) {
    use tauri_plugin_window_state::AppHandleExt;
    #[cfg(not(target_os = "macos"))]
    if let Some(w) = main_window(app) {
        if w.is_fullscreen().unwrap_or(false) {
            let _ = w.set_fullscreen(false);
        }
    }
    let _ = app.save_window_state(window_state_flags());
}

/// 修复全屏中退出留下的窗口几何（Windows / Linux）：插件把整块屏幕存成了窗口的位置与尺寸，恢复出来是一个盖满显示器的
/// 普通窗口（底部压在任务栏下）。盖满所在显示器时改为最大化。
/// 在恢复后的几何稳定下来时（[`Desktop::log_window_restored`]）调用一次：刚建好时 GTK 外框还是 0×0。
#[cfg(all(desktop, not(target_os = "macos")))]
fn heal_restored_geometry(w: &WebviewWindow) {
    if w.is_maximized().unwrap_or(false) {
        return;
    }
    let (Ok(Some(m)), Ok(size), Ok(pos)) =
        (w.current_monitor(), w.outer_size(), w.outer_position())
    else {
        return;
    };
    let (mp, ms) = (m.position(), m.size());
    let covers = pos.x <= mp.x
        && pos.y <= mp.y
        && pos.x + size.width as i32 >= mp.x + ms.width as i32
        && pos.y + size.height as i32 >= mp.y + ms.height as i32;
    if covers {
        eventlog::log(
            "window.healed",
            json!({"width": size.width, "height": size.height, "x": pos.x, "y": pos.y}),
        );
        let _ = w.maximize();
    }
}

/// 重新读取窗口状态；变化时推给页面（`window` 事件）。
#[cfg(desktop)]
pub fn refresh_window(app: &AppHandle) {
    let (Some(d), Some(w)) = (desktop(app), main_window(app)) else {
        return;
    };
    crate::chrome::publish(app, &d.window_flags, crate::chrome::WindowFlags::read(&w));
}

/// 稍后再读一次：GTK 上最大化 / 全屏的状态位可能晚于 `Resized` 到达。
/// 按代数防抖：拖曳窗口边沿期间只保留最后一次 250ms 探测，避免每像素起一个任务与多次 `eval`。
#[cfg(desktop)]
fn refresh_window_soon(app: &AppHandle) {
    let Some(d) = desktop(app) else { return };
    let gen = d.resize_gen.fetch_add(1, Ordering::SeqCst) + 1;
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        tokio::time::sleep(std::time::Duration::from_millis(250)).await;
        if d.resize_gen.load(Ordering::SeqCst) == gen {
            refresh_window(&app);
        }
    });
}

/// 先在导航锁内记录到达顺序，再做可能阻塞的窗口操作；未就绪或未接收时留给下一次握手。
pub fn open_path(app: &AppHandle, path: &str) {
    let path = if crate::session::is_app_path(path) {
        path
    } else {
        "/"
    };
    let Some(d) = desktop(app) else { return };
    let delivery = d.nav().queue(path);
    deliver_path(app, &d, path, delivery);
}

pub fn deliver_path(app: &AppHandle, d: &Desktop, path: &str, delivery: crate::session::Delivery) {
    // 移动端由系统唤起 Activity，插件回调可在 Java UI 线程上，不能同步再调窗口。
    #[cfg(desktop)]
    show_main(app);
    let seq = delivery.seq;
    let current = delivery.ready && d.nav().is_current(seq);
    let delivered = current && main_window(app).is_some_and(|w| {
        let detail = json!({"type": "navigate", "path": path, "intentSeq": seq});
        if !delivery.ack {
            // 旧页面没有确认能力，保持原来的一次投递语义。
            if w.eval(webview::event_script(&detail)).is_ok() {
                d.nav().delivered(seq);
                return true;
            }
            return false;
        }
        // dispatchEvent 仅在页面监听器接收这次导航并 preventDefault 后返回 false。
        let script = format!(
            "!window.dispatchEvent(new CustomEvent('oryn:host',{{detail:{detail},cancelable:true}}))"
        );
        let nav = Arc::downgrade(&d.nav);
        w.eval_with_callback(script, move |accepted| {
            if accepted == "true" {
                if let Some(nav) = nav.upgrade() {
                    nav.lock().unwrap_or_else(|e| e.into_inner()).delivered(seq);
                }
            }
        })
        .is_ok()
    });
    eventlog::log("open", json!({"path": path, "delivered": delivered}));
}

/// 启动完成（[`Desktop`] 交给 Tauri）之前到的分享：`setup` 里取走。
#[cfg(desktop)]
static EARLY: Mutex<Vec<tauri_plugin_oryn_mobile::ShareIntake>> = Mutex::new(Vec::new());

/// 取走启动完成之前到的分享（`setup` 调用）。
#[cfg(desktop)]
pub fn take_early_shares() -> Vec<tauri_plugin_oryn_mobile::ShareIntake> {
    std::mem::take(&mut *EARLY.lock().unwrap_or_else(|e| e.into_inner()))
}

/// 桌面收到一次分享（命令行、第二个实例转来的路径、macOS「打开方式」与服务菜单）：显示主窗口，页面就绪时下发。
#[cfg(desktop)]
pub fn share_in(app: &AppHandle, s: tauri_plugin_oryn_mobile::ShareIntake) {
    let Some(d) = desktop(app) else {
        EARLY.lock().unwrap_or_else(|e| e.into_inner()).push(s);
        return;
    };
    d.intake.received(s);
    show_main(app);
    deliver_share(app, d);
}

/// 一批路径（`source = open`）变成一次分享；没有路径时什么也不做。
#[cfg(desktop)]
pub fn share_paths(app: &AppHandle, paths: &[std::path::PathBuf]) {
    if paths.is_empty() {
        return;
    }
    let s = crate::intake::from_paths(
        crate::intake::desktop_id(eventlog::now_ms()),
        tauri_plugin_oryn_mobile::ShareSource::Open,
        None,
        paths,
    );
    share_in(app, s);
}

/// 页面就绪时把待下发的分享发给它（桌面只发新形状的元数据，不需要连接）。
#[cfg(desktop)]
fn deliver_share(app: &AppHandle, d: Arc<Desktop>) {
    if !d.intake.has_incoming() {
        return;
    }
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        if let Some(event) = d.intake.process(None, d.lang()).await {
            emit(&app, event);
        }
    });
}

/// 配对链接（二维码被系统相机扫到、网页里点到的 `oryn://pair`）：来源不可信，只把服务器预填进连接页等用户确认，
/// 绝不直接发起连接（见 [`Core::propose`]）。
pub fn propose_from_link(app: &AppHandle, server: String) {
    let Some(d) = desktop(app) else { return };
    #[cfg(desktop)]
    show_main(app);
    tauri::async_runtime::spawn(async move {
        d.core.lock().await.propose(&server);
    });
}

/// 托盘「退出 Oryn」、`--quit`：保存窗口状态后显式退出。
#[cfg(desktop)]
pub fn quit(app: &AppHandle) {
    save_window_state(app);
    if let Some(d) = desktop(app) {
        crate::localagent::release(&d);
    }
    app.exit(0);
}

/// 托盘「更换服务器…」：回连接页等待确认。
#[cfg(desktop)]
pub fn change_server(app: &AppHandle) {
    let Some(d) = desktop(app) else { return };
    show_main(app);
    tauri::async_runtime::spawn(async move {
        d.core.lock().await.request_change();
    });
}

/// 托盘的更新项：已下载 → 后台阻塞线程安装并重启（NR2-04，不阻塞 UI / 托盘回调）；否则立即检查。
#[cfg(desktop)]
pub fn tray_update(app: &AppHandle) {
    let Some(d) = desktop(app) else { return };
    if d.updater.ready_version().is_some() {
        let app = app.clone();
        tauri::async_runtime::spawn_blocking(move || {
            crate::updater::install(&app, &d);
        });
        return;
    }
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        crate::updater::check(&app, &d).await;
    });
}

/// 按最新的状态、语言、更新重画托盘。
#[cfg(desktop)]
pub fn refresh_tray(app: &AppHandle, d: &Desktop) {
    if let Some(tray) = d.tray.get() {
        let status = d.status();
        let ready = d.updater.ready_version();
        let quick = d.shortcut.accelerator(crate::shortcut::Slot::Quick);
        tray.apply(
            app,
            crate::tray::model(&status, d.lang(), ready.as_deref(), quick.as_deref()),
        );
    }
    #[cfg(any(target_os = "windows", target_os = "macos"))]
    crate::traypanel::push(app, d);
}

/// 主窗口事件：可见性、关窗藏托盘。
#[cfg(desktop)]
pub fn wire_window(app: &AppHandle, window: &WebviewWindow) {
    let app = app.clone();
    window.on_window_event(move |event| match event {
        tauri::WindowEvent::CloseRequested { api, .. } => {
            if desktop(&app).is_some_and(|d| d.close_to_tray()) {
                api.prevent_close();
                hide_main(&app);
            } else {
                // 关窗即退出：隐藏的浮窗也是窗口，不销毁的话进程会留下来却没有任何可见窗口
                crate::floating::destroy(&app, crate::floating::QUICK);
                crate::floating::destroy(&app, crate::floating::TRAY);
                save_window_state(&app);
            }
        }
        tauri::WindowEvent::Focused(_) => {
            refresh_visibility(&app);
            refresh_window(&app);
        }
        tauri::WindowEvent::Resized(_) => {
            refresh_visibility(&app);
            refresh_window(&app);
            refresh_window_soon(&app);
            note_geometry(&app);
        }
        tauri::WindowEvent::Moved(_) => note_geometry(&app),
        _ => {}
    });
}

/// 外框稳定多久之后记 `window.restored`。
#[cfg(desktop)]
const GEOMETRY_SETTLE: std::time::Duration = std::time::Duration::from_millis(500);

/// 窗口几何变化（或首个页面加载完）：稳定 [`GEOMETRY_SETTLE`] 后记一次 `window.restored`。
/// 刚建好时 GTK 外框为 0×0，窗口管理器映射时还会先报一次自然尺寸，所以不能取第一次的值。
#[cfg(desktop)]
pub fn note_geometry(app: &AppHandle) {
    let Some(d) = desktop(app) else { return };
    if d.restored_logged.load(Ordering::SeqCst) {
        return;
    }
    let gen = d.geometry_gen.fetch_add(1, Ordering::SeqCst) + 1;
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        tokio::time::sleep(GEOMETRY_SETTLE).await;
        if d.geometry_gen.load(Ordering::SeqCst) == gen {
            if let Some(w) = main_window(&app) {
                d.log_window_restored(&w);
            }
        }
    });
}

/// 在会话锁外发起 `app_session` 请求（NR2-03），避免慢网期间阻塞 `launcher_state` / `launcher_cancel` 等命令。
async fn finish_enter_unlocked(
    d: &Arc<Desktop>,
    prep: Result<Option<crate::session::EnterAppRequest>, Next>,
    api: Arc<HttpApi>,
) -> Next {
    match prep {
        Ok(Some(req)) => {
            let result = api.app_session(&req.server, &req.token).await;
            d.core
                .lock()
                .await
                .finish_enter_app(req.gen, req.server, result)
        }
        Ok(None) => Next::Idle,
        Err(next) => next,
    }
}

/// 启动状态机：已配对时在锁外完成 `app_session` 请求。
pub async fn run_start(
    d: Arc<Desktop>,
    #[cfg(desktop)] cli_server: Option<String>,
    #[cfg(mobile)] wired: tokio::sync::oneshot::Receiver<()>,
) {
    let (prep, api) = {
        let mut core = d.core.lock().await;
        (core.begin_start(), core.api())
    };
    let next = match prep {
        #[cfg(desktop)]
        Ok(Some(req)) => finish_enter_unlocked(&d, Ok(Some(req)), api).await,
        #[cfg(mobile)]
        Ok(req) => {
            let prefetched = match req {
                Some(req) => {
                    let result = api.app_session(&req.server, &req.token).await;
                    Some((req.gen, req.server, result))
                }
                None => None,
            };
            // 移动端 WebView 异步创建，wry 在建好前会直接丢掉 navigate。
            if wired.await.is_err() {
                return;
            }
            d.webview_up.wait().await;
            match prefetched {
                Some((gen, server, result)) => {
                    d.core.lock().await.finish_enter_app(gen, server, result)
                }
                None => Next::Idle,
            }
        }
        Err(next) => next,
        #[cfg(desktop)]
        Ok(None) => match cli_server {
            Some(server) => d.core.lock().await.connect(&server).await,
            None => Next::Idle,
        },
    };
    schedule(d, next);
}

/// 按状态机返回的 [`Next`] 安排计时。
pub fn schedule(d: Arc<Desktop>, next: Next) {
    match next {
        Next::Idle => {}
        Next::Poll { epoch, after } => {
            tauri::async_runtime::spawn(async move {
                tokio::time::sleep(after).await;
                // 锁外发请求：轮询期间连接页的「取消」不必等网络；poll_request 记下在途，
                // 期间回前台不会再并发发第二个请求
                let (req, api) = {
                    let mut core = d.core.lock().await;
                    (core.poll_request(epoch), core.api())
                };
                let Some(req) = req else { return };
                let result = api.pair_poll(&req.base, &req.code, &req.verifier).await;
                let next = d.core.lock().await.apply_poll(epoch, result).await;
                schedule(d, next);
            });
        }
        Next::Watchdog { gen, after } => {
            tauri::async_runtime::spawn(async move {
                tokio::time::sleep(after).await;
                d.core.lock().await.watchdog_fired(gen);
            });
        }
        Next::Retry { gen, after } => {
            tauri::async_runtime::spawn(async move {
                tokio::time::sleep(after).await;
                let (prep, api) = {
                    let mut core = d.core.lock().await;
                    (core.begin_retry_fired(gen), core.api())
                };
                let next = finish_enter_unlocked(&d, prep, api).await;
                schedule(d, next);
            });
        }
    }
}

// ---------------------------------------------------------------- 返回类型

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct LauncherInfo {
    pub state: LauncherState,
    pub lang: &'static str,
    pub version: String,
    pub token_store: TokenStoreKind,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct HostReady {
    pub bridge: u32,
    pub visible: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub pending_path: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub intent_seq: Option<u64>,
}

#[cfg(desktop)]
#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct DesktopSettings {
    pub shortcut: String,
    pub quick_shortcut: String,
    pub quick_reset_minutes: u32,
    pub close_to_tray: bool,
    pub auto_update: bool,
    /// 系统里是否登记了开机自启；读不到（含冒烟模式没注册插件）时为 `null`。
    pub autostart: Option<bool>,
    pub start_hidden: bool,
}

#[cfg(desktop)]
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SettingsPatch {
    pub shortcut: Option<String>,
    pub quick_shortcut: Option<String>,
    pub quick_reset_minutes: Option<u32>,
    pub close_to_tray: Option<bool>,
    pub auto_update: Option<bool>,
    pub autostart: Option<bool>,
    pub start_hidden: Option<bool>,
}

#[cfg(desktop)]
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct DesktopInfo {
    pub version: String,
    pub settings: DesktopSettings,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub shortcut_error: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub quick_shortcut_error: Option<String>,
    /// 读取或改动开机自启登记的失败。
    #[serde(skip_serializing_if = "Option::is_none")]
    pub autostart_error: Option<String>,
    pub token_store: TokenStoreKind,
    pub update: Value,
}

#[cfg(desktop)]
async fn desktop_info(app: &AppHandle, d: &Desktop) -> DesktopInfo {
    // 必须用 try_state：冒烟模式没注册自启插件，`ManagerExt::autolaunch()` 会 panic
    let (autostart, autostart_error) =
        match app.try_state::<tauri_plugin_autostart::AutoLaunchManager>() {
            None => (None, None),
            Some(m) => match m.is_enabled() {
                Ok(v) => (Some(v), d.autostart_error()),
                Err(e) => (None, Some(e.to_string())),
            },
        };
    let (settings, token_store) = {
        let core = d.core.lock().await;
        let cfg = core.config();
        (
            DesktopSettings {
                shortcut: cfg.shortcut.clone(),
                quick_shortcut: cfg.quick_shortcut.clone(),
                quick_reset_minutes: cfg.quick_reset_minutes,
                close_to_tray: cfg.close_to_tray,
                auto_update: cfg.auto_update,
                autostart,
                start_hidden: cfg.start_hidden,
            },
            core.token_store(),
        )
    };
    use crate::shortcut::Slot;
    let (shortcut_error, quick_shortcut_error, update) = (
        d.shortcut.error(Slot::Main),
        d.shortcut.error(Slot::Quick),
        serde_json::to_value(d.updater.status()).unwrap_or(Value::Null),
    );
    DesktopInfo {
        version: d.version.clone(),
        settings,
        shortcut_error,
        quick_shortcut_error,
        autostart_error,
        token_store,
        update,
    }
}

type Res<T> = Result<T, String>;

// ---------------------------------------------------------------- 连接页命令（本地能力）

#[tauri::command]
pub async fn launcher_state(app: AppHandle, d: State<'_, Arc<Desktop>>) -> Res<LauncherInfo> {
    // 连接页的脚本在跑 = WebView 已建好（首个页面加载事件之外的兜底）
    #[cfg(mobile)]
    d.webview_up.open();
    let info = {
        let core = d.core.lock().await;
        LauncherInfo {
            state: core.state().clone(),
            lang: core.config().lang().as_str(),
            version: d.version.clone(),
            token_store: core.token_store(),
        }
    };
    if !d.launcher_ready.swap(true, Ordering::SeqCst) {
        eventlog::log("launcher.ready", json!({}));
        if d.smoke {
            #[cfg(target_os = "macos")]
            if let Some(w) = app.get_webview_window(MAIN) {
                if crate::download::waits_for_safe_browsing(&w).await {
                    eprintln!("oryn-desktop: smoke failed: downloads would wait for Safe Browsing");
                    app.exit(1);
                    return Ok(info);
                }
            }
            eprintln!("oryn-desktop: smoke ok");
            app.exit(0);
        }
    }
    // 连接页无 host_mobile_info 权限
    #[cfg(mobile)]
    push_geometry(&app);
    // 已进入过应用却又回到连接页 = WebView 被重建（Activity 重建）：重新换取会话回到应用
    #[cfg(mobile)]
    if matches!(info.state, LauncherState::Connected { .. }) || d.nav().interrupted {
        let d = d.inner().clone();
        tauri::async_runtime::spawn(async move {
            let (prep, api) = {
                let mut core = d.core.lock().await;
                (core.begin_launcher_loaded(), core.api())
            };
            let next = finish_enter_unlocked(&d, prep, api).await;
            schedule(d, next);
        });
    }
    Ok(info)
}

/// 在会话锁内执行一步，按返回的 [`Next`] 安排计时，交出新状态。
macro_rules! step {
    ($d:expr, |$core:ident| $body:expr) => {{
        let (next, state) = {
            let mut $core = $d.core.lock().await;
            let next = $body;
            (next, $core.state().clone())
        };
        schedule($d.inner().clone(), next);
        Ok(state)
    }};
}

#[tauri::command]
pub async fn launcher_connect(url: String, d: State<'_, Arc<Desktop>>) -> Res<LauncherState> {
    step!(d, |core| core.connect(&url).await)
}

#[tauri::command]
pub async fn launcher_cancel(d: State<'_, Arc<Desktop>>) -> Res<LauncherState> {
    let mut core = d.core.lock().await;
    core.cancel();
    Ok(core.state().clone())
}

#[tauri::command]
pub async fn launcher_retry(d: State<'_, Arc<Desktop>>) -> Res<LauncherState> {
    let (prep, api) = {
        let mut core = d.core.lock().await;
        (core.begin_retry(), core.api())
    };
    let next = finish_enter_unlocked(d.inner(), prep, api).await;
    let state = d.core.lock().await.state().clone();
    schedule(d.inner().clone(), next);
    Ok(state)
}

#[tauri::command]
pub async fn launcher_open_browser(d: State<'_, Arc<Desktop>>) -> Res<LauncherState> {
    let core = d.core.lock().await;
    core.reopen_browser();
    Ok(core.state().clone())
}

#[tauri::command]
pub async fn launcher_change_server(
    confirm: bool,
    d: State<'_, Arc<Desktop>>,
) -> Res<LauncherState> {
    step!(d, |core| core.change_server(confirm).await)
}

// ---------------------------------------------------------------- 宿主命令（远程能力）

/// 把已记下的屏幕圆角与安全区推给刚就绪的页面：几何事件多半早于页面加载；`host_mobile_info` 里也有，
/// 但它要先等到推送状态，首次冷启动时可能几十秒都不回。
#[cfg(mobile)]
fn push_geometry(app: &AppHandle) {
    let Some(m) = app.try_state::<Arc<crate::mobile::MobileRt>>() else {
        return;
    };
    let (radii, insets, safe_area) = m.core.geometry();
    if radii != Default::default()
        || insets != Default::default()
        || safe_area != Default::default()
    {
        emit(
            app,
            crate::mobile_logic::insets_event(radii, insets, safe_area),
        );
    }
}

#[tauri::command]
pub async fn host_ready(
    app: AppHandle,
    window: WebviewWindow,
    bridge: u32,
    lang: String,
    path: String,
    navigation_ack: Option<bool>,
    d: State<'_, Arc<Desktop>>,
) -> Res<HostReady> {
    if window.label() != MAIN {
        return Err("host_ready is only for the main window".into());
    }
    let origin = main_window(&app)
        .and_then(|w| w.url().ok())
        .map(|u| u.origin().ascii_serialization())
        .unwrap_or_default();
    d.note_ready(&origin, &path);
    let (pending_path, intent_seq) =
        d.core
            .lock()
            .await
            .host_ready(&origin, bridge, &lang, navigation_ack.unwrap_or(false));
    d.set_prefs(|p| p.lang = Lang::from_tag(&lang));
    #[cfg(mobile)]
    push_geometry(&app);
    #[cfg(desktop)]
    let visible = {
        refresh_tray(&app, &d);
        crate::updater::start_loop(&app, &d);
        crate::localagent::reconcile(&app, d.inner().clone());
        // 尚未确认的分享重发给新页面，待下发的随后发
        if let Some(event) = d.intake.page_ready(bridge) {
            emit(&app, event);
        }
        deliver_share(&app, d.inner().clone());
        crate::quick::page_ready(&app, d.inner(), bridge);
        main_window_flags(&app).0
    };
    // 移动端：页面在前台才会调用；另清掉返回栈、同步推送订阅、下发分享
    #[cfg(mobile)]
    let visible = {
        crate::mobile::host_ready(&app, d.inner().clone(), bridge);
        true
    };
    Ok(HostReady {
        bridge: BRIDGE,
        visible,
        pending_path,
        intent_seq,
    })
}

#[tauri::command]
pub async fn host_notify(
    app: AppHandle,
    notification: HostNotification,
    d: State<'_, Arc<Desktop>>,
) -> Res<()> {
    notify::show(&app, &d.notifier, notification);
    Ok(())
}

/// 移动端没有托盘：空操作。
#[cfg(mobile)]
#[tauri::command]
pub async fn host_set_status(status: serde::de::IgnoredAny) -> Res<()> {
    let _ = status;
    Ok(())
}

#[cfg(desktop)]
#[tauri::command]
pub async fn host_set_status(
    app: AppHandle,
    status: HostStatus,
    d: State<'_, Arc<Desktop>>,
) -> Res<()> {
    let changed = {
        let mut cur = d.status.lock().unwrap_or_else(|e| e.into_inner());
        let changed = *cur != status;
        *cur = status.clone();
        changed
    };
    if changed {
        eventlog::log(
            "status",
            json!({"awaiting": status.awaiting, "unread": status.unread}),
        );
        refresh_tray(&app, &d);
    }
    Ok(())
}

#[tauri::command]
pub async fn host_set_language(
    app: AppHandle,
    lang: String,
    d: State<'_, Arc<Desktop>>,
) -> Res<()> {
    let lang = Lang::from_tag(&lang);
    d.core
        .lock()
        .await
        .update_config(|c| c.lang = lang.as_str().to_string());
    d.set_prefs(|p| p.lang = lang);
    #[cfg(desktop)]
    refresh_tray(&app, &d);
    // iOS：分享扩展跟随主 App 的语言
    #[cfg(target_os = "ios")]
    crate::mobile::intake_prefs(&app, &d).await;
    #[cfg(target_os = "android")]
    let _ = app;
    Ok(())
}

#[tauri::command]
pub async fn host_reauth(path: String, d: State<'_, Arc<Desktop>>) -> Res<()> {
    let (prep, api) = {
        let mut core = d.core.lock().await;
        (core.begin_reauth(&path), core.api())
    };
    let next = finish_enter_unlocked(d.inner(), prep, api).await;
    schedule(d.inner().clone(), next);
    Ok(())
}

#[cfg(desktop)]
#[tauri::command]
pub async fn host_info(app: AppHandle, d: State<'_, Arc<Desktop>>) -> Res<DesktopInfo> {
    Ok(desktop_info(&app, &d).await)
}

#[cfg(desktop)]
#[tauri::command]
pub async fn host_set_settings(
    app: AppHandle,
    patch: SettingsPatch,
    d: State<'_, Arc<Desktop>>,
) -> Res<DesktopInfo> {
    use crate::shortcut::Slot;
    if let Some(shortcut) = patch.shortcut.as_deref() {
        if d.shortcut.apply(&app, Slot::Main, shortcut).is_ok() {
            let shortcut = shortcut.trim().to_string();
            d.core.lock().await.update_config(|c| c.shortcut = shortcut);
        }
    }
    if let Some(shortcut) = patch.quick_shortcut.as_deref() {
        if d.shortcut.apply(&app, Slot::Quick, shortcut).is_ok() {
            let shortcut = shortcut.trim().to_string();
            d.core
                .lock()
                .await
                .update_config(|c| c.quick_shortcut = shortcut);
            // 托盘「快速提问」项带着快捷键提示
            refresh_tray(&app, &d);
        }
    }
    if let Some(v) = patch
        .quick_reset_minutes
        .and_then(crate::quick::reset_minutes)
    {
        d.quick.set_reset_minutes(v);
        d.core
            .lock()
            .await
            .update_config(|c| c.quick_reset_minutes = v);
    }
    // 开机自启以系统登记为准，不写 config.json
    if let Some(on) = patch.autostart {
        if let Some(m) = app.try_state::<tauri_plugin_autostart::AutoLaunchManager>() {
            let res = if on { m.enable() } else { m.disable() };
            d.set_autostart_error(res.err().map(|e| e.to_string()));
        }
    }
    if patch.close_to_tray.is_some() || patch.auto_update.is_some() || patch.start_hidden.is_some()
    {
        d.core.lock().await.update_config(|c| {
            if let Some(v) = patch.close_to_tray {
                c.close_to_tray = v;
            }
            if let Some(v) = patch.auto_update {
                c.auto_update = v;
            }
            if let Some(v) = patch.start_hidden {
                c.start_hidden = v;
            }
        });
        d.set_prefs(|p| {
            if let Some(v) = patch.close_to_tray {
                p.close_to_tray = v;
            }
            if let Some(v) = patch.auto_update {
                p.auto_update = v;
            }
        });
    }
    Ok(desktop_info(&app, &d).await)
}

#[cfg(desktop)]
#[tauri::command]
pub async fn host_check_update(app: AppHandle, d: State<'_, Arc<Desktop>>) -> Res<Option<Value>> {
    let found = crate::updater::check(&app, &d).await;
    Ok(found.and_then(|f| serde_json::to_value(f).ok()))
}

#[cfg(desktop)]
#[tauri::command]
pub async fn host_install_update(app: AppHandle, d: State<'_, Arc<Desktop>>) -> Res<()> {
    crate::updater::install(&app, &d);
    Ok(())
}

/// 自绘标题栏的窗口操作（连接页与远程页面都可调用）；交回执行后的窗口状态。
/// 关闭走 `close()`：触发 `CloseRequested`，与点系统标题栏的关闭一样尊重「关闭时隐藏到托盘」。
#[cfg(desktop)]
#[tauri::command]
pub async fn host_window(
    app: AppHandle,
    action: crate::chrome::WindowAction,
) -> Res<crate::chrome::WindowFlags> {
    use crate::chrome::{WindowAction, WindowFlags};
    let w = main_window(&app).ok_or("main window missing")?;
    crate::chrome::act(&w, action).map_err(|e| e.to_string())?;
    let flags = WindowFlags::read(&w);
    if !matches!(action, WindowAction::State | WindowAction::StartDrag) {
        refresh_window_soon(&app);
    }
    Ok(flags)
}

// ---------------------------------------------------------------- 本机 Agent（桌面）

/// 本机 Agent 的状态。
#[cfg(desktop)]
#[tauri::command]
pub async fn host_local_agent(
    d: State<'_, Arc<Desktop>>,
) -> Res<crate::localagent::LocalAgentInfo> {
    Ok(crate::localagent::info(&d).await)
}

/// 打开 / 关闭本机 Agent；交回之后的状态（打开时多为 `starting`，就绪后另发 `localAgent` 事件）。
#[cfg(desktop)]
#[tauri::command]
pub async fn host_local_agent_set(
    app: AppHandle,
    enabled: bool,
    d: State<'_, Arc<Desktop>>,
) -> Res<crate::localagent::LocalAgentInfo> {
    Ok(crate::localagent::set_enabled(&app, d.inner(), enabled).await)
}

/// 「选择文件夹…」选中的目录：`path` 一律正斜杠（Windows 上为 `C:/Users/a/proj`），`git` = 目录下有 `.git`。
#[cfg(desktop)]
#[derive(Debug, Serialize)]
pub struct PickedFolder {
    pub path: String,
    pub git: bool,
}

/// 弹系统的选择文件夹对话框（主窗口为父窗口）；取消交回 `null`。
#[cfg(desktop)]
#[tauri::command]
pub async fn host_pick_folder(
    app: AppHandle,
    d: State<'_, Arc<Desktop>>,
) -> Res<Option<PickedFolder>> {
    use tauri_plugin_dialog::DialogExt;
    let w = main_window(&app).ok_or("main window missing")?;
    let title = crate::i18n::t(d.lang(), crate::i18n::Key::PickFolder);
    let picked = tauri::async_runtime::spawn_blocking(move || {
        app.dialog()
            .file()
            .set_parent(&w)
            .set_title(title)
            .blocking_pick_folder()
    })
    .await
    .map_err(|e| e.to_string())?;
    let Some(picked) = picked else {
        return Ok(None);
    };
    let path = picked.into_path().map_err(|e| e.to_string())?;
    let git = path.join(".git").exists();
    Ok(Some(PickedFolder {
        path: path.to_string_lossy().replace('\\', "/"),
        git,
    }))
}

#[tauri::command]
pub async fn host_change_server(app: AppHandle, d: State<'_, Arc<Desktop>>) -> Res<()> {
    d.core.lock().await.request_change();
    show_main(&app);
    Ok(())
}

/// 在系统浏览器（或系统邮件 / 拨号应用）中打开外链；全平台共用，受协议白名单与令牌桶限流约束。
#[tauri::command]
pub async fn host_open_external(
    app: AppHandle,
    url: String,
    d: State<'_, Arc<Desktop>>,
) -> Res<()> {
    let Some(url) = crate::mobile_logic::external_url(&url) else {
        return Err("invalid_url".into());
    };
    let logged = eventlog::redact_url(&url);
    if !d.take_open_token() {
        eventlog::log(
            "open.external",
            json!({"url": logged, "ok": false, "reason": "rate_limited"}),
        );
        return Ok(());
    }
    let ok = app.opener().open_url(&url, None::<&str>).is_ok();
    eventlog::log("open.external", json!({"url": logged, "ok": ok}));
    Ok(())
}

// ---------------------------------------------------------------- 分享进来（桌面，M52 S4）

/// 页面预填完成或主人放弃之后确认。桌面只记了路径，没有暂存要删。
#[cfg(desktop)]
#[tauri::command]
pub async fn host_share_ack(id: String, d: State<'_, Arc<Desktop>>) -> Res<()> {
    d.intake.ack(&id);
    Ok(())
}

/// 把已下发的分享按落点的池上传：只认壳发出、尚未确认的 id（否则 `unknown_share`），路径由壳自己持有，页面给不了路径。
#[cfg(desktop)]
#[tauri::command]
pub async fn host_share_import(
    id: String,
    pool: crate::api::Pool,
    d: State<'_, Arc<Desktop>>,
) -> Res<crate::intake::ShareImport> {
    let conn = d.core.lock().await.connection().ok_or("not_connected")?;
    d.intake.import(&conn, &id, pool).await
}

/// 桌面没有系统直达分享目标：收下不做事（页面在启动与回到前台时照常同步）。
#[cfg(desktop)]
#[tauri::command]
pub async fn host_intake_targets_set(targets: serde::de::IgnoredAny) -> Res<()> {
    let _ = targets;
    Ok(())
}

// ---------------------------------------------------------------- Handoff（M52 S5）

/// 页面给的当前活动：站内路径与页面标题。
#[derive(Debug, Deserialize)]
pub struct HostActivity {
    path: String,
    title: String,
}

/// 发布（或 `null` 撤掉）当前页面的 Handoff 活动：`webpageURL` = 已配对服务器的 origin + 路径。
/// iOS 交给 Swift、macOS 交给 AppKit；其它平台什么也不做。没有配对或路径不合法时 `invalid_activity`。
#[tauri::command]
pub async fn host_activity_set(
    app: AppHandle,
    activity: Option<HostActivity>,
    d: State<'_, Arc<Desktop>>,
) -> Res<()> {
    if !crate::handoff::SUPPORTED {
        return Ok(());
    }
    let activity = match activity {
        None => None,
        Some(a) => {
            let server = d.core.lock().await.config().server_url.clone();
            Some(
                crate::handoff::activity(server.as_deref(), &a.path, &a.title)
                    .ok_or("invalid_activity")?,
            )
        }
    };
    crate::handoff::publish(&app, activity).await
}

// ---------------------------------------------------------------- 分享出去（M52）

/// `host_share_stage` 的请求头：文件名（页面用 `encodeURIComponent` 编码）与 MIME。
const SHARE_NAME_HEADER: &str = "x-oryn-name";
const SHARE_MIME_HEADER: &str = "x-oryn-mime";

/// 把页面给的一个文件暂存进壳的私有缓存目录，交回 token（见 [`crate::share_sheet`]）；不记名字与内容。
/// 请求体是原始字节：桌面与 iOS 走自定义协议 IPC，到这里是 `InvokeBody::Raw`；Android 的 IPC 只有 postMessage，
/// `Uint8Array` 被序列化成数字数组，到这里是 `InvokeBody::Json`。
#[tauri::command]
pub async fn host_share_stage(
    request: tauri::ipc::Request<'_>,
    d: State<'_, Arc<Desktop>>,
) -> Res<crate::share_sheet::StageOut> {
    let decoded;
    let bytes: &[u8] = match request.body() {
        tauri::ipc::InvokeBody::Raw(b) => b,
        tauri::ipc::InvokeBody::Json(v) => {
            decoded = crate::share_sheet::json_bytes(v).ok_or("invalid_body")?;
            &decoded
        }
    };
    let header = |k: &str| {
        request
            .headers()
            .get(k)
            .and_then(|v| v.to_str().ok())
            .unwrap_or("")
    };
    let name = crate::share_sheet::decode_name(header(SHARE_NAME_HEADER));
    let token = d.share_out.stage(&name, header(SHARE_MIME_HEADER), bytes)?;
    eventlog::log("share_sheet.stage", json!({ "size": bytes.len() }));
    Ok(crate::share_sheet::StageOut { token })
}

/// 调起系统分享面板，交回 `shared` / `dismissed`。错误码：`invalid_url`、`invalid_file`、`empty`、`rate_limited`，
/// 以及 `unsupported`（Linux 没有系统分享面板；原生调用失败），页面据此退到自绘菜单。
/// 无论成败，这次调用都封住当前批：下一次 `host_share_stage` 先清空暂存目录。
#[tauri::command]
#[allow(clippy::too_many_arguments)]
pub async fn host_share_sheet(
    app: AppHandle,
    title: Option<String>,
    text: Option<String>,
    url: Option<String>,
    files: Option<Vec<String>>,
    anchor: Option<tauri_plugin_oryn_mobile::ShareSheetAnchor>,
    d: State<'_, Arc<Desktop>>,
) -> Res<&'static str> {
    let args = d.share_out.take(crate::share_sheet::SheetRequest {
        title,
        text,
        url,
        files,
        anchor,
    })?;
    if cfg!(target_os = "linux") {
        eventlog::log("share_sheet.result", json!({ "result": "unsupported" }));
        return Err("unsupported".into());
    }
    if !d.take_share_token() {
        eventlog::log("share_sheet.result", json!({ "result": "rate_limited" }));
        return Err("rate_limited".into());
    }
    eventlog::log(
        "share_sheet.shown",
        json!({
            "platform": webview::host_platform(),
            "files": args.files.len(),
            "url": args.url.is_some(),
            "text": args.text.is_some(),
        }),
    );
    let result = share_native(&app, args).await;
    eventlog::log(
        "share_sheet.result",
        json!({ "result": result.unwrap_or("unsupported") }),
    );
    result.ok_or_else(|| "unsupported".into())
}

/// 移动端经 oryn-mobile 插件。Android 的选择器不回报取消，启动成功即 `shared`；iOS 按
/// `completionWithItemsHandler` 的 `completed` 回报。插件拒绝（路径不在暂存目录、没有 Activity）一律 `None`。
#[cfg(mobile)]
pub(crate) async fn share_native(
    app: &AppHandle,
    args: tauri_plugin_oryn_mobile::ShareSheetArgs,
) -> Option<&'static str> {
    use tauri_plugin_oryn_mobile::OrynMobileExt;
    match app.oryn_mobile().share(&args).await {
        Ok(r) if r.result == "dismissed" => Some("dismissed"),
        Ok(_) => Some("shared"),
        Err(_) => None,
    }
}

#[cfg(target_os = "macos")]
async fn share_native(
    app: &AppHandle,
    args: tauri_plugin_oryn_mobile::ShareSheetArgs,
) -> Option<&'static str> {
    crate::share_mac::show(app, args).await
}

#[cfg(target_os = "windows")]
async fn share_native(
    app: &AppHandle,
    args: tauri_plugin_oryn_mobile::ShareSheetArgs,
) -> Option<&'static str> {
    crate::share_win::show(app, args).await
}

/// Linux 没有标准的系统分享面板（没有 `org.freedesktop.portal.Share`）；`host_share_sheet` 在此之前已返回。
#[cfg(target_os = "linux")]
async fn share_native(
    _app: &AppHandle,
    _args: tauri_plugin_oryn_mobile::ShareSheetArgs,
) -> Option<&'static str> {
    None
}

#[cfg(all(test, desktop))]
mod tests {
    use super::*;

    #[test]
    fn status_deserializes_camel_case() {
        let s: HostStatus = serde_json::from_value(json!({
            "awaiting": 1, "unread": 2,
            "items": [{"threadId": "T-1", "title": "a", "kind": "awaiting"}, {"threadId": "T-2", "kind": "unread"}]
        }))
        .unwrap();
        assert_eq!(s.items.len(), 2);
        assert_eq!(s.items[0].kind, StatusKind::Awaiting);
        assert_eq!(s.items[1].title, "");
        let p: SettingsPatch =
            serde_json::from_value(json!({"closeToTray": false, "shortcut": ""})).unwrap();
        assert_eq!(p.close_to_tray, Some(false));
        assert_eq!(p.shortcut.as_deref(), Some(""));
        assert_eq!(p.auto_update, None);
        assert_eq!(p.autostart, None);
        let p: SettingsPatch =
            serde_json::from_value(json!({"autostart": true, "startHidden": true})).unwrap();
        assert_eq!(p.autostart, Some(true));
        assert_eq!(p.start_hidden, Some(true));
        assert_eq!(p.close_to_tray, None);
        let p: SettingsPatch = serde_json::from_value(
            json!({"quickShortcut": "Control+Alt+J", "quickResetMinutes": 0}),
        )
        .unwrap();
        assert_eq!(p.quick_shortcut.as_deref(), Some("Control+Alt+J"));
        assert_eq!(p.quick_reset_minutes, Some(0));
    }

    /// 旧页面不带 `panel`、新页面带：两种都能读；`panel` 里缺的字段取默认。
    #[test]
    fn status_panel_optional() {
        let old: HostStatus = serde_json::from_value(json!({
            "awaiting": 0, "unread": 1,
            "items": [{"threadId": "T-1", "kind": "unread"}]
        }))
        .unwrap();
        assert_eq!(old.panel, None);
        let new: HostStatus = serde_json::from_value(json!({
            "awaiting": 1, "unread": 0, "items": [],
            "panel": {
                "awaiting": [{"threadId": "T-2", "title": "a", "project": "Oryn", "updatedAt": 5}],
                "working": [{"threadId": "T-3", "activity": "跑测试", "updatedAt": 4}],
                "workingCount": 9, "theme": "dark", "accent": "violet"
            }
        }))
        .unwrap();
        let panel = new.panel.unwrap();
        assert_eq!(panel.awaiting[0].project.as_deref(), Some("Oryn"));
        assert_eq!(panel.working[0].activity.as_deref(), Some("跑测试"));
        assert_eq!(panel.working[0].title, "");
        assert!(panel.unread.is_empty() && panel.recent.is_empty());
        assert_eq!(panel.working_count, 9);
        assert_eq!(panel.theme, "dark");
    }

    #[test]
    fn start_visible() {
        for a in [false, true] {
            for h in [false, true] {
                for p in [false, true] {
                    let want = (a, h, p) != (true, true, true);
                    assert_eq!(super::start_visible(a, h, p), want, "{a} {h} {p}");
                }
            }
        }
    }

    #[test]
    fn desktop_info_shape() {
        let info = DesktopInfo {
            version: "0.1.0".into(),
            settings: DesktopSettings {
                shortcut: "Control+Alt+Space".into(),
                quick_shortcut: "Alt+Space".into(),
                quick_reset_minutes: 10,
                close_to_tray: true,
                auto_update: false,
                autostart: None,
                start_hidden: false,
            },
            shortcut_error: None,
            quick_shortcut_error: Some("taken".into()),
            autostart_error: Some("boom".into()),
            token_store: TokenStoreKind::File,
            update: json!({"state": "none"}),
        };
        assert_eq!(
            serde_json::to_value(&info).unwrap(),
            json!({
                "version": "0.1.0",
                "settings": {
                    "shortcut": "Control+Alt+Space", "quickShortcut": "Alt+Space",
                    "quickResetMinutes": 10, "closeToTray": true, "autoUpdate": false,
                    "autostart": null, "startHidden": false
                },
                "quickShortcutError": "taken",
                "autostartError": "boom",
                "tokenStore": "file",
                "update": {"state": "none"}
            })
        );
    }
}
