//! 分享出去（M52 S1）：页面把内容交给系统分享面板之前的暂存、配额与校验；平台实现在 `host::share_native`。
//!
//! 安全边界（见 `host.rs` 头注释）：`host_share_*` 可能被 portal iframe 调用，所以页面给的只有字节与名字，
//! 写到哪里由壳决定（`<app_cache_dir>/share-out/<壳生成的 token>/<净化后的文件名>`）；`host_share_sheet`
//! 只认当前批里的 token，交给原生层的路径全部出自这里。没有平台分支，Linux 上单测。
//!
//! 「一批」：`host_share_sheet` 调用之后（无论成败），下一次 `host_share_stage` 开启新批并清空 `share-out/`；
//! 启动时（setup）也清空。

use std::fs;
use std::path::{Path, PathBuf};
use std::sync::{Mutex, OnceLock};

use rand_core::RngCore;
use serde::Serialize;
use tauri_plugin_oryn_mobile::{ShareSheetAnchor, ShareSheetArgs, ShareSheetFile};

/// 暂存目录名（Android 的 FileProvider 在 `res/xml/file_paths.xml` 里开放同名的 `cache-path`）。
pub const DIR: &str = "share-out";
/// 一批至多几个文件。
pub const MAX_FILES: usize = 10;
/// 一批合计至多几字节。
pub const MAX_BYTES: u64 = 64 * 1024 * 1024;
/// 净化后的文件名至多几字节（UTF-8）。
const MAX_NAME: usize = 128;
/// 截断时保留的扩展名至多几字节（含点）。
const MAX_EXT: usize = 16;
/// 标题至多几个字符（系统面板只显示一行）。
const MAX_TITLE: usize = 200;

/// 暂存的一个文件。
#[derive(Debug, Clone)]
struct Staged {
    token: String,
    path: PathBuf,
    name: String,
    mime: String,
}

#[derive(Debug, Default)]
struct Batch {
    files: Vec<Staged>,
    bytes: u64,
    /// 已调过 `host_share_sheet`：下一次暂存先清空。
    sealed: bool,
}

/// 分享出去的暂存区（挂在 `host::Desktop` 上）。
#[derive(Debug, Default)]
pub struct Outbox {
    root: OnceLock<PathBuf>,
    batch: Mutex<Batch>,
}

/// `host_share_stage` 的返回。
#[derive(Debug, Serialize)]
pub struct StageOut {
    pub token: String,
}

/// `host_share_sheet` 的参数（页面传 `{ title, text, url, files, anchor }`，各项都可为 null）。
#[derive(Debug, Clone, Default, PartialEq)]
pub struct SheetRequest {
    pub title: Option<String>,
    pub text: Option<String>,
    pub url: Option<String>,
    pub files: Option<Vec<String>>,
    pub anchor: Option<ShareSheetAnchor>,
}

impl Outbox {
    /// setup：定下暂存根目录（`<cache_dir>/share-out`）并清空上次运行留下的内容。
    pub fn init(&self, cache_dir: &Path) {
        let root = cache_dir.join(DIR);
        let _ = fs::remove_dir_all(&root);
        let _ = self.root.set(root);
    }

