//! 移动端的 Tauri 接线：原生插件事件、推送订阅同步（含官方推送网关的 challenge）、分享下发、导航处理、移动端宿主命令
//! 与 iOS 原生底栏 / 页头 / 竖栏。
//!
//! 逻辑在 [`crate::mobile_logic`]（主机上单测）；这里只把它接到插件、会话状态机与页面事件上。

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;

use serde_json::json;
use tauri::{AppHandle, Manager, State};
use tauri_plugin_oryn_mobile::{
    CornerRadii, HeaderMenuCmd, HeaderShow, HeaderSpec, Insets, Orientation, RailSpec, TabBarSpec,
};

use crate::api::{HttpApi, Pool};
use crate::eventlog;
use crate::host::{self, Desktop};
use crate::intake::{IntakeTarget, ShareImport};
use crate::mobile_logic::{self, MobileCore, MobileInfo, Platform, Transport};
use crate::secrets::TokenStore;
use crate::session::Connection;
#[cfg(target_os = "android")]
pub use android::AndroidNative as NativeImpl;
#[cfg(target_os = "ios")]
pub use ios::IosNative as NativeImpl;

/// 进程级移动端状态（`app.manage(Arc<MobileRt>)`）。
pub struct MobileRt {
    pub core: MobileCore<NativeImpl, HttpApi>,
    /// 系统 WebView 版本（启动时取一次）。
    pub webview: String,
    /// 防止并发重复派生多个推送退避重试协程（T10）。
    retrying: AtomicBool,
}

impl MobileRt {
    /// `dir` = 推送账本所在的配置目录；`keys` = 设备密钥的存储（与设备令牌同一后端）；`app_id` = 应用标识。
    pub fn new(
        native: NativeImpl,
        webview: String,
        dir: std::path::PathBuf,
        keys: Box<dyn TokenStore>,
        app_id: String,
    ) -> Self {
        Self {
            core: MobileCore::new(
                native,
                Arc::new(HttpApi),
                eventlog::handle(),
                Platform::current(),
                dir,
                keys,
                app_id,
            ),
            webview,
            retrying: AtomicBool::new(false),
        }
    }
}

/// 屏幕圆角、原生外边距或安全区变了：记下（之后打开的页面从 `host_mobile_info` 取），转给当前页面。
fn on_insets(
    app: &AppHandle,
    rt: &MobileRt,
    corner_radii: CornerRadii,
    insets: Insets,
    safe_area: Insets,
) {
    if !rt.core.set_insets(corner_radii, insets, safe_area) {
        return;
    }
    eventlog::log(
        "insets",
        json!({"cornerRadii": corner_radii, "insets": insets, "safeArea": safe_area}),
    );
    host::emit(
        app,
        mobile_logic::insets_event(corner_radii, insets, safe_area),
    );
}

/// 取移动端状态（`setup` 完成前为 `None`）。
pub fn runtime(app: &AppHandle) -> Option<Arc<MobileRt>> {
    app.try_state::<Arc<MobileRt>>().map(|s| s.inner().clone())
}

async fn connection(d: &Desktop) -> Option<Connection> {
    d.core.lock().await.connection()
}

/// 同步推送订阅（`force` 见 [`mobile_logic::sync_target`]）；结果变了就让页面重取 `MobileInfo`，暂时失败时排退避重试。
async fn sync_push(app: &AppHandle, d: &Desktop, m: &MobileRt, force: bool) {
    let conn = connection(d).await;
    if m.core.sync_push(conn.as_ref(), force).await {
        host::emit(app, json!({"type": "mobile"}));
    }
    retry_push(app);
}

struct RetryGuard(Arc<MobileRt>);

impl Drop for RetryGuard {
    fn drop(&mut self) {
        self.0.retrying.store(false, Ordering::SeqCst);
    }
}

/// 订阅同步以暂时失败结束：后台按 [`MobileCore::retry_after`] 的退避重新同步，直到登记成功、不再是暂时失败，
/// 或连续失败到上限（之后页面显示可重试的错误，回到前台或点重试时再登记）。
fn retry_push(app: &AppHandle) {
    let Some(m) = runtime(app) else { return };
    if m.core.retry_after().is_none() || m.retrying.swap(true, Ordering::SeqCst) {
        return;
    }
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        let _guard = RetryGuard(m.clone());
        let Some(d) = host::desktop(&app) else { return };
        while let Some(after) = m.core.retry_after() {
            tokio::time::sleep(after).await;
            let conn = connection(&d).await;
            if m.core.sync_push(conn.as_ref(), false).await {
                host::emit(&app, json!({"type": "mobile"}));
            }
        }
    });
}

/// 已进入应用时下发待处理的分享（新形状只发元数据、不需要连接；旧形状要先上传，没有连接时留着）。
async fn deliver_share(app: &AppHandle, d: &Desktop, m: &MobileRt) {
    if !m.core.intake.has_incoming() {
        return;
    }
    let conn = connection(d).await;
    deliver_share_with_conn(app, d, m, conn.as_ref()).await;
}

async fn deliver_share_with_conn(
    app: &AppHandle,
    d: &Desktop,
    m: &MobileRt,
    conn: Option<&Connection>,
) {
    if !m.core.intake.has_incoming() {
        return;
    }
    if let Some(event) = m.core.intake.process(conn, d.lang()).await {
        host::emit(app, event);
    }
}

/// iOS：把已配对的服务器与语言写进组内偏好（分享扩展据此读令牌、选界面语言）。`server` 用配置里的原字符串，
/// 与令牌存储的账户名逐字相同。
#[cfg(target_os = "ios")]
pub async fn intake_prefs(app: &AppHandle, d: &Desktop) {
    let server = d.core.lock().await.config().server_url.clone();
    let Some(p) = ios::plugin(app) else { return };
    let lang = d.lang();
    if let Err(e) = p.intake_prefs_set(server.as_deref(), Some(lang.as_str())) {
        eventlog::log("intake.prefs_error", json!({"error": e.to_string()}));
    }
}

/// iOS：解除配对（注销、吊销、换服务器、令牌丢失）时清空组内偏好与组容器里的待处理分享。
#[cfg(target_os = "ios")]
pub fn intake_prefs_clear(app: &AppHandle) {
    // 健康数据的同步是为那台服务器开的，一并停掉
    crate::health::disable(app);
    let Some(p) = ios::plugin(app) else { return };
    if let Err(e) = p.intake_prefs_set(None, None) {
        eventlog::log("intake.prefs_error", json!({"error": e.to_string()}));
    }
}

