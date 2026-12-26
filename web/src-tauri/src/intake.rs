//! 分享进来（M52）的平台无关逻辑：分享槽、元数据事件、按池导入，以及桌面「打开方式 / 发送到 / 服务菜单」交来的路径
//! 怎么变成一次分享。桌面（[`crate::host::Desktop`]）与移动端（[`crate::mobile_logic::MobileCore`]）各持一份 [`Intake`]。
//!
//! 暂存归谁：移动端由原生插件拷进自己的目录（Android 的 `cacheDir/share/<id>/`、iOS 的 App Group 容器 `intake/<id>/`），
//! 确认或作废时经 [`Staging::discard`] 删掉；桌面只记路径、不拷贝（[`InPlace`]）。
//! 不带平台 `cfg`、不依赖 Tauri，在主机上即可单测。

use std::path::Path;
#[cfg(any(desktop, test))]
use std::path::PathBuf;
use std::sync::{Arc, Mutex, MutexGuard};

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
#[cfg(any(desktop, test))]
use tauri_plugin_oryn_mobile::ShareRejected;
use tauri_plugin_oryn_mobile::{IntakeShortcut, ShareFile, ShareIntake, ShareSource};

use crate::api::{Api, Pool};
use crate::deeplink::valid_thread_id;
use crate::eventlog::EventLog;
use crate::i18n::{self, Lang};
use crate::session::Connection;

/// 页面从这个 bridge 起认分享的新形状（先发元数据、按池导入，`host_share_ack` 在预填或放弃之后）。
pub const META_SHARE_BRIDGE: u32 = 15;
/// Android 发布为系统直达分享目标的落点数（Sharing Shortcuts 与启动器长按快捷方式共用上限）。
pub const INTAKE_SHORTCUTS: usize = 4;
/// iOS 捐给系统的建议行数（每个带线程的落点一条 `INSendMessageIntent`；列表来自页面，另设上限）。
pub const INTAKE_SUGGESTIONS: usize = 16;
/// 直达目标标题的上限（字符）。
const INTAKE_TITLE_MAX: usize = 64;
/// 一次分享至多带几个文件（与 Android 的 `ShareIntake.MAX_FILES`、iOS 扩展的激活规则一致）。
#[cfg(any(desktop, test))]
pub const MAX_FILES: usize = 20;
/// 助手文件库的单文件上限（`POST /api/v1/assistant/files`）。
pub const LIBRARY_MAX_BYTES: u64 = 100 << 20;

/// 上传失败或被拒收的文件。
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct ShareFailed {
    pub name: String,
    /// `upload` / `too_large` / `too_many` / `unreadable`。
    pub reason: String,
}

/// 旧形状（页面 bridge < 15）下发给页面的分享（`{type:"share", share}` 的 `share`）：文件已上传到附件池。
#[derive(Debug, Clone, PartialEq, Serialize)]
pub struct ShareOut {
    pub id: String,
    pub text: Option<String>,
    /// 服务端返回的 Attachment JSON 原样。
    pub attachments: Vec<Value>,
    pub failed: Vec<ShareFailed>,
    /// 来源只决定被取代时删不删暂存（见 [`Shares::receive`]），旧形状不带给页面。
    #[serde(skip)]
    pub source: ShareSource,
}

impl ShareOut {
    pub fn event(&self) -> Value {
        json!({"type": "share", "share": self})
    }
}

/// 分享 id：壳生成，同时用作投递的幂等键（`^[A-Za-z0-9_-]{8,64}$`）。
pub fn valid_share_id(id: &str) -> bool {
    (8..=64).contains(&id.len())
        && id
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
}

/// 新形状（页面 bridge ≥ 15）的 `share` 事件：只有元数据，文件留在暂存里等页面按落点的池导入。
pub fn meta_event(s: &ShareIntake) -> Value {
    let files: Vec<Value> = s
        .files
        .iter()
        .map(|f| {
            let mime = if f.mime.is_empty() {
                "application/octet-stream"
            } else {
                f.mime.as_str()
            };
            json!({"name": f.name, "mime": mime, "size": f.size})
        })
        .collect();
    let mut share = json!({
        "id": s.id,
        "source": s.source,
        "text": s.text,
        "files": files,
        "rejected": s.rejected,
    });
    if let Some(t) = &s.target {
        share["target"] = json!({"threadId": t.thread_id});
    }
    if let Some(note) = &s.note {
        share["note"] = json!(note);
    }
    if let Some(at) = s.maybe_sent_at {
        share["maybeSentAt"] = json!(at);
    }
    json!({"type": "share", "share": share})
}

/// 已下发、等页面确认的分享。
#[derive(Debug, Clone, PartialEq)]
enum Delivered {
    /// 新形状：文件还在暂存里，`host_share_import` 按池上传。
    Meta(ShareIntake),
    /// 旧形状：已上传到附件池。
    Legacy(ShareOut),
}

impl Delivered {
    fn id(&self) -> &str {
        match self {
            Delivered::Meta(s) => &s.id,
            Delivered::Legacy(o) => &o.id,
        }
    }

    fn source(&self) -> ShareSource {
        match self {
            Delivered::Meta(s) => s.source,
            Delivered::Legacy(o) => o.source,
        }
    }

    fn event(&self) -> Value {
        match self {
            Delivered::Meta(s) => meta_event(s),
            Delivered::Legacy(o) => o.event(),
        }
    }
}

/// 分享槽：同一时刻只保留最新一次（新的到来时旧的作废）。
/// 每次收到分享代次加一；旧形状的上传跨网络 await，完成时只接受仍是最新代次的结果——不能拿 `incoming` 是否为空判断，
/// 较新的分享可能也已被取走上传、甚至已下发（代码审查第 4 条）。
/// 不变式：`ready` 有值时 `incoming` 为空（[`Self::receive`] 清掉 `ready`，[`Self::set_ready`] 只接受最新代次）。
#[derive(Debug, Default)]
pub struct Shares {
    /// 收到、尚未下发（未进入应用或页面还没就绪时在这里等待）。
    incoming: Option<ShareIntake>,
    /// 已下发、等页面确认（新形状时也等页面导入）。
    ready: Option<Delivered>,
    /// 最近一次收到的分享的代次。
    latest: u64,
}

impl Shares {
    /// 收下新分享；返回被它取代、需要删掉暂存的旧分享 id。槽里已经是同一个 id 时（iOS 重新扫描组容器会再发一遍）
    /// 什么也不动，返回 `None`。
    /// iOS 扩展存下的待处理分享（`extension`）被取代时不删：它留在组容器里，槽空出来后的下一次扫描再发。
    pub fn receive(&mut self, s: ShareIntake) -> Option<Vec<String>> {
        if self.incoming.as_ref().is_some_and(|i| i.id == s.id)
            || self.ready.as_ref().is_some_and(|d| d.id() == s.id)
        {
            return None;
        }
        let mut stale: Vec<String> = Vec::new();
        if let Some(old) = self.incoming.take() {
            if old.source != ShareSource::Extension {
                stale.push(old.id);
            }
        }
        if let Some(old) = self.ready.take() {
            if old.source() != ShareSource::Extension {
                stale.push(old.id().to_string());
            }
        }
        self.incoming = Some(s);
        self.latest += 1;
        Some(stale)
    }

