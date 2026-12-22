//! 健康数据（M57，docs/plan-m57.md）：iOS 插件从 HealthKit 读出每日汇总，这里凭设备令牌上传到已配对的服务器。
//!
//! 开关按服务器记在插件里：换了服务器就不再同步，也不会把数据发给没有为它开启过的服务器。服务器回
//! `health_consent_required`（主人在别处撤回了同意）时本机随即停止读取。

use serde::Serialize;
#[cfg(any(test, target_os = "ios"))]
use tauri_plugin_oryn_mobile::HealthState;

#[cfg(any(test, target_os = "ios"))]
use crate::api::ApiError;

/// 首次同步的天数（服务端一次至多 100 天）。
#[cfg(any(test, target_os = "ios"))]
const FULL_DAYS: u32 = 90;
/// 之后每次重传的天数：覆盖补录与手表迟到的数据。
#[cfg(any(test, target_os = "ios"))]
const RECENT_DAYS: u32 = 7;

/// 页面看到的本机状态。
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct HealthInfo {
    /// 这台设备有 HealthKit。
    pub available: bool,
    /// 已为当前服务器开启同步。
    pub enabled: bool,
}

#[cfg(any(test, target_os = "ios"))]
impl HealthInfo {
    pub fn new(state: &HealthState, server: Option<&str>) -> Self {
        Self {
            available: state.available,
            enabled: server.is_some() && state.server.as_deref() == server,
        }
    }
}

/// 这次要读的天数；`None` = 没有为 `server` 开启，不读也不传。
#[cfg(any(test, target_os = "ios"))]
pub fn days_to_read(state: &HealthState, server: &str) -> Option<u32> {
    if !state.available || state.server.as_deref() != Some(server) {
        return None;
    }
    Some(if state.backfilled {
        RECENT_DAYS
    } else {
        FULL_DAYS
    })
}

/// 服务器说主人没有同意（或已撤回）：本机应停止读取。
#[cfg(any(test, target_os = "ios"))]
pub fn consent_missing(e: &ApiError) -> bool {
    matches!(e, ApiError::Status { status: 403, code, .. } if code == "health_consent_required")
}

#[cfg(target_os = "ios")]
pub use ios::{changed, disable, enable, info, resumed, sync_now};

#[cfg(target_os = "ios")]
mod ios {
    use std::sync::LazyLock;
    use std::time::{Duration, Instant};

    use serde_json::json;
    use tauri::AppHandle;
    use tauri_plugin_oryn_mobile::OrynMobile;
    use tokio::sync::Mutex;

    use super::{consent_missing, days_to_read, HealthInfo};
    use crate::session::Connection;
    use crate::{api, eventlog, host, mobile};

    /// 回到前台时，距上次成功不到这么久就不再同步。
    const RESUME_INTERVAL: Duration = Duration::from_secs(300);
    /// HealthKit 报变化时的最短间隔：App 在前台、手表在记录心率时，变化会接连到来。
    const CHANGE_INTERVAL: Duration = Duration::from_secs(60);
    /// 后台被唤醒时会话还没恢复：等连接的时长（系统给的后台时间约 30 秒）。
    const CONNECT_WAIT: Duration = Duration::from_secs(10);

    /// 上次成功的时间；持锁期间不会有第二次同步。
    static LAST: LazyLock<Mutex<Option<Instant>>> = LazyLock::new(|| Mutex::new(None));

    type Plugin = OrynMobile<tauri::Wry>;

    fn text(e: tauri_plugin_oryn_mobile::Error) -> String {
        e.to_string()
    }

    async fn connection(app: &AppHandle) -> Option<Connection> {
        let d = host::desktop(app)?;
        let deadline = Instant::now() + CONNECT_WAIT;
        loop {
            if let Some(conn) = d.core.lock().await.connection() {
                return Some(conn);
            }
            if Instant::now() >= deadline {
                return None;
            }
            tokio::time::sleep(Duration::from_millis(500)).await;
        }
    }