/// iOS 插件句柄（健康数据同步用，见 `health.rs`）。
#[cfg(target_os = "ios")]
pub fn ios_plugin(app: &AppHandle) -> Option<tauri_plugin_oryn_mobile::OrynMobile<tauri::Wry>> {
    ios::plugin(app)
}

/// iOS：分享槽空着时让 Swift 扫描组容器，发来最早的一条待处理分享（`host_ready`、回到前台、每次确认之后）。
#[cfg(target_os = "ios")]
fn intake_rescan(app: &AppHandle, m: &MobileRt) {
    if !m.core.intake.is_idle() {
        return;
    }
    let Some(p) = ios::plugin(app) else { return };
    if let Err(e) = p.intake_pending() {
        eventlog::log("intake.pending_error", json!({"error": e.to_string()}));
    }
}

/// `host_ready` 的移动端部分：清返回栈（返回键不会退回连接页）、配对后自动启用一次推送或强制登记一次订阅、
/// 按页面的 bridge 重发 / 继续分享。
pub fn host_ready(app: &AppHandle, d: Arc<Desktop>, bridge: u32) {
    // 页面加载完重发最近一次的竖栏几何：探针只在几何变了时上报，新页面错过了启动时那一次
    #[cfg(target_os = "ios")]
    if let Some(rail) = ios::rail() {
        host::emit(app, rail);
    }
    let Some(m) = runtime(app) else { return };
    #[cfg(target_os = "android")]
    if let Err(e) = m.core.native().0.clear_history() {
        eventlog::log("history.error", json!({"error": e.to_string()}));
    }
    if let Some(event) = m.core.intake.page_ready(bridge) {
        host::emit(app, event);
    }
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        #[cfg(target_os = "ios")]
        {
            intake_prefs(&app, &d).await;
            intake_rescan(&app, &m);
        }
        let conn = connection(&d).await;
        // T4：推送同步与分享文件上传并行执行，避免待发分享被多步推送登记阻塞。
        let push_fut = async {
            if m.core.ready_push(conn.as_ref()).await {
                host::emit(&app, json!({"type": "mobile"}));
            }
            retry_push(&app);
        };
        let share_fut = deliver_share_with_conn(&app, &d, &m, conn.as_ref());
        tokio::join!(push_fut, share_fut);
    });
}

// ---------------------------------------------------------------- 宿主命令（移动端）

type Res<T> = Result<T, String>;

async fn info(d: &Desktop, m: &MobileRt) -> MobileInfo {
    let store = d.core.lock().await.token_store();
    m.core.info(&d.version, store, &m.webview).await
}

#[tauri::command]
pub async fn host_mobile_info(
    d: State<'_, Arc<Desktop>>,
    m: State<'_, Arc<MobileRt>>,
) -> Res<MobileInfo> {
    Ok(info(&d, &m).await)
}

/// `transport`（bridge 9）：`unifiedpush` = gms 包里手动切到 UnifiedPush；缺省 `default`。
#[tauri::command]
pub async fn host_push_enable(
    app: AppHandle,
    d: State<'_, Arc<Desktop>>,
    m: State<'_, Arc<MobileRt>>,
    transport: Option<Transport>,
) -> Res<MobileInfo> {
    let conn = connection(&d).await;
    m.core
        .push_enable(conn.as_ref(), transport.unwrap_or_default())
        .await?;
    retry_push(&app);
    Ok(info(&d, &m).await)
}

#[tauri::command]
pub async fn host_push_disable(
    d: State<'_, Arc<Desktop>>,
    m: State<'_, Arc<MobileRt>>,
) -> Res<MobileInfo> {
    let conn = connection(&d).await;
    m.core.push_disable(conn.as_ref()).await;
    Ok(info(&d, &m).await)
}

/// 页面预填完成或主人放弃之后确认（bridge 15）；旧页面一收到就确认。iOS 随后接着发组容器里的下一条待处理分享。
#[tauri::command]
pub async fn host_share_ack(id: String, app: AppHandle, m: State<'_, Arc<MobileRt>>) -> Res<()> {
    m.core.intake.ack(&id);
    #[cfg(target_os = "ios")]
    intake_rescan(&app, &m);
    #[cfg(target_os = "android")]
    let _ = app;
    Ok(())
}

/// 把已下发的分享按落点的池上传（bridge 15）：只认壳发出、尚未确认的 id（否则 `unknown_share`），文件由壳自己持有，
/// 页面给不了路径。
#[tauri::command]
pub async fn host_share_import(
    id: String,
    pool: Pool,
    d: State<'_, Arc<Desktop>>,
    m: State<'_, Arc<MobileRt>>,
) -> Res<ShareImport> {
    let conn = connection(&d).await.ok_or("not_connected")?;
    m.core.intake.import(&conn, &id, pool).await
}

/// 页面启动与回到前台时同步 `listIntakeTargets` 的结果（bridge 15）：Android 发布直达分享目标，iOS 写组内快照并捐建议行。
#[tauri::command]
pub async fn host_intake_targets_set(
    targets: Vec<IntakeTarget>,
    m: State<'_, Arc<MobileRt>>,
) -> Res<()> {
    m.core.intake_targets_set(&targets).await.map(|_| ())
}

#[tauri::command]
pub async fn host_set_chrome(dark: bool, color: String, m: State<'_, Arc<MobileRt>>) -> Res<()> {
    if !mobile_logic::valid_color(&color) {
        return Err("invalid_color".into());
    }
    #[cfg(target_os = "android")]
    m.core
        .native()
        .0
        .set_chrome(dark, &color)
        .map_err(|e| e.to_string())?;
    #[cfg(target_os = "ios")]
    let _ = &m;
    eventlog::log("chrome", json!({"dark": dark}));
    Ok(())
}

#[tauri::command]
pub async fn host_open_notification_settings(
    app: AppHandle,
    m: State<'_, Arc<MobileRt>>,
) -> Res<()> {
    #[cfg(target_os = "android")]
    {
        let _ = app;
        m.core
            .native()
            .0
            .open_notification_settings()
            .map_err(|e| e.to_string())?;
    }
    #[cfg(target_os = "ios")]
    {
        let _ = &m;
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        plugin
            .open_notification_settings()
            .map_err(|e| e.to_string())?;
    }
    Ok(())
}

