//! 桌面端本机 Agent：从所连服务器取同版本的 orbd，以设备令牌登记「绑定到本设备的 runner」，
//! 把 `orbd run --runner --managed --any-dir --terminal` 作为子进程托管，线程在这台电脑的任意目录上运行。
//!
//! - 令牌不落盘：每次拉起都调 `ensure_device_runner` 换发新令牌，只经环境变量 `ORYN_RUNNER_TOKEN` 交给子进程。
//! - 随 App 存活：子进程的 stdin 是壳持有的管道，`--managed` 的 orbd 在 stdin 关闭时退出，所以本进程无论怎样
//!   结束（含崩溃）orbd 都会跟着停；正常退出与重启前 [`release`] 先丢掉 stdin。
//! - 令牌被服务器拒绝（runner 已被删除、设备已吊销）时 orbd 以退出码 3 结束：这里随之关掉本机 Agent。
//! - 其余异常退出与请求失败按 1、2、4 … 60 秒退避重来；连续运行满 60 秒清零退避。
//!
//! 页面只能开关它、读状态：命令不接收页面给的路径或程序，orbd 只连到已配对的服务器。

use std::collections::VecDeque;
use std::path::Path;
use std::process::Stdio;
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::{Duration, Instant};

use serde::Serialize;
use serde_json::{json, Value};
use tauri::{AppHandle, Manager as _};
use tokio::io::AsyncBufReadExt;
use tokio::sync::{oneshot, watch};

use crate::api::{self, RunnerDistPlatform};
use crate::eventlog;
use crate::host::{self, Desktop};

/// orbd 的参数：runner 形态、随父进程退出、任意绝对目录、终端面板。
const ORBD_ARGS: [&str; 5] = ["run", "--runner", "--managed", "--any-dir", "--terminal"];
/// orbd 在令牌被拒绝时的退出码（`--managed`）。
const EXIT_UNAUTHORIZED: i32 = 3;
/// 关闭时等 orbd 优雅停止（停掉在跑的回合）的上限，之后强杀。
const STOP_GRACE: Duration = Duration::from_secs(25);
/// 连续运行这么久之后再退出，退避从头算。
const STABLE_RUN: Duration = Duration::from_secs(60);
/// 退避上限。
const BACKOFF_CAP_SECS: u64 = 60;
/// 只留 stderr 的末尾几行（失败时取最后一行给页面看）。
const STDERR_LINES: usize = 40;
/// orbd 缓存目录（`<app_data_dir>/local-agent`）。
const CACHE_DIR: &str = "local-agent";
/// Windows：子进程不弹控制台窗口。
#[cfg(windows)]
const CREATE_NO_WINDOW: u32 = 0x0800_0000;

/// `host_local_agent` / `host_local_agent_set` 的返回值。
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct LocalAgentInfo {
    pub enabled: bool,
    /// `unsupported` | `off` | `starting` | `running` | `failed`
    pub state: &'static str,
    /// `unsupported` 时：`platform`（这台电脑的系统或芯片没有 orbd 构建）| `server`（服务器没有分发本平台的 orbd）。
    #[serde(skip_serializing_if = "Option::is_none")]
    pub reason: Option<&'static str>,
    /// `failed` 时：orbd 最后一行 stderr 或请求错误。
    #[serde(skip_serializing_if = "Option::is_none")]
    pub message: Option<String>,
}

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
enum Phase {
    #[default]
    Off,
    Starting,
    Running,
    Failed,
    Unsupported,
}

impl Phase {
    fn as_str(self) -> &'static str {
        match self {
            Phase::Off => "off",
            Phase::Starting => "starting",
            Phase::Running => "running",
            Phase::Failed => "failed",
            Phase::Unsupported => "unsupported",
        }
    }
}

/// 在跑的 orbd。
struct Child {
    seq: u64,
    /// 正在运行的二进制的摘要：服务器升级后清单里的不同，就换新的。
    sha256: String,
    /// 丢掉 = 让 orbd 停下。
    stdin: Option<tokio::process::ChildStdin>,
    /// 优雅停止超时后强杀。
    kill: Option<oneshot::Sender<()>>,
    exited: watch::Receiver<bool>,
    /// 是我们要求停的（关闭、换版本、退出）：退出后不重启。
    stopping: bool,
}

#[derive(Default)]
struct Inner {
    phase: Phase,
    reason: Option<&'static str>,
    message: Option<String>,
    child: Option<Child>,
    /// 启动流程（含失败后的退避重试）；新的启动、关闭都先中止它。
    starter: Option<tauri::async_runtime::JoinHandle<()>>,
    /// 启动代次：中止旧流程后它在最后一步（拉起子进程）前发现自己过期就放弃。
    gen: u64,
    child_seq: u64,
    /// 连续失败次数（决定下一次退避）。
    failures: u32,
}

