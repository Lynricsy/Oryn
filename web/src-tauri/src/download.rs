//! 下载处理：落到系统下载目录、文件名净化与去重；开始、完成、失败推给发起的页面，完成与失败另发系统通知。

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

/// 进行中的下载。引擎的结束事件只保证带着与开始时相同的 URL：macOS 不给路径，失败时各平台都不给，
/// 所以落盘位置在开始时记下，结束时取回。
#[derive(Default)]
struct InFlight {
    seq: u64,
    items: Vec<(u64, url::Url, PathBuf)>,
}

impl InFlight {
    /// 登记一次下载，返回它的编号。
    fn start(&mut self, url: url::Url, path: PathBuf) -> u64 {
        self.seq += 1;
        self.items.push((self.seq, url, path));
        self.seq
    }

    /// 取出结束的那一次：同一 URL 有几份在下时先按路径认，认不出取最早的；没登记过返回 `None`。
    fn finish(&mut self, url: &url::Url, path: Option<&Path>) -> Option<(u64, PathBuf)> {
        let same_url = |item: &(u64, url::Url, PathBuf)| item.1 == *url;
        let at = self
            .items
            .iter()
            .position(|item| same_url(item) && path == Some(item.2.as_path()))
            .or_else(|| self.items.iter().position(same_url))?;
        let (id, _, path) = self.items.remove(at);
        Some((id, path))
    }
}

pub use wiring::handler;

mod wiring {
    use std::path::{Path, PathBuf};
    use std::sync::{Mutex, PoisonError};

    use serde_json::json;
    use tauri::webview::DownloadEvent;
    use tauri::{AppHandle, Manager, Webview};

    use crate::{eventlog, host, i18n, notify, webview::event_script};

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

    /// `WebviewWindowBuilder::on_download` 的回调。
    pub fn handler(
        app: AppHandle,
    ) -> impl Fn(Webview, DownloadEvent<'_>) -> bool + Send + Sync + 'static {
        let in_flight = Mutex::new(super::InFlight::default());
        move |webview, event| {
            match event {
                DownloadEvent::Requested { url, destination } => {
                    let name = super::sanitize(&super::suggested_name(destination, &url));
                    if let Ok(dir) = app.path().download_dir() {
                        *destination = super::unique_path(&dir, &name, |p| p.exists());
                    }
                    let name = super::suggested_name(destination, &url);
                    let id = in_flight
                        .lock()
                        .unwrap_or_else(PoisonError::into_inner)
                        .start(url.clone(), destination.clone());
                    report(&webview, id, "started", &name, &url);
                }
                DownloadEvent::Finished { url, path, success } => {
                    let started = in_flight
                        .lock()
                        .unwrap_or_else(PoisonError::into_inner)
                        .finish(&url, path.as_deref());
                    // 没登记过有两种：Linux 上所有窗口共用一个下载上下文，别的窗口的下载也会通知到这里，不重复报；
                    // 或者在引擎决定落盘位置之前就失败了，用 0 号报（Linux 上各窗口都会收到，只由主窗口报）
                    if started.is_none()
                        && (success || (cfg!(target_os = "linux") && webview.label() != host::MAIN))
                    {
                        return true;
                    }
                    let (id, saved) = started.map_or((0, None), |(id, p)| (id, Some(p)));
                    let path: Option<PathBuf> = path.or(saved);
                    let name =
                        super::suggested_name(path.as_deref().unwrap_or(Path::new("")), &url);
                    report(
                        &webview,
                        id,
                        if success { "done" } else { "failed" },
                        &name,
                        &url,
                    );
                    eventlog::log(
                        "download",
                        json!({
                            "name": name,
                            "path": path.as_ref().map(|p| p.display().to_string()),
                            "ok": success,
                        }),
                    );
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
        let a = f.start(url.clone(), path("a.zip"));
        let b = f.start(url.clone(), path("a (1).zip"));
        let c = f.start(url.clone(), path("a (2).zip"));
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
    fn suggested_from_url() {
        let url = url::Url::parse("https://a.example/f/abc/report.pdf?x=1").unwrap();
        assert_eq!(suggested_name(Path::new(""), &url), "report.pdf");
        assert_eq!(
            suggested_name(Path::new("/tmp/given.bin"), &url),
            "given.bin"
        );
    }
}