/// 请系统把屏幕转到指定方向并停在那里，用户锁着竖屏也转；`None` 还给系统。
#[tauri::command]
pub async fn host_orientation_set(
    app: AppHandle,
    m: State<'_, Arc<MobileRt>>,
    to: Option<Orientation>,
) -> Res<()> {
    #[cfg(target_os = "android")]
    {
        let _ = app;
        m.core
            .native()
            .0
            .set_orientation(to)
            .map_err(|e| e.to_string())?;
    }
    #[cfg(target_os = "ios")]
    {
        let _ = &m;
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        plugin.set_orientation(to).map_err(|e| e.to_string())?;
    }
    Ok(())
}

/// 清掉通知中心里已投递的系统通知（页面在线程被标为已读时调用）：给 `thread_id` 只清该线程，不给清本应用全部。
/// 线程 id 只接受 `[A-Za-z0-9_-]`（1–64 字符），不合法的当作无效请求忽略（不会退化成清全部）。
#[tauri::command]
pub async fn host_clear_notifications(
    app: AppHandle,
    m: State<'_, Arc<MobileRt>>,
    thread_id: Option<String>,
) -> Res<()> {
    let path = match thread_id {
        Some(id) if valid_thread_id(&id) => Some(format!("/t/{id}")),
        Some(_) => return Ok(()),
        None => None,
    };
    let args = tauri_plugin_oryn_mobile::ClearNotificationsArgs { path };
    #[cfg(target_os = "android")]
    {
        let _ = app;
        m.core
            .native()
            .0
            .clear_notifications(&args)
            .await
            .map_err(|e| e.to_string())?;
    }
    #[cfg(target_os = "ios")]
    {
        let _ = &m;
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        plugin
            .clear_notifications(&args)
            .await
            .map_err(|e| e.to_string())?;
    }
    Ok(())
}

fn valid_thread_id(id: &str) -> bool {
    (1..=64).contains(&id.len())
        && id
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'_' || b == b'-')
}

/// 同步全局助手头像到原生共享缓存（iOS 共享 Keychain / Android cacheDir），供后台推送按 8 位 hash 零网络命中。
#[tauri::command]
pub async fn host_sync_assistant_avatar(
    app: AppHandle,
    m: State<'_, Arc<MobileRt>>,
    icon: Option<String>,
    image: Option<String>,
) -> Res<()> {
    let icon = icon.filter(|s| !s.is_empty() && s.len() <= 64);
    let image = image.filter(|s| !s.is_empty() && s.len() <= 256 * 1024);
    let args = tauri_plugin_oryn_mobile::AssistantAvatarSyncArgs { icon, image };
    #[cfg(target_os = "android")]
    {
        let _ = app;
        m.core
            .native()
            .0
            .sync_assistant_avatar(&args)
            .map_err(|e| e.to_string())?;
    }
    #[cfg(target_os = "ios")]
    {
        let _ = &m;
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        plugin
            .sync_assistant_avatar(&args)
            .map_err(|e| e.to_string())?;
    }
    Ok(())
}

/// 原生底栏（iOS 26+）：整份状态；`null` 撤掉。其它平台与更低系统版本返回 `unsupported`，页面继续用网页底栏。
/// 非空 spec 要等本页 `host_sink_set(true)` 生效后才接受（bridge 8）：旧网页按 bridge 7 的语义直接 set，
/// 在这里被拒，走它已有的「set 被拒 → 网页底栏」路径。
#[tauri::command]
pub async fn host_tab_bar_set(app: AppHandle, spec: Option<TabBarSpec>) -> Res<()> {
    if spec
        .as_ref()
        .is_some_and(|s| !mobile_logic::valid_tab_bar(s))
    {
        return Err("invalid_tab_bar".into());
    }
    #[cfg(target_os = "ios")]
    {
        if !mobile_logic::native_chrome_allowed(ios::sink_on(), spec.is_some()) {
            return Err("unsupported".into());
        }
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        plugin
            .tab_bar_set(spec.as_ref())
            .map_err(|e| e.to_string())?;
        // selected / frame：CI 端到端检查据此确认网页的分区切换与胶囊位置（mobile.yml 的 ios-check）
        eventlog::log(
            "tabbar.set",
            json!({
                "on": spec.is_some(),
                "selected": spec.as_ref().map(|s| &s.selected),
                "frame": spec.as_ref().map(|s| &s.frame),
            }),
        );
        Ok(())
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = app;
        Err("unsupported".into())
    }
}

/// 健康数据（bridge 22，M57）在这台设备上的状态；没有 HealthKit 的平台 `available = false`。
#[tauri::command]
pub async fn host_health_state(
    app: AppHandle,
    d: State<'_, Arc<Desktop>>,
) -> Res<crate::health::HealthInfo> {
    #[cfg(target_os = "ios")]
    {
        let conn = connection(&d).await;
        crate::health::info(&app, conn.as_ref().map(|c| c.base.as_str()))
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = (app, d);
        Ok(crate::health::HealthInfo {
            available: false,
            enabled: false,
        })
    }
}

/// 弹系统授权页、为当前服务器开启同步并做首次同步。已开启、只是首次同步失败时也返回错误，状态以
/// `host_health_state` 为准。
#[tauri::command]
pub async fn host_health_enable(app: AppHandle, d: State<'_, Arc<Desktop>>) -> Res<()> {
    #[cfg(target_os = "ios")]
    {
        let conn = connection(&d).await.ok_or("not_connected")?;
        crate::health::enable(&app, &conn.base).await
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = (app, d);
        Err("unsupported".into())
    }
}

/// 停止在这台设备上读取与同步；服务器上的数据由撤回同意删除。
#[tauri::command]
pub async fn host_health_disable(app: AppHandle) -> Res<()> {
    #[cfg(target_os = "ios")]
    crate::health::disable(&app);
    #[cfg(not(target_os = "ios"))]
    let _ = app;
    Ok(())
}

/// 立即同步一次。
#[tauri::command]
pub async fn host_health_sync(app: AppHandle) -> Res<()> {
    #[cfg(target_os = "ios")]
    {
        crate::health::sync_now(&app).await
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = app;
        Err("unsupported".into())
    }
}

