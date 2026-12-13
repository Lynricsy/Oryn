//! `oryn://` 深链接解析与接线。

/// 解析深链接：`oryn://thread/<T-…>` → `/t/<id>`；`oryn://`、`oryn://open` → `/`；
/// `oryn://stats` → `/stats/usage`；`oryn://automations` → `/settings/automations`；
/// `oryn://go?path=<百分号编码的站内路径>` → 该路径（M52「在 App 中打开」，须是合法的站内路径）；其余 `None`。
/// scheme 与主机名不分大小写，忽略查询与片段与单个尾斜杠；除 `go` 外落点是封闭集合，不透传任意路径
/// （`oryn://stats/evil`、`oryn://statsx` 均为 `None`）。
pub fn parse(url: &str) -> Option<String> {
    let url = url.trim();
    let rest = url
        .get(..7)
        .filter(|p| p.eq_ignore_ascii_case("oryn://"))
        .map(|_| &url[7..])?;
    let rest = rest.split(['?', '#']).next().unwrap_or("");
    let rest = rest.strip_suffix('/').unwrap_or(rest);
    if rest.eq_ignore_ascii_case("go") {
        return parse_go(url);
    }
    if rest.is_empty() || rest.eq_ignore_ascii_case("open") {
        return Some("/".into());
    }
    if rest.eq_ignore_ascii_case("stats") {
        return Some("/stats/usage".into());
    }
    if rest.eq_ignore_ascii_case("automations") {
        return Some("/settings/automations".into());
    }
    let (host, id) = rest.split_once('/')?;
    if !host.eq_ignore_ascii_case("thread") || !valid_thread_id(id) {
        return None;
    }
    Some(format!("/t/{id}"))
}

/// `oryn://go?path=…`：只取第一个 `path`，解码后必须是合法的站内路径（[`crate::session::is_app_path`]）。
fn parse_go(url: &str) -> Option<String> {
    let u = url::Url::parse(url).ok()?;
    let path = u
        .query_pairs()
        .find(|(k, _)| k == "path")
        .map(|(_, v)| v.into_owned())?;
    crate::session::is_app_path(&path).then_some(path)
}

/// 配对二维码 / 链接：`oryn://pair?server=<encodeURIComponent(origin)>` → 服务器地址原文（只认 http / https，
/// 规范化与回环限制交给 [`crate::config::normalize_server_url`]）；其余 `None`。
pub fn parse_pair(url: &str) -> Option<String> {
    let u = url::Url::parse(url.trim()).ok()?;
    if !u.scheme().eq_ignore_ascii_case("oryn")
        || !u.host_str().is_some_and(|h| h.eq_ignore_ascii_case("pair"))
        || !matches!(u.path(), "" | "/")
    {
        return None;
    }
    let server = u
        .query_pairs()
        .find(|(k, _)| k == "server")
        .map(|(_, v)| v.trim().to_string())?;
    let scheme = server.split_once("://").map(|(s, _)| s)?;
    (scheme.eq_ignore_ascii_case("http") || scheme.eq_ignore_ascii_case("https")).then_some(server)
}

/// `^T-[0-9a-fA-F-]{36}$`（分享直达的落点也用它校验）。
pub fn valid_thread_id(id: &str) -> bool {
    id.strip_prefix("T-").is_some_and(|rest| {
        rest.len() == 36 && rest.bytes().all(|b| b.is_ascii_hexdigit() || b == b'-')
    })
}

pub use wiring::open_url;
pub use wiring::setup;

mod wiring {
    use serde_json::json;
    use tauri::AppHandle;
    use tauri_plugin_deep_link::DeepLinkExt;

    use crate::eventlog;
    use crate::host;