/// 本机 Agent 的进程级状态（[`Desktop::local_agent`]）。
#[derive(Default)]
pub struct Manager {
    inner: Mutex<Inner>,
}

impl Manager {
    fn lock(&self) -> MutexGuard<'_, Inner> {
        self.inner.lock().unwrap_or_else(|e| e.into_inner())
    }
}

/// 服务器分发 orbd 用的平台名；Oryn Core 没有构建的平台（Intel Mac、Windows arm64 等）为 `None`。
pub fn dist_platform() -> Option<&'static str> {
    platform_of(std::env::consts::OS, std::env::consts::ARCH)
}

fn platform_of(os: &str, arch: &str) -> Option<&'static str> {
    match (os, arch) {
        ("linux", "x86_64") => Some("linux-x64"),
        ("linux", "aarch64") => Some("linux-arm64"),
        ("macos", "aarch64") => Some("darwin-arm64"),
        ("windows", "x86_64") => Some("windows-x64"),
        _ => None,
    }
}

/// 缓存文件名：`orbd-<摘要前 16 位>`（Windows 加 `.exe`）。
fn cache_name(sha256: &str) -> String {
    format!(
        "orbd-{}{}",
        sha256[..16].to_ascii_lowercase(),
        std::env::consts::EXE_SUFFIX
    )
}

/// 清单里的摘要要是 64 位十六进制（它会进文件名）。
fn valid_sha256(s: &str) -> bool {
    s.len() == 64 && s.bytes().all(|b| b.is_ascii_hexdigit())
}

/// 第 `n` 次（从 0 起）连续失败后的退避：1、2、4 … 封顶 60 秒。
fn backoff(n: u32) -> Duration {
    Duration::from_secs(
        1u64.checked_shl(n)
            .unwrap_or(u64::MAX)
            .min(BACKOFF_CAP_SECS),
    )
}

/// 当前状态（`enabled` 取配置）。
pub async fn info(d: &Desktop) -> LocalAgentInfo {
    let enabled = d.core.lock().await.config().local_agent;
    snapshot(&d.local_agent, enabled)
}

fn snapshot(m: &Manager, enabled: bool) -> LocalAgentInfo {
    if dist_platform().is_none() {
        return LocalAgentInfo {
            enabled,
            state: Phase::Unsupported.as_str(),
            reason: Some("platform"),
            message: None,
        };
    }
    let g = m.lock();
    LocalAgentInfo {
        enabled,
        state: g.phase.as_str(),
        reason: g.reason,
        message: g.message.clone(),
    }
}

/// 打开 / 关闭（设置页的开关；执行位置里第一次「选择文件夹…」时由页面打开）。
/// 打开只记配置并在后台启动，立即交回 `starting`；关闭等 orbd 停下（至多 25 秒后强杀）再交回。
pub async fn set_enabled(app: &AppHandle, d: &Arc<Desktop>, on: bool) -> LocalAgentInfo {
    if d.smoke || dist_platform().is_none() {
        return info(d).await;
    }
    d.core.lock().await.update_config(|c| c.local_agent = on);
    if on {
        let idle = {
            let mut g = d.local_agent.lock();
            g.failures = 0;
            g.child.is_none()
        };
        if idle {
            transition(app, &d.local_agent, Phase::Starting, None, None, json!({}));
        }
        spawn_start(app, d.clone(), Duration::ZERO);
    } else {
        cancel_start(&d.local_agent);
        stop_child(&d.local_agent).await;
        transition(
            app,
            &d.local_agent,
            Phase::Off,
            None,
            None,
            json!({"reason": "user"}),
        );
    }
    info(d).await
}

/// 页面就绪（`host_ready`）时调用：开着就确保 orbd 在跑、且与服务器分发的是同一版本（服务器升级了就换）。
pub fn reconcile(app: &AppHandle, d: Arc<Desktop>) {
    if d.smoke {
        return;
    }
    {
        let g = d.local_agent.lock();
        // 正在准备（多半在下载）：不打断
        if g.phase == Phase::Starting
            && g.starter.as_ref().is_some_and(|h| !h.inner().is_finished())
        {
            return;
        }
    }
    spawn_start(app, d, Duration::ZERO);
}

