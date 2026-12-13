//! Handoff（M52 S5）：iOS 与 macOS 之间接力当前页面。
//!
//! 活动类型 [`ACTIVITY_TYPE`]，`webpageURL = <已配对服务器的 origin><站内路径>`，`title` 是页面标题，`userInfo` 为空。
//! 发送：页面 `host_activity_set` → [`activity`] 校验拼好 → iOS 交给 Swift 插件、macOS 交给 `handoff_mac`，其它平台不做。
//! 接收（两端相同）：`webpageURL` 的 origin 必须等于本机已配对的服务器、路径是合法的站内路径（[`accept`]），然后交给窗口；
//! 否则忽略并记事件日志 `handoff.rejected`。iOS 上 tao 把接力的 `webpageURL` 转成 `RunEvent::Opened`，由深链接插件交给
//! [`crate::deeplink::open_url`]；macOS 上 tao 的应用代理只认浏览器类型的活动，由 `handoff_mac` 接管。

use serde_json::json;
use tauri::AppHandle;
use url::Url;

use crate::session::is_app_path;
use crate::{eventlog, host};

/// 接力活动的类型（iOS `Info.ios.plist` 与 macOS `Info.macos.plist` 的 `NSUserActivityTypes` 里声明同一个）。
#[cfg_attr(not(any(target_os = "macos", target_os = "ios")), allow(dead_code))]
pub const ACTIVITY_TYPE: &str = "com.lynricsy.oryn.view";
/// 活动标题的上限（字符）。
const TITLE_MAX: usize = 200;

/// 要发布的一个活动。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Activity {
    pub url: String,
    pub title: String,
}

/// 服务器地址的 origin（只认 http(s)）。
fn origin(server: &str) -> Option<Url> {
    let u = Url::parse(server).ok()?;
    matches!(u.scheme(), "http" | "https").then_some(u)
}

/// 页面给的站内路径与标题 → 要发布的活动；没有配对或路径不是合法的站内路径时 `None`。标题去首尾空白并截断。
pub fn activity(server: Option<&str>, path: &str, title: &str) -> Option<Activity> {
    let server = origin(server?)?;
    if !is_app_path(path) {
        return None;
    }
    let url = format!("{}{path}", server.origin().ascii_serialization());
    Url::parse(&url).ok()?;
    Some(Activity {
        url,
        title: title.trim().chars().take(TITLE_MAX).collect(),
    })
}

/// 收到的 `webpageURL` → 要打开的站内路径（含查询串，不含片段）。拒绝的原因进事件日志：
/// `invalid_url`、`scheme`（非 http(s)）、`not_paired`、`origin`（不是已配对的服务器，或带用户信息）、`path`。
pub fn accept(url: &str, server: Option<&str>) -> Result<String, &'static str> {
    let u = Url::parse(url).map_err(|_| "invalid_url")?;
    if !matches!(u.scheme(), "http" | "https") {
        return Err("scheme");
    }
    let server = server.and_then(origin).ok_or("not_paired")?;
    if u.origin() != server.origin() || !u.username().is_empty() || u.password().is_some() {
        return Err("origin");
    }
    let mut path = u.path().to_string();
    if let Some(q) = u.query() {
        path.push('?');
        path.push_str(q);
    }
    if !is_app_path(&path) {
        return Err("path");
    }
    Ok(path)
}

/// 收到一次接力（iOS 经深链接插件，macOS 经 `handoff_mac`）：按已配对的服务器校验后打开。
pub fn receive(app: &AppHandle, url: &str) {
    let Some(d) = host::desktop(app) else { return };
    // 同步校验并入队：不排在网络请求的会话锁之后，旧接力不会晚于新通知才成为待开路径。
    let accepted = {
        let mut nav = d.nav();
        accept(url, nav.server.as_deref()).map(|path| {
            let delivery = nav.queue(&path);
            (path, delivery)
        })
    };
    match accepted {
        Ok((path, delivery)) => {
            eventlog::log("handoff.received", json!({"path": path}));
            host::deliver_path(app, &d, &path, delivery);
        }
        Err(reason) => eventlog::log(
            "handoff.rejected",
            json!({"reason": reason, "url": eventlog::redact_url(url)}),
        ),
    }
}