/// 网页内容（菜单、弹层、软键盘）是否压在底栏位置上：只决定原生底栏接不接触摸（卡片位置原生自己从根滚动算）。
/// 遮挡变化时发一条。还没 set 过时 Swift 侧空操作并成功。
#[tauri::command]
pub async fn host_tab_bar_cover(app: AppHandle, covered: bool) -> Res<()> {
    #[cfg(target_os = "ios")]
    {
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        plugin.tab_bar_cover(covered).map_err(|e| e.to_string())?;
        // 仅 debug：供 CI 端到端检查确认遮挡状态；发布包不写
        #[cfg(debug_assertions)]
        eventlog::log("tabbar.cover", json!({"covered": covered}));
        Ok(())
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = (app, covered);
        Err("unsupported".into())
    }
}

/// 下沉侧栏改由 WKWebView 的根滚动驱动（iOS 26+，bridge 8）：`true` 时原生按 `contentOffset` 跟随，
/// 之后本页的原生底栏与页头才允许接管；`false` 撤掉跟随。其它平台与更低系统版本返回 `unsupported`。
#[tauri::command]
pub async fn host_sink_set(app: AppHandle, on: bool) -> Res<()> {
    #[cfg(target_os = "ios")]
    {
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        // 根滚动轨迹（sink.trace）只给 debug 包：发布包不让原生装轨迹回调
        plugin
            .sink_set(on, cfg!(debug_assertions))
            .map_err(|e| e.to_string())?;
        ios::set_sink_on(on);
        // CI 端到端检查据此确认接管顺序（sink.set 早于第一条 tabbar.set）
        eventlog::log("sink.set", json!({"on": on}));
        Ok(())
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = (app, on);
        Err("unsupported".into())
    }
}

/// 程序化开合：原生把根滚动视图滚到打开位 / 关闭位（`animated` = UIKit 滚动动画）。网页自己发起的 smooth 滚动
/// 在 WKWebView 主框架上会被拉回（M20 探针），平滑开合因此交给原生。没有 `host_sink_set(true)` 时返回 `unsupported`。
#[tauri::command]
pub async fn host_sink_show(app: AppHandle, open: bool, animated: bool) -> Res<()> {
    #[cfg(target_os = "ios")]
    {
        if !ios::sink_on() {
            return Err("unsupported".into());
        }
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        plugin
            .sink_show(open, animated)
            .map_err(|e| e.to_string())?;
        // 仅 debug：供 CI 端到端检查确认开合请求；发布包不写
        #[cfg(debug_assertions)]
        eventlog::log("sink.show", json!({"open": open, "animated": animated}));
        Ok(())
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = (app, open, animated);
        Err("unsupported".into())
    }
}

/// 原生页头（iOS 26+，线程页的侧栏钮 / 标题胶囊 / 视图钮与两个菜单）：整份状态；`null` 撤掉。
/// 应答 = 原生已把它挂到窗口上。其它平台与更低系统版本返回 `unsupported`，页面继续用网页页头；
/// 非空 spec 同 `host_tab_bar_set` 要等 `host_sink_set(true)` 生效。
#[tauri::command]
pub async fn host_header_set(app: AppHandle, spec: Option<HeaderSpec>) -> Res<()> {
    if spec
        .as_ref()
        .is_some_and(|s| !mobile_logic::valid_header(s))
    {
        return Err("invalid_header".into());
    }
    #[cfg(target_os = "ios")]
    {
        // 被拒也记一条：没有 header.set 时据此分清「网页没发」与「发了被拒」（by = sink：根滚动跟随不在；native：没画进窗口）
        if !mobile_logic::native_chrome_allowed(ios::sink_on(), spec.is_some()) {
            eventlog::log("header.refused", json!({"by": "sink"}));
            return Err("unsupported".into());
        }
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        plugin.header_set(spec.as_ref()).await.map_err(|e| {
            eventlog::log("header.refused", json!({"by": "native"}));
            e.to_string()
        })?;
        // key / 三件矩形：CI 端到端检查据此确认网页接管了页头与量出的位置（mobile.yml 的 ios-check）
        eventlog::log(
            "header.set",
            json!({
                "on": spec.is_some(),
                "key": spec.as_ref().map(|s| &s.key),
                "lead": spec.as_ref().and_then(|s| s.lead.as_ref()).map(|l| &l.frame),
                "title": spec.as_ref().and_then(|s| s.title.as_ref()).map(|t| &t.frame),
                "trail": spec.as_ref().and_then(|s| s.trail.as_ref()).map(|t| &t.frame),
            }),
        );
        Ok(())
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = app;
        Err("unsupported".into())
    }
}

/// 原生页头控件层的透明度（水平位移与是否接触摸由原生按根滚动自己算）。还没 set 过时 Swift 侧空操作并成功。
#[tauri::command]
pub async fn host_header_show(app: AppHandle, show: HeaderShow) -> Res<()> {
    if !mobile_logic::valid_header_show(&show) {
        return Err("invalid_show".into());
    }
    #[cfg(target_os = "ios")]
    {
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        plugin.header_show(&show).map_err(|e| e.to_string())?;
        // 仅 debug：供 CI 端到端检查断言让位 / 出现；发布包不写
        #[cfg(debug_assertions)]
        eventlog::log("header.show", json!({"alpha": show.alpha, "ms": show.ms}));
        Ok(())
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = app;
        Err("unsupported".into())
    }
}

/// 打开 / 收起原生页头的菜单（网页强制收起：软键盘弹出、Esc）。不产生 `menu` 事件。
#[tauri::command]
pub async fn host_header_menu(app: AppHandle, menu: HeaderMenuCmd) -> Res<()> {
    if !mobile_logic::valid_header_menu(&menu) {
        return Err("invalid_menu".into());
    }
    #[cfg(target_os = "ios")]
    {
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        plugin.header_menu(&menu).map_err(|e| e.to_string())?;
        // 仅 debug：供 CI 端到端检查断言网页的强制收起；发布包不写
        #[cfg(debug_assertions)]
        eventlog::log("header.menu", json!({"open": menu.open, "page": menu.page}));
        Ok(())
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = app;
        Err("unsupported".into())
    }
}