/// 进程退出 / 重启前：丢掉 stdin（orbd 随之优雅停止），不等待。
pub fn release(d: &Desktop) {
    let mut g = d.local_agent.lock();
    g.gen += 1;
    if let Some(h) = g.starter.take() {
        h.abort();
    }
    if let Some(c) = g.child.as_mut() {
        c.stopping = true;
        c.stdin = None;
    }
}

/// 中止在途的启动流程（含退避中的重试）。
fn cancel_start(m: &Manager) {
    let mut g = m.lock();
    g.gen += 1;
    if let Some(h) = g.starter.take() {
        h.abort();
    }
}

/// 中止在途的启动流程，`delay` 之后从头启动；失败时在同一个任务里按退避重试。
fn spawn_start(app: &AppHandle, d: Arc<Desktop>, delay: Duration) {
    let app = app.clone();
    let task = d.clone();
    let mut g = d.local_agent.lock();
    if let Some(h) = g.starter.take() {
        h.abort();
    }
    g.gen += 1;
    let gen = g.gen;
    g.starter = Some(tauri::async_runtime::spawn(async move {
        let mut delay = delay;
        loop {
            if !delay.is_zero() {
                tokio::time::sleep(delay).await;
            }
            match start(&app, &task, gen).await {
                Some(next) => delay = next,
                None => break,
            }
        }
    }));
}

/// 启动一次；需要稍后重试时交回退避时长。
async fn start(app: &AppHandle, d: &Arc<Desktop>, gen: u64) -> Option<Duration> {
    let m = &d.local_agent;
    let (enabled, conn) = {
        let core = d.core.lock().await;
        (core.config().local_agent, core.connection())
    };
    if !enabled {
        return None;
    }
    let Some(conn) = conn else {
        if m.lock().child.is_none() {
            transition(app, m, Phase::Off, None, None, json!({}));
        }
        return None;
    };
    let Some(platform) = dist_platform() else {
        transition(
            app,
            m,
            Phase::Unsupported,
            Some("platform"),
            None,
            json!({}),
        );
        return None;
    };
    let dist = match api::runner_dist(&conn.base, &conn.token).await {
        Ok(v) => v,
        Err(e) => return fail(app, m, gen, e.to_string()),
    };
    let found: Option<(String, RunnerDistPlatform)> = dist.and_then(|dist| {
        let p = dist
            .platforms
            .into_iter()
            .find(|p| p.platform == platform)?;
        Some((dist.version, p))
    });
    let Some((version, p)) = found else {
        d.core.lock().await.update_config(|c| c.local_agent = false);
        transition(app, m, Phase::Unsupported, Some("server"), None, json!({}));
        return None;
    };
    if !valid_sha256(&p.sha256) {
        return fail(app, m, gen, "invalid runner manifest".into());
    }
    {
        let g = m.lock();
        if g.child
            .as_ref()
            .is_some_and(|c| !c.stopping && c.sha256.eq_ignore_ascii_case(&p.sha256))
        {
            return None;
        }
    }
    // 服务器升级了（或旧的正在停）：先停旧的再起新的
    stop_child(m).await;
    transition(app, m, Phase::Starting, None, None, json!({}));

    let dir = match app.path().app_data_dir() {
        Ok(dir) => dir.join(CACHE_DIR),
        Err(e) => return fail(app, m, gen, e.to_string()),
    };
    let bin = dir.join(cache_name(&p.sha256));
    if !bin.is_file() {
        if let Err(e) = api::download_runner(&conn.base, &conn.token, &p, &bin).await {
            return fail(app, m, gen, e.to_string());
        }
        prune(&dir, &bin);
    }
    let runner = match api::ensure_device_runner(&conn.base, &conn.token).await {
        Ok(r) => r,
        Err(e) => return fail(app, m, gen, e.to_string()),
    };
    match launch(app, d, gen, &bin, &conn.base, &runner.token, &p.sha256) {
        Ok(true) => {
            transition(
                app,
                m,
                Phase::Running,
                None,
                None,
                json!({"runnerId": runner.runner_id, "version": version}),
            );
            None
        }
        Ok(false) => None,
        Err(e) => fail(app, m, gen, e),
    }
}

/// 记一次失败，交回下一次的退避。流程已过期（被新的启动或关闭取代）时不改状态、不重试。
fn fail(app: &AppHandle, m: &Manager, gen: u64, message: String) -> Option<Duration> {
    let delay = {
        let mut g = m.lock();
        if g.gen != gen {
            return None;
        }
        let n = g.failures;
        g.failures = g.failures.saturating_add(1);
        backoff(n)
    };
    transition(app, m, Phase::Failed, None, Some(message), json!({}));
    Some(delay)
}

