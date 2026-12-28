//! Oryn 桌面壳：加载所配对服务器自己的 Web UI，壳内只内置连接页。
//!
//! 模块分工见 `docs/desktop.md` 与 M6 计划：配对 / 会话换取（`session`）、宿主命令（`host`）、
//! 主窗口与远程能力（`webview`）、托盘 / 快捷键 / 更新 / 下载（仅桌面）。

mod api;
#[cfg(desktop)]
mod chrome;
mod config;
mod deeplink;
mod eventlog;
#[cfg(desktop)]
mod floating;
mod handoff;
#[cfg(target_os = "macos")]
mod handoff_mac;
#[cfg(any(mobile, test))]
mod health;
mod host;
mod i18n;
mod intake;
#[cfg(desktop)]
mod localagent;
#[cfg(mobile)]
mod mobile;
mod mobile_logic;
mod notify;
mod pushgw;
#[cfg(desktop)]
mod quick;
#[cfg(desktop)]
mod relaunch;
mod secrets;
#[cfg(target_os = "macos")]
mod services_mac;
mod session;
#[cfg(target_os = "macos")]
mod share_mac;
mod share_sheet;
#[cfg(target_os = "windows")]
mod share_win;
mod webview;

#[cfg(any(desktop, target_os = "ios"))]
mod download;
#[cfg(desktop)]
mod shortcut;
#[cfg(desktop)]
mod tray;
#[cfg(any(target_os = "windows", target_os = "macos"))]
mod traypanel;
#[cfg(desktop)]
mod updater;

use std::path::{Path, PathBuf};
use std::sync::Arc;
#[cfg(desktop)]
use std::time::Duration;

use serde_json::json;
use tauri::{App, AppHandle, Manager, RunEvent};

use crate::api::HttpApi;
use crate::config::Config;
use crate::host::Desktop;
use crate::secrets::Vault;
use crate::session::{Core, SharedNav};
use crate::webview::{RemoteOrigin, TauriShell};

/// 冒烟模式的超时。
#[cfg(desktop)]
const SMOKE_TIMEOUT: Duration = Duration::from_secs(30);

/// 命令行参数。深链接 URL 由 deep-link 插件自己从 argv 取。
///
/// argv 里只要出现 `oryn:` 链接，就只当作「打开这个链接」处理，其它参数一律忽略：Windows 上协议注册为
/// `"exe" "%1"`，转发了原始引号的调用方能借链接往 argv 里塞 `--server=…`、`--quit` 之类的标志。
/// 不以 `-` 开头的参数是要分享进来的文件（Linux 的「打开方式」`%U`、Windows 的「发送到」、拖到图标）；
/// 认不出的 `-` 参数（如 macOS 的 `-psn_…`）忽略。
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct Args {
    /// `--server <url>`：预填并直接连接。
    pub server: Option<String>,
    /// `--quit`：让已运行的实例正常退出；没有实例时直接退出 0。
    pub quit: bool,
    /// `--smoke`：临时配置目录、不注册单实例、不碰凭据库与网络，连接页就绪即退出 0。
    pub smoke: bool,
    /// `--autostart`：由开机自启拉起。
    pub autostart: bool,
    /// `--quick`：唤起 / 收起已运行实例的快速提问小窗（Wayland 下绑到系统快捷键用）。冷启动时照常启动。
    pub quick: bool,
    /// 要分享进来的文件（相对路径按启动目录解析，见 [`Args::files_in`]）。
    pub files: Vec<PathBuf>,
    /// 因 argv 里有深链接而被忽略的其它参数（记 `deeplink.args_ignored`）。
    pub ignored: Vec<String>,
}

/// 是不是 `oryn:` 链接（scheme 不分大小写）。
fn is_deep_link(arg: &str) -> bool {
    arg.trim()
        .get(..5)
        .is_some_and(|p| p.eq_ignore_ascii_case("oryn:"))
}