/// 原生竖栏（iPhone Duo，iOS 27.1+）：整份内容；`null` 撤掉。几何由原生 `RailProbe` 自己算。
/// 应答 = 原生已应用且宿主视图在窗口里。其它平台与更低系统版本返回 `unsupported`，页面继续用网页竖栏。
#[tauri::command]
pub async fn host_rail_set(app: AppHandle, spec: Option<RailSpec>) -> Res<()> {
    if spec.as_ref().is_some_and(|s| !mobile_logic::valid_rail(s)) {
        return Err("invalid_rail".into());
    }
    #[cfg(target_os = "ios")]
    {
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        let args = tauri_plugin_oryn_mobile::RailSetArgs { spec };
        plugin.rail_set(&args).await.map_err(|e| e.to_string())?;
        // CI 端到端检查据此确认原生接管了竖栏、点按后开合状态翻转
        eventlog::log(
            "rail.set",
            match &args.spec {
                Some(s) => json!({
                    "key": s.key,
                    "covered": s.covered,
                    "lead": s.lead.active,
                    "actions": s.actions.iter().map(|a| &a.id).collect::<Vec<_>>(),
                    "active": s.actions.iter().filter(|a| a.active == Some(true)).map(|a| &a.id).collect::<Vec<_>>(),
                    "selected": s.tabs.selected,
                }),
                None => json!({"on": false}),
            },
        );
        Ok(())
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = app;
        Err("unsupported".into())
    }
}

/// 可替换图标（只有 iOS）：`{supported, current, options}`，id 见 `mobile_logic::APP_ICONS`。其它平台返回 `unsupported`。
#[tauri::command]
pub async fn host_app_icon_get(app: AppHandle) -> Res<mobile_logic::AppIconInfo> {
    #[cfg(target_os = "ios")]
    {
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        let s = plugin.app_icon_get().await.map_err(|e| e.to_string())?;
        Ok(mobile_logic::app_icon_info(
            s.supported,
            s.current.as_deref(),
        ))
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = app;
        Err("unsupported".into())
    }
}

/// 换成 id 对应的图标；系统改完（并弹出系统提示）才返回。不认识的 id 返回 `invalid_app_icon`。
#[tauri::command]
pub async fn host_app_icon_set(app: AppHandle, id: String) -> Res<()> {
    let asset = mobile_logic::app_icon_asset(&id).ok_or("invalid_app_icon")?;
    #[cfg(target_os = "ios")]
    {
        let plugin = ios::plugin(&app).ok_or("unsupported")?;
        plugin
            .app_icon_set(asset)
            .await
            .map_err(|e| e.to_string())?;
        eventlog::log("appicon.set", json!({"id": id}));
        Ok(())
    }
    #[cfg(not(target_os = "ios"))]
    {
        let _ = (app, asset);
        Err("unsupported".into())
    }
}

// ---------------------------------------------------------------- iOS 原生插件（原生底栏与页头）

#[cfg(target_os = "ios")]
mod ios {
    use std::sync::atomic::{AtomicBool, Ordering};
    use std::sync::Mutex;

    use serde_json::json;
    use tauri::{AppHandle, Manager};
    use tauri_plugin_oryn_mobile::{Event, IntakeShortcut, OrynMobile, PushState};

    use super::{deliver_share, intake_rescan, runtime, sync_push};
    use crate::intake::Staging;
    use crate::mobile_logic::{self, Native, Transport};
    use crate::{eventlog, host};

    /// [`Native`] 的 iOS 实现：推送命令直接调插件（Swift 侧 APNs，见 K5）；分享的暂存是组容器里的待处理分享，
    /// 落点发布是组内快照加建议行。iOS 没有 toast。
    #[derive(Clone)]
    pub struct IosNative(pub OrynMobile<tauri::Wry>);

    fn err(e: tauri_plugin_oryn_mobile::Error) -> String {
        e.to_string()
    }

    impl Staging for IosNative {
        fn discard(&self, id: &str) {
            if let Err(e) = self.0.share_ack(id) {
                eventlog::log("share.ack_error", json!({"error": e.to_string()}));
            }
        }
        fn toast(&self, _text: &str) {}
    }

    impl Native for IosNative {
        async fn push_state(&self) -> Result<PushState, String> {
            self.0.push_state().await.map_err(err)
        }
        async fn push_enable(
            &self,
            vapid: Option<&str>,
            transport: Transport,
        ) -> Result<PushState, String> {
            self.0.push_enable(vapid, transport).await.map_err(err)
        }
        fn push_disable(&self) -> Result<(), String> {
            self.0.push_disable().map_err(err)
        }
        fn push_mark_synced(&self, endpoint: &str, id: &str, server: &str) -> Result<(), String> {
            self.0.push_mark_synced(endpoint, id, server).map_err(err)
        }
        async fn intake_targets(&self, targets: &[IntakeShortcut]) -> Result<u32, String> {
            self.0
                .intake_targets_set(targets)
                .await
                .map(|r| r.published)
                .map_err(err)
        }
    }

    /// 当前页面的 `host_sink_set` 是否生效：原生底栏与页头的非空 set 以它为前提（整页导航时由 `sink_reset` 清掉）。
    static SINK_ON: AtomicBool = AtomicBool::new(false);

    pub fn sink_on() -> bool {
        SINK_ON.load(Ordering::Acquire)
    }

    pub fn set_sink_on(on: bool) {
        SINK_ON.store(on, Ordering::Release);
    }

    /// 最近一次的竖栏几何（页面事件 `{type:"rail", …}`，iPhone Duo）：`host_ready` 时重发给新页面。
    static RAIL: Mutex<Option<serde_json::Value>> = Mutex::new(None);

    pub fn rail() -> Option<serde_json::Value> {
        RAIL.lock().ok().and_then(|r| r.clone())
    }

    pub fn plugin(app: &AppHandle) -> Option<OrynMobile<tauri::Wry>> {
        app.try_state::<OrynMobile<tauri::Wry>>()
            .map(|s| s.inner().clone())
    }

