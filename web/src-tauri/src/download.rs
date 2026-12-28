//! 下载处理：文件名净化与去重；开始、进度、完成、失败推给发起的页面。
//! 桌面落到系统下载目录，完成与失败另发系统通知；iOS 没有这样的目录，先落到 `<app_cache_dir>/downloads/`，
//! 下完弹系统分享面板由用户选去处，面板关掉就删。

use std::path::{Path, PathBuf};

/// 文件名（含去重编号）的 UTF-8 字节上限：常见文件系统单个路径分量上限是 255 字节，
/// 再给引擎写下载时追加的临时后缀（`.crdownload`、`.part` 等）留 15 字节。
/// UTF-16 计数的 Windows 上，同一名字的码元数不会多于 UTF-8 字节数，这个上限同样够用。
const NAME_MAX_BYTES: usize = 240;
/// 扩展名不超过这个字节数时截断只截主干、保留扩展名。
const EXT_KEEP_MAX: usize = 32;

/// `s` 在 `max` 字节以内的最长前缀（落在字符边界上）。
fn prefix_within(s: &str, max: usize) -> &str {
    if s.len() <= max {
        return s;
    }
    let mut end = max;
    while !s.is_char_boundary(end) {
        end -= 1;
    }
    &s[..end]
}

/// 拼出 `主干 + 编号 + 扩展名`，整体不超过 [`NAME_MAX_BYTES`]：先截主干；扩展名过长时连同扩展名一起截。
/// 结尾的点和空格（Windows 不允许）一并去掉。
fn fit(stem: &str, suffix: &str, ext: &str) -> String {
    let budget = NAME_MAX_BYTES - suffix.len();
    let name = if stem.len() + ext.len() <= budget {
        format!("{stem}{suffix}{ext}")
    } else if ext.len() <= EXT_KEEP_MAX {
        format!("{}{suffix}{ext}", prefix_within(stem, budget - ext.len()))
    } else {
        let whole = format!("{stem}{ext}");
        format!("{}{suffix}", prefix_within(&whole, budget))
    };
    name.trim_end_matches(['.', ' ']).to_string()
}

/// 净化建议文件名：只取最后一段（去掉 `/` `\` 之前的部分）、去掉控制字符与 Windows 保留字符、
/// 去掉前导点与首尾空白（以及 Windows 不允许的结尾点）；空名用 `download`。
pub fn sanitize(name: &str) -> String {
    let last = name.rsplit(['/', '\\']).next().unwrap_or("");
    let cleaned: String = last
        .chars()
        .filter(|c| !c.is_control() && !matches!(c, '<' | '>' | ':' | '"' | '|' | '?' | '*'))
        .collect();
    let trimmed = cleaned
        .trim()
        .trim_start_matches('.')
        .trim_end_matches(['.', ' '])
        .trim();
    let (stem, ext) = split_ext(trimmed);
    let limited = fit(stem, "", ext);
    if limited.is_empty() {
        "download".into()
    } else {
        limited
    }
}

/// 在 `dir` 下为 `name` 找一个不重名的路径：`a.txt` → `a (1).txt` → `a (2).txt` …
/// 每个候选都按字节预算收紧主干，给编号留出位置（不能指望 `exists` 对超长名字报错）。
pub fn unique_path(dir: &Path, name: &str, exists: impl Fn(&Path) -> bool) -> PathBuf {
    let (stem, ext) = split_ext(name);
    let first = dir.join(fit(stem, "", ext));
    if !exists(&first) {
        return first;
    }
    for i in 1..10_000 {
        let candidate = dir.join(fit(stem, &format!(" ({i})"), ext));
        if !exists(&candidate) {
            return candidate;
        }
    }
    dir.join(fit(stem, &format!(" ({})", std::process::id()), ext))
}

/// `a.tar.gz` 视为 `a` + `.tar.gz`（常见双扩展名），其余按最后一个点。
fn split_ext(name: &str) -> (&str, &str) {
    for double in [".tar.gz", ".tar.xz", ".tar.bz2", ".tar.zst"] {
        if name.len() > double.len() && name.to_ascii_lowercase().ends_with(double) {
            let at = name.len() - double.len();
            return (&name[..at], &name[at..]);
        }
    }
    match name.rfind('.') {
        Some(at) if at > 0 => (&name[..at], &name[at..]),
        _ => (name, ""),
    }
}