    /// 处理系统交来的一个链接：配对链接 → 预填连接页等用户确认（来源不可信，不直接连接）；站内链接 → 打开路径；
    /// http(s)（iOS 上 tao 把 Handoff 的 `webpageURL` 转成这里）→ 按接力校验；`file:`（macOS「打开方式」）
    /// 由 `RunEvent::Opened` 交给分享进来，这里不重复处理。
    pub fn open_url(app: &AppHandle, url: &str) {
        let scheme = url::Url::parse(url.trim())
            .map(|u| u.scheme().to_string())
            .unwrap_or_default();
        match scheme.as_str() {
            "file" => return,
            "http" | "https" => {
                crate::handoff::receive(app, url.trim());
                return;
            }
            _ => {}
        }
        if let Some(server) = super::parse_pair(url) {
            eventlog::log("pair.link", json!({"server": server, "source": "deeplink"}));
            host::propose_from_link(app, server);
            return;
        }
        let path = super::parse(url);
        eventlog::log(
            "deeplink",
            json!({"url": eventlog::redact_url(url), "path": path}),
        );
        if let Some(path) = path {
            host::open_path(app, &path);
        }
    }

    /// 先监听再读取冷启动快照；读快照期间有新事件则只处理事件，不再回放可能已过期的快照。
    pub fn setup(app: &AppHandle, register: bool) {
        let dl = app.deep_link();
        let handle_app = app.clone();
        // on_open_url 可在持有插件 current 锁时回调；get_current 期间只缓存，不在锁内做窗口操作。
        let startup = std::sync::Arc::new(std::sync::Mutex::new(Some(Vec::new())));
        let live = startup.clone();
        dl.on_open_url(move |event| {
            let urls = event.urls();
            if let Some(queue) = live.lock().unwrap_or_else(|e| e.into_inner()).as_mut() {
                queue.extend(urls);
                return;
            }
            for url in urls {
                open_url(&handle_app, url.as_str());
            }
        });
        let mut initial = dl.get_current().ok().flatten();
        loop {
            let urls = {
                let mut startup = startup.lock().unwrap_or_else(|e| e.into_inner());
                let queued = startup.take().unwrap_or_default();
                let urls = if queued.is_empty() {
                    initial.take().unwrap_or_default()
                } else {
                    initial = None;
                    queued
                };
                if urls.is_empty() {
                    break;
                }
                *startup = Some(Vec::new());
                urls
            };
            for url in urls {
                open_url(app, url.as_str());
            }
        }
        // Linux 的协议注册会启动 update-desktop-database / xdg-mime，不让它挡住主线程。
        #[cfg(any(windows, target_os = "linux"))]
        if register {
            let app = app.clone();
            tauri::async_runtime::spawn_blocking(move || {
                if let Err(e) = app.deep_link().register_all() {
                    eventlog::log("deeplink.register", json!({"error": e.to_string()}));
                }
            });
        }
        #[cfg(not(any(windows, target_os = "linux")))]
        let _ = register;
    }
}

#[cfg(test)]
mod tests {
    use super::{parse, parse_pair};

    #[test]
    fn pair_links() {
        assert_eq!(
            parse_pair("oryn://pair?server=https%3A%2F%2Foryn.example.com").as_deref(),
            Some("https://oryn.example.com")
        );
        assert_eq!(
            parse_pair("ORYN://Pair/?server=http%3A%2F%2Flocalhost%3A7600&x=1").as_deref(),
            Some("http://localhost:7600")
        );
        for bad in [
            "oryn://pair",
            "oryn://pair?server=",
            "oryn://pair?server=oryn.example.com",
            "oryn://pair?server=javascript%3Aalert(1)",
            "oryn://pair?server=file%3A%2F%2F%2Fetc%2Fpasswd",
            "oryn://pair/extra?server=https%3A%2F%2Fa.example",
            "oryn://thread/T-01932f6e-8d1a-7c3b-9f2e-0123456789ab",
            "https://pair?server=https%3A%2F%2Fa.example",
            "not a url",
        ] {
            assert_eq!(parse_pair(bad), None, "{bad}");
        }
        // 配对链接不是站内路径
        assert_eq!(parse("oryn://pair?server=https%3A%2F%2Fa.example"), None);
    }