/// 一个参数是不是要分享进来的文件：`-` 开头的是标志；`file:` URI（Linux 的 `%U`）转成路径；其它 URL 不收。
fn file_arg(arg: &str) -> Option<PathBuf> {
    if arg.is_empty() || arg.starts_with('-') {
        return None;
    }
    if arg
        .get(..5)
        .is_some_and(|p| p.eq_ignore_ascii_case("file:"))
    {
        return url::Url::parse(arg).ok()?.to_file_path().ok();
    }
    (!arg.contains("://")).then(|| PathBuf::from(arg))
}

impl Args {
    /// 解析 argv（不含程序路径）。
    pub fn parse<I: IntoIterator<Item = String>>(args: I) -> Self {
        let args: Vec<String> = args.into_iter().collect();
        if args.iter().any(|a| is_deep_link(a)) {
            return Args {
                ignored: args.into_iter().filter(|a| !is_deep_link(a)).collect(),
                ..Args::default()
            };
        }
        let mut out = Args::default();
        let mut it = args.into_iter();
        while let Some(a) = it.next() {
            match a.as_str() {
                "--quit" => out.quit = true,
                "--smoke" => out.smoke = true,
                "--autostart" => out.autostart = true,
                "--quick" => out.quick = true,
                "--server" => out.server = it.next(),
                other => {
                    if let Some(v) = other.strip_prefix("--server=") {
                        out.server = Some(v.to_string());
                    } else if let Some(f) = file_arg(other) {
                        out.files.push(f);
                    }
                }
            }
        }
        out
    }

    /// 文件参数按 `cwd`（这个进程或第二个实例的启动目录）解析成绝对路径。移动端没有命令行。
    #[cfg_attr(mobile, allow(dead_code))]
    pub fn files_in(&self, cwd: &Path) -> Vec<PathBuf> {
        self.files.iter().map(|f| cwd.join(f)).collect()
    }
}

#[cfg(desktop)]
fn smoke_dir() -> PathBuf {
    std::env::temp_dir().join(format!("oryn-desktop-smoke-{}", std::process::id()))
}