/// 建议文件名：引擎给出的目标路径的文件名，否则取 URL 最后一段。
pub fn suggested_name(destination: &Path, url: &url::Url) -> String {
    destination
        .file_name()
        .map(|n| n.to_string_lossy().into_owned())
        .filter(|n| !n.is_empty())
        .or_else(|| {
            url.path_segments()
                .and_then(|mut s| s.next_back().map(str::to_string))
                .filter(|n| !n.is_empty())
        })
        .unwrap_or_default()
}

/// 一次进行中的下载。
struct Item {
    id: u64,
    url: url::Url,
    path: PathBuf,
    received: u64,
    /// 总字节数；`Some(0)` = 服务器没给，`None` = 引擎不告诉我们（macOS、iOS），由页面自己去问。
    total: Option<u64>,
}

/// 进行中的下载。引擎的结束事件只保证带着与开始时相同的 URL：macOS 不给路径，失败时各平台都不给，
/// 所以落盘位置在开始时记下，结束时取回。
#[derive(Default)]
struct InFlight {
    seq: u64,
    items: Vec<Item>,
    /// 定时推送进度的线程在跑。
    ticking: bool,
    /// 拒掉的重复下载，等引擎各报一次失败（见 [`InFlight::refuse_repeat`]）。
    #[cfg(any(target_os = "ios", test))]
    refused: Vec<url::Url>,
}

impl InFlight {
    /// 登记一次下载，返回它的编号。已登记过同一地址、同一落盘位置时是引擎在重试，返回 `None`：
    /// WebView2 断线后会从头再下几次，每次都报开始，却不报上一次结束。
    fn start(&mut self, url: url::Url, path: PathBuf) -> Option<u64> {
        if self.items.iter().any(|i| i.url == url && i.path == path) {
            return None;
        }
        self.seq += 1;
        self.items.push(Item {
            id: self.seq,
            url,
            path,
            received: 0,
            total: (!cfg!(target_vendor = "apple")).then_some(0),
        });
        Some(self.seq)
    }

    /// 同一 URL 有几份在下时先按路径认，认不出取最早的；没登记过返回 `None`。
    fn position(&self, url: &url::Url, path: Option<&Path>) -> Option<usize> {
        self.items
            .iter()
            .position(|item| item.url == *url && path == Some(item.path.as_path()))
            .or_else(|| self.items.iter().position(|item| item.url == *url))
    }

    /// 取出结束的那一次。
    fn finish(&mut self, url: &url::Url, path: Option<&Path>) -> Option<(u64, PathBuf)> {
        let item = self.items.remove(self.position(url, path)?);
        Some((item.id, item.path))
    }

    /// iOS：同一地址正在下时不再开第二份，返回是否该拒绝。结束事件只带地址，两份同时在下就分不清哪份好了，
    /// 会把没写完的那份交给用户再删掉。
    #[cfg(any(target_os = "ios", test))]
    fn refuse_repeat(&mut self, url: &url::Url) -> bool {
        let repeat = self.items.iter().any(|item| item.url == *url);
        if repeat {
            self.refused.push(url.clone());
        }
        repeat
    }

    /// 这次失败是不是拒绝重复下载引起的：WebKit 对没给落盘位置的下载也报一次失败（已取消），不能算到正在下的那份头上。
    #[cfg(any(target_os = "ios", test))]
    fn take_refused(&mut self, url: &url::Url) -> bool {
        let at = self.refused.iter().position(|refused| refused == url);
        at.map(|at| self.refused.swap_remove(at)).is_some()
    }

    /// 引擎报来的进度；已结束的编号不理。
    #[cfg_attr(target_vendor = "apple", allow(dead_code))]
    fn record(&mut self, id: u64, received: u64, total: u64) {
        if let Some(item) = self.items.iter_mut().find(|item| item.id == id) {
            item.received = received;
            item.total = Some(total);
        }
    }
}

#[cfg(target_os = "ios")]
pub use wiring::ios_dir;
#[cfg(target_os = "macos")]
pub use wiring::waits_for_safe_browsing;
pub use wiring::Downloads;

mod wiring {
    use std::path::{Path, PathBuf};
    use std::sync::{Arc, Mutex, MutexGuard, PoisonError};
    use std::time::Duration;

