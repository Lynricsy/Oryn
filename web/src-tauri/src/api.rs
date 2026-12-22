//! 与控制面的 HTTP 交互：健康检查、设备配对、App 会话换取、自我吊销；移动端另有推送订阅、推送网关与分享上传。

use std::future::Future;
use std::path::Path;
use std::sync::{LazyLock, OnceLock};
use std::time::Duration;

use serde::Deserialize;
use serde_json::{json, Value};

#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
pub enum ApiError {
    /// 连不上、超时、TLS 失败等。
    #[error("network error: {0}")]
    Network(String),
    /// 地址可达，但不是 Oryn 控制面（`/healthz` 不符）。
    #[error("not an Oryn server")]
    NotOryn,
    /// 非预期的 HTTP 状态；`code` / `message` 取自错误体（不是 JSON 时为空 / 原文）。
    #[error("HTTP {status}: {code} {message}")]
    Status {
        status: u16,
        code: String,
        message: String,
    },
}

#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct Health {
    pub ok: bool,
    pub version: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PairStart {
    pub code: String,
    pub verifier: String,
    pub verify_url: String,
    /// UTC 毫秒。
    pub expires_at: i64,
    /// 建议轮询间隔（秒）。
    pub interval: u64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum PairPoll {
    Pending,
    Approved {
        device_token: String,
        device_id: String,
    },
}

/// 要登记到服务器的推送订阅。
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum PushSubscription {
    /// UnifiedPush（RFC 8291 Web Push）：端点 + 公钥。
    WebPush {
        endpoint: String,
        p256dh: String,
        auth: String,
    },
    /// 官方推送网关（FCM / APNs）：网关 origin + 授权 id + RFC 8291 公钥；orynd 只把密文交给网关。
    /// `endpoint` 是登记成功后记作「已同步」的 `<gateway>/v1/grants/<grant>`，不发给服务器。
    Gateway {
        endpoint: String,
        gateway: String,
        grant: String,
        p256dh: String,
        auth: String,
    },
}

impl PushSubscription {
    /// 登记成功后记作「已同步」的键：Web Push 为分发器端点，网关为授权端点。
    pub fn key(&self) -> &str {
        match self {
            PushSubscription::WebPush { endpoint, .. }
            | PushSubscription::Gateway { endpoint, .. } => endpoint,
        }
    }

    fn body(&self) -> Value {
        match self {
            PushSubscription::WebPush {
                endpoint,
                p256dh,
                auth,
            } => json!({"endpoint": endpoint, "keys": {"p256dh": p256dh, "auth": auth}}),
            PushSubscription::Gateway {
                gateway,
                grant,
                p256dh,
                auth,
                ..
            } => json!({
                "kind": "gateway", "gateway": gateway, "grant": grant,
                "keys": {"p256dh": p256dh, "auth": auth}
            }),
        }
    }
}

/// `GET /api/v1/push/gateway`：orynd 选用的网关与它的主机公钥。
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct GatewayInfo {
    pub v: u32,
    pub origin: String,
    pub host_key: String,
}

/// 发给推送网关的一次请求（已签好名）。`origin` 必须先经 [`crate::pushgw::trusted_origins`] 核对。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct GatewayCall {
    pub method: &'static str,
    pub origin: String,
    pub path: String,
    pub headers: Vec<(String, String)>,
    pub body: Vec<u8>,
}

/// 网关的应答：任何非 3xx 的状态都原样交回，由调用方按错误码处理。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct GatewayReply {
    pub status: u16,
    pub body: Vec<u8>,
}

/// 会话状态机与移动端编排依赖的接口；生产实现为 [`HttpApi`]，测试用假实现。
/// 推送只在移动端调用（桌面在单测里覆盖）；分享进来的上传与附件上限两端都用。
pub trait Api: Send + Sync + 'static {
    fn healthz(&self, base: &str) -> impl Future<Output = Result<Health, ApiError>> + Send;
    fn pair_start(
        &self,
        base: &str,
        name: &str,
        platform: &str,
    ) -> impl Future<Output = Result<PairStart, ApiError>> + Send;
    fn pair_poll(
        &self,
        base: &str,
        code: &str,
        verifier: &str,
    ) -> impl Future<Output = Result<PairPoll, ApiError>> + Send;
    fn app_session(
        &self,
        base: &str,
        token: &str,
    ) -> impl Future<Output = Result<String, ApiError>> + Send;
    fn revoke_self(
        &self,
        base: &str,
        token: &str,
        device_id: &str,
    ) -> impl Future<Output = Result<(), ApiError>> + Send;
    #[cfg_attr(not(mobile), allow(dead_code))]
    fn vapid_key(
        &self,
        base: &str,
        token: &str,
    ) -> impl Future<Output = Result<String, ApiError>> + Send;
    #[cfg_attr(not(mobile), allow(dead_code))]
    fn push_subscribe(
        &self,
        base: &str,
        token: &str,
        sub: &PushSubscription,
    ) -> impl Future<Output = Result<String, ApiError>> + Send;
    #[cfg_attr(not(mobile), allow(dead_code))]
    fn push_unsubscribe(
        &self,
        base: &str,
        token: &str,
        id: &str,
    ) -> impl Future<Output = Result<(), ApiError>> + Send;
    /// 按池流式上传分享进来的一个文件（不带 `threadId`，随消息发出时才绑定）。
    fn upload(
        &self,
        base: &str,
        token: &str,
        pool: Pool,
        name: &str,
        path: &Path,
    ) -> impl Future<Output = Result<Value, ApiError>> + Send;
    /// `GET /api/v1/attachments/limits` 的 `maxBytes`：附件池的单文件上限。
    fn attachment_limit(
        &self,
        base: &str,
        token: &str,
    ) -> impl Future<Output = Result<u64, ApiError>> + Send;
    /// `GET /api/v1/push/gateway`。404 `gateway_disabled` 原样返回；其它 404（旧 orynd 没有这个接口）
    /// 映射成 `gateway_unsupported`。
    #[cfg_attr(not(mobile), allow(dead_code))]
    fn push_gateway(
        &self,
        base: &str,
        token: &str,
    ) -> impl Future<Output = Result<GatewayInfo, ApiError>> + Send;
    /// 向推送网关发一次已签名的请求；不跟随重定向，3xx 当失败。
    #[cfg_attr(not(mobile), allow(dead_code))]
    fn gateway_call(
        &self,
        call: GatewayCall,
    ) -> impl Future<Output = Result<GatewayReply, ApiError>> + Send;
}

/// 走 [`reqwest`] 的生产实现。
#[derive(Clone, Copy, Default)]
pub struct HttpApi;