    /// 插件事件：底栏点击转成页面事件 `{type:"tabbar", id}`，页头交互转成 `{type:"header", op, key, …}`，
    /// 竖栏点击转成 `{type:"railtap", key, part, …}`；
    /// 推送状态变化（APNs 令牌到了、权限变了）让页面重取并同步订阅，回到前台时同步订阅（暂时失败后重新登记）
    /// 并扫描组容器里的待处理分享，网关的 challenge 交给登记流程，组容器里的待处理分享（`share`）收下并下发。
    pub fn listen(app: &AppHandle) {
        let Some(p) = plugin(app) else { return };
        let handle = app.clone();
        let res = p.on_event(move |event| match event {
            Event::TabBar { id } => {
                if mobile_logic::valid_tab_id(&id) {
                    eventlog::log("tabbar.tap", json!({"id": id}));
                    host::emit(&handle, mobile_logic::tab_bar_event(&id));
                }
            }
            Event::Header { op, key, menu, id } => {
                if let Some(detail) = mobile_logic::header_event(op, &key, menu, id.as_deref()) {
                    // CI 端到端检查据此断言真实触摸的落点（select 的 menu / id）
                    eventlog::log(
                        "header.event",
                        json!({"op": op, "key": key, "menu": menu, "id": id}),
                    );
                    host::emit(&handle, detail);
                }
            }
            Event::RailTap {
                key,
                part,
                id,
                item,
            } => {
                if let Some(detail) =
                    mobile_logic::rail_tap_event(&key, part, id.as_deref(), item.as_deref())
                {
                    // 字段同页面事件（去掉 type）
                    let mut fields = detail.clone();
                    if let Some(o) = fields.as_object_mut() {
                        o.remove("type");
                    }
                    eventlog::log("rail.tap", fields);
                    host::emit(&handle, detail);
                }
            }
            Event::NotificationTap { id, path } => {
                let path = crate::session::valid_app_path(&path);
                eventlog::log("notify.clicked", json!({"id": id, "path": path}));
                host::open_path(&handle, &path);
            }
            Event::Push { .. } => {
                host::emit(&handle, json!({"type": "mobile"}));
                let (Some(d), Some(m)) = (host::desktop(&handle), runtime(&handle)) else {
                    return;
                };
                let app = handle.clone();
                tauri::async_runtime::spawn(async move {
                    sync_push(&app, &d, &m, false).await;
                });
            }
            // 回到前台（权限与令牌未变时没有 push 事件）：补上暂时失败后没登记成功的订阅
            Event::Resume => {
                let (Some(d), Some(m)) = (host::desktop(&handle), runtime(&handle)) else {
                    return;
                };
                let app = handle.clone();
                tauri::async_runtime::spawn(async move {
                    intake_rescan(&app, &m);
                    tokio::join!(sync_push(&app, &d, &m, false), crate::health::resumed(&app));
                });
            }
            Event::Health => {
                let app = handle.clone();
                tauri::async_runtime::spawn(async move { crate::health::changed(&app).await });
            }
            Event::Share { share } => {
                let (Some(d), Some(m)) = (host::desktop(&handle), runtime(&handle)) else {
                    return;
                };
                let app = handle.clone();
                tauri::async_runtime::spawn(async move {
                    m.core.intake.received(share);
                    deliver_share(&app, &d, &m).await;
                });
            }
            // 不记 nonce
            Event::PushChallenge {
                challenge_id,
                nonce,
            } => {
                if let Some(m) = runtime(&handle) {
                    m.core.challenge_received(&challenge_id, &nonce);
                }
            }
            #[cfg(debug_assertions)]
            Event::HeaderHit { x, y, info } => {
                eventlog::log("header.hit", json!({"x": x, "y": y, "info": info}));
            }
            // 仅 debug：根滚动的轨迹（CI 端到端据此区分「原生动画晚起步 / 没跑」与「被拉回」，move 带调用栈查卡片被谁挪走）；
            // 发布包不写
            #[cfg(debug_assertions)]
            Event::Sink { op, x, to, stack } => {
                eventlog::log(
                    "sink.trace",
                    json!({"op": op, "x": x, "to": to, "stack": stack}),
                );
            }
            // iPhone Duo 竖栏：几何进事件日志（含原始量测，CI 在 Duo 模拟器上核对），页面事件不带 probe
            Event::Rail {
                side,
                frame,
                safe_area,
                probe,
            } => {
                eventlog::log(
                    "rail",
                    json!({"side": side, "frame": frame, "safeArea": safe_area, "probe": probe}),
                );
                let detail =
                    json!({"type": "rail", "side": side, "frame": frame, "safeArea": safe_area});
                if let Ok(mut r) = RAIL.lock() {
                    *r = Some(detail.clone());
                }
                host::emit(&handle, detail);
            }
            // iOS 只报屏幕圆角（CornerProbe），外边距与安全区都是 0
            Event::Insets {
                corner_radii,
                insets,
                safe_area,
            } => {
                if let Some(rt) = runtime(&handle) {
                    super::on_insets(&handle, &rt, corner_radii, insets, safe_area);
                }
            }
            _ => {}
        });
        if let Err(e) = res {
            eventlog::log("mobile.listen_error", json!({"error": e.to_string()}));
        }
    }

    /// 主框架开始加载新文档：旧页面的底栏撤掉（页面来不及自己撤）。回调在主线程上，插件调用放进异步任务。
    pub fn tab_bar_reset(app: &AppHandle) {
        let Some(p) = plugin(app) else { return };
        tauri::async_runtime::spawn(async move {
            let _ = p.tab_bar_set(None);
        });
    }

    /// 主框架开始加载新文档：旧页面的原生页头撤掉。回调在主线程上，插件调用放进异步任务
    /// （`header_set` 要等 Swift 在主线程挂好 / 撤掉才应答，绝不能在主线程上等）。
    pub fn header_reset(app: &AppHandle) {
        let Some(p) = plugin(app) else { return };
        tauri::async_runtime::spawn(async move {
            let _ = p.header_set(None).await;
        });
    }

    /// 主框架开始加载新文档：旧页面的原生竖栏撤掉。回调在主线程上，插件调用放进异步任务
    /// （`rail_set` 要等 Swift 在主线程应用完才应答，绝不能在主线程上等）。
    pub fn rail_reset(app: &AppHandle) {
        let Some(p) = plugin(app) else { return };
        tauri::async_runtime::spawn(async move {
            let _ = p
                .rail_set(&tauri_plugin_oryn_mobile::RailSetArgs { spec: None })
                .await;
        });
    }

    /// 主框架开始加载新文档：清掉接管标志并撤掉根滚动跟随（新页面要重新 `host_sink_set`）。
    /// 标志同步清（新页面的 set 不会在它之前被放行），插件调用放进异步任务。
    pub fn sink_reset(app: &AppHandle) {
        set_sink_on(false);
        let Some(p) = plugin(app) else { return };
        tauri::async_runtime::spawn(async move {
            let _ = p.sink_set(false, false);
        });
    }