    use serde_json::json;
    use tauri::webview::DownloadEvent;
    #[cfg(desktop)]
    use tauri::{webview::PlatformWebview, WebviewWindow};
    use tauri::{AppHandle, Manager, Webview};
    #[cfg(target_os = "macos")]
    use {
        objc2::{msg_send, rc::Retained, runtime::AnyObject},
        tokio::sync::oneshot,
    };

    use crate::{eventlog, host, webview::event_script};
    #[cfg(desktop)]
    use crate::{i18n, notify};

    /// iOS 上放下载文件的目录（应用缓存目录里）；App 启动时清掉上次留下的。
    #[cfg(target_os = "ios")]
    pub fn ios_dir(app: &AppHandle) -> tauri::Result<PathBuf> {
        Ok(app.path().app_cache_dir()?.join("downloads"))
    }

    /// iOS 下完之后：弹系统分享面板（存到「文件」、存进相册、发给别的 App），用户选完或关掉再告诉页面，并删掉缓存里的文件。
    #[cfg(target_os = "ios")]
    async fn hand_over(
        app: AppHandle,
        webview: Webview,
        id: u64,
        name: String,
        url: url::Url,
        path: PathBuf,
    ) {
        use tauri_plugin_oryn_mobile::{ShareSheetArgs, ShareSheetFile};
        // 几份接连下完时一份一份来：上一个面板还在弹出时再弹，系统会直接丢掉后一个
        static SHEET: tauri::async_runtime::Mutex<()> = tauri::async_runtime::Mutex::const_new(());
        let _turn = SHEET.lock().await;
        report(&webview, id, "ready", &name, &url);
        let args = ShareSheetArgs {
            files: vec![ShareSheetFile {
                path: path.to_string_lossy().into_owned(),
                name: name.clone(),
                mime: "application/octet-stream".into(),
            }],
            ..Default::default()
        };
        let result = host::share_native(&app, args).await;
        eventlog::log("download.share", json!({"name": name, "result": result}));
        let state = match result {
            Some("shared") => "done",
            Some(_) => "dismissed",
            None => "failed",
        };
        report(&webview, id, state, &name, &url);
        let _ = std::fs::remove_file(&path);
    }

    /// 把下载状态推给发起下载的页面。`blob:` / `data:` 的内容已在页面里、一瞬间就存好，只报失败，
    /// 也不带地址（`data:` 地址就是整份内容）。
    fn report(webview: &Webview, id: u64, state: &str, name: &str, url: &url::Url) {
        let remote = matches!(url.scheme(), "http" | "https");
        if !remote && state != "failed" {
            return;
        }
        let _ = webview.eval(event_script(&json!({
            "type": "download",
            "id": id,
            "state": state,
            "name": name,
            "url": remote.then(|| url.as_str()),
        })));
    }

    /// 推送进度的间隔。按固定间隔而不是收到数据才推：网络卡住时页面算出的速度才会降到 0。
    const TICK: Duration = Duration::from_millis(500);

    /// 一个窗口的下载：[`Downloads::handler`] 交给窗口的 builder，建好后再 [`Downloads::watch`]。
    #[derive(Clone, Default)]
    pub struct Downloads(Arc<Mutex<super::InFlight>>);

    #[cfg(target_os = "macos")]
    fn preferences(wv: &PlatformWebview) -> Retained<AnyObject> {
        // SAFETY: 只在 with_webview 的主线程回调里调用，给的是仍存活的 WKWebView；两个属性都不会是空
        unsafe {
            let webview = &*wv.inner().cast::<AnyObject>();
            let config: Retained<AnyObject> = msg_send![webview, configuration];
            msg_send![&*config, preferences]
        }
    }

    /// 这个窗口的下载还会不会等系统的 Safe Browsing 服务（见 macOS 的 `hook`）；冒烟启动据此判失败，防止那一行被误删。
    #[cfg(target_os = "macos")]
    pub async fn waits_for_safe_browsing(window: &WebviewWindow) -> bool {
        let (reply, answer) = oneshot::channel();
        let _ = window.with_webview(move |wv| {
            let prefs = preferences(&wv);
            // SAFETY: 同 `preferences`
            let on: bool = unsafe { msg_send![&*prefs, isFraudulentWebsiteWarningEnabled] };
            let _ = reply.send(on);
        });
        answer.await.unwrap_or(true)
    }