impl Api for HttpApi {
    async fn healthz(&self, base: &str) -> Result<Health, ApiError> {
        healthz(base).await
    }
    async fn pair_start(
        &self,
        base: &str,
        name: &str,
        platform: &str,
    ) -> Result<PairStart, ApiError> {
        pair_start(base, name, platform).await
    }
    async fn pair_poll(
        &self,
        base: &str,
        code: &str,
        verifier: &str,
    ) -> Result<PairPoll, ApiError> {
        pair_poll(base, code, verifier).await
    }
    async fn app_session(&self, base: &str, token: &str) -> Result<String, ApiError> {
        app_session(base, token).await
    }
    async fn revoke_self(&self, base: &str, token: &str, device_id: &str) -> Result<(), ApiError> {
        revoke_self(base, token, device_id).await
    }
    async fn vapid_key(&self, base: &str, token: &str) -> Result<String, ApiError> {
        vapid_key(base, token).await
    }
    async fn push_subscribe(
        &self,
        base: &str,
        token: &str,
        sub: &PushSubscription,
    ) -> Result<String, ApiError> {
        push_subscribe(base, token, sub).await
    }
    async fn push_unsubscribe(&self, base: &str, token: &str, id: &str) -> Result<(), ApiError> {
        push_unsubscribe(base, token, id).await
    }
    async fn upload(
        &self,
        base: &str,
        token: &str,
        pool: Pool,
        name: &str,
        path: &Path,
    ) -> Result<Value, ApiError> {
        upload(base, token, pool, name, path).await
    }
    async fn attachment_limit(&self, base: &str, token: &str) -> Result<u64, ApiError> {
        attachment_limit(base, token).await
    }
    async fn push_gateway(&self, base: &str, token: &str) -> Result<GatewayInfo, ApiError> {
        push_gateway(base, token).await
    }
    async fn gateway_call(&self, call: GatewayCall) -> Result<GatewayReply, ApiError> {
        gateway_call(call).await
    }
}

/// 应用版本（`package_info().version`），启动时在第一个请求之前设置。
static APP_VERSION: OnceLock<String> = OnceLock::new();

/// 设置 User-Agent 里的版本；只认第一次。
pub fn set_app_version(version: String) {
    let _ = APP_VERSION.set(version);
}

/// `User-Agent: OrynDesktop/<版本> (<os>-<arch>)`（移动端 `OrynMobile/…`）；版本未设置（单测）时取 crate 版本。
pub fn user_agent() -> String {
    let version = APP_VERSION
        .get()
        .map(String::as_str)
        .unwrap_or(env!("CARGO_PKG_VERSION"));
    let product = if cfg!(mobile) {
        "OrynMobile"
    } else {
        "OrynDesktop"
    };
    format!("{product}/{version} ({})", platform())
}

/// 配对时上报的设备种类。
pub const DEVICE_KIND: &str = if cfg!(mobile) { "mobile" } else { "desktop" };

/// `<linux|macos|windows|android|ios>-<x64|arm64|…>`。
pub fn platform() -> String {
    // std 的 OS 名（linux / macos / windows）与约定一致，只换架构名
    let os = std::env::consts::OS;
    let arch = match std::env::consts::ARCH {
        "x86_64" => "x64",
        "aarch64" => "arm64",
        other => other,
    };
    format!("{os}-{arch}")
}

/// 设备名：主机名；取不到时 `Oryn Desktop`（移动端的设备名由原生侧给出）。
#[cfg(desktop)]
pub fn device_name() -> String {
    let name = host_name()
        .map(|n| n.trim().to_string())
        .filter(|n| !n.is_empty())
        .unwrap_or_else(|| "Oryn Desktop".to_string());
    name.chars().take(100).collect()
}

#[cfg(desktop)]
fn host_name() -> Option<String> {
    #[cfg(windows)]
    {
        std::env::var("COMPUTERNAME").ok()
    }
    #[cfg(target_os = "macos")]
    {
        std::process::Command::new("scutil")
            .args(["--get", "ComputerName"])
            .output()
            .ok()
            .filter(|o| o.status.success())
            .and_then(|o| String::from_utf8(o.stdout).ok())
    }
    #[cfg(all(unix, not(target_os = "macos")))]
    {
        std::fs::read_to_string("/proc/sys/kernel/hostname")
            .or_else(|_| std::fs::read_to_string("/etc/hostname"))
            .ok()
    }
    #[cfg(not(any(unix, windows)))]
    {
        None
    }
}

/// 普通请求：连接 10 秒、总计 30 秒。
fn build_client() -> reqwest::Client {
    client_builder()
        .timeout(Duration::from_secs(30))
        .build()
        .expect("reqwest client")
}

/// 上传：只限连接 10 秒，不限总时长（附件最大 100MiB，手机网络可能很慢）。
fn build_upload_client() -> reqwest::Client {
    client_builder().build().expect("reqwest client")
}

fn client_builder() -> reqwest::ClientBuilder {
    let builder = reqwest::Client::builder()
        .connect_timeout(Duration::from_secs(10))
        .user_agent(user_agent())
        .redirect(reqwest::redirect::Policy::none());
    // Android：不走 rustls-platform-verifier（未经 JNI 初始化即 panic），只信 Mozilla 根证书；
    // 加密后端用 ring，进程内只装一次（已装过时 install_default 返回 Err，忽略即可）
    #[cfg(target_os = "android")]
    let builder = {
        let _ = rustls::crypto::ring::default_provider().install_default();
        builder.tls_certs_only(
            webpki_root_certs::TLS_SERVER_ROOT_CERTS
                .iter()
                .filter_map(|der| reqwest::Certificate::from_der(der.as_ref()).ok()),
        )
    };
    builder
}

static CLIENT: LazyLock<reqwest::Client> = LazyLock::new(build_client);
static UPLOAD_CLIENT: LazyLock<reqwest::Client> = LazyLock::new(build_upload_client);

/// 进程共享的连接池。测试里每次新建：每个 `#[tokio::test]` 各有运行时，而 wiremock 会复用端口，
/// 共享池里属于已关闭运行时的连接会让请求失败。
fn client() -> reqwest::Client {
    if cfg!(test) {
        build_client()
    } else {
        CLIENT.clone()
    }
}

fn upload_client() -> reqwest::Client {
    if cfg!(test) {
        build_upload_client()
    } else {
        UPLOAD_CLIENT.clone()
    }
}

fn endpoint(base: &str, path: &str) -> String {
    format!("{}{path}", base.trim_end_matches('/'))
}