    /// 读出汇总并上传；没有为这台服务器开启时什么都不做。
    async fn run(p: &Plugin, conn: &Connection) -> Result<(), String> {
        let state = p.health_state().map_err(text)?;
        let Some(days) = days_to_read(&state, &conn.base) else {
            return Ok(());
        };
        let body = p.health_read(days).await.map_err(text)?;
        if let Err(e) = api::put_health_days(&conn.base, &conn.token, &body).await {
            if consent_missing(&e) {
                p.health_disable().map_err(text)?;
            }
            return Err(e.to_string());
        }
        if !state.backfilled {
            p.health_synced().map_err(text)?;
        }
        Ok(())
    }

    async fn sync(app: &AppHandle, min_interval: Duration) -> Result<(), String> {
        let p = mobile::ios_plugin(app).ok_or("unsupported")?;
        let mut last = LAST.lock().await;
        let result = if last.is_some_and(|at| at.elapsed() < min_interval) {
            Ok(())
        } else {
            match connection(app).await {
                Some(conn) => {
                    let r = run(&p, &conn).await;
                    if r.is_ok() {
                        *last = Some(Instant::now());
                    }
                    r
                }
                None => Err("not_connected".into()),
            }
        };
        // 不论成败都要应答 HealthKit，否则它会退避并停止后台投递；没传上的下次重传
        let _ = p.health_done();
        if let Err(e) = &result {
            // 只记错误，不记任何健康数据
            eventlog::log("health.sync_error", json!({"error": e}));
        }
        result
    }

    pub fn info(app: &AppHandle, server: Option<&str>) -> Result<HealthInfo, String> {
        let p = mobile::ios_plugin(app).ok_or("unsupported")?;
        Ok(HealthInfo::new(&p.health_state().map_err(text)?, server))
    }

    /// 弹系统授权页并开启，随后做首次同步（失败不影响开启：下次回到前台重试）。
    pub async fn enable(app: &AppHandle, server: &str) -> Result<(), String> {
        let p = mobile::ios_plugin(app).ok_or("unsupported")?;
        p.health_enable(server).await.map_err(text)?;
        sync(app, Duration::ZERO).await
    }

    pub fn disable(app: &AppHandle) {
        let Some(p) = mobile::ios_plugin(app) else {
            return;
        };
        if let Err(e) = p.health_disable() {
            eventlog::log("health.disable_error", json!({"error": e.to_string()}));
        }
    }

    pub async fn sync_now(app: &AppHandle) -> Result<(), String> {
        sync(app, Duration::ZERO).await
    }

    pub async fn resumed(app: &AppHandle) {
        let _ = sync(app, RESUME_INTERVAL).await;
    }

    pub async fn changed(app: &AppHandle) {
        let _ = sync(app, CHANGE_INTERVAL).await;
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn state(server: Option<&str>, backfilled: bool) -> HealthState {
        HealthState {
            available: true,
            server: server.map(Into::into),
            backfilled,
        }
    }

    #[test]
    fn reads_only_for_the_server_it_was_enabled_for() {
        let a = "https://a.example";
        assert_eq!(days_to_read(&state(Some(a), false), a), Some(FULL_DAYS));
        assert_eq!(days_to_read(&state(Some(a), true), a), Some(RECENT_DAYS));
        assert_eq!(
            days_to_read(&state(Some(a), true), "https://b.example"),
            None
        );
        assert_eq!(days_to_read(&state(None, false), a), None);
        assert!(!HealthInfo::new(&state(None, false), None).enabled);
        assert!(HealthInfo::new(&state(Some(a), false), Some(a)).enabled);
    }

    #[test]
    fn only_missing_consent_turns_sync_off() {
        let status = |status, code: &str| ApiError::Status {
            status,
            code: code.into(),
            message: String::new(),
        };
        assert!(consent_missing(&status(403, "health_consent_required")));
        assert!(!consent_missing(&status(403, "forbidden")));
        assert!(!consent_missing(&status(500, "internal")));
        assert!(!consent_missing(&ApiError::Network("down".into())));
    }
}