    /// CI 用（仅 debug 构建）：环境变量 `ORYN_HEADER_DEMO` = `hidden` / `bar` / `title` / `title:<子页 id>` 时，
    /// 在连接页上按夹具摆出页头（`hidden` 之外都显示），按模式打开菜单，再取触摸探测结果，记到事件日志 `header.demo`。
    /// 视图菜单是系统菜单、没有程序化打开，由端到端测试（ios-e2e-check.sh）真实点开。
    /// 经与页面相同的 Rust → Swift 路径。
    #[cfg(debug_assertions)]
    pub async fn header_demo(app: &AppHandle) {
        use tauri_plugin_oryn_mobile::{HeaderMenuCmd, HeaderMenuKind, HeaderShow};
        let Ok(mode) = std::env::var("ORYN_HEADER_DEMO") else {
            return;
        };
        // 等连接页的 PageLoadEvent::Started 那次撤除先跑完
        tokio::time::sleep(std::time::Duration::from_millis(1500)).await;
        let fail =
            |error: String| eventlog::log("header.demo", json!({"ok": false, "error": error}));
        let (Some(plugin), Some(w)) = (plugin(app), app.get_webview_window(host::MAIN)) else {
            return fail("no plugin or window".into());
        };
        // tao 在 iOS 上：outer = 屏幕框，inner = 安全区
        let scale = w.scale_factor().unwrap_or(1.0);
        let (Ok(outer), Ok(inner_pos), Ok(outer_pos)) =
            (w.outer_size(), w.inner_position(), w.outer_position())
        else {
            return fail("no window size".into());
        };
        let (width, height) = (outer.width as f64 / scale, outer.height as f64 / scale);
        let safe_top = ((inner_pos.y - outer_pos.y) as f64 / scale).max(0.0);
        let spec = mobile_logic::demo_header(width, safe_top);
        let (open, page) = match mode.split_once(':') {
            Some(("title", page)) => (Some(HeaderMenuKind::Title), Some(page.to_string())),
            None if mode == "title" => (Some(HeaderMenuKind::Title), None),
            None if mode == "bar" || mode == "hidden" => (None, None),
            _ => return fail(format!("unknown mode {mode}")),
        };
        let show = HeaderShow {
            alpha: if mode == "hidden" { 0.0 } else { 1.0 },
            ms: 0,
        };
        let res = async {
            plugin.header_set(Some(&spec)).await?;
            plugin.header_show(&show)?;
            plugin.header_menu(&HeaderMenuCmd { open, page })?;
            // 菜单的出现动画走完再探测
            tokio::time::sleep(std::time::Duration::from_millis(400)).await;
            plugin.header_probe().await
        }
        .await;
        match res {
            Ok(probe) => eventlog::log(
                "header.demo",
                json!({"ok": true, "mode": mode, "lead": spec.lead.as_ref().map(|l| l.frame),
                       "title": spec.title.as_ref().map(|t| t.frame),
                       "trail": spec.trail.as_ref().map(|t| t.frame), "width": width, "height": height,
                       "scale": scale, "probe": probe}),
            ),
            Err(e) => fail(e.to_string()),
        }
    }
}

#[cfg(all(debug_assertions, target_os = "ios"))]
pub use ios::header_demo;
#[cfg(target_os = "ios")]
pub use ios::{header_reset, listen as listen_ios, rail_reset, sink_reset, tab_bar_reset};

/// Android 调试构建的端到端地址文件（应用缓存目录下；CI 冒烟 `ci/android-smoke.sh` 以 `run-as` 写入）。
#[cfg(all(debug_assertions, target_os = "android"))]
const E2E_URL_FILE: &str = "e2e-url";

/// CI 用（仅 debug 构建）：端到端检查要直接打开的地址；没有时返回 `None`，启动照常。
/// iOS 读环境变量 `ORYN_E2E_URL`（`simctl` / XCUITest 传入）；Android 的 `am start` 传不了环境变量，
/// 读应用缓存目录（`context.cacheDir`）里的 [`E2E_URL_FILE`]，内容是一行地址。
#[cfg(debug_assertions)]
pub fn e2e_url(app: &AppHandle) -> Option<String> {
    #[cfg(target_os = "ios")]
    let raw = {
        let _ = app;
        std::env::var("ORYN_E2E_URL").ok()
    };
    #[cfg(target_os = "android")]
    let raw = {
        let dir = app.path().app_cache_dir().ok()?;
        std::fs::read_to_string(dir.join(E2E_URL_FILE)).ok()
    };
    raw.map(|s| s.trim().to_string()).filter(|s| !s.is_empty())
}

/// CI 用（仅 debug 构建）：不读令牌、不配对，把 [`e2e_url`] 给的地址当作已配对服务器的页面打开
/// （[`crate::session::Core::open_unpaired`]：与生产相同的 `open_remote`，远程能力与 `MOBILE_HOST_PERMISSIONS` 照常注入），
/// 结果记到事件日志 `e2e.open`。只收 http(s)。
#[cfg(debug_assertions)]
pub async fn e2e_open(d: &Desktop, raw: &str) {
    let res = match tauri::Url::parse(raw) {
        Ok(u) if matches!(u.scheme(), "http" | "https") => {
            let origin = u.origin().ascii_serialization();
            d.core.lock().await.open_unpaired(&origin, u.as_str())
        }
        _ => Err("e2e url is not an http(s) URL".to_string()),
    };
    let ok = res.is_ok();
    eventlog::log(
        "e2e.open",
        json!({"url": raw, "ok": ok, "error": res.err()}),
    );
}

// ---------------------------------------------------------------- Android 原生插件

#[cfg(target_os = "android")]
mod android {
    use std::sync::Mutex;

    use serde_json::json;
    use tauri::{AppHandle, Manager};
    use tauri_plugin_oryn_mobile::{Event, IntakeShortcut, OrynMobile, PushState};

    use super::{deliver_share, runtime, sync_push};
    use crate::eventlog;
    use crate::host;
    use crate::intake::Staging;
    use crate::mobile_logic::{self, MainWindowLife, Native, Transport};
    use crate::webview::{self, RemoteOrigin};

    /// 主窗口随 Activity 销毁后重建要用的状态（`app.manage`）。
    pub struct MainLife {
        life: Mutex<MainWindowLife>,
        remote: RemoteOrigin,
    }

    /// `setup` 建好主窗口后调用。
    pub fn manage_main_life(app: &AppHandle, remote: RemoteOrigin) {
        app.manage(MainLife {
            life: Mutex::new(MainWindowLife::default()),
            remote,
        });
    }

    /// 对主窗口生命周期状态做一步；`true` = 现在为新 Activity 建主窗口。
    fn step(app: &AppHandle, f: impl FnOnce(&mut MainWindowLife) -> bool) -> bool {
        let Some(m) = app.try_state::<MainLife>() else {
            return false;
        };
        let mut life = m.life.lock().unwrap_or_else(|e| e.into_inner());
        f(&mut life)
    }