fn network(e: reqwest::Error) -> ApiError {
    // 带上底层原因（连接被拒、证书不受信任等），连接页与日志才看得出问题在哪
    let e = e.without_url();
    let mut msg = e.to_string();
    let mut source = std::error::Error::source(&e);
    while let Some(s) = source {
        msg.push_str(": ");
        msg.push_str(&s.to_string());
        source = s.source();
    }
    ApiError::Network(msg)
}

#[derive(Deserialize, Default)]
struct ErrorBody {
    #[serde(default)]
    code: String,
    #[serde(default)]
    message: String,
}

async fn status_error(resp: reqwest::Response) -> ApiError {
    let status = resp.status().as_u16();
    let text = resp.text().await.unwrap_or_default();
    let body = serde_json::from_str::<ErrorBody>(&text).unwrap_or_else(|_| ErrorBody {
        code: String::new(),
        message: text.chars().take(200).collect(),
    });
    ApiError::Status {
        status,
        code: body.code,
        message: body.message,
    }
}

/// `GET /healthz`：要求 `{ok: true, version}`。
pub async fn healthz(base: &str) -> Result<Health, ApiError> {
    let resp = client()
        .get(endpoint(base, "/healthz"))
        .send()
        .await
        .map_err(network)?;
    if !resp.status().is_success() {
        return Err(ApiError::NotOryn);
    }
    let bytes = resp.bytes().await.map_err(network)?;
    match serde_json::from_slice::<Health>(&bytes) {
        Ok(h) if h.ok => Ok(h),
        _ => Err(ApiError::NotOryn),
    }
}

/// `POST /api/v1/devices/pair/start`，`kind` = [`DEVICE_KIND`]。
pub async fn pair_start(base: &str, name: &str, platform: &str) -> Result<PairStart, ApiError> {
    let resp = client()
        .post(endpoint(base, "/api/v1/devices/pair/start"))
        .json(&json!({"name": name, "kind": DEVICE_KIND, "platform": platform}))
        .send()
        .await
        .map_err(network)?;
    if resp.status() != reqwest::StatusCode::OK {
        return Err(status_error(resp).await);
    }
    resp.json::<PairStart>().await.map_err(network)
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct PollBody {
    device_token: String,
    device: PollDevice,
}

#[derive(Deserialize)]
struct PollDevice {
    id: String,
}

/// `POST /api/v1/devices/pair/poll`：202 → `Pending`；200 → `Approved`。
pub async fn pair_poll(base: &str, code: &str, verifier: &str) -> Result<PairPoll, ApiError> {
    let resp = client()
        .post(endpoint(base, "/api/v1/devices/pair/poll"))
        .json(&json!({"code": code, "verifier": verifier}))
        .send()
        .await
        .map_err(network)?;
    match resp.status().as_u16() {
        202 => Ok(PairPoll::Pending),
        200 => {
            let body = resp.json::<PollBody>().await.map_err(network)?;
            Ok(PairPoll::Approved {
                device_token: body.device_token,
                device_id: body.device.id,
            })
        }
        _ => Err(status_error(resp).await),
    }
}

#[derive(Deserialize)]
struct AppSessionBody {
    code: String,
}

/// `POST /api/v1/auth/app-session`（Bearer 设备令牌）→ 一次性码。
pub async fn app_session(base: &str, token: &str) -> Result<String, ApiError> {
    let resp = client()
        .post(endpoint(base, "/api/v1/auth/app-session"))
        .bearer_auth(token)
        .send()
        .await
        .map_err(network)?;
    if resp.status() != reqwest::StatusCode::OK {
        return Err(status_error(resp).await);
    }
    Ok(resp.json::<AppSessionBody>().await.map_err(network)?.code)
}

/// `PUT /api/v1/health-data/days`（M57）：`body` 是 iOS 插件读出的每日汇总，原样上传。
#[cfg(any(test, target_os = "ios"))]
pub async fn put_health_days(
    base: &str,
    token: &str,
    body: &serde_json::Value,
) -> Result<(), ApiError> {
    let resp = client()
        .put(endpoint(base, "/api/v1/health-data/days"))
        .bearer_auth(token)
        .json(body)
        .send()
        .await
        .map_err(network)?;
    if !resp.status().is_success() {
        return Err(status_error(resp).await);
    }
    Ok(())
}

/// `DELETE /api/v1/devices/<id>`（Bearer 设备令牌）。
pub async fn revoke_self(base: &str, token: &str, device_id: &str) -> Result<(), ApiError> {
    let id: String = url::form_urlencoded::byte_serialize(device_id.as_bytes()).collect();
    let resp = client()
        .delete(endpoint(base, &format!("/api/v1/devices/{id}")))
        .bearer_auth(token)
        .send()
        .await
        .map_err(network)?;
    if !resp.status().is_success() {
        return Err(status_error(resp).await);
    }
    Ok(())
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct VapidBody {
    public_key: String,
}

/// `GET /api/v1/push/vapid-key`（Bearer 设备令牌）→ `publicKey`。
pub async fn vapid_key(base: &str, token: &str) -> Result<String, ApiError> {
    let resp = client()
        .get(endpoint(base, "/api/v1/push/vapid-key"))
        .bearer_auth(token)
        .send()
        .await
        .map_err(network)?;
    if !resp.status().is_success() {
        return Err(status_error(resp).await);
    }
    Ok(resp.json::<VapidBody>().await.map_err(network)?.public_key)
}

#[derive(Deserialize)]
struct IdBody {
    id: String,
}

/// `POST /api/v1/push/subscriptions`（Bearer 设备令牌，订阅归属该设备）→ 订阅 id。
pub async fn push_subscribe(
    base: &str,
    token: &str,
    sub: &PushSubscription,
) -> Result<String, ApiError> {
    let resp = client()
        .post(endpoint(base, "/api/v1/push/subscriptions"))
        .bearer_auth(token)
        .json(&sub.body())
        .send()
        .await
        .map_err(network)?;
    if !resp.status().is_success() {
        return Err(status_error(resp).await);
    }
    Ok(resp.json::<IdBody>().await.map_err(network)?.id)
}

/// `DELETE /api/v1/push/subscriptions/<id>`；404（已被删掉）视为成功。
pub async fn push_unsubscribe(base: &str, token: &str, id: &str) -> Result<(), ApiError> {
    let id: String = url::form_urlencoded::byte_serialize(id.as_bytes()).collect();
    let resp = client()
        .delete(endpoint(base, &format!("/api/v1/push/subscriptions/{id}")))
        .bearer_auth(token)
        .send()
        .await
        .map_err(network)?;
    if resp.status().is_success() || resp.status() == reqwest::StatusCode::NOT_FOUND {
        return Ok(());
    }
    Err(status_error(resp).await)
}

/// `GET /api/v1/push/gateway`（Bearer 设备令牌）→ `{v, origin, hostKey}`。
/// 404 `gateway_disabled`（orynd 关了网关）原样返回；其它 404 = 旧 orynd 没有这个接口 → `gateway_unsupported`。
pub async fn push_gateway(base: &str, token: &str) -> Result<GatewayInfo, ApiError> {
    let resp = client()
        .get(endpoint(base, "/api/v1/push/gateway"))
        .bearer_auth(token)
        .send()
        .await
        .map_err(network)?;
    if resp.status().is_success() {
        return resp.json::<GatewayInfo>().await.map_err(network);
    }
    match status_error(resp).await {
        ApiError::Status {
            status: 404,
            code,
            message,
        } if code != "gateway_disabled" => Err(ApiError::Status {
            status: 404,
            code: "gateway_unsupported".into(),
            message: if code.is_empty() { message } else { code },
        }),
        other => Err(other),
    }
}

/// 向推送网关发一次请求。共用客户端本来就不跟随重定向（`Policy::none()`）；3xx 当网络失败处理，
/// 不把签名请求转交给别处。其它状态原样交回。
pub async fn gateway_call(call: GatewayCall) -> Result<GatewayReply, ApiError> {
    let method = reqwest::Method::from_bytes(call.method.as_bytes())
        .map_err(|e| ApiError::Network(e.to_string()))?;
    let mut req = client().request(method, endpoint(&call.origin, &call.path));
    for (k, v) in &call.headers {
        req = req.header(k.as_str(), v.as_str());
    }
    if !call.body.is_empty() {
        req = req
            .header(reqwest::header::CONTENT_TYPE, "application/json")
            .body(call.body);
    }
    let resp = req.send().await.map_err(network)?;
    let status = resp.status();
    if status.is_redirection() {
        return Err(ApiError::Network(format!(
            "push gateway answered {} (redirects are not followed)",
            status.as_u16()
        )));
    }
    let body = resp.bytes().await.map_err(network)?;
    Ok(GatewayReply {
        status: status.as_u16(),
        body: body.to_vec(),
    })
}

/// 分享进来的文件上传到哪个池（M52）：工作线程用附件池（`orynAttachments`），全局助手、Bot、Space 用助手文件库（`orynFiles`）。
#[derive(Debug, Clone, Copy, PartialEq, Eq, serde::Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Pool {
    Attachments,
    Library,
}

impl Pool {
    pub fn as_str(self) -> &'static str {
        match self {
            Pool::Attachments => "attachments",
            Pool::Library => "library",
        }
    }

    /// 上传接口：附件池 `POST /api/v1/attachments`，文件库 `POST /api/v1/assistant/files`。
    fn endpoint(self) -> &'static str {
        match self {
            Pool::Attachments => "/api/v1/attachments",
            Pool::Library => "/api/v1/assistant/files",
        }
    }
}