    fn lock(&self) -> std::sync::MutexGuard<'_, Batch> {
        self.batch.lock().unwrap_or_else(|e| e.into_inner())
    }

    /// 暂存一个文件，交回 token。错误码：`unavailable`（根目录未定、写盘失败）、`too_many`、`too_large`。
    /// `name` 是已解码、尚未净化的原名；`mime` 不合法时按 `application/octet-stream`。
    pub fn stage(&self, name: &str, mime: &str, bytes: &[u8]) -> Result<String, &'static str> {
        let root = self.root.get().ok_or("unavailable")?;
        let mut batch = self.lock();
        if batch.sealed {
            let _ = fs::remove_dir_all(root);
            *batch = Batch::default();
        }
        if batch.files.len() >= MAX_FILES {
            return Err("too_many");
        }
        let size = bytes.len() as u64;
        if batch.bytes.saturating_add(size) > MAX_BYTES {
            return Err("too_large");
        }
        let token = new_token();
        let name = sanitize_name(name);
        let dir = root.join(&token);
        let path = dir.join(&name);
        fs::create_dir_all(&dir)
            .and_then(|_| fs::write(&path, bytes))
            .map_err(|_| {
                let _ = fs::remove_dir_all(&dir);
                "unavailable"
            })?;
        batch.bytes += size;
        batch.files.push(Staged {
            token: token.clone(),
            path,
            name,
            mime: sanitize_mime(mime),
        });
        Ok(token)
    }

    /// 校验 `host_share_sheet` 的参数，交出给原生层的 [`ShareSheetArgs`]，并封住当前批（下一次暂存开启新批）。
    /// 错误码：`invalid_url`（不是 http(s)）、`invalid_file`（token 不属于当前批）、`empty`（什么都没有）。
    pub fn take(&self, req: SheetRequest) -> Result<ShareSheetArgs, &'static str> {
        let mut batch = self.lock();
        batch.sealed = true;
        let url = match non_blank(req.url) {
            Some(u) => Some(http_url(&u).ok_or("invalid_url")?),
            None => None,
        };
        let mut files = Vec::new();
        for token in req.files.unwrap_or_default() {
            let f = batch
                .files
                .iter()
                .find(|f| f.token == token)
                .ok_or("invalid_file")?;
            files.push(ShareSheetFile {
                path: f.path.to_string_lossy().into_owned(),
                name: f.name.clone(),
                mime: f.mime.clone(),
            });
        }
        let title = non_blank(req.title).map(|t| t.trim().chars().take(MAX_TITLE).collect());
        let text = non_blank(req.text);
        if title.is_none() && text.is_none() && url.is_none() && files.is_empty() {
            return Err("empty");
        }
        let anchor = req.anchor.filter(|a| {
            [a.x, a.y, a.w, a.h].iter().all(|v| v.is_finite()) && a.w >= 0.0 && a.h >= 0.0
        });
        Ok(ShareSheetArgs {
            title,
            text,
            url,
            files,
            anchor,
        })
    }
}

fn non_blank(s: Option<String>) -> Option<String> {
    s.filter(|s| !s.trim().is_empty())
}

/// 随机 16 字节的十六进制 token（目录名）。
fn new_token() -> String {
    let mut b = [0u8; 16];
    rand_core::OsRng.fill_bytes(&mut b);
    b.iter().map(|x| format!("{x:02x}")).collect()
}

/// 只放行 http / https（与 `host_open_external` 不同：mailto / tel 交给系统分享面板没有意义）。
pub fn http_url(url: &str) -> Option<String> {
    let u = url::Url::parse(url.trim()).ok()?;
    matches!(u.scheme(), "http" | "https").then(|| u.into())
}

/// Android 上 postMessage IPC 把 `Uint8Array` 序列化成的数字数组还原成字节；有不是 0–255 整数的元素就是 `None`。
pub fn json_bytes(v: &serde_json::Value) -> Option<Vec<u8>> {
    v.as_array()?
        .iter()
        .map(|n| n.as_u64().and_then(|n| u8::try_from(n).ok()))
        .collect()
}

/// 解码页面用 `encodeURIComponent` 编码的文件名（请求头只能是 ASCII）；非法序列原样保留，非 UTF-8 按替换字符。
pub fn decode_name(raw: &str) -> String {
    let b = raw.as_bytes();
    let mut out = Vec::with_capacity(b.len());
    let mut i = 0;
    while i < b.len() {
        if b[i] == b'%' && i + 2 < b.len() {
            let hex = |c: u8| (c as char).to_digit(16);
            if let (Some(h), Some(l)) = (hex(b[i + 1]), hex(b[i + 2])) {
                out.push((h * 16 + l) as u8);
                i += 3;
                continue;
            }
        }
        out.push(b[i]);
        i += 1;
    }
    String::from_utf8_lossy(&out).into_owned()
}

/// 文件名净化：只取最后一个路径分隔符之后的部分，去控制字符与 Windows 不许的 `:*?"<>|`，去首尾空白、前导点与
/// 结尾的点；Windows 保留名前加 `_`；超过 [`MAX_NAME`] 字节时按字符边界截断（尽量保留扩展名）；空名为 `file`。
pub fn sanitize_name(raw: &str) -> String {
    let base = raw.rsplit(['/', '\\']).next().unwrap_or("");
    let cleaned: String = base
        .chars()
        .filter(|c| !c.is_control() && !matches!(c, ':' | '*' | '?' | '"' | '<' | '>' | '|'))
        .collect();
    let mut n = cleaned
        .trim()
        .trim_start_matches(['.', ' '])
        .trim_end_matches(['.', ' '])
        .to_string();
    if n.is_empty() {
        return "file".into();
    }
    let stem = n.split('.').next().unwrap_or("").to_ascii_uppercase();
    if matches!(stem.as_str(), "CON" | "PRN" | "AUX" | "NUL")
        || (stem.len() == 4
            && (stem.starts_with("COM") || stem.starts_with("LPT"))
            && stem.as_bytes()[3].is_ascii_digit())
    {
        n.insert(0, '_');
    }
    if n.len() > MAX_NAME {
        let ext = n
            .rfind('.')
            .filter(|&dot| dot > 0 && n.len() - dot <= MAX_EXT)
            .map(|dot| n[dot..].to_string())
            .unwrap_or_default();
        let mut cut = MAX_NAME - ext.len();
        while !n.is_char_boundary(cut) {
            cut -= 1;
        }
        n.truncate(cut);
        n.push_str(&ext);
    }
    n
}