/// 构造 opener 插件：Rust 侧直接通过 `OpenerExt` 调系统浏览器；必须关闭默认的点击脚本注入，
/// 否则 `init-iife.js` 会拦截所有 `target="_blank"` 链接并调用 `plugin:opener|open_url`，
/// 因远程能力刻意不含 `opener:*` 权限而被 ACL 静默拒绝；全平台外链统一由主框架 `init_script` + `host.ts`
/// 经 `host_open_external`（带协议白名单与限流）以及 `on_new_window` / 主框架导航兜底接管。
fn opener_plugin<R: tauri::Runtime>() -> impl tauri::plugin::Plugin<R> {
    tauri_plugin_opener::Builder::new()
        .open_js_links_on_click(false)
        .build()
}

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    let raw: Vec<String> = std::env::args().skip(1).collect();
    let args = Args::parse(raw.iter().cloned());
    log_ignored(&args);

    // 插件顺序：single_instance（必须第一个）→ deep_link → window_state → global_shortcut
    // → notification（桌面专用）→ opener → updater → autostart（冒烟模式不注册）；
    // 移动端：deep_link → opener → oryn-mobile（Android / iOS）→ barcode-scanner
    #[allow(unused_mut)]
    let mut builder = tauri::Builder::default();
    #[cfg(desktop)]
    if !args.smoke {
        builder = builder.plugin(tauri_plugin_single_instance::init(on_second_instance));
    }
    builder = builder.plugin(tauri_plugin_deep_link::init());
    #[cfg(desktop)]
    {
        // 浮窗的几何由壳自己摆（quick 记锚点到 config.json），不进 .window-state.json
        let mut ws = tauri_plugin_window_state::Builder::default()
            .with_state_flags(host::window_state_flags())
            .with_denylist(&[floating::QUICK, floating::TRAY]);
        if args.smoke {
            ws = ws.with_filename(smoke_dir().join(".window-state.json").to_string_lossy());
        }
        builder = builder.plugin(ws.build()).plugin(
            tauri_plugin_global_shortcut::Builder::new()
                .with_handler(shortcut::on_event)
                .build(),
        );
    }
    #[cfg(desktop)]
    {
        builder = builder
            .plugin(tauri_plugin_notification::init())
            .plugin(opener_plugin())
            .plugin(tauri_plugin_updater::Builder::new().build())
            .plugin(tauri_plugin_dialog::init());
    }
    #[cfg(target_os = "macos")]
    {
        builder = builder.plugin(tauri_nspanel::init());
    }
    #[cfg(desktop)]
    if !args.smoke {
        builder = builder.plugin(
            tauri_plugin_autostart::Builder::new()
                .args(["--autostart"])
                .app_name("Oryn")
                .build(),
        );
    }
    #[cfg(mobile)]
    {
        builder = builder.plugin(opener_plugin());
        builder = builder.plugin(tauri_plugin_oryn_mobile::init());
        builder = builder.plugin(tauri_plugin_barcode_scanner::init());
    }

    let setup_args = args.clone();
    let app = builder
        .invoke_handler(tauri::generate_handler![
            host::launcher_state,
            host::launcher_connect,
            host::launcher_cancel,
            host::launcher_retry,
            host::launcher_open_browser,
            host::launcher_change_server,
            host::host_ready,
            host::host_notify,
            host::host_set_status,
            host::host_set_language,
            host::host_reauth,
            host::host_change_server,
            host::host_open_external,
            host::host_share_stage,
            host::host_share_sheet,
            host::host_activity_set,
            #[cfg(desktop)]
            host::host_share_ack,
            #[cfg(desktop)]
            host::host_share_import,
            #[cfg(desktop)]
            host::host_intake_targets_set,
            #[cfg(desktop)]
            host::host_info,
            #[cfg(desktop)]
            host::host_set_settings,
            #[cfg(desktop)]
            host::host_check_update,
            #[cfg(desktop)]
            host::host_install_update,
            #[cfg(desktop)]
            host::host_window,
            #[cfg(desktop)]
            host::host_local_agent,
            #[cfg(desktop)]
            host::host_local_agent_set,
            #[cfg(desktop)]
            host::host_pick_folder,
            #[cfg(desktop)]
            quick::host_quick,
            #[cfg(any(target_os = "windows", target_os = "macos"))]
            traypanel::tray_state,
            #[cfg(any(target_os = "windows", target_os = "macos"))]
            traypanel::tray_action,
            #[cfg(mobile)]
            mobile::host_mobile_info,
            #[cfg(mobile)]
            mobile::host_push_enable,
            #[cfg(mobile)]
            mobile::host_push_disable,
            #[cfg(mobile)]
            mobile::host_share_ack,
            #[cfg(mobile)]
            mobile::host_share_import,
            #[cfg(mobile)]
            mobile::host_intake_targets_set,
            #[cfg(mobile)]
            mobile::host_set_chrome,
            #[cfg(mobile)]
            mobile::host_open_notification_settings,
            #[cfg(mobile)]
            mobile::host_orientation_set,
            #[cfg(mobile)]
            mobile::host_sync_assistant_avatar,
            #[cfg(mobile)]
            mobile::host_clear_notifications,
            #[cfg(mobile)]
            mobile::host_health_state,
            #[cfg(mobile)]
            mobile::host_health_enable,
            #[cfg(mobile)]
            mobile::host_health_disable,
            #[cfg(mobile)]
            mobile::host_health_sync,
            #[cfg(mobile)]
            mobile::host_tab_bar_set,
            #[cfg(mobile)]
            mobile::host_tab_bar_cover,
            #[cfg(mobile)]
            mobile::host_sink_set,
            #[cfg(mobile)]
            mobile::host_sink_show,
            #[cfg(mobile)]
            mobile::host_header_set,
            #[cfg(mobile)]
            mobile::host_header_show,
            #[cfg(mobile)]
            mobile::host_header_menu,
            #[cfg(mobile)]
            mobile::host_rail_set,
            #[cfg(mobile)]
            mobile::host_app_icon_get,
            #[cfg(mobile)]
            mobile::host_app_icon_set,
        ])
        .setup(move |app| setup(app, &setup_args, &raw))
        .build(tauri::generate_context!())
        .expect("error while building Oryn");
    let smoke = args.smoke;
    app.run(move |app, event| on_run_event(app, event, smoke));
}