    impl Downloads {
        fn lock(&self) -> MutexGuard<'_, super::InFlight> {
            self.0.lock().unwrap_or_else(PoisonError::into_inner)
        }

        /// 听引擎的已收字节（wry 的下载回调不给）；macOS 看文件大小、不用听，但要在这里关掉下载前的系统检查。
        /// iOS 同样看文件大小，那项检查由插件关（OrynMobilePlugin.swift）。
        #[cfg(desktop)]
        pub fn watch(&self, window: &WebviewWindow) {
            let downloads = self.clone();
            let _ = window.with_webview(move |wv| downloads.hook(wv));
        }

        #[cfg(target_os = "linux")]
        fn hook(self, wv: PlatformWebview) {
            use std::cell::Cell;
            use webkit2gtk::{
                DownloadExt, URIRequestExt, URIResponseExt, WebContextExt, WebViewExt,
            };

            let Some(context) = wv.inner().context() else {
                return;
            };
            context.connect_download_started(move |_, download| {
                let downloads = self.clone();
                // 每收到一块数据都会回调，编号只认一次
                let id = Cell::new(None);
                download.connect_received_data(move |download, _| {
                    let mut in_flight = downloads.lock();
                    if id.get().is_none() {
                        id.set(
                            download
                                .request()
                                .and_then(|r| r.uri())
                                .and_then(|uri| url::Url::parse(&uri).ok())
                                .and_then(|url| {
                                    let path = download.destination().map(PathBuf::from);
                                    in_flight.position(&url, path.as_deref())
                                })
                                .map(|at| in_flight.items[at].id),
                        );
                    }
                    if let Some(id) = id.get() {
                        let total = download.response().map_or(0, |r| r.content_length());
                        in_flight.record(id, download.received_data_length(), total);
                    }
                });
            });
        }

        #[cfg(target_os = "windows")]
        fn hook(self, wv: PlatformWebview) {
            use std::cell::{Cell, RefCell};
            use webview2_com::Microsoft::Web::WebView2::Win32::{
                ICoreWebView2DownloadOperation, ICoreWebView2_4,
            };
            use webview2_com::{
                take_pwstr, BytesReceivedChangedEventHandler, DownloadStartingEventHandler,
            };
            use windows::core::{Interface, PWSTR};

            // SAFETY（下面两个 unsafe 块）：都在主线程的回调里，用的是引擎刚交来、仍存活的 COM 对象
            let find = |downloads: &Downloads, op: &ICoreWebView2DownloadOperation| unsafe {
                let (mut uri, mut path) = (PWSTR::null(), PWSTR::null());
                op.Uri(&mut uri).ok()?;
                op.ResultFilePath(&mut path).ok()?;
                let url = url::Url::parse(&take_pwstr(uri)).ok()?;
                let path = PathBuf::from(take_pwstr(path));
                let in_flight = downloads.lock();
                in_flight
                    .position(&url, Some(&path))
                    .map(|at| in_flight.items[at].id)
            };
            let listen = || unsafe {
                let core: ICoreWebView2_4 = wv.controller().CoreWebView2()?.cast()?;
                let mut token = Default::default();
                // 断线重试时引擎每次换一个新的下载对象；上一个对象这时被释放的话，新对象的进度与结束事件（wry 的也是）
                // 就都收不到了（Windows 实测）。所以都留着引用，到下一次全新的下载开始、且没有别的在进行时再一起放掉
                let held = RefCell::new(Vec::new());
                let last_seq = Cell::new(0);
                core.add_DownloadStarting(
                    &DownloadStartingEventHandler::create(Box::new(move |_, args| {
                        let Some(args) = args else { return Ok(()) };
                        let downloads = self.clone();
                        let id = Cell::new(None);
                        let op = args.DownloadOperation()?;
                        // wry 的回调在前，这一次已登记：编号没涨就是重试，只有一个在进行就是它自己
                        let (seq, count) = {
                            let in_flight = downloads.lock();
                            (in_flight.seq, in_flight.items.len())
                        };
                        if last_seq.replace(seq) != seq && count <= 1 {
                            held.borrow_mut().clear();
                        }
                        held.borrow_mut().push(op.clone());
                        op.add_BytesReceivedChanged(
                            &BytesReceivedChangedEventHandler::create(Box::new(move |op, _| {
                                let Some(op) = op else { return Ok(()) };
                                if id.get().is_none() {
                                    id.set(find(&downloads, &op));
                                }
                                if let Some(id) = id.get() {
                                    let (mut received, mut total) = (0, 0);
                                    op.BytesReceived(&mut received)?;
                                    op.TotalBytesToReceive(&mut total)?;
                                    // 总大小未知时是负数
                                    downloads.lock().record(
                                        id,
                                        u64::try_from(received).unwrap_or(0),
                                        u64::try_from(total).unwrap_or(0),
                                    );
                                }
                                Ok(())
                            })),
                            &mut Default::default(),
                        )
                    })),
                    &mut token,
                )
            };
            if let Err(e) = listen() {
                eventlog::log("download.watch", json!({"error": e.to_string()}));
            }
        }