/// 删掉缓存目录里其它版本的 orbd（下载新版本之后）。
fn prune(dir: &Path, keep: &Path) {
    let Ok(entries) = std::fs::read_dir(dir) else {
        return;
    };
    for e in entries.flatten() {
        let path = e.path();
        if path != keep && e.file_name().to_string_lossy().starts_with("orbd-") {
            let _ = std::fs::remove_file(path);
        }
    }
}

/// 拉起 orbd。在锁内核对代次并登记子进程，关闭流程因此不会漏掉刚拉起的进程；代次过期时不拉起，交回 `false`。
#[allow(clippy::too_many_arguments)]
fn launch(
    app: &AppHandle,
    d: &Arc<Desktop>,
    gen: u64,
    bin: &Path,
    base: &str,
    token: &str,
    sha256: &str,
) -> Result<bool, String> {
    let mut g = d.local_agent.lock();
    if g.gen != gen {
        return Ok(false);
    }
    let mut cmd = tokio::process::Command::new(bin);
    cmd.args(ORBD_ARGS)
        .env("ORYN_URL", base)
        .env("ORYN_RUNNER_TOKEN", token)
        .stdin(Stdio::piped())
        .stdout(Stdio::null())
        .stderr(Stdio::piped());
    #[cfg(windows)]
    cmd.creation_flags(CREATE_NO_WINDOW);
    let mut child = cmd.spawn().map_err(|e| e.to_string())?;
    let stdin = child.stdin.take();
    let tail: Arc<Mutex<VecDeque<String>>> = Default::default();
    let reader = child
        .stderr
        .take()
        .map(|s| tauri::async_runtime::spawn(read_tail(s, tail.clone())));
    g.child_seq += 1;
    let seq = g.child_seq;
    let (kill_tx, kill_rx) = oneshot::channel();
    let (exit_tx, exit_rx) = watch::channel(false);
    g.child = Some(Child {
        seq,
        sha256: sha256.to_string(),
        stdin,
        kill: Some(kill_tx),
        exited: exit_rx,
        stopping: false,
    });
    drop(g);
    tauri::async_runtime::spawn(watch_child(
        app.clone(),
        d.clone(),
        seq,
        child,
        kill_rx,
        exit_tx,
        reader,
        tail,
    ));
    Ok(true)
}

/// 读 orbd 的 stderr，只留末尾 [`STDERR_LINES`] 行。
async fn read_tail(stderr: tokio::process::ChildStderr, tail: Arc<Mutex<VecDeque<String>>>) {
    let mut lines = tokio::io::BufReader::new(stderr).lines();
    while let Ok(Some(line)) = lines.next_line().await {
        let mut t = tail.lock().unwrap_or_else(|e| e.into_inner());
        if t.len() == STDERR_LINES {
            t.pop_front();
        }
        t.push_back(line);
    }
}

/// 等 orbd 退出并决定下一步：我们要求停的 → 什么也不做；退出码 3 → 关掉本机 Agent；其余 → 失败并退避重来。
#[allow(clippy::too_many_arguments)]
async fn watch_child(
    app: AppHandle,
    d: Arc<Desktop>,
    seq: u64,
    mut child: tokio::process::Child,
    kill: oneshot::Receiver<()>,
    exited: watch::Sender<bool>,
    reader: Option<tauri::async_runtime::JoinHandle<()>>,
    tail: Arc<Mutex<VecDeque<String>>>,
) {
    let started = Instant::now();
    let status = tokio::select! {
        s = child.wait() => s,
        Ok(()) = kill => {
            let _ = child.start_kill();
            child.wait().await
        }
    };
    // 孙进程可能还握着 stderr：最多再等 1 秒读完最后几行
    if let Some(r) = reader {
        let _ = tokio::time::timeout(Duration::from_secs(1), r).await;
    }
    let m = &d.local_agent;
    let stopping = {
        let mut g = m.lock();
        if g.child.as_ref().map(|c| c.seq) != Some(seq) {
            return;
        }
        g.child.take().is_some_and(|c| c.stopping)
    };
    // 先摘掉子进程再通知：关闭流程醒来时看到的已经是「没有在跑的」
    let _ = exited.send(true);
    if stopping {
        return;
    }
    let code = status.as_ref().ok().and_then(|s| s.code());
    if code == Some(EXIT_UNAUTHORIZED) {
        // 服务器上已删除这台 runner（或设备已吊销）：关掉，等用户重新打开
        cancel_start(m);
        d.core.lock().await.update_config(|c| c.local_agent = false);
        transition(
            &app,
            m,
            Phase::Off,
            None,
            None,
            json!({"reason": "unauthorized"}),
        );
        return;
    }
    let message = tail
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .back()
        .cloned()
        .unwrap_or_else(|| match &status {
            Ok(s) => format!("orbd exited: {s}"),
            Err(e) => format!("orbd: {e}"),
        });
    let delay = {
        let mut g = m.lock();
        if started.elapsed() >= STABLE_RUN {
            g.failures = 0;
        }
        let n = g.failures;
        g.failures = g.failures.saturating_add(1);
        backoff(n)
    };
    transition(&app, m, Phase::Failed, None, Some(message), json!({}));
    spawn_start(&app, d.clone(), delay);
}