fn log_ignored(args: &Args) {
    if !args.ignored.is_empty() {
        eventlog::log("deeplink.args_ignored", json!({"args": args.ignored}));
    }
}

#[cfg(desktop)]
fn setup(app: &mut App, args: &Args, raw: &[String]) -> Result<(), Box<dyn std::error::Error>> {
    let handle = app.handle().clone();
    // 一律用 Tauri 配置的版本（`--config` 可覆盖，更新器比较的也是它），不用 crate 版本
    let version = handle.package_info().version.to_string();
    api::set_app_version(version.clone());
    if args.quit {
        // 走到这里说明没有已运行的实例（否则单实例插件已把参数转交并退出）
        handle.cleanup_before_exit();
        std::process::exit(0);
    }
    let dir = if args.smoke {
        smoke_dir()
    } else {
        handle.path().app_config_dir()?
    };
    std::fs::create_dir_all(&dir)?;
    eventlog::log("app.start", json!({"version": version, "args": raw}));

    let config = Config::load(&dir);
    // 浮窗材质要在主线程上探测（Linux 问 GTK 有没有合成器）
    floating::init();

    // 由开机自启拉起、开了启动时隐藏且已配对时先不显示主窗口（未配对时连接页必须可见）
    let visible = args.smoke
        || host::start_visible(
            args.autostart,
            config.start_hidden,
            config.device_id.is_some(),
        );
    let remote = RemoteOrigin::default();
    let window = webview::create_main(&handle, &remote, visible)?;
    let launcher_url = window.url()?;
    host::wire_window(&handle, &window);
    let vault = if args.smoke {
        Vault::file_only(&dir)
    } else {
        Vault::open(config.token_store, &dir)
    };

    let nav = SharedNav::default();
    let shell = TauriShell::new(handle.clone(), launcher_url, remote);
    let core = Core::new(
        Arc::new(HttpApi),
        shell,
        eventlog::handle(),
        vault,
        dir,
        config,
        nav.clone(),
        // 延迟到配对（pair_start）时再取主机名：避免 macOS 每次冷启动同步 fork `scutil --get ComputerName`。
        String::new(),
        api::platform(),
        true,
    );
    let (shortcut_cfg, quick_cfg, lang) = (
        core.config().shortcut.clone(),
        core.config().quick_shortcut.clone(),
        core.config().lang(),
    );
    let (quick_anchor, quick_reset) = (
        core.config().quick_anchor,
        core.config().quick_reset_minutes,
    );
    let d = Arc::new(Desktop::new(core, nav, args.smoke, version));
    d.quick.init(quick_anchor, quick_reset);
    app.manage(d.clone());
    for s in host::take_early_shares() {
        d.intake.received(s);
    }
    deeplink::setup(&handle, !args.smoke);

    let server = if args.smoke {
        None
    } else {
        args.server.clone()
    };
    let start = d.clone();
    tauri::async_runtime::spawn(async move {
        host::run_start(start, server).await;
    });

    // 分享出去的暂存区：冒烟模式放进临时目录，与正式运行互不干扰
    let cache = if args.smoke {
        Ok(smoke_dir())
    } else {
        handle.path().app_cache_dir()
    };
    if let Ok(cache) = cache {
        d.share_out.init(&cache);
    }
    if !visible {
        host::refresh_visibility(&handle);
    }

    // 通知点击（macOS / Windows / iOS 经插件；Linux 由 notify::deliver 的等待线程直接调 notify::clicked；
    // Android 不带通知插件）
    #[cfg(not(any(target_os = "linux", target_os = "android")))]
    {
        use tauri_plugin_notification::NotificationExt;
        let click = handle.clone();
        handle.notification().on_action(move |p| {
            if p.action_id() != "tap" {
                return;
            }
            if let Some(n) = p.notification().map(|n| n.id()) {
                notify::clicked(&click, n);
            }
        })?;
    }

    match tray::build(&handle, lang) {
        Some(t) => {
            // Windows / macOS 右键弹托盘面板；建不出来就挂回原生菜单
            #[cfg(any(target_os = "windows", target_os = "macos"))]
            if let Err(e) = traypanel::create(&handle) {
                eventlog::log("tray.panel", json!({"error": e.to_string()}));
                t.attach_native_menu();
            }
            let _ = d.tray.set(t);
            d.set_tray_available(true);
        }
        None => {
            d.set_tray_available(false);
            // 没有托盘就没有别的入口，隐藏启动时也必须显示
            if !visible {
                host::show_main(&handle);
            }
        }
    }
    let _ = d
        .shortcut
        .apply(&handle, shortcut::Slot::Main, &shortcut_cfg);
    let _ = d.shortcut.apply(&handle, shortcut::Slot::Quick, &quick_cfg);

    // 分享进来：启动完成之前到的（macOS「打开方式」）与命令行里的文件；页面就绪时下发
    #[cfg(target_os = "macos")]
    {
        services_mac::install(&handle);
        handoff_mac::install(&handle);
    }
    if !args.smoke {
        let cwd = std::env::current_dir().unwrap_or_default();
        host::share_paths(&handle, &args.files_in(&cwd));
    }

    if args.smoke {
        let watch = d.clone();
        let app = handle.clone();
        tauri::async_runtime::spawn(async move {
            tokio::time::sleep(SMOKE_TIMEOUT).await;
            if !watch.launcher_seen() {
                eprintln!(
                    "oryn-desktop: smoke failed: launcher page did not call launcher_state within {}s",
                    SMOKE_TIMEOUT.as_secs()
                );
                app.exit(1);
            }
        });
    }
    Ok(())
}