/// MIME 只收 `type/subtype`（去参数、转小写）；不合法时 `application/octet-stream`。
fn sanitize_mime(raw: &str) -> String {
    let m = raw
        .split(';')
        .next()
        .unwrap_or("")
        .trim()
        .to_ascii_lowercase();
    let token = |s: &str| {
        !s.is_empty()
            && s.bytes()
                .all(|c| c.is_ascii_alphanumeric() || b"!#$&^_.+-".contains(&c))
    };
    match m.split_once('/') {
        Some((t, s)) if m.len() <= 127 && token(t) && token(s) => m,
        _ => "application/octet-stream".into(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn outbox() -> (tempfile::TempDir, Outbox) {
        let dir = tempfile::tempdir().unwrap();
        let o = Outbox::default();
        o.init(dir.path());
        (dir, o)
    }

    fn files(tokens: &[&str]) -> SheetRequest {
        SheetRequest {
            files: Some(tokens.iter().map(|t| t.to_string()).collect()),
            ..Default::default()
        }
    }

    #[test]
    fn sanitize_names() {
        for (input, want) in [
            ("photo.png", "photo.png"),
            ("../a", "a"),
            ("a/b", "b"),
            ("C:\\Users\\me\\notes.txt", "notes.txt"),
            ("../../etc/passwd", "passwd"),
            (".hidden", "hidden"),
            ("...env", "env"),
            ("a\u{0}b\nc\u{7f}.txt", "abc.txt"),
            ("what?<>|*\".md", "what.md"),
            ("  spaced.txt. ", "spaced.txt"),
            ("con.txt", "_con.txt"),
            ("COM1", "_COM1"),
            ("", "file"),
            ("/", "file"),
            ("..", "file"),
            ("中文 文件.docx", "中文 文件.docx"),
        ] {
            assert_eq!(sanitize_name(input), want, "input={input:?}");
        }
    }

    #[test]
    fn sanitize_truncates_on_char_boundary_keeping_extension() {
        // 每个汉字 3 字节：60 个 = 180 字节
        let long = format!("{}.pdf", "文".repeat(60));
        let out = sanitize_name(&long);
        assert!(out.len() <= MAX_NAME, "{}", out.len());
        assert!(out.ends_with(".pdf"));
        assert_eq!(out.len(), 123 + 4); // 扩展名占 4 字节，余 124 字节只放得下 41 个汉字，不切半个字
        let out = sanitize_name(&"x".repeat(300));
        assert_eq!(out.len(), MAX_NAME);
    }

    #[test]
    fn json_body_bytes() {
        use serde_json::json;
        assert_eq!(json_bytes(&json!([0, 1, 255])), Some(vec![0, 1, 255]));
        assert_eq!(json_bytes(&json!([])), Some(vec![]));
        assert_eq!(json_bytes(&json!([256])), None);
        assert_eq!(json_bytes(&json!([-1])), None);
        assert_eq!(json_bytes(&json!([1.5])), None);
        assert_eq!(json_bytes(&json!({"0": 1})), None);
    }

    #[test]
    fn decodes_percent_names() {
        assert_eq!(decode_name("%E4%B8%AD%E6%96%87.txt"), "中文.txt");
        assert_eq!(decode_name("a%2Fb"), "a/b");
        assert_eq!(decode_name("100%"), "100%");
        assert_eq!(decode_name("%zz"), "%zz");
        assert_eq!(sanitize_name(&decode_name("..%2F..%2Fx")), "x");
    }

    #[test]
    fn mime() {
        assert_eq!(sanitize_mime("image/PNG"), "image/png");
        assert_eq!(sanitize_mime("text/plain; charset=utf-8"), "text/plain");
        assert_eq!(sanitize_mime(""), "application/octet-stream");
        assert_eq!(sanitize_mime("a/b/c"), "application/octet-stream");
        assert_eq!(sanitize_mime("text/<x>"), "application/octet-stream");
    }

    #[test]
    fn urls() {
        assert_eq!(http_url("https://x").as_deref(), Some("https://x/"));
        assert!(http_url("http://x/a?b").is_some());
        assert_eq!(http_url("javascript:alert(1)"), None);
        assert_eq!(http_url("file:///etc/passwd"), None);
        assert_eq!(http_url("mailto:a@b"), None);
        assert_eq!(http_url("not a url"), None);
    }

    #[test]
    fn stage_writes_under_token_dir() {
        let (dir, o) = outbox();
        let token = o.stage("../evil.png", "image/png", b"abc").unwrap();
        assert_eq!(token.len(), 32);
        assert!(token.bytes().all(|c| c.is_ascii_hexdigit()));
        let path = dir.path().join(DIR).join(&token).join("evil.png");
        assert_eq!(fs::read(&path).unwrap(), b"abc");
        let args = o.take(files(&[&token])).unwrap();
        assert_eq!(
            args.files,
            vec![ShareSheetFile {
                path: path.to_string_lossy().into_owned(),
                name: "evil.png".into(),
                mime: "image/png".into(),
            }]
        );
    }

    #[test]
    fn stage_without_init_is_unavailable() {
        assert_eq!(Outbox::default().stage("a", "", b"x"), Err("unavailable"));
    }

    #[test]
    fn quota_files_and_bytes() {
        let (_dir, o) = outbox();
        for i in 0..MAX_FILES {
            o.stage(&format!("{i}.txt"), "text/plain", b"x").unwrap();
        }
        assert_eq!(o.stage("11.txt", "text/plain", b"x"), Err("too_many"));

        let (_dir, o) = outbox();
        let half = vec![0u8; (MAX_BYTES / 2) as usize];
        o.stage("a", "", &half).unwrap();
        o.stage("b", "", &half).unwrap();
        assert_eq!(o.stage("c", "", b"x"), Err("too_large"));
    }

    #[test]
    fn sheet_seals_batch_and_next_stage_clears_it() {
        let (dir, o) = outbox();
        let old = o.stage("a.txt", "text/plain", b"a").unwrap();
        o.take(files(&[&old])).unwrap();
        // 同一批再调一次 sheet（例如第一次被取消）仍认得
        o.take(files(&[&old])).unwrap();
        let new = o.stage("b.txt", "text/plain", b"b").unwrap();
        assert!(!dir.path().join(DIR).join(&old).exists());
        assert!(dir.path().join(DIR).join(&new).join("b.txt").exists());
        // 配额随新批重新计算
        for i in 1..MAX_FILES {
            o.stage(&format!("{i}"), "", b"x").unwrap();
        }
        assert_eq!(o.stage("x", "", b"x"), Err("too_many"));
        assert_eq!(o.take(files(&[&old])), Err("invalid_file"));
        o.take(files(&[&new])).unwrap();
    }

    #[test]
    fn sheet_validation() {
        let (_dir, o) = outbox();
        assert_eq!(o.take(SheetRequest::default()), Err("empty"));
        assert_eq!(
            o.take(SheetRequest {
                title: Some("  ".into()),
                text: Some("".into()),
                url: Some(" ".into()),
                files: Some(vec![]),
                anchor: None,
            }),
            Err("empty")
        );
        for bad in ["javascript:alert(1)", "file:///etc/passwd"] {
            let req = SheetRequest {
                url: Some(bad.into()),
                ..Default::default()
            };
            assert_eq!(o.take(req), Err("invalid_url"));
        }
        assert_eq!(o.take(files(&["nope"])), Err("invalid_file"));
        let args = o
            .take(SheetRequest {
                title: Some(" 线程 ".into()),
                url: Some("https://x".into()),
                anchor: Some(ShareSheetAnchor {
                    x: 1.0,
                    y: 2.0,
                    w: 3.0,
                    h: 4.0,
                }),
                ..Default::default()
            })
            .unwrap();
        assert_eq!(args.title.as_deref(), Some("线程"));
        assert_eq!(args.url.as_deref(), Some("https://x/"));
        assert_eq!(args.text, None);
        assert!(args.anchor.is_some());
        let args = o
            .take(SheetRequest {
                text: Some("hi".into()),
                anchor: Some(ShareSheetAnchor {
                    x: f64::NAN,
                    y: 0.0,
                    w: 1.0,
                    h: 1.0,
                }),
                ..Default::default()
            })
            .unwrap();
        assert_eq!(args.anchor, None);
    }
}