/// `POST <池的接口>?name=<name>`：原始字节流式上传（带 `Content-Length`），返回服务端的 Attachment / AssistantFile JSON 原样。
pub async fn upload(
    base: &str,
    token: &str,
    pool: Pool,
    name: &str,
    path: &Path,
) -> Result<Value, ApiError> {
    let io = |e: std::io::Error| ApiError::Network(e.to_string());
    let file = tokio::fs::File::open(path).await.map_err(io)?;
    let len = file.metadata().await.map_err(io)?.len();
    let body = reqwest::Body::wrap_stream(tokio_util::io::ReaderStream::new(file));
    let query: String = url::form_urlencoded::Serializer::new(String::new())
        .append_pair("name", name)
        .finish();
    let resp = upload_client()
        .post(endpoint(base, &format!("{}?{query}", pool.endpoint())))
        .bearer_auth(token)
        .header(reqwest::header::CONTENT_TYPE, "application/octet-stream")
        .header(reqwest::header::CONTENT_LENGTH, len)
        .body(body)
        .send()
        .await
        .map_err(network)?;
    if !resp.status().is_success() {
        return Err(status_error(resp).await);
    }
    resp.json::<Value>().await.map_err(network)
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct LimitsBody {
    max_bytes: u64,
}

/// `GET /api/v1/attachments/limits`（Bearer 设备令牌）→ 附件的单文件字节上限。
pub async fn attachment_limit(base: &str, token: &str) -> Result<u64, ApiError> {
    let resp = client()
        .get(endpoint(base, "/api/v1/attachments/limits"))
        .bearer_auth(token)
        .send()
        .await
        .map_err(network)?;
    if !resp.status().is_success() {
        return Err(status_error(resp).await);
    }
    Ok(resp.json::<LimitsBody>().await.map_err(network)?.max_bytes)
}

/// 服务器分发的一个平台的 orbd（桌面端本机 Agent）。`sha256` 是解压后二进制的小写十六进制摘要。
#[cfg(desktop)]
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct RunnerDistPlatform {
    pub platform: String,
    pub sha256: String,
    pub size: u64,
}

/// `GET /api/v1/runner-dist` 的清单：服务器版本与内嵌了 orbd 的平台。
#[cfg(desktop)]
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct RunnerDist {
    pub version: String,
    pub platforms: Vec<RunnerDistPlatform>,
}

/// 绑定到本设备的 runner 与刚换发的令牌（`ort_…`，只经环境变量交给子进程，不落盘）。
#[cfg(desktop)]
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DeviceRunner {
    pub runner_id: String,
    pub token: String,
}

/// `GET /api/v1/runner-dist`（Bearer 设备令牌）；404（旧服务器没有这个接口）→ `Ok(None)`。
#[cfg(desktop)]
pub async fn runner_dist(base: &str, token: &str) -> Result<Option<RunnerDist>, ApiError> {
    let resp = client()
        .get(endpoint(base, "/api/v1/runner-dist"))
        .bearer_auth(token)
        .send()
        .await
        .map_err(network)?;
    if resp.status() == reqwest::StatusCode::NOT_FOUND {
        return Ok(None);
    }
    if !resp.status().is_success() {
        return Err(status_error(resp).await);
    }
    Ok(Some(resp.json::<RunnerDist>().await.map_err(network)?))
}

/// `GET /api/v1/runner-dist/{platform}`：流式写 `<dest>.part`，边写边算 sha256，与清单一致后（Unix 上先 chmod 0755）
/// 改名为 `dest`；不一致删掉 `.part` 并返回 `Network("runner binary checksum mismatch")`。不限总时长（几十 MiB）。
#[cfg(desktop)]
pub async fn download_runner(
    base: &str,
    token: &str,
    p: &RunnerDistPlatform,
    dest: &Path,
) -> Result<(), ApiError> {
    use sha2::{Digest, Sha256};
    use tokio::io::AsyncWriteExt;

    let io = |e: std::io::Error| ApiError::Network(e.to_string());
    let platform: String = url::form_urlencoded::byte_serialize(p.platform.as_bytes()).collect();
    let mut resp = upload_client()
        .get(endpoint(base, &format!("/api/v1/runner-dist/{platform}")))
        .bearer_auth(token)
        .send()
        .await
        .map_err(network)?;
    if !resp.status().is_success() {
        return Err(status_error(resp).await);
    }
    if let Some(dir) = dest.parent() {
        tokio::fs::create_dir_all(dir).await.map_err(io)?;
    }
    let mut part = dest.as_os_str().to_owned();
    part.push(".part");
    let part = std::path::PathBuf::from(part);
    let written = async {
        let mut file = tokio::fs::File::create(&part).await.map_err(io)?;
        let mut hasher = Sha256::new();
        while let Some(chunk) = resp.chunk().await.map_err(network)? {
            hasher.update(&chunk);
            file.write_all(&chunk).await.map_err(io)?;
        }
        file.sync_all().await.map_err(io)?;
        Ok::<_, ApiError>(format!("{:x}", hasher.finalize()))
    }
    .await;
    let digest = match written {
        Ok(d) => d,
        Err(e) => {
            let _ = tokio::fs::remove_file(&part).await;
            return Err(e);
        }
    };
    if !digest.eq_ignore_ascii_case(&p.sha256) {
        let _ = tokio::fs::remove_file(&part).await;
        return Err(ApiError::Network("runner binary checksum mismatch".into()));
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        tokio::fs::set_permissions(&part, std::fs::Permissions::from_mode(0o755))
            .await
            .map_err(io)?;
    }
    tokio::fs::rename(&part, dest).await.map_err(|e| {
        let _ = std::fs::remove_file(&part);
        io(e)
    })
}

#[cfg(desktop)]
#[derive(Deserialize)]
struct RunnerCreatedBody {
    runner: IdBody,
    token: String,
}

/// `POST /api/v1/devices/self/runner`（Bearer 设备令牌）：取绑定到本设备的 runner 并换发令牌（没有则新建）。
#[cfg(desktop)]
pub async fn ensure_device_runner(base: &str, token: &str) -> Result<DeviceRunner, ApiError> {
    let resp = client()
        .post(endpoint(base, "/api/v1/devices/self/runner"))
        .bearer_auth(token)
        .send()
        .await
        .map_err(network)?;
    if !resp.status().is_success() {
        return Err(status_error(resp).await);
    }
    let body = resp.json::<RunnerCreatedBody>().await.map_err(network)?;
    Ok(DeviceRunner {
        runner_id: body.runner.id,
        token: body.token,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use wiremock::matchers::{body_json, header, method, path};
    use wiremock::{Match, Mock, MockServer, Request, ResponseTemplate};

    struct NoAuth;
    impl Match for NoAuth {
        fn matches(&self, req: &Request) -> bool {
            !req.headers.contains_key("authorization")
        }
    }

    #[tokio::test]
    async fn health_days_report_missing_consent() {
        let s = MockServer::start().await;
        let body = json!({"timezone": "Asia/Shanghai", "from": "2026-12-21", "to": "2026-12-21", "items": []});
        Mock::given(method("PUT"))
            .and(path("/api/v1/health-data/days"))
            .and(header("authorization", "Bearer ok"))
            .and(body_json(&body))
            .respond_with(ResponseTemplate::new(204))
            .mount(&s)
            .await;
        Mock::given(method("PUT"))
            .and(path("/api/v1/health-data/days"))
            .and(header("authorization", "Bearer revoked"))
            .respond_with(
                ResponseTemplate::new(403).set_body_json(
                    json!({"code": "health_consent_required", "message": "没有同意"}),
                ),
            )
            .mount(&s)
            .await;
        put_health_days(&s.uri(), "ok", &body).await.unwrap();
        let err = put_health_days(&s.uri(), "revoked", &body)
            .await
            .unwrap_err();
        assert!(crate::health::consent_missing(&err), "{err}");
    }

    #[tokio::test]
    async fn healthz_variants() {
        let s = MockServer::start().await;
        Mock::given(method("GET"))
            .and(path("/healthz"))
            .and(NoAuth)
            .respond_with(
                ResponseTemplate::new(200).set_body_json(json!({"ok": true, "version": "v1"})),
            )
            .mount(&s)
            .await;
        assert_eq!(
            healthz(&s.uri()).await.unwrap(),
            Health {
                ok: true,
                version: "v1".into()
            }
        );

        let s = MockServer::start().await;
        Mock::given(path("/healthz"))
            .respond_with(ResponseTemplate::new(200).set_body_string("<html>hello</html>"))
            .mount(&s)
            .await;
        assert_eq!(healthz(&s.uri()).await, Err(ApiError::NotOryn));

        let s = MockServer::start().await;
        Mock::given(path("/healthz"))
            .respond_with(
                ResponseTemplate::new(200).set_body_json(json!({"ok": false, "version": "v1"})),
            )
            .mount(&s)
            .await;
        assert_eq!(healthz(&s.uri()).await, Err(ApiError::NotOryn));

        let s = MockServer::start().await;
        Mock::given(path("/healthz"))
            .respond_with(ResponseTemplate::new(404))
            .mount(&s)
            .await;
        assert_eq!(healthz(&s.uri()).await, Err(ApiError::NotOryn));
    }

    #[tokio::test]
    async fn network_error() {
        // 绑定后立即释放的端口：连接被拒绝
        let port = {
            let l = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
            l.local_addr().unwrap().port()
        };
        let base = format!("http://127.0.0.1:{port}");
        assert!(matches!(healthz(&base).await, Err(ApiError::Network(_))));
        assert!(matches!(
            app_session(&base, "odt_x").await,
            Err(ApiError::Network(_))
        ));
    }

    #[tokio::test]
    async fn pair_start_body() {
        let s = MockServer::start().await;
        Mock::given(method("POST"))
            .and(path("/api/v1/devices/pair/start"))
            .and(NoAuth)
            .and(body_json(
                json!({"name": "box", "kind": "desktop", "platform": "linux-x64"}),
            ))
            .respond_with(ResponseTemplate::new(200).set_body_json(json!({
                "code": "ABCD-EFGH", "verifier": "v1", "verifyUrl": "https://a.example/pair",
                "expiresAt": 1_700_000_000_000_i64, "interval": 2
            })))
            .expect(1)
            .mount(&s)
            .await;
        let p = pair_start(&s.uri(), "box", "linux-x64").await.unwrap();
        assert_eq!(p.code, "ABCD-EFGH");
        assert_eq!(p.verify_url, "https://a.example/pair");
        assert_eq!(p.expires_at, 1_700_000_000_000);
        assert_eq!(p.interval, 2);
    }

    #[tokio::test]
    async fn pair_poll_pending_then_approved() {
        let s = MockServer::start().await;
        Mock::given(method("POST"))
            .and(path("/api/v1/devices/pair/poll"))
            .and(NoAuth)
            .and(body_json(json!({"code": "ABCD-EFGH", "verifier": "v1"})))
            .respond_with(ResponseTemplate::new(202))
            .up_to_n_times(1)
            .mount(&s)
            .await;
        Mock::given(method("POST"))
            .and(path("/api/v1/devices/pair/poll"))
            .respond_with(ResponseTemplate::new(200).set_body_json(json!({
                "deviceToken": "odt_tok",
                "device": {"id": "dev_1", "name": "box", "kind": "desktop", "platform": "linux-x64", "createdAt": 1}
            })))
            .mount(&s)
            .await;
        assert_eq!(
            pair_poll(&s.uri(), "ABCD-EFGH", "v1").await.unwrap(),
            PairPoll::Pending
        );
        assert_eq!(
            pair_poll(&s.uri(), "ABCD-EFGH", "v1").await.unwrap(),
            PairPoll::Approved {
                device_token: "odt_tok".into(),
                device_id: "dev_1".into()
            }
        );
    }

    #[tokio::test]
    async fn pair_poll_errors() {
        for (status, code) in [(404, "not_found"), (403, "forbidden")] {
            let s = MockServer::start().await;
            Mock::given(path("/api/v1/devices/pair/poll"))
                .respond_with(
                    ResponseTemplate::new(status)
                        .set_body_json(json!({"code": code, "message": "m"})),
                )
                .mount(&s)
                .await;
            assert_eq!(
                pair_poll(&s.uri(), "c", "v").await,
                Err(ApiError::Status {
                    status,
                    code: code.into(),
                    message: "m".into()
                })
            );
        }
    }

    #[tokio::test]
    async fn app_session_variants() {
        let s = MockServer::start().await;
        Mock::given(method("POST"))
            .and(path("/api/v1/auth/app-session"))
            .and(header("authorization", "Bearer odt_good"))
            .respond_with(
                ResponseTemplate::new(200).set_body_json(json!({"code": "oac_1", "expiresIn": 30})),
            )
            .mount(&s)
            .await;
        Mock::given(method("POST"))
            .and(path("/api/v1/auth/app-session"))
            .and(header("authorization", "Bearer odt_revoked"))
            .respond_with(
                ResponseTemplate::new(401)
                    .set_body_json(json!({"code": "unauthorized", "message": "no"})),
            )
            .mount(&s)
            .await;
        Mock::given(method("POST"))
            .and(path("/api/v1/auth/app-session"))
            .and(header("authorization", "Bearer odt_cli"))
            .respond_with(
                ResponseTemplate::new(403)
                    .set_body_json(json!({"code": "app_session_unsupported", "message": "cli"})),
            )
            .mount(&s)
            .await;
        assert_eq!(app_session(&s.uri(), "odt_good").await.unwrap(), "oac_1");
        assert!(matches!(
            app_session(&s.uri(), "odt_revoked").await,
            Err(ApiError::Status { status: 401, .. })
        ));
        assert_eq!(
            app_session(&s.uri(), "odt_cli").await,
            Err(ApiError::Status {
                status: 403,
                code: "app_session_unsupported".into(),
                message: "cli".into()
            })
        );

        // 早于 M6 的服务器：404 且错误体不是 JSON
        let old = MockServer::start().await;
        Mock::given(path("/api/v1/auth/app-session"))
            .respond_with(ResponseTemplate::new(404).set_body_string("404 page not found"))
            .mount(&old)
            .await;
        assert_eq!(
            app_session(&old.uri(), "odt_good").await,
            Err(ApiError::Status {
                status: 404,
                code: String::new(),
                message: "404 page not found".into()
            })
        );
    }

    #[tokio::test]
    async fn revoke_self_sends_bearer() {
        let s = MockServer::start().await;
        Mock::given(method("DELETE"))
            .and(path("/api/v1/devices/dev_1"))
            .and(header("authorization", "Bearer odt_tok"))
            .respond_with(ResponseTemplate::new(204))
            .expect(1)
            .mount(&s)
            .await;
        revoke_self(&s.uri(), "odt_tok", "dev_1").await.unwrap();
    }

    #[tokio::test]
    async fn vapid_and_subscribe_shapes() {
        let s = MockServer::start().await;
        Mock::given(method("GET"))
            .and(path("/api/v1/push/vapid-key"))
            .and(header("authorization", "Bearer odt_tok"))
            .respond_with(ResponseTemplate::new(200).set_body_json(json!({"publicKey": "BPk"})))
            .expect(1)
            .mount(&s)
            .await;
        Mock::given(method("POST"))
            .and(path("/api/v1/push/subscriptions"))
            .and(header("authorization", "Bearer odt_tok"))
            .and(body_json(json!({
                "endpoint": "http://localhost:7680/upX",
                "keys": {"p256dh": "pk", "auth": "au"}
            })))
            .respond_with(ResponseTemplate::new(201).set_body_json(json!({
                "id": "ps_1", "kind": "webpush", "endpoint": "http://localhost:7680/upX",
                "userAgent": "u", "createdAt": 1
            })))
            .expect(1)
            .mount(&s)
            .await;
        Mock::given(method("POST"))
            .and(path("/api/v1/push/subscriptions"))
            .and(body_json(json!({
                "kind": "gateway", "gateway": "https://push.oryn.best", "grant": "AAAAAAAAAAAAAAAAAAAAAA",
                "keys": {"p256dh": "fpk", "auth": "fau"}
            })))
            .respond_with(
                ResponseTemplate::new(409)
                    .set_body_json(json!({"code": "gateway_grant_invalid", "message": "m"})),
            )
            .expect(1)
            .mount(&s)
            .await;
        assert_eq!(vapid_key(&s.uri(), "odt_tok").await.unwrap(), "BPk");
        let web = PushSubscription::WebPush {
            endpoint: "http://localhost:7680/upX".into(),
            p256dh: "pk".into(),
            auth: "au".into(),
        };
        assert_eq!(web.key(), "http://localhost:7680/upX");
        assert_eq!(
            push_subscribe(&s.uri(), "odt_tok", &web).await.unwrap(),
            "ps_1"
        );
        let gw = PushSubscription::Gateway {
            endpoint: "https://push.oryn.best/v1/grants/AAAAAAAAAAAAAAAAAAAAAA".into(),
            gateway: "https://push.oryn.best".into(),
            grant: "AAAAAAAAAAAAAAAAAAAAAA".into(),
            p256dh: "fpk".into(),
            auth: "fau".into(),
        };
        assert_eq!(
            gw.key(),
            "https://push.oryn.best/v1/grants/AAAAAAAAAAAAAAAAAAAAAA"
        );
        assert_eq!(
            push_subscribe(&s.uri(), "odt_tok", &gw).await,
            Err(ApiError::Status {
                status: 409,
                code: "gateway_grant_invalid".into(),
                message: "m".into()
            })
        );
    }

    #[tokio::test]
    async fn push_gateway_maps_404() {
        let s = MockServer::start().await;
        Mock::given(method("GET"))
            .and(path("/api/v1/push/gateway"))
            .and(header("authorization", "Bearer odt_on"))
            .respond_with(ResponseTemplate::new(200).set_body_json(json!({
                "v": 1, "origin": "https://push.oryn.best", "hostKey": "IVL40Zt5HSRFMkLhXy6rbLfP-ntqXtMAl5YOBpiB2xI"
            })))
            .mount(&s)
            .await;
        Mock::given(method("GET"))
            .and(path("/api/v1/push/gateway"))
            .and(header("authorization", "Bearer odt_off"))
            .respond_with(
                ResponseTemplate::new(404)
                    .set_body_json(json!({"code": "gateway_disabled", "message": "off"})),
            )
            .mount(&s)
            .await;
        assert_eq!(
            push_gateway(&s.uri(), "odt_on").await.unwrap(),
            GatewayInfo {
                v: 1,
                origin: "https://push.oryn.best".into(),
                host_key: "IVL40Zt5HSRFMkLhXy6rbLfP-ntqXtMAl5YOBpiB2xI".into()
            }
        );
        assert_eq!(
            push_gateway(&s.uri(), "odt_off").await,
            Err(ApiError::Status {
                status: 404,
                code: "gateway_disabled".into(),
                message: "off".into()
            })
        );
        // 旧 orynd：没有这个接口
        let old = MockServer::start().await;
        Mock::given(path("/api/v1/push/gateway"))
            .respond_with(ResponseTemplate::new(404).set_body_json(json!({"code": "not_found"})))
            .mount(&old)
            .await;
        assert!(matches!(
            push_gateway(&old.uri(), "odt_on").await,
            Err(ApiError::Status { status: 404, code, .. }) if code == "gateway_unsupported"
        ));
    }

    #[tokio::test]
    async fn gateway_call_sends_headers_and_refuses_redirects() {
        let s = MockServer::start().await;
        Mock::given(method("POST"))
            .and(path("/v1/challenges"))
            .and(NoAuth)
            .and(header("oryn-device-key", "dk"))
            .and(header("content-type", "application/json"))
            .and(body_json(json!({"a": 1})))
            .respond_with(ResponseTemplate::new(409).set_body_json(json!({"code": "app_mismatch"})))
            .expect(1)
            .mount(&s)
            .await;
        Mock::given(method("GET"))
            .and(path("/v1/info"))
            .respond_with(
                ResponseTemplate::new(302)
                    .insert_header("location", "https://evil.example/v1/info"),
            )
            .mount(&s)
            .await;
        let reply = gateway_call(GatewayCall {
            method: "POST",
            origin: s.uri(),
            path: "/v1/challenges".into(),
            headers: vec![("Oryn-Device-Key".into(), "dk".into())],
            body: br#"{"a":1}"#.to_vec(),
        })
        .await
        .unwrap();
        assert_eq!(reply.status, 409);
        assert_eq!(
            serde_json::from_slice::<Value>(&reply.body).unwrap()["code"],
            "app_mismatch"
        );
        assert!(matches!(
            gateway_call(GatewayCall {
                method: "GET",
                origin: s.uri(),
                path: "/v1/info".into(),
                headers: vec![],
                body: vec![],
            })
            .await,
            Err(ApiError::Network(_))
        ));
    }

    #[tokio::test]
    async fn unsubscribe_treats_404_as_done() {
        let s = MockServer::start().await;
        Mock::given(method("DELETE"))
            .and(path("/api/v1/push/subscriptions/ps_1"))
            .and(header("authorization", "Bearer odt_tok"))
            .respond_with(ResponseTemplate::new(204))
            .expect(1)
            .mount(&s)
            .await;
        Mock::given(method("DELETE"))
            .and(path("/api/v1/push/subscriptions/ps_gone"))
            .respond_with(ResponseTemplate::new(404).set_body_json(json!({"code": "not_found"})))
            .mount(&s)
            .await;
        Mock::given(method("DELETE"))
            .and(path("/api/v1/push/subscriptions/ps_bad"))
            .respond_with(ResponseTemplate::new(401).set_body_json(json!({"code": "unauthorized"})))
            .mount(&s)
            .await;
        push_unsubscribe(&s.uri(), "odt_tok", "ps_1").await.unwrap();
        push_unsubscribe(&s.uri(), "odt_tok", "ps_gone")
            .await
            .unwrap();
        assert!(matches!(
            push_unsubscribe(&s.uri(), "odt_tok", "ps_bad").await,
            Err(ApiError::Status { status: 401, .. })
        ));
    }

    #[tokio::test]
    async fn upload_streams_file_with_length() {
        let dir = tempfile::tempdir().unwrap();
        let file = dir.path().join("0-m7.txt");
        let data: Vec<u8> = (0..200_000u32).map(|i| (i % 251) as u8).collect();
        std::fs::write(&file, &data).unwrap();
        let s = MockServer::start().await;
        Mock::given(method("POST"))
            .and(path("/api/v1/attachments"))
            .and(wiremock::matchers::query_param("name", "m7 图.txt"))
            .and(header("authorization", "Bearer odt_tok"))
            .and(header("content-type", "application/octet-stream"))
            .and(header("content-length", "200000"))
            .and(wiremock::matchers::body_bytes(data.clone()))
            .respond_with(ResponseTemplate::new(201).set_body_json(json!({
                "id": "att_1", "name": "m7 图.txt", "size": 200000, "mime": "text/plain"
            })))
            .expect(1)
            .mount(&s)
            .await;
        let att = upload(&s.uri(), "odt_tok", Pool::Attachments, "m7 图.txt", &file)
            .await
            .unwrap();
        assert_eq!(att["id"], "att_1");
        assert_eq!(att["size"], 200000);
        // 文件不存在：本地错误，不发请求
        assert!(matches!(
            upload(
                &s.uri(),
                "odt_tok",
                Pool::Attachments,
                "x",
                &dir.path().join("missing")
            )
            .await,
            Err(ApiError::Network(_))
        ));
    }

    #[tokio::test]
    async fn upload_library_pool_hits_assistant_files() {
        let dir = tempfile::tempdir().unwrap();
        let file = dir.path().join("0-note.md");
        std::fs::write(&file, b"# hi").unwrap();
        let s = MockServer::start().await;
        Mock::given(method("POST"))
            .and(path("/api/v1/assistant/files"))
            .and(wiremock::matchers::query_param("name", "note.md"))
            .and(header("authorization", "Bearer odt_tok"))
            .and(header("content-length", "4"))
            .respond_with(ResponseTemplate::new(201).set_body_json(json!({
                "id": "af_1", "name": "note.md", "size": 4, "scope": "thread"
            })))
            .expect(1)
            .mount(&s)
            .await;
        let f = upload(&s.uri(), "odt_tok", Pool::Library, "note.md", &file)
            .await
            .unwrap();
        assert_eq!(f["id"], "af_1");
        // 被服务端拒绝：状态与错误码原样交回
        let s = MockServer::start().await;
        Mock::given(method("POST"))
            .and(path("/api/v1/assistant/files"))
            .respond_with(ResponseTemplate::new(413).set_body_json(json!({
                "error": {"code": "too_large", "message": "too large"}
            })))
            .mount(&s)
            .await;
        assert!(matches!(
            upload(&s.uri(), "odt_tok", Pool::Library, "note.md", &file).await,
            Err(ApiError::Status { status: 413, .. })
        ));
    }

    #[cfg(desktop)]
    #[tokio::test]
    async fn runner_dist_ok_and_old_server() {
        let s = MockServer::start().await;
        Mock::given(method("GET"))
            .and(path("/api/v1/runner-dist"))
            .and(header("authorization", "Bearer odt_tok"))
            .respond_with(ResponseTemplate::new(200).set_body_json(json!({
                "version": "v0.3.0",
                "platforms": [{"platform": "linux-x64", "sha256": "ab", "size": 12}]
            })))
            .mount(&s)
            .await;
        assert_eq!(
            runner_dist(&s.uri(), "odt_tok").await.unwrap(),
            Some(RunnerDist {
                version: "v0.3.0".into(),
                platforms: vec![RunnerDistPlatform {
                    platform: "linux-x64".into(),
                    sha256: "ab".into(),
                    size: 12
                }]
            })
        );
        // 旧服务器没有这个接口
        let old = MockServer::start().await;
        Mock::given(path("/api/v1/runner-dist"))
            .respond_with(ResponseTemplate::new(404).set_body_json(json!({"code": "not_found"})))
            .mount(&old)
            .await;
        assert_eq!(runner_dist(&old.uri(), "odt_tok").await, Ok(None));
    }

    #[cfg(desktop)]
    #[tokio::test]
    async fn ensure_device_runner_variants() {
        let s = MockServer::start().await;
        Mock::given(method("POST"))
            .and(path("/api/v1/devices/self/runner"))
            .and(header("authorization", "Bearer odt_desk"))
            .respond_with(ResponseTemplate::new(200).set_body_json(json!({
                "runner": {"id": "prv_1", "name": "laptop", "online": false, "orbId": "orb_1",
                           "dirs": [], "features": [], "createdAt": 1, "deviceId": "dev_1"},
                "token": "ort_new"
            })))
            .expect(1)
            .mount(&s)
            .await;
        Mock::given(method("POST"))
            .and(path("/api/v1/devices/self/runner"))
            .and(header("authorization", "Bearer odt_cli"))
            .respond_with(
                ResponseTemplate::new(403)
                    .set_body_json(json!({"code": "forbidden", "message": "desktop only"})),
            )
            .mount(&s)
            .await;
        assert_eq!(
            ensure_device_runner(&s.uri(), "odt_desk").await.unwrap(),
            DeviceRunner {
                runner_id: "prv_1".into(),
                token: "ort_new".into()
            }
        );
        assert_eq!(
            ensure_device_runner(&s.uri(), "odt_cli").await,
            Err(ApiError::Status {
                status: 403,
                code: "forbidden".into(),
                message: "desktop only".into()
            })
        );
    }

    #[cfg(desktop)]
    #[tokio::test]
    async fn download_runner_verifies_checksum() {
        use sha2::{Digest, Sha256};
        let data: Vec<u8> = (0..300_000u32).map(|i| (i % 253) as u8).collect();
        let sha = format!("{:x}", Sha256::digest(&data));
        let s = MockServer::start().await;
        Mock::given(method("GET"))
            .and(path("/api/v1/runner-dist/linux-x64"))
            .and(header("authorization", "Bearer odt_tok"))
            .respond_with(
                ResponseTemplate::new(200)
                    .insert_header("content-type", "application/octet-stream")
                    .insert_header("x-oryn-sha256", sha.as_str())
                    .set_body_bytes(data.clone()),
            )
            .mount(&s)
            .await;
        let dir = tempfile::tempdir().unwrap();
        let dest = dir.path().join("local-agent").join("orbd-x");
        let part = dir.path().join("local-agent").join("orbd-x.part");
        let mut p = RunnerDistPlatform {
            platform: "linux-x64".into(),
            sha256: sha.clone(),
            size: data.len() as u64,
        };
        download_runner(&s.uri(), "odt_tok", &p, &dest)
            .await
            .unwrap();
        assert_eq!(std::fs::read(&dest).unwrap(), data);
        assert!(!part.exists());
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = std::fs::metadata(&dest).unwrap().permissions().mode();
            assert_eq!(mode & 0o777, 0o755);
        }

        // 摘要不符：目标与 .part 都不留下
        std::fs::remove_file(&dest).unwrap();
        p.sha256 = "0".repeat(64);
        assert_eq!(
            download_runner(&s.uri(), "odt_tok", &p, &dest).await,
            Err(ApiError::Network("runner binary checksum mismatch".into()))
        );
        assert!(!dest.exists());
        assert!(!part.exists());
    }

    #[test]
    fn platform_shape() {
        let p = platform();
        assert!(p.contains('-'), "{p}");
        assert!(user_agent().starts_with("OrynDesktop/"));
        assert!(!device_name().is_empty());
    }
}