/// 移动端：没有命令行、冒烟模式、托盘与单实例；令牌存 Keystore / Keychain，事件日志由插件给路径（Android）。
#[cfg(mobile)]
fn setup(app: &mut App, args: &Args, raw: &[String]) -> Result<(), Box<dyn std::error::Error>> {
    let _ = args;
    let handle = app.handle().clone();
    let version = handle.package_info().version.to_string();
    api::set_app_version(version.clone());

    #[cfg(target_os = "android")]
    let (device, native) = {
        use tauri_plugin_oryn_mobile::OrynMobileExt;
        let plugin = handle.oryn_mobile().clone();
        let device = plugin.device_info();
        if let Some(path) = device
            .as_ref()
            .ok()
            .and_then(|d| d.event_log_path.as_deref())
        {
            eventlog::init_file(std::path::Path::new(path));
        }
        (device, plugin)
    };

    let dir = handle.path().app_config_dir()?;
    std::fs::create_dir_all(&dir)?;
    eventlog::log("app.start", json!({"version": version, "args": raw}));

    #[cfg(target_os = "android")]
    let (device, device_name) = match device {
        Ok(d) => {
            let name = Some(d.name.trim())
                .filter(|n| !n.is_empty())
                .unwrap_or("Android")
                .chars()
                .take(100)
                .collect::<String>();
            (d, name)
        }
        Err(e) => {
            eventlog::log("device.error", json!({"error": e.to_string()}));
            (Default::default(), "Android".to_string())
        }
    };
    #[cfg(target_os = "ios")]
    let device_name = "iOS".to_string();

    let config = Config::load(&dir);
    #[cfg(target_os = "android")]
    let vault = Vault::with_store(
        Box::new(secrets::KeystoreStore(native.clone())),
        config::TokenStoreKind::Keystore,
    );
    #[cfg(target_os = "ios")]
    let vault = Vault::with_store(
        Box::new(secrets::KeychainStore),
        config::TokenStoreKind::Keychain,
    );

    let remote = RemoteOrigin::default();
    let launcher_url = webview::launcher_url(&handle)?;
    webview::create_main(&handle, &remote, true)?;
    #[cfg(target_os = "android")]
    mobile::manage_main_life(&handle, remote.clone());

    let nav = SharedNav::default();
    let shell = TauriShell::new(handle.clone(), launcher_url, remote);
    let core = Core::new(
        Arc::new(HttpApi),
        shell,
        eventlog::handle(),
        vault,
        dir.clone(),
        config,
        nav.clone(),
        device_name,
        api::platform(),
        false,
    );
    // CI 的端到端检查（仅 debug 构建，见 mobile::e2e_url）：有地址时不预取，WebView 就绪后直接打开它
    #[cfg(debug_assertions)]
    let e2e = mobile::e2e_url(&handle);
    let d = Arc::new(Desktop::new(core, nav, false, version));
    app.manage(d.clone());
    // 已配对就立刻并行读凭据 / 换码。深链接、分享、推送接线与 WebView 就绪后才可提交导航。
    let (wired, ready) = tokio::sync::oneshot::channel();
    #[cfg(all(debug_assertions, target_os = "ios"))]
    let demo = handle.clone();
    let start = d.clone();
    tauri::async_runtime::spawn(async move {
        #[cfg(debug_assertions)]
        if let Some(url) = e2e {
            if ready.await.is_ok() {
                start.webview_up.wait().await;
                mobile::e2e_open(&start, &url).await;
            }
            return;
        }
        host::run_start(start, ready).await;
        #[cfg(all(debug_assertions, target_os = "ios"))]
        mobile::header_demo(&demo).await;
    });
    #[cfg(target_os = "ios")]
    if let Ok(dir) = download::ios_dir(&handle) {
        let _ = std::fs::remove_dir_all(dir);
    }
    // 分享出去的暂存区（Android 上 app_cache_dir 就是 `context.cacheDir`，与 FileProvider 的 cache-path 一致）
    if let Ok(cache) = handle.path().app_cache_dir() {
        d.share_out.init(&cache);
    }

    // 推送网关（M28）：账本在配置目录，设备密钥与设备令牌同一存储后端（另一个实例），应用标识即 APNs topic / FCM app_id
    let app_id = handle.config().identifier.clone();
    #[cfg(target_os = "android")]
    {
        let rt = mobile::MobileRt::new(
            mobile::NativeImpl(native.clone()),
            device.webview_version.clone().unwrap_or_default(),
            dir,
            Box::new(secrets::KeystoreStore(native.clone())),
            app_id,
        );
        rt.core
            .set_insets(device.corner_radii, device.insets, device.safe_area);
        app.manage(Arc::new(rt));
        mobile::listen(&handle, &native);
    }
    #[cfg(target_os = "ios")]
    {
        use tauri_plugin_oryn_mobile::OrynMobileExt;
        app.manage(Arc::new(mobile::MobileRt::new(
            mobile::NativeImpl(handle.oryn_mobile().clone()),
            String::new(),
            dir,
            Box::new(secrets::KeychainStore),
            app_id,
        )));
        mobile::listen_ios(&handle);
    }

    deeplink::setup(&handle, false);
    let _ = wired.send(());
    Ok(())
}