    /// 为同一进程里新建的 Activity 重建主窗口（tao 取尚无窗口的 Activity 上下文，wry 在它里面建 WebView）；
    /// WebView 建好后插件改绑并报 `recreated`，新连接页按设备令牌恢复会话。
    fn recreate_main(app: &AppHandle) {
        let app = app.clone();
        tauri::async_runtime::spawn(async move {
            let Some(m) = app.try_state::<MainLife>() else {
                return;
            };
            match webview::create_main(&app, &m.remote, true) {
                Ok(_) => eventlog::log("window.recreated", json!({})),
                Err(e) => {
                    m.life
                        .lock()
                        .unwrap_or_else(|e| e.into_inner())
                        .create_failed();
                    eventlog::log("window.recreate_error", json!({"error": e.to_string()}));
                }
            }
        });
    }

    /// 主窗口随 Activity 销毁（`RunEvent::WindowEvent::Destroyed`；此时 Tauri 已删掉这个标签）。
    /// 页面没了：之后的待开路径留给新页面的 `host_ready`，不再派发给不存在的页面。
    pub fn main_destroyed(app: &AppHandle) {
        eventlog::log("window.destroyed", json!({}));
        if let Some(d) = host::desktop(app) {
            d.nav().web_ready = false;
        }
        if step(app, MainWindowLife::destroyed) {
            recreate_main(app);
        }
    }

    /// [`Native`] 的 Android 实现：oryn-mobile 插件。
    #[derive(Clone)]
    pub struct AndroidNative(pub OrynMobile<tauri::Wry>);

    fn err(e: tauri_plugin_oryn_mobile::Error) -> String {
        e.to_string()
    }

    impl Staging for AndroidNative {
        fn discard(&self, id: &str) {
            if let Err(e) = self.0.share_ack(id) {
                eventlog::log("share.ack_error", json!({"error": e.to_string()}));
            }
        }
        fn toast(&self, text: &str) {
            let _ = self.0.toast(text);
        }
    }

    impl Native for AndroidNative {
        async fn push_state(&self) -> Result<PushState, String> {
            self.0.push_state().await.map_err(err)
        }
        async fn push_enable(
            &self,
            vapid: Option<&str>,
            transport: Transport,
        ) -> Result<PushState, String> {
            self.0.push_enable(vapid, transport).await.map_err(err)
        }
        fn push_disable(&self) -> Result<(), String> {
            self.0.push_disable().map_err(err)
        }
        fn push_mark_synced(&self, endpoint: &str, id: &str, server: &str) -> Result<(), String> {
            self.0.push_mark_synced(endpoint, id, server).map_err(err)
        }
        async fn intake_targets(&self, targets: &[IntakeShortcut]) -> Result<u32, String> {
            self.0
                .intake_targets_set(targets)
                .await
                .map(|r| r.published)
                .map_err(err)
        }
    }

    /// 插件事件：前后台切换、推送状态变化、系统分享、屏幕圆角与 inset、Activity 重建。
    /// 回调在 Java 线程上：凡是要同步调插件的都放进异步任务（否则等 UI 线程处理时死锁）。
    pub fn on_event(app: &AppHandle, event: Event) {
        let (Some(d), Some(m)) = (host::desktop(app), runtime(app)) else {
            return;
        };
        let app = app.clone();
        match event {
            Event::Resume => {
                eventlog::log("lifecycle", json!({"state": "resume"}));
                tauri::async_runtime::spawn(async move {
                    let next = d.core.lock().await.resumed();
                    host::schedule(d.clone(), next);
                    sync_push(&app, &d, &m, false).await;
                    deliver_share(&app, &d, &m).await;
                });
            }
            Event::Stop => {
                eventlog::log("lifecycle", json!({"state": "stop"}));
                tauri::async_runtime::spawn(async move {
                    d.core.lock().await.stopped();
                });
            }
            Event::Push { .. } => {
                host::emit(&app, json!({"type": "mobile"}));
                tauri::async_runtime::spawn(async move {
                    sync_push(&app, &d, &m, false).await;
                });
            }
            // 网关的 challenge 推送：交给正在等它的登记流程（不记 nonce）
            Event::PushChallenge {
                challenge_id,
                nonce,
            } => m.core.challenge_received(&challenge_id, &nonce),
            Event::Share { share } => {
                tauri::async_runtime::spawn(async move {
                    m.core.intake.received(share);
                    deliver_share(&app, &d, &m).await;
                });
            }
            Event::Insets {
                corner_radii,
                insets,
                safe_area,
            } => super::on_insets(&app, &m, corner_radii, insets, safe_area),
            // wry 在 setWebView → onWebViewCreate 同步报改绑，然后才加载连接页。
            // 直接在导航锁下记下这一轮恢复候选，不排队等会话锁而错过本轮换码。
            Event::Recreated { url } => {
                let mut nav = d.nav();
                let path = nav.recreated(url.as_deref());
                eventlog::log("webview.recreated", json!({"path": path}));
            }
            Event::Activity { url } => {
                // Activity 可能先于旧窗口的 Destroyed 到达：不能把新 VIEW 发给即将消失的页面。
                d.nav().web_ready = false;
                if let Some(url) = url.as_deref().filter(|url| crate::is_deep_link(url)) {
                    crate::deeplink::open_url(&app, url);
                }
                eventlog::log("lifecycle", json!({"state": "activity"}));
                if step(&app, MainWindowLife::activity_created) {
                    recreate_main(&app);
                }
            }
            // 这些是 iOS 插件事件，Kotlin 不发。
            Event::Health
            | Event::TabBar { .. }
            | Event::Header { .. }
            | Event::HeaderHit { .. }
            | Event::Sink { .. }
            | Event::NotificationTap { .. }
            | Event::Rail { .. }
            | Event::RailTap { .. } => {}
        }
    }

    /// 注册插件事件回调。
    pub fn listen(app: &AppHandle, plugin: &OrynMobile<tauri::Wry>) {
        let handle = app.clone();
        if let Err(e) = plugin.on_event(move |event| on_event(&handle, event)) {
            eventlog::log("mobile.listen_error", json!({"error": e.to_string()}));
        }
    }
}

#[cfg(target_os = "android")]
pub use android::{listen, main_destroyed, manage_main_life};