    /// 取走待下发的分享与它的代次（[`Self::set_meta`] / [`Self::set_legacy`] 时交回）。
    pub fn take_incoming(&mut self) -> Option<(ShareIntake, u64)> {
        self.incoming.take().map(|s| (s, self.latest))
    }

    /// 新形状已下发、等页面导入与确认。
    pub fn set_meta(&mut self, s: ShareIntake, generation: u64) -> Result<(), String> {
        self.set_ready(Delivered::Meta(s), generation)
    }

    /// 旧形状上传完成。上传期间又收到过新分享（代次已变）时这份作废：返回 `Err(它的 id)`。
    pub fn set_legacy(&mut self, out: ShareOut, generation: u64) -> Result<(), String> {
        self.set_ready(Delivered::Legacy(out), generation)
    }

    fn set_ready(&mut self, d: Delivered, generation: u64) -> Result<(), String> {
        if generation != self.latest {
            return Err(d.id().to_string());
        }
        self.ready = Some(d);
        Ok(())
    }

    /// 等页面确认的分享事件（页面重新就绪时重发）。
    pub fn ready_event(&self) -> Option<Value> {
        self.ready.as_ref().map(Delivered::event)
    }

    /// 新形状等确认的那一次的暂存文件；只认壳自己发出、尚未确认的 id（id 来自页面）。
    pub fn importable(&self, id: &str) -> Option<Vec<ShareFile>> {
        match &self.ready {
            Some(Delivered::Meta(s)) if s.id == id => Some(s.files.clone()),
            _ => None,
        }
    }

    /// 已按新形状下发、页面却换成了旧页面（bridge < 15）：放回待下发，改走旧流程。
    pub fn requeue_meta(&mut self) -> bool {
        if !matches!(self.ready, Some(Delivered::Meta(_))) {
            return false;
        }
        if let Some(Delivered::Meta(s)) = self.ready.take() {
            self.incoming = Some(s);
        }
        true
    }

    pub fn has_incoming(&self) -> bool {
        self.incoming.is_some()
    }

    /// 槽是空的：没有待下发、也没有等确认的。
    #[cfg_attr(not(target_os = "ios"), allow(dead_code))]
    pub fn is_empty(&self) -> bool {
        self.incoming.is_none() && self.ready.is_none()
    }

    /// 页面确认；只认当前待确认的那一次（id 来自页面，不能拿去删任意目录）。
    pub fn ack(&mut self, id: &str) -> bool {
        if self.ready.as_ref().is_some_and(|d| d.id() == id) {
            self.ready = None;
            true
        } else {
            false
        }
    }
}

/// `host_share_import` 的结果：附件池给 `attachments`，文件库给 `files`（服务端 JSON 原样），另列没导入的文件。
#[derive(Debug, Clone, PartialEq, Serialize)]
pub struct ShareImport {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub attachments: Option<Vec<Value>>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub files: Option<Vec<Value>>,
    pub failed: Vec<ShareFailed>,
}

/// 页面同步来的一个落点（`IntakeTarget`；其余字段忽略）。
#[derive(Debug, Clone, PartialEq, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct IntakeTarget {
    pub kind: String,
    #[serde(default)]
    pub thread_id: Option<String>,
    pub title: String,
    #[serde(default)]
    pub avatar: Value,
}

/// 要发布给系统的落点：按页面给的顺序取前 `max` 个带合法线程 id 的（同一线程只取一次），
/// 标题去首尾空白并截到 [`INTAKE_TITLE_MAX`] 字符，空标题的跳过。
pub fn intake_shortcuts(targets: &[IntakeTarget], max: usize) -> Vec<IntakeShortcut> {
    let mut out: Vec<IntakeShortcut> = Vec::with_capacity(max.min(targets.len()));
    for t in targets {
        if out.len() == max {
            break;
        }
        if !matches!(t.kind.as_str(), "thread" | "assistant" | "bot" | "space") {
            continue;
        }
        let Some(id) = t.thread_id.as_deref().filter(|id| valid_thread_id(id)) else {
            continue;
        };
        let title: String = t.title.trim().chars().take(INTAKE_TITLE_MAX).collect();
        if title.is_empty() || out.iter().any(|s| s.thread_id == id) {
            continue;
        }
        out.push(IntakeShortcut {
            kind: t.kind.clone(),
            thread_id: id.to_string(),
            title,
            avatar: t.avatar.clone(),
        });
    }
    out
}

// ---------------------------------------------------------------- 编排

/// 分享暂存的持有者：移动端是原生插件，桌面是 [`InPlace`]。
pub trait Staging: Send + Sync + 'static {
    /// 删掉某次分享的暂存（页面确认、或被新分享取代）。
    fn discard(&self, id: &str);
    /// 旧流程上传前的提示（Android 的 toast；其它平台没有）。
    fn toast(&self, text: &str);
}

/// 桌面的暂存：只记路径、不拷贝。文件是主人自己的，确认或作废时没有东西可删；桌面不走旧流程，也就没有上传前的提示。
#[cfg(any(desktop, test))]
pub struct InPlace;

#[cfg(any(desktop, test))]
impl Staging for InPlace {
    fn discard(&self, _id: &str) {}
    fn toast(&self, _text: &str) {}
}

#[derive(Default)]
struct State {
    shares: Shares,
    /// 当前页面 `host_ready` 报的 bridge（页面还没就绪过为 `None`）：决定分享发新形状还是旧形状。
    page_bridge: Option<u32>,
}

/// 分享进来的编排（进程级一份）：收下、按页面的 bridge 下发、按池导入、确认。
pub struct Intake<St: Staging, A: Api> {
    staging: St,
    api: Arc<A>,
    log: EventLog,
    /// 页面 bridge < 15 时走旧流程（先上传到附件池再发旧形状）。只有移动端：bridge < 16 的桌面页面不处理分享事件，
    /// 桌面的分享留在待下发里等新页面。
    legacy: bool,
    state: Mutex<State>,
}

impl<St: Staging, A: Api> Intake<St, A> {
    pub fn new(staging: St, api: Arc<A>, log: EventLog, legacy: bool) -> Self {
        Self {
            staging,
            api,
            log,
            legacy,
            state: Mutex::new(State::default()),
        }
    }