    const ID: &str = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab";

    #[test]
    fn parse_table() {
        let want = format!("/t/{ID}");
        assert_eq!(parse(&format!("oryn://thread/{ID}")), Some(want.clone()));
        assert_eq!(parse(&format!("ORYN://thread/{ID}")), Some(want.clone()));
        assert_eq!(parse(&format!("Oryn://Thread/{ID}/")), Some(want.clone()));
        assert_eq!(
            parse(&format!("oryn://thread/{ID}?x=1#frag")),
            Some(want.clone())
        );
        assert_eq!(
            parse(&format!("oryn://thread/{}", ID.to_uppercase())),
            Some(format!("/t/{}", ID.to_uppercase()))
        );
        assert_eq!(parse("oryn://"), Some("/".into()));
        assert_eq!(parse("oryn://open"), Some("/".into()));
        assert_eq!(parse("oryn://open/"), Some("/".into()));
    }

    #[test]
    fn parse_system_hosts() {
        for url in [
            "oryn://stats",
            "ORYN://Stats/",
            "oryn://stats?x=1",
            "oryn://stats#f",
        ] {
            assert_eq!(parse(url).as_deref(), Some("/stats/usage"), "{url}");
        }
        for url in ["oryn://automations", "Oryn://AUTOMATIONS/?schedule=x"] {
            assert_eq!(
                parse(url).as_deref(),
                Some("/settings/automations"),
                "{url}"
            );
        }
        for bad in [
            "oryn://stats/evil",
            "oryn://statsx",
            "oryn://stats/usage",
            "oryn://automations/x",
            "oryn://automationsx",
            "oryn://settings/automations",
        ] {
            assert_eq!(parse(bad), None, "{bad}");
        }
    }

    #[test]
    fn parse_go() {
        let t = "/t/T-01932f6e-8d1a-7c3b-9f2e-0123456789ab";
        for (url, want) in [
            (
                "oryn://go?path=%2Ft%2FT-01932f6e-8d1a-7c3b-9f2e-0123456789ab",
                t,
            ),
            (
                "ORYN://Go/?path=%2Fstats%2Fusage%3Fr%3D7d",
                "/stats/usage?r=7d",
            ),
            (
                "oryn://go?x=1&path=/settings/automations#f",
                "/settings/automations",
            ),
            ("oryn://go?path=%2F", "/"),
            ("oryn://go?path=%2F%E4%B8%AD", "/中"),
        ] {
            assert_eq!(parse(url).as_deref(), Some(want), "{url}");
        }
        for bad in [
            "oryn://go",
            "oryn://go?path=",
            "oryn://go?path=t%2Fx",
            "oryn://go?path=%2F%2Fevil.example%2Fx",
            "oryn://go?path=https%3A%2F%2Fevil.example",
            "oryn://go?path=%2Fa%5Cb",
            "oryn://go?path=%2Fa%0Ab",
            "oryn://go/x?path=%2F",
            "oryn://gox?path=%2F",
        ] {
            assert_eq!(parse(bad), None, "{bad}");
        }
    }

    #[test]
    fn parse_rejects() {
        for bad in [
            "oryn://thread/T-123",
            "oryn://thread/../x",
            "oryn://thread/../../settings",
            "oryn://thread/",
            "oryn://settings",
            "oryn://thread/T-01932f6e-8d1a-7c3b-9f2e-0123456789zz",
            "oryn://thread/T-01932f6e-8d1a-7c3b-9f2e-0123456789ab/extra",
            "https://thread/T-01932f6e-8d1a-7c3b-9f2e-0123456789ab",
            "oryn:thread/T-01932f6e-8d1a-7c3b-9f2e-0123456789ab",
            "",
            "oryn:/",
        ] {
            assert_eq!(parse(bad), None, "{bad}");
        }
    }
}