        /// wry 自己占着 WKDownload 的委托，拿不到它的进度；WebKit 直接写到落盘位置，
        /// 推送时看文件长到多大（见 [`Downloads::tick`]）。
        ///
        /// 这里只关掉系统的「欺诈网站警告」：开着时 WebKit 每次下载都先等系统的 Safe Browsing 服务答复，而且没有超时
        /// （WebKit 314651@main 起）；那个服务卡住几分钟，点了下载就几分钟没动静。
        /// 代价：portal 里的应用自己再嵌的外站（服务器的 CSP frame-src 管不到）也没有这项警告。
        #[cfg(target_os = "macos")]
        fn hook(self, wv: PlatformWebview) {
            let prefs = preferences(&wv);
            // SAFETY: with_webview 在主线程回调；WKPreferences 的公开属性（macOS 10.15 起），偏好对象与 WebView 共用
            let _: () = unsafe { msg_send![&*prefs, setFraudulentWebsiteWarningEnabled: false] };
        }

        /// 有下载在进行时每 [`TICK`] 推一次进度，都结束后线程退出。
        fn tick(&self, webview: Webview) {
            if std::mem::replace(&mut self.lock().ticking, true) {
                return;
            }
            let downloads = self.clone();
            std::thread::spawn(move || loop {
                std::thread::sleep(TICK);
                let mut in_flight = downloads.lock();
                if in_flight.items.is_empty() {
                    in_flight.ticking = false;
                    return;
                }
                let events: Vec<_> = in_flight
                    .items
                    .iter_mut()
                    .map(|item| {
                        #[cfg(target_vendor = "apple")]
                        if let Ok(meta) = std::fs::metadata(&item.path) {
                            item.received = meta.len();
                        }
                        json!({
                            "type": "download",
                            "id": item.id,
                            "state": "progress",
                            "received": item.received,
                            "total": item.total,
                        })
                    })
                    .collect();
                drop(in_flight);
                for event in events {
                    let _ = webview.eval(event_script(&event));
                }
            });
        }