    fn state(&self) -> MutexGuard<'_, State> {
        self.state.lock().unwrap_or_else(|e| e.into_inner())
    }

    /// 收到一次分享。id 不合法的整个丢弃；直达落点的线程 id 不合法时只去掉落点；槽里已有同一个 id 时忽略。
    pub fn received(&self, mut s: ShareIntake) {
        if !valid_share_id(&s.id) {
            self.log
                .log("share.invalid", json!({"files": s.files.len()}));
            return;
        }
        s.target = s.target.filter(|t| valid_thread_id(&t.thread_id));
        let fields = json!({
            "source": s.source,
            "files": s.files.len(),
            "text": s.text.is_some(),
            "target": s.target.is_some(),
        });
        let Some(stale) = self.state().shares.receive(s) else {
            return;
        };
        self.log.log("share.received", fields);
        for id in stale {
            self.staging.discard(&id);
        }
    }

    pub fn has_incoming(&self) -> bool {
        self.state().shares.has_incoming()
    }

    /// 槽是空的（iOS 据此决定要不要重新扫描组容器里的待处理分享）。
    #[cfg_attr(not(target_os = "ios"), allow(dead_code))]
    pub fn is_idle(&self) -> bool {
        self.state().shares.is_empty()
    }

    /// 页面就绪（`host_ready`）：记下它的 bridge；返回要重发的、尚未确认的分享事件。
    /// 已按新形状下发而新页面是旧页面（bridge < 15）时放回待下发，由随后的 [`Self::process`] 处理。
    pub fn page_ready(&self, bridge: u32) -> Option<Value> {
        let mut st = self.state();
        st.page_bridge = Some(bridge);
        if bridge < META_SHARE_BRIDGE && st.shares.requeue_meta() {
            return None;
        }
        st.shares.ready_event()
    }

    /// 页面就绪时下发待处理的分享；返回要发给页面的 `share` 事件（没有待处理、页面未就绪或已作废时 `None`）。
    /// 页面 bridge ≥ 15 只发元数据，等页面选落点后 [`Self::import`]，不需要连接（调试构建的端到端打开没有配对）；
    /// 更旧的页面在有旧流程的平台上先上传到附件池再发旧形状（没有连接时留在待下发里），否则一直留在待下发里。
    pub async fn process(&self, conn: Option<&Connection>, lang: Lang) -> Option<Value> {
        let (intake, generation, legacy_conn) = {
            let mut st = self.state();
            let bridge = st.page_bridge?;
            // 旧形状要先上传：在取出之前确认有连接
            let legacy_conn = if bridge >= META_SHARE_BRIDGE {
                None
            } else if self.legacy {
                Some(conn?)
            } else {
                return None;
            };
            let (intake, generation) = st.shares.take_incoming()?;
            (intake, generation, legacy_conn)
        };
        let Some(conn) = legacy_conn else {
            let id = intake.id.clone();
            let event = meta_event(&intake);
            // 中间没有 await，代次不会变
            return match self.state().shares.set_meta(intake, generation) {
                Ok(()) => {
                    self.log
                        .log("share.delivered", json!({"id": id, "shape": "meta"}));
                    Some(event)
                }
                Err(stale) => {
                    self.staging.discard(&stale);
                    None
                }
            };
        };
        if !intake.files.is_empty() {
            self.staging.toast(i18n::share_importing(lang));
        }
        let mut failed: Vec<ShareFailed> = intake
            .rejected
            .iter()
            .map(|r| ShareFailed {
                name: r.name.clone(),
                reason: r.reason.clone(),
            })
            .collect();
        let (attachments, upload_failed) = self
            .upload_files(conn, Pool::Attachments, &intake.files, None)
            .await;
        failed.extend(upload_failed);
        self.log.log(
            "share.uploaded",
            json!({"count": attachments.len(), "failed": failed.len()}),
        );
        let out = ShareOut {
            id: intake.id,
            text: intake.text,
            attachments,
            failed,
            source: intake.source,
        };
        let event = out.event();
        let id = out.id.clone();
        let ready = self.state().shares.set_legacy(out, generation);
        match ready {
            Ok(()) => {
                self.log
                    .log("share.delivered", json!({"id": id, "shape": "legacy"}));
                Some(event)
            }
            Err(stale) => {
                self.staging.discard(&stale);
                None
            }
        }
    }

    /// 逐个流式上传；读不到的记 `unreadable`，超过 `max` 字节的记 `too_large`（不上传），上传失败的记 `upload`。
    /// 大小以此刻的文件为准（桌面只记了路径，文件可能在选落点期间变了）。
    async fn upload_files(
        &self,
        conn: &Connection,
        pool: Pool,
        files: &[ShareFile],
        max: Option<u64>,
    ) -> (Vec<Value>, Vec<ShareFailed>) {
        let mut ok = Vec::with_capacity(files.len());
        let mut failed = Vec::new();
        let fail = |name: &str, reason: &str| ShareFailed {
            name: name.to_string(),
            reason: reason.to_string(),
        };
        for f in files {
            let path = Path::new(&f.path);
            let size = match std::fs::metadata(path) {
                Ok(m) if m.is_file() => m.len(),
                _ => {
                    failed.push(fail(&f.name, "unreadable"));
                    continue;
                }
            };
            if max.is_some_and(|max| size > max) {
                failed.push(fail(&f.name, "too_large"));
                continue;
            }
            match self
                .api
                .upload(&conn.base, &conn.token, pool, &f.name, path)
                .await
            {
                Ok(v) => ok.push(v),
                Err(e) => {
                    self.log.log(
                        "share.upload_error",
                        json!({"name": f.name, "pool": pool.as_str(), "error": e.to_string()}),
                    );
                    failed.push(fail(&f.name, "upload"));
                }
            }
        }
        (ok, failed)
    }

    /// 池的单文件上限：文件库固定 [`LIBRARY_MAX_BYTES`]，附件池问服务器；问不到时不预检（服务端照样校验，超限 413）。
    async fn pool_limit(&self, conn: &Connection, pool: Pool) -> Option<u64> {
        match pool {
            Pool::Library => Some(LIBRARY_MAX_BYTES),
            Pool::Attachments => self
                .api
                .attachment_limit(&conn.base, &conn.token)
                .await
                .inspect_err(|e| {
                    self.log
                        .log("share.limits_error", json!({"error": e.to_string()}));
                })
                .ok(),
        }
    }

    /// `host_share_import`：把已下发（新形状）、尚未确认的那次分享的文件上传到 `pool`；不带 `threadId`，随消息发出时才绑定。
    /// 只认壳自己发出的 id，否则 `unknown_share`；同一个 id 可以导入不止一次（主人换落点时）。
    pub async fn import(
        &self,
        conn: &Connection,
        id: &str,
        pool: Pool,
    ) -> Result<ShareImport, String> {
        let files = self
            .state()
            .shares
            .importable(id)
            .ok_or_else(|| "unknown_share".to_string())?;
        let max = if files.is_empty() {
            None
        } else {
            self.pool_limit(conn, pool).await
        };
        let (uploaded, failed) = self.upload_files(conn, pool, &files, max).await;
        self.log.log(
            "share.import",
            json!({"id": id, "pool": pool.as_str(), "ok": uploaded.len(), "failed": failed.len()}),
        );
        Ok(match pool {
            Pool::Attachments => ShareImport {
                attachments: Some(uploaded),
                files: None,
                failed,
            },
            Pool::Library => ShareImport {
                attachments: None,
                files: Some(uploaded),
                failed,
            },
        })
    }

    /// `host_share_ack`：页面预填完成或主人放弃之后确认，删掉暂存。只认当前待确认的那一次。
    pub fn ack(&self, id: &str) -> bool {
        if !self.state().shares.ack(id) {
            return false;
        }
        self.staging.discard(id);
        self.log.log("share.ack", json!({"id": id}));
        true
    }
}