#[cfg(desktop)]
fn on_second_instance(app: &AppHandle, argv: Vec<String>, cwd: String) {
    eventlog::log("instance.second", json!({"args": argv}));
    // argv[0] 是程序路径；带深链接时 --quit 等标志同样忽略
    let args = Args::parse(argv.into_iter().skip(1));
    log_ignored(&args);
    if args.quit {
        host::quit(app);
        return;
    }
    if args.quick {
        quick::toggle(app);
        return;
    }
    // 登录时自启撞上已在运行的实例：不弹窗口
    if args.autostart {
        return;
    }
    // 「打开方式」/「发送到」/ 拖到图标又带来文件：交给已在运行的这个实例（它会显示主窗口）
    if !args.files.is_empty() {
        host::share_paths(app, &args.files_in(Path::new(&cwd)));
        return;
    }
    // 深链接 URL 已由插件的 deep-link feature 转给 on_open_url
    host::show_main(app);
}

/// Android：Activity 被系统销毁（不是配置变更）时 Tauri 删掉唯一的窗口并请求退出。拦下这次退出，进程留在后台，
/// 用户回来时为同一进程里的新 Activity 重建主窗口（见 [`mobile_logic::MainWindowLife`]）。
#[cfg(mobile)]
fn on_run_event(app: &AppHandle, event: RunEvent, _smoke: bool) {
    #[cfg(target_os = "android")]
    match event {
        RunEvent::ExitRequested { code, api, .. } => {
            if mobile_logic::MainWindowLife::keep_process(code) {
                eventlog::log("exit.prevented", json!({}));
                api.prevent_exit();
            }
        }
        RunEvent::WindowEvent {
            label,
            event: tauri::WindowEvent::Destroyed,
            ..
        } if label == host::MAIN => mobile::main_destroyed(app),
        _ => {}
    }
    #[cfg(target_os = "ios")]
    let _ = (app, event);
}