/// 这个平台能发 Handoff（其它平台 `host_activity_set` 什么也不做）。
pub const SUPPORTED: bool = cfg!(any(target_os = "macos", target_os = "ios"));

/// 发布（`Some`）或撤掉（`None`）当前活动。
#[cfg(target_os = "ios")]
pub async fn publish(app: &AppHandle, activity: Option<Activity>) -> Result<(), String> {
    use tauri_plugin_oryn_mobile::OrynMobileExt;
    let a = activity
        .as_ref()
        .map(|a| (a.url.as_str(), a.title.as_str()));
    app.oryn_mobile().set_activity(a).map_err(|e| e.to_string())
}

#[cfg(target_os = "macos")]
pub async fn publish(app: &AppHandle, activity: Option<Activity>) -> Result<(), String> {
    crate::handoff_mac::publish(app, activity)
}

#[cfg(not(any(target_os = "macos", target_os = "ios")))]
pub async fn publish(_app: &AppHandle, _activity: Option<Activity>) -> Result<(), String> {
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    const SERVER: &str = "https://oryn.example.com";
    const T: &str = "/t/T-01932f6e-8d1a-7c3b-9f2e-0123456789ab";

    #[test]
    fn builds_activity_from_paired_server() {
        assert_eq!(
            activity(Some(SERVER), T, "  标题  "),
            Some(Activity {
                url: format!("{SERVER}{T}"),
                title: "标题".into()
            })
        );
        // 带端口与查询串
        let a = activity(Some("http://127.0.0.1:7600"), "/stats/usage?r=7d", "x").unwrap();
        assert_eq!(a.url, "http://127.0.0.1:7600/stats/usage?r=7d");
        assert_eq!(
            activity(Some(SERVER), "/", &"长".repeat(500))
                .unwrap()
                .title
                .chars()
                .count(),
            TITLE_MAX
        );
        for (server, path) in [
            (None, T),
            (Some(SERVER), "t/x"),
            (Some(SERVER), "//evil.example/x"),
            (Some(SERVER), "/a\\b"),
            (Some(SERVER), "/a\nb"),
            (Some("oryn://x"), T),
            (Some("not a url"), T),
        ] {
            assert_eq!(activity(server, path, "t"), None, "{server:?} {path}");
        }
    }

    #[test]
    fn accepts_only_paired_origin_and_app_paths() {
        assert_eq!(accept(&format!("{SERVER}{T}"), Some(SERVER)), Ok(T.into()));
        assert_eq!(
            accept("https://ORYN.example.com:443/t/x?a=1#frag", Some(SERVER)),
            Ok("/t/x?a=1".into())
        );
        assert_eq!(accept(SERVER, Some(SERVER)), Ok("/".into()));
        for (url, server, reason) in [
            ("not a url", Some(SERVER), "invalid_url"),
            ("oryn://thread/x", Some(SERVER), "scheme"),
            ("file:///etc/passwd", Some(SERVER), "scheme"),
            ("javascript:alert(1)", Some(SERVER), "scheme"),
            ("https://oryn.example.com/t/x", None, "not_paired"),
            ("https://evil.example/t/x", Some(SERVER), "origin"),
            ("http://oryn.example.com/t/x", Some(SERVER), "origin"),
            ("https://oryn.example.com:8443/t/x", Some(SERVER), "origin"),
            ("https://u:p@oryn.example.com/t/x", Some(SERVER), "origin"),
            (
                "https://oryn.example.com//evil.example",
                Some(SERVER),
                "path",
            ),
        ] {
            assert_eq!(accept(url, server), Err(reason), "{url}");
        }
    }

    /// 发出去的活动再接回来得到同一条路径。
    #[test]
    fn round_trip() {
        let a = activity(Some(SERVER), "/t/x?view=files", "t").unwrap();
        assert_eq!(accept(&a.url, Some(SERVER)), Ok("/t/x?view=files".into()));
    }
}