// ---------------------------------------------------------------- 桌面：路径与文本

/// 桌面分享的 id：`d<毫秒时间>-<进程内序号>`。
#[cfg(any(desktop, test))]
pub fn desktop_id(now_ms: i64) -> String {
    use std::sync::atomic::{AtomicU32, Ordering};
    static SEQ: AtomicU32 = AtomicU32::new(0);
    format!("d{now_ms}-{}", SEQ.fetch_add(1, Ordering::Relaxed))
}

/// 按扩展名给个 MIME（页面只拿它挑图标与预览；服务端会自己判定）。
#[cfg(any(desktop, test))]
fn mime_for(name: &str) -> &'static str {
    let ext = name
        .rsplit_once('.')
        .map(|(_, e)| e.to_ascii_lowercase())
        .unwrap_or_default();
    match ext.as_str() {
        "txt" | "log" => "text/plain",
        "md" | "markdown" => "text/markdown",
        "csv" => "text/csv",
        "html" | "htm" => "text/html",
        "json" => "application/json",
        "pdf" => "application/pdf",
        "zip" => "application/zip",
        "png" => "image/png",
        "jpg" | "jpeg" => "image/jpeg",
        "gif" => "image/gif",
        "webp" => "image/webp",
        "svg" => "image/svg+xml",
        "heic" => "image/heic",
        "mp4" => "video/mp4",
        "mov" => "video/quicktime",
        "mp3" => "audio/mpeg",
        "wav" => "audio/wav",
        _ => "application/octet-stream",
    }
}