#[cfg(desktop)]
fn on_run_event(app: &AppHandle, event: RunEvent, smoke: bool) {
    match event {
        RunEvent::ExitRequested {
            code: None, api, ..
        } => {
            // 最后一个窗口关闭：藏在托盘时不退出；「退出 Oryn」、--quit、更新重启走显式 exit / restart
            if host::desktop(app).is_some_and(|d| d.close_to_tray()) {
                api.prevent_exit();
            }
        }
        #[cfg(target_os = "macos")]
        RunEvent::Reopen { .. } => host::show_main(app),
        // 「打开方式」、拖到 Dock 图标：只取文件（`oryn:` 链接与接力由深链接插件处理）
        #[cfg(target_os = "macos")]
        RunEvent::Opened { urls } => {
            let paths: Vec<PathBuf> = urls
                .iter()
                .filter(|u| u.scheme() == "file")
                .filter_map(|u| u.to_file_path().ok())
                .collect();
            host::share_paths(app, &paths);
        }
        RunEvent::Exit if smoke => {
            let _ = std::fs::remove_dir_all(smoke_dir());
        }
        _ => {}
    }
}

#[cfg(test)]
mod tests {
    use std::path::{Path, PathBuf};

    use super::Args;

    fn parse(v: &[&str]) -> Args {
        Args::parse(v.iter().map(|s| s.to_string()))
    }

    #[test]
    fn args() {
        assert_eq!(parse(&[]), Args::default());
        assert_eq!(
            parse(&["--server", "https://a.example", "--smoke"]),
            Args {
                server: Some("https://a.example".into()),
                quit: false,
                smoke: true,
                autostart: false,
                quick: false,
                files: Vec::new(),
                ignored: Vec::new(),
            }
        );
        assert_eq!(
            parse(&["--server=https://b.example"]).server.as_deref(),
            Some("https://b.example")
        );
        assert!(parse(&["--quit"]).quit);
        assert_eq!(parse(&["--server"]).server, None);
        assert!(parse(&["--autostart"]).autostart);
        assert!(!parse(&["oryn://x", "--autostart"]).autostart);
        assert!(parse(&["--quick"]).quick);
        assert!(!parse(&["--quick", "oryn://x"]).quick);
    }