        /// `WebviewWindowBuilder::on_download` 的回调。
        pub fn handler(
            &self,
            app: AppHandle,
        ) -> impl Fn(Webview, DownloadEvent<'_>) -> bool + Send + Sync + 'static {
            let downloads = self.clone();
            move |webview, event| {
                match event {
                    DownloadEvent::Requested { url, destination } => {
                        #[cfg(target_os = "ios")]
                        if downloads.lock().refuse_repeat(&url) {
                            return false;
                        }
                        let name = super::sanitize(&super::suggested_name(destination, &url));
                        #[cfg(target_os = "ios")]
                        let dir = ios_dir(&app).inspect(|dir| {
                            let _ = std::fs::create_dir_all(dir);
                        });
                        #[cfg(desktop)]
                        let dir = app.path().download_dir();
                        if let Ok(dir) = dir {
                            *destination = super::unique_path(&dir, &name, |p| p.exists());
                        }
                        let name = super::suggested_name(destination, &url);
                        let id = downloads.lock().start(url.clone(), destination.clone());
                        if let Some(id) = id {
                            report(&webview, id, "started", &name, &url);
                            downloads.tick(webview);
                        }
                    }
                    DownloadEvent::Finished { url, path, success } => {
                        #[cfg(target_os = "ios")]
                        if !success && downloads.lock().take_refused(&url) {
                            return true;
                        }
                        let started = downloads.lock().finish(&url, path.as_deref());
                        // 没登记过有两种：Linux 上所有窗口共用一个下载上下文，别的窗口的下载也会通知到这里，不重复报；
                        // 或者在引擎决定落盘位置之前就失败了，用 0 号报（Linux 上各窗口都会收到，只由主窗口报）
                        if started.is_none()
                            && (success
                                || (cfg!(target_os = "linux") && webview.label() != host::MAIN))
                        {
                            return true;
                        }
                        let (id, saved) = started.map_or((0, None), |(id, p)| (id, Some(p)));
                        let path: Option<PathBuf> = path.or(saved);
                        let name =
                            super::suggested_name(path.as_deref().unwrap_or(Path::new("")), &url);
                        eventlog::log(
                            "download",
                            json!({
                                "name": name,
                                "path": path.as_ref().map(|p| p.display().to_string()),
                                "ok": success,
                            }),
                        );
                        #[cfg(target_os = "ios")]
                        match path {
                            Some(path) if success => {
                                tauri::async_runtime::spawn(hand_over(
                                    app.clone(),
                                    webview,
                                    id,
                                    name,
                                    url,
                                    path,
                                ));
                                return true;
                            }
                            // 没下完的残件
                            Some(path) => {
                                let _ = std::fs::remove_file(path);
                            }
                            None => {}
                        }
                        report(
                            &webview,
                            id,
                            if success { "done" } else { "failed" },
                            &name,
                            &url,
                        );
                        #[cfg(desktop)]
                        if let Some(d) = host::desktop(&app) {
                            let (title, body) = if success {
                                let body = path.map(|p| p.display().to_string());
                                (i18n::downloaded(d.lang(), &name), body.unwrap_or_default())
                            } else {
                                (i18n::download_failed(d.lang(), &name), String::new())
                            };
                            notify::show_plain(&app, &d.notifier, &title, &body);
                        }
                    }
                    _ => {}
                }
                true
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::collections::HashSet;

    #[test]
    fn sanitize_names() {
        let cases = [
            ("report.pdf", "report.pdf"),
            ("../../etc/passwd", "passwd"),
            ("..\\..\\Windows\\system.ini", "system.ini"),
            (".bashrc", "bashrc"),
            ("...", "download"),
            ("..", "download"),
            ("", "download"),
            ("   ", "download"),
            ("a<b>c:d\"e|f?g*h.txt", "abcdefgh.txt"),
            ("bad\u{0}name\n.txt", "badname.txt"),
            ("trailing. . ", "trailing"),
            ("dir/", "download"),
        ];
        for (input, want) in cases {
            assert_eq!(sanitize(input), want, "{input:?}");
        }
        assert_eq!(sanitize(&"a".repeat(500)).len(), NAME_MAX_BYTES);
    }

    #[test]
    fn long_multibyte_names_fit_in_bytes() {
        // 83 个「长」+ .txt = 253 字节：Linux 上合法，但再加 ` (1)` 就超 255
        let name = format!("{}.txt", "长".repeat(83));
        let s = sanitize(&name);
        assert!(s.len() <= NAME_MAX_BYTES, "{}", s.len());
        assert!(s.ends_with(".txt"));
        assert!(s.starts_with("长长"));
        // 4 字节字符在边界上不被切开
        let emoji = sanitize(&format!("{}.tar.gz", "😀".repeat(70)));
        assert!(emoji.len() <= NAME_MAX_BYTES);
        assert!(emoji.ends_with(".tar.gz"));
        // 扩展名本身过长：整体截断
        let long_ext = sanitize(&format!("a.{}", "b".repeat(300)));
        assert_eq!(long_ext.len(), NAME_MAX_BYTES);

        // 去重编号的每个候选（含 pid 兜底）都不超过预算，且保留扩展名
        let dir = Path::new("/dl");
        for name in [s.as_str(), emoji.as_str(), long_ext.as_str()] {
            let seen = std::cell::RefCell::new(Vec::new());
            let p = unique_path(dir, name, |p| {
                seen.borrow_mut().push(p.to_path_buf());
                true
            });
            seen.borrow_mut().push(p);
            let seen = seen.into_inner();
            assert_eq!(seen.len(), 10_001);
            for c in &seen {
                let file = c.file_name().unwrap().to_str().unwrap();
                assert!(file.len() <= NAME_MAX_BYTES, "{file} = {}", file.len());
                assert_eq!(c.parent(), Some(dir));
            }
            let second = seen[1].file_name().unwrap().to_str().unwrap();
            assert!(second.contains(" (1)"), "{second}");
        }
        let second = unique_path(dir, &s, |p| p == dir.join(&s));
        let second = second.file_name().unwrap().to_str().unwrap();
        assert!(second.ends_with(" (1).txt"), "{second}");
    }

    #[test]
    fn unique_paths() {
        let dir = Path::new("/dl");
        let taken: HashSet<PathBuf> = ["/dl/a.txt", "/dl/a (1).txt", "/dl/b", "/dl/x.tar.gz"]
            .into_iter()
            .map(PathBuf::from)
            .collect();
        let exists = |p: &Path| taken.contains(p);
        assert_eq!(
            unique_path(dir, "new.txt", exists),
            PathBuf::from("/dl/new.txt")
        );
        assert_eq!(
            unique_path(dir, "a.txt", exists),
            PathBuf::from("/dl/a (2).txt")
        );
        assert_eq!(unique_path(dir, "b", exists), PathBuf::from("/dl/b (1)"));
        assert_eq!(
            unique_path(dir, "x.tar.gz", exists),
            PathBuf::from("/dl/x (1).tar.gz")
        );
    }

    #[test]
    fn traversal_input_stays_in_dir() {
        let dir = Path::new("/dl");
        for evil in ["../../x", "/etc/passwd", "..", "C:\\x\\..\\y"] {
            let p = unique_path(dir, &sanitize(evil), |_| false);
            assert_eq!(p.parent(), Some(dir), "{evil}");
        }
    }

    #[test]
    fn in_flight_pairs_finish_with_start() {
        let url = url::Url::parse("https://a.example/files/1/content").unwrap();
        let other = url::Url::parse("https://a.example/files/2/content").unwrap();
        let path = |n: &str| Path::new("/dl").join(n);
        let mut f = InFlight::default();
        let a = f.start(url.clone(), path("a.zip")).unwrap();
        let b = f.start(url.clone(), path("a (1).zip")).unwrap();
        let c = f.start(url.clone(), path("a (2).zip")).unwrap();
        // 引擎断线重试：还是原来那次，不多出一条
        assert_eq!(f.start(url.clone(), path("a.zip")), None);
        // 后开始的先下完：按路径认出来
        assert_eq!(
            f.finish(&url, Some(&path("a (1).zip"))),
            Some((b, path("a (1).zip")))
        );
        // 不给路径（macOS、失败）：取最早的，并补回落盘位置
        assert_eq!(f.finish(&url, None), Some((a, path("a.zip"))));
        assert_eq!(f.finish(&other, None), None);
        assert_eq!(f.finish(&url, None), Some((c, path("a (2).zip"))));
        assert_eq!(f.finish(&url, None), None);
    }

    #[test]
    fn repeat_of_running_download_is_refused_once() {
        let url = url::Url::parse("https://a.example/files/1/content").unwrap();
        let other = url::Url::parse("https://a.example/files/2/content").unwrap();
        let mut f = InFlight::default();
        assert!(!f.refuse_repeat(&url));
        let a = f.start(url.clone(), "/dl/a.zip".into()).unwrap();
        assert!(!f.refuse_repeat(&other));
        assert!(f.refuse_repeat(&url));
        // 拒绝引起的那次失败只吃掉一次，之后的失败是正在下的那份自己的
        assert!(!f.take_refused(&other));
        assert!(f.take_refused(&url));
        assert!(!f.take_refused(&url));
        assert_eq!(f.finish(&url, None), Some((a, "/dl/a.zip".into())));
        // 下完了可以再下
        assert!(!f.refuse_repeat(&url));
    }

    #[test]
    fn suggested_from_url() {
        let url = url::Url::parse("https://a.example/f/abc/report.pdf?x=1").unwrap();
        assert_eq!(suggested_name(Path::new(""), &url), "report.pdf");
        assert_eq!(
            suggested_name(Path::new("/tmp/given.bin"), &url),
            "given.bin"
        );
    }
}