/// 让在跑的 orbd 停下并等它退出：丢掉 stdin，至多等 [`STOP_GRACE`]，仍在就强杀。没有在跑的立即返回。
async fn stop_child(m: &Manager) {
    let mut exited = {
        let mut g = m.lock();
        let Some(c) = g.child.as_mut() else { return };
        c.stopping = true;
        c.stdin = None;
        c.exited.clone()
    };
    let graceful = tokio::time::timeout(STOP_GRACE, exited.wait_for(|v| *v))
        .await
        .is_ok();
    if !graceful {
        let kill = m.lock().child.as_mut().and_then(|c| c.kill.take());
        if let Some(k) = kill {
            let _ = k.send(());
        }
        let _ = exited.wait_for(|v| *v).await.map(|_| ());
    }
}

/// 改状态；有变化时通知页面（`localAgent` 事件）并记事件日志 `localagent`（不记令牌）。
fn transition(
    app: &AppHandle,
    m: &Manager,
    phase: Phase,
    reason: Option<&'static str>,
    message: Option<String>,
    extra: Value,
) {
    let reason = reason.filter(|_| phase == Phase::Unsupported);
    let message = message.filter(|_| phase == Phase::Failed);
    {
        let mut g = m.lock();
        if g.phase == phase && g.reason == reason && g.message == message {
            return;
        }
        g.phase = phase;
        g.reason = reason;
        g.message = message.clone();
    }
    let mut fields = json!({"state": phase.as_str()});
    if let Some(r) = reason {
        fields["reason"] = json!(r);
    }
    if let Some(msg) = message {
        fields["message"] = json!(msg);
    }
    if let Value::Object(extra) = extra {
        for (k, v) in extra {
            fields[k] = v;
        }
    }
    eventlog::log("localagent", fields);
    host::emit(app, json!({"type": "localAgent"}));
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn dist_platform_for_this_target() {
        let want = if cfg!(all(target_os = "linux", target_arch = "x86_64")) {
            Some("linux-x64")
        } else if cfg!(all(target_os = "linux", target_arch = "aarch64")) {
            Some("linux-arm64")
        } else if cfg!(all(target_os = "macos", target_arch = "aarch64")) {
            Some("darwin-arm64")
        } else if cfg!(all(target_os = "windows", target_arch = "x86_64")) {
            Some("windows-x64")
        } else {
            None
        };
        assert_eq!(dist_platform(), want);
        assert_eq!(platform_of("macos", "x86_64"), None);
        assert_eq!(platform_of("windows", "aarch64"), None);
    }

    #[test]
    fn cache_file_name() {
        let sha = "ABCDEF0123456789".to_string() + &"0".repeat(48);
        assert!(valid_sha256(&sha));
        assert!(!valid_sha256("../../etc/passwd"));
        assert!(!valid_sha256(&"g".repeat(64)));
        let name = format!("orbd-abcdef0123456789{}", std::env::consts::EXE_SUFFIX);
        assert_eq!(cache_name(&sha), name);
        if cfg!(windows) {
            assert!(cache_name(&sha).ends_with(".exe"));
        }
    }

    #[test]
    fn backoff_sequence() {
        let secs: Vec<u64> = (0..8).map(|n| backoff(n).as_secs()).collect();
        assert_eq!(secs, [1, 2, 4, 8, 16, 32, 60, 60]);
        assert_eq!(backoff(200).as_secs(), 60);
    }

    #[test]
    fn info_shape() {
        let m = Manager::default();
        {
            let mut g = m.lock();
            g.phase = Phase::Failed;
            g.message = Some("boom".into());
        }
        let v = serde_json::to_value(snapshot(&m, true)).unwrap();
        if dist_platform().is_some() {
            assert_eq!(
                v,
                json!({"enabled": true, "state": "failed", "message": "boom"})
            );
        } else {
            assert_eq!(
                v,
                json!({"enabled": true, "state": "unsupported", "reason": "platform"})
            );
        }
    }
}