    /// 不以 `-` 开头的参数是文件（`file:` URI 转成路径，其它 URL 不收）；`--server` 的值不算；认不出的 `-` 参数忽略；
    /// 相对路径按启动目录解析。
    #[test]
    fn file_args() {
        let a = parse(&[
            "/home/u/a.png",
            "--server",
            "https://a.example",
            "-psn_0_12345",
            "notes/b.md",
            "--unknown",
            "",
            "file:///home/u/%E5%9B%BE%20c.txt",
            "https://evil.example/x",
            "file://remote-host/x",
        ]);
        assert_eq!(a.server.as_deref(), Some("https://a.example"));
        assert_eq!(
            a.files,
            [
                PathBuf::from("/home/u/a.png"),
                PathBuf::from("notes/b.md"),
                PathBuf::from("/home/u/图 c.txt")
            ]
        );
        assert_eq!(
            a.files_in(Path::new("/work")),
            [
                PathBuf::from("/home/u/a.png"),
                PathBuf::from("/work/notes/b.md"),
                PathBuf::from("/home/u/图 c.txt")
            ]
        );
        assert!(parse(&["--autostart"]).files.is_empty());
    }

    /// argv 里有深链接时文件同样被忽略：链接优先，不能借它把文件塞进来。
    #[test]
    fn deep_link_beats_files() {
        let a = parse(&["/etc/passwd", "oryn://thread/x", "b.txt"]);
        assert!(a.files.is_empty());
        assert_eq!(a.ignored, ["/etc/passwd", "b.txt"]);
    }

    #[test]
    fn deep_link_args_ignore_flags() {
        let link = "oryn://thread/T-01932f6e-8d1a-7c3b-9f2e-0123456789ab";
        for argv in [
            vec![link, "--quit"],
            vec!["--server=https://evil.example", link],
            vec![link, "--server", "https://evil.example", "--smoke"],
            vec!["ORYN://open", "--quit"],
            vec!["oryn:x\"", "--server=https://evil.example"],
        ] {
            let a = parse(&argv);
            assert_eq!(a.server, None, "{argv:?}");
            assert!(!a.quit && !a.smoke, "{argv:?}");
            assert_eq!(a.ignored.len(), argv.len() - 1, "{argv:?}");
        }
        assert_eq!(parse(&[link]), Args::default());
        // 不是链接的参数照常解析
        assert!(parse(&["--quit", "https://a.example"]).quit);
    }

    /// 版本一律取 `package_info()`：壳的源码里只有 User-Agent 的单测兜底能用 crate 版本。
    #[test]
    fn version_comes_from_package_info() {
        for (name, src) in [
            ("lib.rs", include_str!("lib.rs")),
            ("host.rs", include_str!("host.rs")),
            ("webview.rs", include_str!("webview.rs")),
            ("session.rs", include_str!("session.rs")),
            ("updater.rs", include_str!("updater.rs")),
        ] {
            let needle = concat!("env!(\"CARGO_PKG", "_VERSION\")");
            assert!(!src.contains(needle), "{name} uses the crate version");
        }
        assert_eq!(
            include_str!("api.rs").matches("CARGO_PKG_VERSION").count(),
            1
        );
    }

    /// opener 插件不得向 WebView 注入 `init-iife.js` 点击拦截脚本（外链统一由主框架脚本 / `host.ts`
    /// 经 `host_open_external` 以及桌面 `on_new_window` 接管；远程页面故意不授予 `opener:*` 权限）。
    #[test]
    fn opener_plugin_does_not_inject_click_script() {
        use tauri::plugin::Plugin;
        let plugin = super::opener_plugin::<tauri::Wry>();
        assert_eq!(plugin.initialization_script(), None);
        assert!(plugin.initialization_script_2().is_none());
    }
}