/// 桌面交来的一批路径（命令行、「打开方式」、拖到图标、「发送到」、服务菜单）与文字变成一次分享：
/// 只收可读的普通文件（目录、不存在、打不开的记 `unreadable`），同一路径只收一次，至多 [`MAX_FILES`] 个，
/// 其余记 `too_many`。只记路径、不拷贝；大小在导入时按落点的池再核一次。
#[cfg(any(desktop, test))]
pub fn from_paths(
    id: String,
    source: ShareSource,
    text: Option<String>,
    paths: &[PathBuf],
) -> ShareIntake {
    let mut files: Vec<ShareFile> = Vec::new();
    let mut rejected: Vec<ShareRejected> = Vec::new();
    let mut seen: Vec<&Path> = Vec::new();
    for p in paths {
        if seen.contains(&p.as_path()) {
            continue;
        }
        seen.push(p);
        let name = p
            .file_name()
            .map(|n| n.to_string_lossy().into_owned())
            .unwrap_or_else(|| p.to_string_lossy().into_owned());
        let reject = |reason: &str| ShareRejected {
            name: name.clone(),
            reason: reason.into(),
        };
        let size = match std::fs::metadata(p) {
            Ok(m) if m.is_file() && std::fs::File::open(p).is_ok() => m.len(),
            _ => {
                rejected.push(reject("unreadable"));
                continue;
            }
        };
        if files.len() == MAX_FILES {
            rejected.push(reject("too_many"));
            continue;
        }
        files.push(ShareFile {
            path: p.to_string_lossy().into_owned(),
            mime: mime_for(&name).into(),
            name,
            size,
        });
    }
    ShareIntake {
        id,
        source,
        text: text.filter(|t| !t.trim().is_empty()),
        files,
        rejected,
        target: None,
        note: None,
        maybe_sent_at: None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::api::{
        ApiError, GatewayCall, GatewayInfo, GatewayReply, Health, PairPoll, PairStart,
        PushSubscription,
    };
    use crate::eventlog::testing::{memory, Buffer};
    use tauri_plugin_oryn_mobile::{ShareRejected, ShareTarget};

    #[derive(Default)]
    struct FakeStaging {
        discarded: Mutex<Vec<String>>,
        toasts: Mutex<Vec<String>>,
    }

    impl Staging for Arc<FakeStaging> {
        fn discard(&self, id: &str) {
            self.discarded.lock().unwrap().push(id.into());
        }
        fn toast(&self, text: &str) {
            self.toasts.lock().unwrap().push(text.into());
        }
    }

    #[derive(Default)]
    struct FakeApi {
        uploads: Mutex<Vec<(String, String, Vec<u8>)>>,
        /// 每次上传的池（与 `uploads` 一一对应）。
        pools: Mutex<Vec<Pool>>,
        /// 这些文件名的上传失败。
        fail_names: Vec<&'static str>,
        /// `GET /api/v1/attachments/limits`；`None` = 1 GiB。
        limit: Option<Result<u64, u16>>,
        limit_calls: Mutex<u32>,
    }

    impl Api for FakeApi {
        async fn healthz(&self, _: &str) -> Result<Health, ApiError> {
            unreachable!()
        }
        async fn pair_start(&self, _: &str, _: &str, _: &str) -> Result<PairStart, ApiError> {
            unreachable!()
        }
        async fn pair_poll(&self, _: &str, _: &str, _: &str) -> Result<PairPoll, ApiError> {
            unreachable!()
        }
        async fn app_session(&self, _: &str, _: &str) -> Result<String, ApiError> {
            unreachable!()
        }
        async fn revoke_self(&self, _: &str, _: &str, _: &str) -> Result<(), ApiError> {
            unreachable!()
        }
        async fn vapid_key(&self, _: &str, _: &str) -> Result<String, ApiError> {
            unreachable!()
        }
        async fn push_subscribe(
            &self,
            _: &str,
            _: &str,
            _: &PushSubscription,
        ) -> Result<String, ApiError> {
            unreachable!()
        }
        async fn push_unsubscribe(&self, _: &str, _: &str, _: &str) -> Result<(), ApiError> {
            unreachable!()
        }
        async fn upload(
            &self,
            _: &str,
            token: &str,
            pool: Pool,
            name: &str,
            path: &Path,
        ) -> Result<Value, ApiError> {
            if self.fail_names.contains(&name) {
                return Err(ApiError::Status {
                    status: 413,
                    code: "too_large".into(),
                    message: String::new(),
                });
            }
            let bytes = std::fs::read(path).map_err(|e| ApiError::Network(e.to_string()))?;
            let n = self.uploads.lock().unwrap().len();
            self.uploads
                .lock()
                .unwrap()
                .push((token.into(), name.into(), bytes.clone()));
            self.pools.lock().unwrap().push(pool);
            let prefix = match pool {
                Pool::Attachments => "att",
                Pool::Library => "af",
            };
            Ok(json!({"id": format!("{prefix}_{n}"), "name": name, "size": bytes.len()}))
        }
        async fn attachment_limit(&self, _: &str, token: &str) -> Result<u64, ApiError> {
            assert_eq!(token, "odt_secret");
            *self.limit_calls.lock().unwrap() += 1;
            match self.limit {
                None => Ok(1 << 30),
                Some(Ok(n)) => Ok(n),
                Some(Err(status)) => Err(ApiError::Status {
                    status,
                    code: String::new(),
                    message: String::new(),
                }),
            }
        }
        async fn push_gateway(&self, _: &str, _: &str) -> Result<GatewayInfo, ApiError> {
            unreachable!()
        }
        async fn gateway_call(&self, _: GatewayCall) -> Result<GatewayReply, ApiError> {
            unreachable!()
        }
    }

    struct Rig {
        intake: Intake<Arc<FakeStaging>, FakeApi>,
        staging: Arc<FakeStaging>,
        api: Arc<FakeApi>,
        log: Buffer,
    }

    impl Drop for Rig {
        fn drop(&mut self) {
            let text = self.log.text();
            assert!(!text.contains("odt_"), "event log leaked a token: {text}");
        }
    }

    fn rig_with(api: FakeApi, legacy: bool) -> Rig {
        let staging = Arc::new(FakeStaging::default());
        let api = Arc::new(api);
        let (log, buf) = memory();
        Rig {
            intake: Intake::new(staging.clone(), api.clone(), log, legacy),
            staging,
            api,
            log: buf,
        }
    }

    /// 移动端的配置（有旧流程）。
    fn rig(api: FakeApi) -> Rig {
        rig_with(api, true)
    }

    impl Rig {
        fn discarded(&self) -> Vec<String> {
            self.staging.discarded.lock().unwrap().clone()
        }
        fn uploads(&self) -> usize {
            self.api.uploads.lock().unwrap().len()
        }
    }

    fn conn() -> Connection {
        Connection {
            base: "https://oryn.example.com".into(),
            token: "odt_secret".into(),
        }
    }

    fn events(b: &Buffer) -> Vec<String> {
        b.events()
            .iter()
            .map(|e| e["event"].as_str().unwrap().to_string())
            .collect()
    }

    const S1: &str = "1765400000000-1";
    const S2: &str = "1765400000000-2";
    const S3: &str = "1765400000000-3";
    const THREAD: &str = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab";

    fn intake(dir: &Path, id: &str, names: &[&str]) -> ShareIntake {
        let files = names
            .iter()
            .enumerate()
            .map(|(i, name)| {
                let path = dir.join(format!("{i}-{name}"));
                std::fs::write(&path, name.as_bytes()).unwrap();
                ShareFile {
                    path: path.to_string_lossy().into_owned(),
                    name: (*name).into(),
                    mime: "application/octet-stream".into(),
                    size: name.len() as u64,
                }
            })
            .collect();
        ShareIntake {
            id: id.into(),
            source: ShareSource::Share,
            text: Some("m7 share".into()),
            files,
            rejected: vec![ShareRejected {
                name: "huge.bin".into(),
                reason: "too_large".into(),
            }],
            target: None,
            note: None,
            maybe_sent_at: None,
        }
    }

    /// 旧页面（bridge < 15）：先上传到附件池再发旧形状，页面一收到就确认。
    #[tokio::test]
    async fn legacy_page_uploads_delivers_and_acks() {
        let dir = tempfile::tempdir().unwrap();
        let r = rig(FakeApi {
            fail_names: vec!["bad.png"],
            ..FakeApi::default()
        });
        // 未进入应用：先存着
        r.intake
            .received(intake(dir.path(), S1, &["m7.png", "bad.png"]));
        assert!(r.intake.has_incoming());
        // 页面还没就绪：不知道该发哪种形状，留在待下发里
        assert_eq!(r.intake.process(Some(&conn()), Lang::En).await, None);
        assert!(r.intake.has_incoming());
        assert_eq!(r.intake.page_ready(14), None);
        assert_eq!(r.uploads(), 0);

        // 页面就绪后上传并下发
        let event = r.intake.process(Some(&conn()), Lang::En).await.unwrap();
        assert_eq!(
            event,
            json!({"type": "share", "share": {
                "id": S1, "text": "m7 share",
                "attachments": [{"id": "att_0", "name": "m7.png", "size": 6}],
                "failed": [{"name": "huge.bin", "reason": "too_large"}, {"name": "bad.png", "reason": "upload"}]
            }})
        );
        let uploads = r.api.uploads.lock().unwrap().clone();
        assert_eq!(
            uploads,
            [(
                "odt_secret".to_string(),
                "m7.png".to_string(),
                b"m7.png".to_vec()
            )]
        );
        assert_eq!(r.api.pools.lock().unwrap().as_slice(), [Pool::Attachments]);
        assert_eq!(
            r.staging.toasts.lock().unwrap().as_slice(),
            ["Importing into Oryn…"]
        );
        // 页面确认前，每次 host_ready 重发同一事件（旧页面也认得旧形状，不再放回待下发）
        assert_eq!(r.intake.page_ready(14), Some(event.clone()));
        assert_eq!(r.intake.page_ready(15), Some(event));
        assert_eq!(r.intake.process(Some(&conn()), Lang::En).await, None);
        // 旧形状不能再按池导入
        assert_eq!(
            r.intake.import(&conn(), S1, Pool::Library).await,
            Err("unknown_share".into())
        );

        // 页面给的未知 id 不删任何东西
        assert!(!r.intake.ack("../../shared_prefs"));
        assert!(r.discarded().is_empty());
        assert!(r.intake.ack(S1));
        assert_eq!(r.discarded(), [S1]);
        assert_eq!(r.intake.page_ready(14), None);
        assert_eq!(
            events(&r.log),
            [
                "share.received",
                "share.upload_error",
                "share.uploaded",
                "share.delivered",
                "share.ack"
            ]
        );
        let ev = r.log.events();
        assert_eq!(ev[0]["source"], "share");
        assert_eq!(ev[0]["text"], true);
        assert_eq!(ev[0]["files"], 2);
        assert_eq!(ev[0]["target"], false);
        assert_eq!(ev[2]["count"], 1);
        assert_eq!(ev[2]["failed"], 2);
        assert_eq!(ev[3]["shape"], "legacy");
    }

    /// 新页面：先发元数据，页面选了落点才按池上传；导入可重复（换落点），确认之后才删暂存。
    #[tokio::test]
    async fn meta_share_imports_by_pool_then_acks() {
        let dir = tempfile::tempdir().unwrap();
        let r = rig(FakeApi {
            fail_names: vec!["bad.png"],
            ..FakeApi::default()
        });
        assert_eq!(r.intake.page_ready(15), None);
        let mut s = intake(dir.path(), S1, &["m7.png", "bad.png"]);
        s.source = ShareSource::Text;
        s.target = Some(ShareTarget {
            thread_id: THREAD.into(),
        });
        s.files[1].mime = String::new();
        r.intake.received(s);
        let event = r.intake.process(Some(&conn()), Lang::En).await.unwrap();
        assert_eq!(
            event,
            json!({"type": "share", "share": {
                "id": S1, "source": "text", "text": "m7 share",
                "files": [
                    {"name": "m7.png", "mime": "application/octet-stream", "size": 6},
                    {"name": "bad.png", "mime": "application/octet-stream", "size": 7}
                ],
                "rejected": [{"name": "huge.bin", "reason": "too_large"}],
                "target": {"threadId": THREAD}
            }})
        );
        // 下发元数据不上传、不弹「正在导入」
        assert_eq!(r.uploads(), 0);
        assert!(r.staging.toasts.lock().unwrap().is_empty());
        assert_eq!(r.intake.page_ready(15), Some(event));

        let got = r
            .intake
            .import(&conn(), S1, Pool::Attachments)
            .await
            .unwrap();
        assert_eq!(
            serde_json::to_value(&got).unwrap(),
            json!({
                "attachments": [{"id": "att_0", "name": "m7.png", "size": 6}],
                "failed": [{"name": "bad.png", "reason": "upload"}]
            })
        );
        // 导入后仍未确认：暂存还在，可以换个池再导入一次
        assert!(r.discarded().is_empty());
        let got = r.intake.import(&conn(), S1, Pool::Library).await.unwrap();
        assert_eq!(
            serde_json::to_value(&got).unwrap(),
            json!({
                "files": [{"id": "af_1", "name": "m7.png", "size": 6}],
                "failed": [{"name": "bad.png", "reason": "upload"}]
            })
        );
        assert_eq!(
            r.api.pools.lock().unwrap().as_slice(),
            [Pool::Attachments, Pool::Library]
        );
        // 附件池的上限问服务器，文件库是固定值
        assert_eq!(*r.api.limit_calls.lock().unwrap(), 1);
        assert!(r.discarded().is_empty());

        assert!(r.intake.ack(S1));
        assert_eq!(r.discarded(), [S1]);
        assert_eq!(r.intake.page_ready(15), None);
        // 确认之后这个 id 不再认
        assert_eq!(
            r.intake.import(&conn(), S1, Pool::Attachments).await,
            Err("unknown_share".into())
        );
        assert_eq!(
            events(&r.log),
            [
                "share.received",
                "share.delivered",
                "share.upload_error",
                "share.import",
                "share.upload_error",
                "share.import",
                "share.ack"
            ]
        );
        let ev = r.log.events();
        assert_eq!(ev[0]["source"], "text");
        assert_eq!(ev[0]["target"], true);
        assert_eq!(ev[1]["shape"], "meta");
        assert_eq!(ev[3]["pool"], "attachments");
        assert_eq!(ev[3]["ok"], 1);
        assert_eq!(ev[3]["failed"], 1);
        assert_eq!(ev[5]["pool"], "library");
    }

    /// 主人在选择页取消：不导入直接确认，暂存随即删掉。
    #[tokio::test]
    async fn cancel_acks_and_drops_staging() {
        let dir = tempfile::tempdir().unwrap();
        let r = rig(FakeApi::default());
        r.intake.page_ready(15);
        r.intake.received(intake(dir.path(), S1, &["m7.png"]));
        r.intake.process(Some(&conn()), Lang::En).await.unwrap();
        assert!(r.intake.ack(S1));
        assert_eq!(r.discarded(), [S1]);
        assert_eq!(r.uploads(), 0);
        assert!(r.intake.is_idle());
    }

    /// 页面给的 id 不是壳发出的、或还没下发：`unknown_share`，什么也不上传、不删。
    #[tokio::test]
    async fn unknown_share_id_is_rejected() {
        let dir = tempfile::tempdir().unwrap();
        let r = rig(FakeApi::default());
        r.intake.page_ready(15);
        r.intake.received(intake(dir.path(), S1, &["m7.png"]));
        // 收到了但还没下发
        assert_eq!(
            r.intake.import(&conn(), S1, Pool::Attachments).await,
            Err("unknown_share".into())
        );
        r.intake.process(Some(&conn()), Lang::En).await.unwrap();
        for id in ["../../shared_prefs", S2, ""] {
            assert_eq!(
                r.intake.import(&conn(), id, Pool::Attachments).await,
                Err("unknown_share".into())
            );
            assert!(!r.intake.ack(id));
        }
        assert!(r.discarded().is_empty());
        assert_eq!(r.uploads(), 0);
        // id 不合法的分享整个不收；落点线程 id 不合法时只去掉落点
        r.intake.received(intake(dir.path(), "short", &[]));
        assert!(r.discarded().is_empty());
        let mut s = intake(dir.path(), S2, &[]);
        s.target = Some(ShareTarget {
            thread_id: "../t/x".into(),
        });
        r.intake.received(s);
        assert_eq!(r.discarded(), [S1]);
        let ev = r.intake.process(Some(&conn()), Lang::En).await.unwrap();
        assert_eq!(ev["share"]["id"], S2);
        assert!(ev["share"].get("target").is_none());
    }

    /// 已按新形状下发，页面却换成旧页面（服务器回退）：放回待下发，改走旧流程。
    #[tokio::test]
    async fn meta_share_falls_back_when_page_downgrades() {
        let dir = tempfile::tempdir().unwrap();
        let r = rig(FakeApi::default());
        r.intake.page_ready(15);
        r.intake.received(intake(dir.path(), S1, &["m7.png"]));
        let meta = r.intake.process(Some(&conn()), Lang::En).await.unwrap();
        assert!(meta["share"].get("attachments").is_none());
        assert_eq!(r.intake.page_ready(14), None);
        assert!(r.intake.has_incoming());
        let legacy = r.intake.process(Some(&conn()), Lang::En).await.unwrap();
        assert_eq!(legacy["share"]["attachments"][0]["id"], "att_0");
        assert!(r.discarded().is_empty());
    }

    /// 没有连接（调试构建的端到端打开没有配对）：新形状照样下发元数据；旧形状要上传，留在待下发里不丢。
    #[tokio::test]
    async fn share_without_connection_delivers_meta_and_keeps_legacy() {
        let dir = tempfile::tempdir().unwrap();
        let r = rig(FakeApi::default());
        r.intake.page_ready(14);
        r.intake.received(intake(dir.path(), S1, &["m7.png"]));
        assert_eq!(r.intake.process(None, Lang::En).await, None);
        assert!(r.intake.has_incoming());
        assert_eq!(r.uploads(), 0);

        r.intake.page_ready(15);
        let meta = r.intake.process(None, Lang::En).await.unwrap();
        assert_eq!(meta["share"]["id"], S1);
        assert!(meta["share"].get("attachments").is_none());
        assert!(!r.intake.has_incoming());
        assert_eq!(r.uploads(), 0);
    }

    #[tokio::test]
    async fn newer_share_replaces_older() {
        let dir = tempfile::tempdir().unwrap();
        let r = rig(FakeApi::default());
        r.intake.page_ready(14);
        r.intake.received(intake(dir.path(), S1, &[]));
        r.intake.received(intake(dir.path(), S2, &[]));
        assert_eq!(r.discarded(), [S1]);
        let ev = r.intake.process(Some(&conn()), Lang::ZhCn).await.unwrap();
        assert_eq!(ev["share"]["id"], S2);
        // 只有文字：不弹「正在导入」
        assert!(r.staging.toasts.lock().unwrap().is_empty());
        // 待确认时又来一次：旧的作废
        r.intake.received(intake(dir.path(), S3, &[]));
        assert_eq!(r.discarded(), [S1, S2]);
        assert_eq!(r.intake.page_ready(14), None);
        // 新形状待确认（可能正在导入）时来新的：同样作废，旧 id 不能再导入
        r.intake.page_ready(15);
        r.intake.process(Some(&conn()), Lang::ZhCn).await.unwrap();
        r.intake.received(intake(dir.path(), S1, &[]));
        assert_eq!(r.discarded(), [S1, S2, S3]);
        assert_eq!(
            r.intake.import(&conn(), S3, Pool::Attachments).await,
            Err("unknown_share".into())
        );

        // 上传期间又来新的：上传完的那份作废，不下发
        let out = |id: &str| ShareOut {
            id: id.into(),
            text: None,
            attachments: vec![],
            failed: vec![],
            source: ShareSource::Share,
        };
        let mut shares = Shares::default();
        shares.receive(intake(dir.path(), "a", &[]));
        let (_, ga) = shares.take_incoming().unwrap();
        shares.receive(intake(dir.path(), "b", &[]));
        assert_eq!(shares.set_legacy(out("a"), ga), Err("a".into()));
        assert!(shares.has_incoming());

        // 代码审查第 4 条：新分享也已被取走上传（incoming 又空了），旧的大文件后完成也必须作废
        let mut shares = Shares::default();
        shares.receive(intake(dir.path(), "a", &[]));
        let (_, ga) = shares.take_incoming().unwrap();
        shares.receive(intake(dir.path(), "b", &[]));
        let (b, gb) = shares.take_incoming().unwrap();
        assert!(!shares.has_incoming());
        // b 尚在上传时 a 先完成
        assert_eq!(shares.set_legacy(out("a"), ga), Err("a".into()));
        assert!(shares.ready_event().is_none());
        // b 完成并被页面确认之后 a 才完成
        assert_eq!(shares.set_meta(b, gb), Ok(()));
        assert!(shares.importable("b").is_some());
        assert!(shares.ack("b"));
        assert_eq!(shares.set_legacy(out("a"), ga), Err("a".into()));
        assert!(shares.ready_event().is_none());
    }

    /// iOS 扩展存下的待处理分享：同一个 id 再来（重新扫描组容器）不动槽；被更新的取代时不删组容器里的目录，
    /// 槽空出来之后下一次扫描再发。
    #[tokio::test]
    async fn extension_shares_survive_replacement() {
        let dir = tempfile::tempdir().unwrap();
        let r = rig(FakeApi::default());
        r.intake.page_ready(15);
        let ext = |id: &str| {
            let mut s = intake(dir.path(), id, &["a.txt"]);
            s.source = ShareSource::Extension;
            s.note = Some("记一下".into());
            s.maybe_sent_at = Some(1_766_707_200_000);
            s
        };
        assert!(r.intake.is_idle());
        r.intake.received(ext(S1));
        let first = r.intake.process(None, Lang::En).await.unwrap();
        assert_eq!(first["share"]["source"], "extension");
        assert_eq!(first["share"]["note"], "记一下");
        assert_eq!(first["share"]["maybeSentAt"], 1_766_707_200_000_i64);
        // 扫描又发来同一个：不作废、不重发
        r.intake.received(ext(S1));
        assert!(!r.intake.has_incoming());
        assert_eq!(r.intake.page_ready(15), Some(first));
        // 第二个待处理分享取代它：不删 S1 的目录
        r.intake.received(ext(S2));
        assert!(r.discarded().is_empty());
        r.intake.process(None, Lang::En).await.unwrap();
        assert!(!r.intake.is_idle());
        assert!(r.intake.ack(S2));
        assert_eq!(r.discarded(), [S2]);
        assert!(r.intake.is_idle());
        // 系统分享面板来的照旧作废
        r.intake.received(intake(dir.path(), S3, &[]));
        r.intake.received(ext(S1));
        assert_eq!(r.discarded(), [S2, S3]);
        assert_eq!(
            events(&r.log)
                .iter()
                .filter(|e| *e == "share.received")
                .count(),
            4
        );
    }

    /// 桌面（没有旧流程）：bridge < 15 的页面不处理分享事件，分享一直留在待下发里，不上传。
    #[tokio::test]
    async fn desktop_waits_for_new_page() {
        let dir = tempfile::tempdir().unwrap();
        let r = rig_with(FakeApi::default(), false);
        r.intake.received(intake(dir.path(), S1, &["m7.png"]));
        r.intake.page_ready(14);
        assert_eq!(r.intake.process(Some(&conn()), Lang::En).await, None);
        assert!(r.intake.has_incoming());
        assert_eq!(r.uploads(), 0);
        // 已按新形状下发、页面又换成旧页面：放回待下发，同样不上传
        r.intake.page_ready(15);
        assert!(r.intake.process(Some(&conn()), Lang::En).await.is_some());
        assert_eq!(r.intake.page_ready(13), None);
        assert_eq!(r.intake.process(Some(&conn()), Lang::En).await, None);
        assert!(r.intake.has_incoming());
        assert_eq!(r.uploads(), 0);
        assert!(r.staging.toasts.lock().unwrap().is_empty());
    }

    /// 桌面的路径：只收可读的普通文件，同一路径只收一次，至多 20 个；只记路径不拷贝。
    #[test]
    fn desktop_paths_are_checked_and_capped() {
        let dir = tempfile::tempdir().unwrap();
        let mut paths: Vec<PathBuf> = Vec::new();
        for i in 0..22 {
            let p = dir.path().join(format!("f{i:02}.PNG"));
            std::fs::write(&p, b"x").unwrap();
            paths.push(p);
        }
        let missing = dir.path().join("gone.txt");
        let sub = dir.path().join("folder");
        std::fs::create_dir(&sub).unwrap();
        // 重复的路径、目录与不存在的文件排在前面：不占名额
        let mut input = vec![paths[0].clone(), sub, missing, paths[0].clone()];
        input.extend(paths.iter().skip(1).cloned());
        let id = desktop_id(1_765_400_000_000);
        assert!(valid_share_id(&id), "{id}");
        assert_ne!(desktop_id(1), desktop_id(1));
        let s = from_paths(id.clone(), ShareSource::Open, Some("  ".into()), &input);
        assert_eq!(s.id, id);
        assert_eq!(s.source, ShareSource::Open);
        assert_eq!(s.text, None);
        assert_eq!(s.files.len(), MAX_FILES);
        assert_eq!(s.files[0].name, "f00.PNG");
        assert_eq!(s.files[0].mime, "image/png");
        assert_eq!(s.files[0].size, 1);
        assert_eq!(s.files[0].path, paths[0].to_string_lossy());
        let rejected: Vec<(&str, &str)> = s
            .rejected
            .iter()
            .map(|r| (r.name.as_str(), r.reason.as_str()))
            .collect();
        assert_eq!(
            rejected,
            [
                ("folder", "unreadable"),
                ("gone.txt", "unreadable"),
                ("f20.PNG", "too_many"),
                ("f21.PNG", "too_many"),
            ]
        );
        assert_eq!(mime_for("a.tar.gz"), "application/octet-stream");
        assert_eq!(mime_for("README"), "application/octet-stream");
        assert_eq!(mime_for("x.Md"), "text/markdown");
        // 只有文字（服务菜单）
        let t = from_paths(desktop_id(2), ShareSource::Service, Some("hi".into()), &[]);
        assert_eq!(t.text.as_deref(), Some("hi"));
        assert!(t.files.is_empty() && t.rejected.is_empty());
    }

    /// 导入时按落点的池核大小：文件库 100 MiB，附件池问服务器（问不到不预检）；超限与已删掉的文件不上传。
    #[tokio::test]
    async fn import_checks_pool_limits() {
        let dir = tempfile::tempdir().unwrap();
        let big = dir.path().join("big.bin");
        std::fs::File::create(&big)
            .unwrap()
            .set_len(LIBRARY_MAX_BYTES + 1)
            .unwrap();
        let small = dir.path().join("small.txt");
        std::fs::write(&small, b"0123456789AB").unwrap();
        let gone = dir.path().join("gone.txt");
        std::fs::write(&gone, b"x").unwrap();
        let share = || {
            from_paths(
                desktop_id(1_765_400_000_003),
                ShareSource::Open,
                None,
                &[big.clone(), small.clone(), gone.clone()],
            )
        };
        let r = rig_with(
            FakeApi {
                limit: Some(Ok(10)),
                ..FakeApi::default()
            },
            false,
        );
        r.intake.page_ready(16);
        let s = share();
        let id = s.id.clone();
        r.intake.received(s);
        r.intake.process(Some(&conn()), Lang::En).await.unwrap();
        // 选落点期间文件被删了
        std::fs::remove_file(&gone).unwrap();
        let got = r.intake.import(&conn(), &id, Pool::Library).await.unwrap();
        assert_eq!(
            serde_json::to_value(&got).unwrap(),
            json!({
                "files": [{"id": "af_0", "name": "small.txt", "size": 12}],
                "failed": [
                    {"name": "big.bin", "reason": "too_large"},
                    {"name": "gone.txt", "reason": "unreadable"}
                ]
            })
        );
        // 附件池：服务器说 10 字节，small 也超了
        let got = r
            .intake
            .import(&conn(), &id, Pool::Attachments)
            .await
            .unwrap();
        assert_eq!(got.attachments, Some(vec![]));
        assert_eq!(got.failed.len(), 3);
        assert_eq!(got.failed[1].reason, "too_large");
        assert_eq!(r.uploads(), 1);

        // 服务器的上限问不到：不预检，交给服务器
        std::fs::write(&gone, b"x").unwrap();
        let r = rig_with(
            FakeApi {
                limit: Some(Err(404)),
                ..FakeApi::default()
            },
            false,
        );
        r.intake.page_ready(16);
        let s = share();
        let id = s.id.clone();
        r.intake.received(s);
        r.intake.process(None, Lang::En).await.unwrap();
        std::fs::File::create(&big).unwrap().set_len(1).unwrap();
        let got = r
            .intake
            .import(&conn(), &id, Pool::Attachments)
            .await
            .unwrap();
        assert_eq!(got.attachments.unwrap().len(), 3);
        assert!(got.failed.is_empty());
        assert!(events(&r.log).contains(&"share.limits_error".to_string()));
    }

    fn target(kind: &str, thread: Option<&str>, title: &str) -> IntakeTarget {
        IntakeTarget {
            kind: kind.into(),
            thread_id: thread.map(str::to_string),
            title: title.into(),
            avatar: json!({"kind": "thread", "icon": "🦊", "color": "teal"}),
        }
    }

    #[test]
    fn intake_shortcuts_take_first_valid_threads() {
        let t = |n: u8| format!("T-01932f6e-8d1a-7c3b-9f2e-0123456789{n:02x}");
        let targets = vec![
            // 主线还没创建：没有线程，跳过
            target("assistant", None, "Assistant"),
            target("thread", Some(&t(1)), "  一  "),
            target("thread", Some("T-../../x"), "bad id"),
            target("weird", Some(&t(2)), "unknown kind"),
            target("thread", Some(&t(3)), "   "),
            target("thread", Some(&t(1)), "dup"),
            target("bot", Some(&t(4)), &"长".repeat(100)),
            target("space", Some(&t(5)), "Space"),
            target("thread", Some(&t(6)), "four"),
            target("thread", Some(&t(7)), "five"),
        ];
        let got = intake_shortcuts(&targets, INTAKE_SHORTCUTS);
        let ids: Vec<&str> = got.iter().map(|s| s.thread_id.as_str()).collect();
        assert_eq!(ids, [t(1), t(4), t(5), t(6)]);
        assert_eq!(got[0].title, "一");
        assert_eq!(got[0].kind, "thread");
        assert_eq!(got[1].title.chars().count(), 64);
        assert_eq!(got[1].kind, "bot");
        assert_eq!(got[0].avatar["icon"], "🦊");
        // iOS 的建议行上限更高：同样的规则取到所有合法的
        let got = intake_shortcuts(&targets, INTAKE_SUGGESTIONS);
        assert_eq!(got.len(), 5);
        assert_eq!(got[4].thread_id, t(7));
        // 页面给的 IntakeTarget 带的其余字段忽略
        let parsed: IntakeTarget = serde_json::from_value(json!({
            "kind": "space", "threadId": THREAD, "spaceId": "S-x", "title": "S",
            "avatar": {"kind": "system"}, "pool": "library"
        }))
        .unwrap();
        assert_eq!(parsed.thread_id.as_deref(), Some(THREAD));
    }
}
