//! Rust ↔ 原生插件的数据形状（字段 camelCase，与 `android/` 的 Kotlin、`ios/` 的 Swift 实现一一对应）。
//!
//! 这些类型不依赖平台：壳的推送 / 分享编排与原生底栏、原生页头的校验在主机上单测时用的是同一组类型。

use serde::{Deserialize, Serialize};

/// 屏幕物理圆角（CSS px；取不到为 0）。
#[derive(Debug, Clone, Copy, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct CornerRadii {
    pub tl: f64,
    pub tr: f64,
    pub bl: f64,
    pub br: f64,
}

/// 原生容器加在 WebView 外的 padding（CSS px）。
#[derive(Debug, Clone, Copy, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct Insets {
    pub top: f64,
    pub right: f64,
    pub bottom: f64,
    pub left: f64,
}

/// `deviceInfo` 的返回。
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct DeviceInfo {
    /// `MANUFACTURER MODEL`。
    pub name: String,
    pub sdk_int: u32,
    pub webview_version: Option<String>,
    pub debuggable: bool,
    /// 仅 debuggable 时给：Rust 与 Kotlin 共写的事件日志。
    pub event_log_path: Option<String>,
    pub corner_radii: CornerRadii,
    pub insets: Insets,
    pub safe_area: Insets,
}

/// 系统通知权限。
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Permission {
    Granted,
    Denied,
    #[default]
    Prompt,
}

/// 实际在用的推送通道：gms 包缺省走 `fcm`（经官方推送网关），手动切换或 foss 包走 `unifiedpush`；iOS 为 `apns`。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum PushChannel {
    #[serde(rename = "unifiedpush")]
    UnifiedPush,
    Fcm,
    Apns,
}

/// `pushEnable` 的通道选择：`default` = gms 包走 FCM（经网关）、foss 包走 UnifiedPush；
/// `unifiedpush` = 用户在 gms 包里手动切到 UnifiedPush。iOS 忽略。
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum PushTransport {
    #[default]
    Default,
    #[serde(rename = "unifiedpush")]
    UnifiedPush,
}

/// 健康数据（M57）在本机的状态（iOS 的 `healthState`）。
#[derive(Debug, Clone, Default, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct HealthState {
    /// 这台设备有 HealthKit。
    pub available: bool,
    /// 为哪台服务器开启了同步；缺省 = 没有开启。
    pub server: Option<String>,
    /// 首次的完整同步已经成功。
    pub backfilled: bool,
}

/// 原生侧保存的推送状态（`pushState` / `pushEnable` / `pushDisable` 的返回、`push` 事件的载荷）。
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct PushState {
    pub permission: Permission,
    pub enabled: bool,
    pub distributor: Option<String>,
    pub channel: Option<PushChannel>,
    /// UnifiedPush 端点（网关通道时为空）；RFC 8291 公钥各通道都有（FCM 的由插件自己生成，见 `FcmKeys.kt`）。
    pub endpoint: Option<String>,
    pub p256dh: Option<String>,
    pub auth: Option<String>,
    /// FCM 注册令牌（`channel = fcm` 时有值）。
    pub fcm_token: Option<String>,
    /// APNs 设备令牌（小写十六进制，`channel = apns` 时有值）。
    pub apns_token: Option<String>,
    /// 本包带 FCM（gms 包）；iOS 恒为假。
    pub fcm_available: bool,
    /// 本包编进的 Firebase 项目 id（与网关 `/v1/info` 的 `fcm.projectId` 比对）。
    pub fcm_project_id: Option<String>,
    /// 已登记到服务器的端点（UnifiedPush 为分发器端点，网关通道为 `<网关 origin>/v1/grants/<grant>`）。
    pub synced_endpoint: Option<String>,
    pub subscription_id: Option<String>,
    pub error: Option<String>,
}

/// 分享进来的一个文件（已拷到应用缓存目录）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ShareFile {
    pub path: String,
    pub name: String,
    #[serde(default)]
    pub mime: String,
    #[serde(default)]
    pub size: u64,
}

/// 原生侧没收下的文件：`too_large` / `too_many` / `unreadable`。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ShareRejected {
    pub name: String,
    pub reason: String,
}

/// 分享从哪里来（M52）：`share` = 系统分享面板；`text` = Android 选中文字菜单；`open` = 打开方式、拖到图标、「发送到」；
/// `service` = macOS 服务菜单；`extension` = iOS 扩展存下的待处理分享。
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum ShareSource {
    #[default]
    Share,
    Text,
    Open,
    Service,
    Extension,
}

/// 分享已选好的落点（Android 直达快捷方式、iOS 建议行或扩展里选的线程）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ShareTarget {
    pub thread_id: String,
}

/// 一次系统分享（`ACTION_SEND` / `SEND_MULTIPLE` / `PROCESS_TEXT`）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ShareIntake {
    pub id: String,
    #[serde(default)]
    pub source: ShareSource,
    #[serde(default)]
    pub text: Option<String>,
    #[serde(default)]
    pub files: Vec<ShareFile>,
    #[serde(default)]
    pub rejected: Vec<ShareRejected>,
    #[serde(default)]
    pub target: Option<ShareTarget>,
    /// 仅 `extension`：扩展里已选落点但没发出时写下的话。
    #[serde(default)]
    pub note: Option<String>,
    /// 仅 `extension`：扩展投递过、没等到结果，这是开始投递的时刻（Unix 毫秒）；服务端可能已经收到。
    #[serde(default)]
    pub maybe_sent_at: Option<i64>,
}

/// 发布为系统直达分享目标的一个落点（`intakeTargetsSet` 的一项；Rust 已校验线程 id 与标题）。
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct IntakeShortcut {
    /// `thread` / `assistant` / `bot` / `space`。
    pub kind: String,
    pub thread_id: String,
    pub title: String,
    /// `NotificationAvatar` 原样（原生侧自行校验字段）。
    #[serde(default)]
    pub avatar: serde_json::Value,
}

/// `intakeTargetsSet` 的应答：实际发布的直达目标数。
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct IntakeTargetsResult {
    #[serde(default)]
    pub published: u32,
}

/// 原生底栏一项的图标：SF Symbol 名、单个字形，或 PNG 的 base64（不带 `data:` 前缀）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum TabBarIcon {
    Symbol(String),
    Glyph(String),
    Image(String),
}

/// 原生底栏一项右上角的状态点。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum TabBarBadge {
    Accent,
    Warn,
    Err,
}

/// 原生底栏的一项。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct TabBarItem {
    pub id: String,
    pub label: String,
    pub icon: TabBarIcon,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub badge: Option<TabBarBadge>,
}

/// 胶囊在网页布局视口里的矩形（CSS px）。
#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize)]
pub struct TabBarFrame {
    pub x: f64,
    pub y: f64,
    pub width: f64,
    pub height: f64,
}

/// iPhone Duo 竖栏所在的物理边（`RailProbe` 按竖栏矩形在屏幕中线哪一侧判定，不随书写方向翻转）。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum RailSide {
    Left,
    Right,
}

/// 原生底栏的整份状态（`tabBarSet` 的 `spec`）。底栏浮在 WebView 之上，右缘随根滚动裁到卡片左缘（bridge ≥ 8）。
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct TabBarSpec {
    pub items: Vec<TabBarItem>,
    /// 选中项 id（= 当前路由的分区；原生点击不自己改它）。
    pub selected: String,
    pub frame: TabBarFrame,
    pub dark: bool,
    /// `#rrggbb`；`None` = 系统强调色。
    pub accent: Option<String>,
}

/// 网页内容（菜单、弹层、软键盘）是否压在底栏位置上（`tabBarCover` 的载荷）：压住时原生底栏整块隐藏、不接触摸。
/// 没压住时只在卡片左缘越过底栏右缘（原生自己从根滚动位移算出）后接触摸。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub struct TabBarCover {
    pub covered: bool,
}

/// 下沉侧栏改由 WKWebView 的根滚动驱动（`sinkSet` 的载荷，bridge ≥ 8）：`on` 时原生按 `contentOffset` 跟随，
/// 原生底栏与页头才允许接管。`trace`：原生回传根滚动轨迹（`Event::Sink`，含 move 的调用栈）；只有 debug 包为真，
/// 发布包不装轨迹回调，滚动的 KVO 里不取栈、不发事件。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub struct SinkSet {
    pub on: bool,
    #[serde(default)]
    pub trace: bool,
}

/// 程序化开合（`sinkShow` 的载荷）：滚到打开位（`open`）或关闭位；`animated` 时逐帧推进，否则一步落位。
/// 网页发起的 smooth 滚动在 WKWebView 的主框架上会被拉回（M20 探针），所以平滑开合由原生做。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub struct SinkShow {
    pub open: bool,
    pub animated: bool,
}

/// 原生页头里各控件的矩形（CSS px）；与底栏同形。
pub type HeaderFrame = TabBarFrame;

/// orb 状态珠的画法（网页 `OrbBead` 的各档 + `err` = 7pt 错误色圆点）。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum HeaderOrb {
    Booting,
    Ready,
    Working,
    Freezing,
    Frozen,
    Stopped,
    Deleted,
    Failed,
    Err,
}

/// 五选一：`symbol` / `glyph`（可带 `bg`、`fg`）/ `mask`（可带 `bg`、`fg`）/ `dot` / `orb`（校验在壳的 `mobile_logic::valid_header`）。
/// 颜色一律 `#rrggbb`。`mask` 是白色字形、透明底的 PNG（base64，不带 data: 前缀），原生当模板图按 `fg` 着色：
/// 系统字体画不了的 Nerd Font 私有区字形由网页用自带字体画好后这样交过来。
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct HeaderIcon {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub symbol: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub glyph: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub mask: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub bg: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub fg: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub dot: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub orb: Option<HeaderOrb>,
}

/// 说明行的语气（目前只有错误色）。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum HeaderTone {
    Err,
}

/// 视图钮 / 菜单项文字后的提醒点。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum HeaderDot {
    Accent,
    Warn,
}

/// 一段「图形 + 文字」：标题胶囊第二行的一段、菜单行的说明行。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct HeaderSeg {
    pub text: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub icon: Option<HeaderIcon>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub tone: Option<HeaderTone>,
}

/// 标题胶囊第二行末尾的标记图标（定时、公开、PR…）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct HeaderMark {
    pub symbol: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub dim: Option<bool>,
}

/// 菜单的一项：`id` 在菜单内唯一，子项是 `<父 id>/<key>`；原生点击原样回传。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct HeaderItem {
    pub id: String,
    pub label: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub icon: Option<HeaderIcon>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub sub: Option<HeaderSeg>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub hint: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub dot: Option<HeaderDot>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub pulse: Option<bool>,
    /// 给出即单选项；`true` 时右侧打勾。
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub checked: Option<bool>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub danger: Option<bool>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub disabled: Option<bool>,
    /// 选中时原生把这段文字写进剪贴板。
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub copy: Option<String>,
    /// 一级子页（子项不能再有 children）。
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub children: Vec<HeaderItem>,
}

/// 一个弹出菜单：顶部宫格、浅底状态块、其余分组（组间一条细线）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct HeaderMenu {
    /// 读屏用的菜单名。
    pub label: String,
    /// 打开时是否压暗页面（标题菜单 true，视图菜单 false）。
    pub dim: bool,
    #[serde(default)]
    pub quick: Vec<HeaderItem>,
    #[serde(default)]
    pub status: Vec<HeaderItem>,
    pub groups: Vec<Vec<HeaderItem>>,
}

/// 网页给的调色板（`#rrggbb`）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct HeaderPalette {
    pub accent: String,
    pub brand: String,
    pub err: String,
    pub warn: String,
    pub good: String,
    pub frost: String,
}

/// 可调参数（0–1）：遮罩不透明度、面板底色着色强度。
#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize)]
pub struct HeaderTune {
    pub scrim: f64,
    pub tint: f64,
}

/// 读屏文案：子页的返回行、关闭区。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct HeaderText {
    pub back: String,
    pub close: String,
}

/// 侧栏圆钮。
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct HeaderLead {
    pub frame: HeaderFrame,
    pub symbol: String,
    pub label: String,
}

/// 两行标题胶囊与它的菜单。
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct HeaderTitle {
    pub frame: HeaderFrame,
    pub text: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub icon: Option<HeaderIcon>,
    /// 有值时第二行只显示它（错误色）。
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    pub meta: Vec<HeaderSeg>,
    pub marks: Vec<HeaderMark>,
    /// 读屏读的整句。
    pub label: String,
    pub menu: HeaderMenu,
    /// 一行的名字胶囊（Bot 主线页头，bridge ≥ 20）：名字 + 细竖线 + 状态（`meta` 第一段，圆点呼吸）；
    /// 标题菜单面板居中挂在胶囊下方，宽度不随胶囊。缺省 = 两行标题胶囊。
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub pill: bool,
}

/// 工具钮里的圆形头像（bridge ≥ 21）四选一：`image`（`AVATAR_PX` 见方的 PNG，base64，不带 data: 前缀）/
/// `glyph` / `mask`（同 `HeaderIcon`）/ `symbol`；后三种原生画在品牌色浅底的圆里（校验在壳的 `mobile_logic::valid_header`）。
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct HeaderAvatar {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub image: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub glyph: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub mask: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub symbol: Option<String>,
}

/// 工具胶囊里的一枚图标钮（Bot 主线页头的「现场」「文件库」；旁支对话页头的「回主线」头像钮）。
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct HeaderTool {
    pub id: String,
    /// SF Symbol；带 `avatar` 时只是旧壳（bridge 20）的退路。
    pub symbol: String,
    pub label: String,
    /// 开着（如「现场」已打开）：钮下垫一层浅底。
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub on: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub dot: Option<HeaderDot>,
    /// 圆形头像（bridge ≥ 21）：有它时钮里画头像、不画 `symbol`。
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub avatar: Option<HeaderAvatar>,
    /// 头像右下角的小角标（SF Symbol，bridge ≥ 21），只配 `avatar`。
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub badge: Option<String>,
}

/// 右上的工具胶囊（bridge ≥ 20）：一块玻璃里并排几枚图标钮，点了发 `tool` 事件。
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct HeaderTools {
    pub frame: HeaderFrame,
    pub items: Vec<HeaderTool>,
}

/// 视图圆钮与它的菜单。
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct HeaderTrail {
    pub frame: HeaderFrame,
    pub symbol: String,
    pub label: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub dot: Option<HeaderDot>,
    pub menu: HeaderMenu,
}

/// 原生页头的整份状态（`headerSet` 的 `spec`）。
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct HeaderSpec {
    /// 线程 id（只有侧栏钮的页是页名，如 `home`）：变了原生收起菜单；事件原样带回。
    pub key: String,
    pub dark: bool,
    pub palette: HeaderPalette,
    pub tune: HeaderTune,
    pub text: HeaderText,
    /// 竖栏在时（iPhone Duo，bridge ≥ 13）侧栏钮挪进竖栏，页头只有标题胶囊：为 `null`（此时必须有 title）。
    pub lead: Option<HeaderLead>,
    /// 没有标题胶囊（首页：只有侧栏钮）时为 `null`（不省略）。
    pub title: Option<HeaderTitle>,
    /// 没有视图钮时为 `null`（不省略）。
    pub trail: Option<HeaderTrail>,
    /// 工具胶囊（bridge ≥ 20）；没有时省略。
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub tools: Option<HeaderTools>,
}

/// 控件层的呈现状态（`headerShow` 的载荷）：透明度；`ms` 为 0 立即生效，否则淡入淡出 `ms` 毫秒。
/// 水平位移与是否接触摸由原生按根滚动位移自己算（bridge ≥ 8），网页不发。
#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize)]
pub struct HeaderShow {
    pub alpha: f64,
    #[serde(default)]
    pub ms: u32,
}

/// 两个菜单。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum HeaderMenuKind {
    Title,
    Trail,
}

/// `headerMenu` 的载荷：`open` 为空 = 收起（不省略）；`page` = 直接停在某个子页（父项 id）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct HeaderMenuCmd {
    pub open: Option<HeaderMenuKind>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub page: Option<String>,
}

/// 原生页头事件的种类：`lead` 点了侧栏钮；`menu` 用户打开 / 关闭了菜单；`select` 选了一项；
/// `tool` 点了工具胶囊里的一枚钮（`id` = 钮的 id，bridge ≥ 20）。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum HeaderOp {
    Lead,
    Menu,
    Select,
    Tool,
}

/// `headerProbe` 的返回（调试）：屏幕中心与三件控件中心的触摸是否被原生层截住。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub struct HeaderProbe {
    pub center: bool,
    pub lead: bool,
    pub title: bool,
    #[serde(default)]
    pub trail: bool,
}

/// 原生竖栏的侧栏开关（iPhone Duo，iOS 27.1+）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RailLead {
    pub label: String,
    /// 侧栏开着。
    pub active: bool,
}

/// 原生竖栏的一个页头操作：有 `menu` 的是系统菜单钮（点开 UIMenu），没有的是普通钮。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RailAction {
    pub id: String,
    pub symbol: String,
    pub label: String,
    /// 缺省 false。
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub active: Option<bool>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub dot: Option<HeaderDot>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub menu: Option<HeaderMenu>,
}

/// 竖排的分区（与原生底栏同一组项）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RailTabs {
    /// 读屏名。
    pub label: String,
    pub items: Vec<TabBarItem>,
    /// 选中项 id（必须是某一项的 id；原生点击不自己改它）。
    pub selected: String,
}

/// 原生竖栏的整份状态（`railSet` 的 `spec`，bridge ≥ 13）。几何由原生 `RailProbe` 自己算，网页只发内容。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RailSpec {
    /// 页面键：变了原生收起开着的菜单；事件原样带回。
    pub key: String,
    pub dark: bool,
    pub palette: HeaderPalette,
    /// 网页内容（对话框、遮罩）压在竖栏上：原生隐藏且不接触摸。
    pub covered: bool,
    pub lead: RailLead,
    /// 从上到下。
    pub actions: Vec<RailAction>,
    pub tabs: RailTabs,
}

/// `railSet` 的载荷：`spec` 为 null = 撤掉原生竖栏（不省略）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RailSetArgs {
    pub spec: Option<RailSpec>,
}

/// 原生竖栏被点的部位：`lead` 侧栏开关、`action` 普通操作钮、`item` 菜单钮里选了一项、`tab` 分区。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum RailPart {
    Lead,
    Action,
    Item,
    Tab,
}

/// `appIconGet` 的返回：系统是否支持可替换图标，当前用的资源名（`None` = 默认图标）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AppIconState {
    pub supported: bool,
    #[serde(default)]
    pub current: Option<String>,
}

/// 原生 → Rust 事件（`trigger("event", {type, …})`）。
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(
    tag = "type",
    rename_all = "lowercase",
    rename_all_fields = "camelCase"
)]
pub enum Event {
    Resume,
    /// 健康数据有变化，或启动后的第一次检查（iOS）：同步后要调 `health_done`。
    Health,
    Stop,
    Push {
        state: PushState,
    },
    /// 官方推送网关的 challenge 推送到了（FCM data / APNs 载荷里的 `challengeId` 与 `nonce`），交给 Rust 完成授权。
    PushChallenge {
        challenge_id: String,
        nonce: String,
    },
    Share {
        share: ShareIntake,
    },
    Insets {
        #[serde(default)]
        corner_radii: CornerRadii,
        #[serde(default)]
        insets: Insets,
        #[serde(default)]
        safe_area: Insets,
    },
    /// 插件已绑定新的 WebView（Activity 重建后，或被系统销毁后在同一进程里新建并重建了主窗口）；
    /// `url` 是销毁前主框架所在地址（那时还没加载页面则为空）。
    Recreated {
        #[serde(default)]
        url: Option<String>,
    },
    /// 先前的 Activity 已被系统销毁（不是配置变更），同一进程里又新建了 Activity：Rust 要为它重建主窗口。
    /// `url` 仅为这次新收到的 VIEW 深链接，不是销毁前的页面，也不是从任务历史恢复的旧链接。
    Activity {
        #[serde(default)]
        url: Option<String>,
    },
    /// 原生底栏被点了一项（iOS；点已选中项同样上报）。
    TabBar {
        id: String,
    },
    /// 原生页头的交互（iOS）：`lead` 点了侧栏钮；`menu` 用户打开 / 关闭了菜单（`menu` 缺省 = 关闭）；`select` 选了一项。
    Header {
        op: HeaderOp,
        key: String,
        #[serde(default)]
        menu: Option<HeaderMenuKind>,
        #[serde(default)]
        id: Option<String>,
    },
    /// iOS 端到端调试：触摸在页头宿主坐标里的命中结果，不转发给网页。
    HeaderHit {
        x: f64,
        y: f64,
        info: String,
    },
    /// 根滚动的轨迹（iOS，`SinkFollow`）：`op` 为 start / jump / noop / busy / done / cancel（程序化开合），
    /// 或 move（不是程序化开合、也不是手指与惯性造成的位移，带 `stack` 调用栈，查卡片被谁挪走）；
    /// `x` 是当时的 contentOffset.x、`to` 是目的地（move 为位移后的位置）。只供 debug 包的事件日志（CI 端到端）。
    Sink {
        op: String,
        x: f64,
        to: f64,
        #[serde(default)]
        stack: Option<String>,
    },
    /// iOS 点击系统通知后带回站内路径（Android 经 `oryn://` 深链接）。
    NotificationTap {
        #[serde(default)]
        id: String,
        path: String,
    },
    /// 原生竖栏的点击（iOS 27.1+，bridge ≥ 13）：`id` 是操作钮 / 分区的 id（`lead` 没有）；
    /// `item` 是菜单钮里选中的菜单项路径 id（只有 `part` 为 `item` 时有）。
    RailTap {
        key: String,
        part: RailPart,
        #[serde(default, skip_serializing_if = "Option::is_none")]
        id: Option<String>,
        #[serde(default, skip_serializing_if = "Option::is_none")]
        item: Option<String>,
    },
    /// iPhone Duo 的系统竖栏（iOS 27.1+，`RailProbe`）：`side` / `frame` 是 Oryn 自绘竖栏的物理边与矩形（UIKit 的 bar 布局指引，
    /// 顶端让开状态栏与相机；WebView 坐标，pt = CSS px），当前不竖排时两者都缺省；`safe_area` 是竖栏之外内容区的安全区。
    /// `probe` 是原始量测（系统安全区、各布局指引、遮挡区），只进事件日志。
    Rail {
        #[serde(default)]
        side: Option<RailSide>,
        #[serde(default)]
        frame: Option<TabBarFrame>,
        #[serde(default)]
        safe_area: Insets,
        #[serde(default)]
        probe: Option<serde_json::Value>,
    },
}

/// 通知发送者头像种类。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum NotificationAvatarKind {
    Thread,
    Assistant,
    System,
}

/// 通知发送者头像元数据（Android MessagingStyle / iOS Communication Notifications 共用）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct NotificationAvatar {
    pub kind: NotificationAvatarKind,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub icon: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub color: Option<String>,
    /// 预栅格化好的 128×128 头像 PNG base64（不带 `data:` 前缀）。
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub image: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub hash: Option<String>,
}

/// `notify` 的参数（Android 与 iOS 共用）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct NotifyArgs {
    /// 页面给的通知 id。
    pub id: String,
    pub title: String,
    pub body: String,
    /// 点击后打开的站内路径。
    pub path: String,
    /// `zh-CN` | `en`（渠道名等原生文案）。
    pub lang: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub timestamp: Option<i64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub avatar: Option<NotificationAvatar>,
}
/// `notify` 的返回。
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct NotifyResult {
    pub posted: bool,
    #[serde(default)]
    pub reason: Option<String>,
}

/// `syncAssistantAvatar` 的参数（主 App 在拉取或保存全局助手身份后同步给原生通知缓存，供后台推送按 hash 命中）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct AssistantAvatarSyncArgs {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub icon: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub image: Option<String>,
}

/// `clearNotifications` 的参数：`path` 为线程路径（`/t/<id>`）时只清该线程已投递的系统通知，缺省清本应用全部。
/// 屏幕方向（左右两边的横屏都算横屏）。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub enum Orientation {
    Landscape,
    Portrait,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ClearNotificationsArgs {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub path: Option<String>,
}

/// 系统分享面板的锚点：触发按钮的视口矩形（CSS px，WebView 左上为原点），供 iPad 浮层与 macOS picker 定位。
#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize)]
pub struct ShareSheetAnchor {
    pub x: f64,
    pub y: f64,
    pub w: f64,
    pub h: f64,
}

/// 交给系统分享面板的一个文件：壳暂存目录（`<cache>/share-out/<token>/`）里的绝对路径。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ShareSheetFile {
    pub path: String,
    pub name: String,
    pub mime: String,
}

/// `share` 的参数（M52 分享出去）；壳已校验过：`url` 只会是 http(s)，至少有一项非空。
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ShareSheetArgs {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub title: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub text: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub url: Option<String>,
    #[serde(default)]
    pub files: Vec<ShareSheetFile>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub anchor: Option<ShareSheetAnchor>,
}

/// `share` 的返回：`shared` 或 `dismissed`（Android 不回报取消，启动选择器即 `shared`）。
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct ShareSheetResult {
    pub result: String,
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::{json, Value};

    const SET: &str = include_str!("../fixtures/tab-bar-set.json");
    const COVER: &str = include_str!("../fixtures/tab-bar-cover.json");
    const SINK_SET: &str = include_str!("../fixtures/sink-set.json");
    const SINK_SHOW: &str = include_str!("../fixtures/sink-show.json");
    const HEADER_SET: &str = include_str!("../fixtures/header-set.json");
    const HEADER_SHOW: &str = include_str!("../fixtures/header-show.json");
    const HEADER_MENU: &str = include_str!("../fixtures/header-menu.json");
    const HEADER_LEAD: &str = include_str!("../fixtures/header-lead.json");
    const RAIL_SET: &str = include_str!("../fixtures/rail-set.json");
    const RAIL_TAP: &str = include_str!("../fixtures/rail-tap.json");

    /// JSON 里整数与浮点不相等（`12` ≠ `12.0`），比较前统一成浮点。
    fn norm(v: Value) -> Value {
        match v {
            Value::Number(n) => json!(n.as_f64()),
            Value::Array(a) => Value::Array(a.into_iter().map(norm).collect()),
            Value::Object(o) => Value::Object(o.into_iter().map(|(k, v)| (k, norm(v))).collect()),
            other => other,
        }
    }

    #[test]
    fn tab_bar_set_fixture_round_trips() {
        let raw: Value = serde_json::from_str(SET).unwrap();
        let spec: TabBarSpec = serde_json::from_value(raw.clone()).unwrap();
        assert_eq!(spec.items.len(), 4);
        assert_eq!(
            spec.items[1].icon,
            TabBarIcon::Glyph("🦊".into()),
            "图标是外部标记的单键对象"
        );
        assert_eq!(spec.items[1].badge, Some(TabBarBadge::Accent));
        assert_eq!(spec.items[2].badge, None);
        assert_eq!(norm(serde_json::to_value(&spec).unwrap()), norm(raw));
        // 撤栏：`{"spec": null}`
        let none: Option<TabBarSpec> = serde_json::from_value(Value::Null).unwrap();
        assert_eq!(json!({ "spec": none }), json!({ "spec": null }));
    }

    #[test]
    fn sink_and_cover_fixtures_round_trip() {
        let raw: Value = serde_json::from_str(COVER).unwrap();
        let cover: TabBarCover = serde_json::from_value(raw.clone()).unwrap();
        assert_eq!(cover, TabBarCover { covered: true });
        assert_eq!(serde_json::to_value(cover).unwrap(), raw);
        let raw: Value = serde_json::from_str(SINK_SET).unwrap();
        let set: SinkSet = serde_json::from_value(raw.clone()).unwrap();
        assert_eq!(
            set,
            SinkSet {
                on: true,
                trace: true
            }
        );
        assert_eq!(serde_json::to_value(set).unwrap(), raw);
        let raw: Value = serde_json::from_str(SINK_SHOW).unwrap();
        let show: SinkShow = serde_json::from_value(raw.clone()).unwrap();
        assert_eq!(
            show,
            SinkShow {
                open: true,
                animated: true
            }
        );
        assert_eq!(serde_json::to_value(show).unwrap(), raw);
    }

    #[test]
    fn tab_bar_event_parses() {
        let event: Event = serde_json::from_value(json!({"type": "tabbar", "id": "more"})).unwrap();
        assert_eq!(event, Event::TabBar { id: "more".into() });
    }

    #[test]
    fn header_set_fixture_round_trips() {
        let raw: Value = serde_json::from_str(HEADER_SET).unwrap();
        let spec: HeaderSpec = serde_json::from_value(raw.clone()).unwrap();
        assert_eq!(norm(serde_json::to_value(&spec).unwrap()), norm(raw));
        let menu = &spec.title.as_ref().unwrap().menu;
        assert_eq!(menu.quick.len(), 3);
        assert_eq!(menu.status[0].children.len(), 4);
        assert_eq!(
            menu.status[0]
                .sub
                .as_ref()
                .and_then(|s| s.icon.as_ref())
                .and_then(|i| i.orb),
            Some(HeaderOrb::Working)
        );
        assert_eq!(
            menu.status[2].sub.as_ref().and_then(|s| s.tone),
            Some(HeaderTone::Err)
        );
        assert!(menu.groups[1][1].copy.is_some());
        let trail = spec.trail.as_ref().unwrap();
        assert_eq!(trail.dot, Some(HeaderDot::Warn));
        assert_eq!(
            trail.menu.groups[0][1].checked,
            Some(false),
            "单选项未选中时 checked 显式为 false"
        );
        // 没有视图钮：`trail` 序列化为 null（不省略）
        let bare = HeaderSpec {
            trail: None,
            ..spec
        };
        assert_eq!(serde_json::to_value(&bare).unwrap()["trail"], Value::Null);
        // 撤掉：`{"spec": null}`
        let none: Option<HeaderSpec> = serde_json::from_value(Value::Null).unwrap();
        assert_eq!(json!({ "spec": none }), json!({ "spec": null }));
    }

    #[test]
    fn header_lead_fixture_round_trips() {
        // 只有侧栏钮（首页）：`title` 与 `trail` 都序列化为 null（不省略）
        let raw: Value = serde_json::from_str(HEADER_LEAD).unwrap();
        let spec: HeaderSpec = serde_json::from_value(raw.clone()).unwrap();
        assert_eq!(spec.key, "home");
        assert_eq!((spec.title.is_none(), spec.trail.is_none()), (true, true));
        let back = serde_json::to_value(&spec).unwrap();
        assert_eq!(back["title"], Value::Null);
        assert_eq!(back["trail"], Value::Null);
        assert_eq!(norm(back), norm(raw));
    }

    #[test]
    fn header_show_fixture_round_trips() {
        let raw: Value = serde_json::from_str(HEADER_SHOW).unwrap();
        let show: HeaderShow = serde_json::from_value(raw.clone()).unwrap();
        assert_eq!(
            show,
            HeaderShow {
                alpha: 1.0,
                ms: 120,
            }
        );
        assert_eq!(norm(serde_json::to_value(show).unwrap()), norm(raw));
        // ms 可省
        let bare: HeaderShow = serde_json::from_value(json!({"alpha": 0})).unwrap();
        assert_eq!(bare.ms, 0);
    }

    #[test]
    fn header_menu_fixture_round_trips() {
        let raw: Value = serde_json::from_str(HEADER_MENU).unwrap();
        let menu: HeaderMenuCmd = serde_json::from_value(raw.clone()).unwrap();
        assert_eq!(
            menu,
            HeaderMenuCmd {
                open: Some(HeaderMenuKind::Title),
                page: Some("env".into())
            }
        );
        assert_eq!(serde_json::to_value(&menu).unwrap(), raw);
        // 收起：`open` 为 null 且不省略
        let close = HeaderMenuCmd {
            open: None,
            page: None,
        };
        assert_eq!(serde_json::to_value(&close).unwrap(), json!({"open": null}));
    }

    #[test]
    fn header_event_parses() {
        let select: Event = serde_json::from_value(
            json!({"type": "header", "op": "select", "key": "k", "menu": "title", "id": "env/freeze"}),
        )
        .unwrap();
        assert_eq!(
            select,
            Event::Header {
                op: HeaderOp::Select,
                key: "k".into(),
                menu: Some(HeaderMenuKind::Title),
                id: Some("env/freeze".into()),
            }
        );
        let close: Event =
            serde_json::from_value(json!({"type": "header", "op": "menu", "key": "k"})).unwrap();
        assert_eq!(
            close,
            Event::Header {
                op: HeaderOp::Menu,
                key: "k".into(),
                menu: None,
                id: None
            }
        );
    }

    #[test]
    fn header_probe_parses() {
        let probe: HeaderProbe =
            serde_json::from_value(json!({"center": false, "lead": true, "title": true})).unwrap();
        assert_eq!(
            probe,
            HeaderProbe {
                center: false,
                lead: true,
                title: true,
                trail: false
            }
        );
    }

    #[test]
    fn rail_set_fixture_round_trips() {
        let raw: Value = serde_json::from_str(RAIL_SET).unwrap();
        let args: RailSetArgs = serde_json::from_value(raw.clone()).unwrap();
        assert_eq!(serde_json::to_value(&args).unwrap(), raw);
        let spec = args.spec.as_ref().unwrap();
        assert_eq!(spec.actions.len(), 2);
        let tree = &spec.actions[0];
        assert_eq!(
            (tree.active, tree.dot, tree.menu.is_none()),
            (Some(true), Some(HeaderDot::Accent), true)
        );
        let more = &spec.actions[1];
        assert_eq!(more.active, None);
        assert_eq!(more.menu.as_ref().unwrap().groups[0].len(), 2);
        assert_eq!(spec.tabs.items.len(), 4);
        assert_eq!(spec.tabs.items[1].icon, TabBarIcon::Glyph("🦊".into()));
        assert_eq!(spec.tabs.selected, "threads");
        // 撤掉：`{"spec": null}`（不省略）
        assert_eq!(
            serde_json::to_value(RailSetArgs { spec: None }).unwrap(),
            json!({ "spec": null })
        );
    }

    #[test]
    fn rail_tap_events_round_trip() {
        let raw: Vec<Value> = serde_json::from_str(RAIL_TAP).unwrap();
        let events: Vec<Event> = raw
            .iter()
            .map(|v| serde_json::from_value(v.clone()).unwrap())
            .collect();
        let tap = |part, id: Option<&str>, item: Option<&str>| Event::RailTap {
            key: "t/T-1".into(),
            part,
            id: id.map(Into::into),
            item: item.map(Into::into),
        };
        assert_eq!(
            events,
            [
                tap(RailPart::Lead, None, None),
                tap(RailPart::Action, Some("tree"), None),
                tap(RailPart::Item, Some("more"), Some("archive")),
                tap(RailPart::Tab, Some("projects"), None),
            ]
        );
        // 缺省的 id / item 不输出
        for (event, raw) in events.iter().zip(&raw) {
            assert_eq!(&serde_json::to_value(event).unwrap(), raw);
        }
        // 与竖栏几何事件并存
        let rail: Event = serde_json::from_value(json!({"type": "rail"})).unwrap();
        assert!(matches!(rail, Event::Rail { side: None, .. }));
    }

    #[test]
    fn notify_args_and_tap_event_round_trip() {
        let args = NotifyArgs {
            id: "ntf_1".into(),
            title: "DOCKER: Fix".into(),
            body: "Done".into(),
            path: "/t/T-1".into(),
            lang: "zh-CN".into(),
            timestamp: Some(1_730_000_000_000),
            avatar: Some(NotificationAvatar {
                kind: NotificationAvatarKind::Thread,
                icon: Some("🐳".into()),
                color: Some("blue".into()),
                image: None,
                hash: None,
            }),
        };
        let v = serde_json::to_value(&args).unwrap();
        assert_eq!(v["timestamp"], 1_730_000_000_000i64);
        assert_eq!(v["avatar"]["kind"], "thread");
        assert_eq!(v["avatar"]["icon"], "🐳");
        assert_eq!(v["avatar"]["color"], "blue");
        assert!(v["avatar"].get("image").is_none());

        let tap: Event = serde_json::from_value(json!({
            "type": "notificationtap",
            "id": "ntf_1",
            "path": "/t/T-1"
        }))
        .unwrap();
        assert_eq!(
            tap,
            Event::NotificationTap {
                id: "ntf_1".into(),
                path: "/t/T-1".into(),
            }
        );
    }

    /// K5：推送状态的新字段、`apns` 通道、`pushchallenge` 事件与 `pushEnable` 的 `transport`。
    #[test]
    fn push_k5_shapes() {
        let s: PushState = serde_json::from_value(json!({
            "permission": "granted", "enabled": true, "channel": "apns",
            "p256dh": "k", "auth": "a", "apnsToken": "abcd", "syncedEndpoint": null
        }))
        .unwrap();
        assert_eq!(s.channel, Some(PushChannel::Apns));
        assert_eq!(s.apns_token.as_deref(), Some("abcd"));
        assert!(!s.fcm_available, "iOS 缺省 false");
        let s: PushState = serde_json::from_value(json!({
            "enabled": true, "channel": "fcm", "fcmAvailable": true, "fcmProjectId": "oryn-test"
        }))
        .unwrap();
        assert!(s.fcm_available);
        assert_eq!(s.fcm_project_id.as_deref(), Some("oryn-test"));
        let e: Event = serde_json::from_value(json!({
            "type": "pushchallenge", "challengeId": "BBBBBBBBBBBBBBBBBBBBBB", "nonce": "CCCCCCCCCCCCCCCCCCCCCC"
        }))
        .unwrap();
        assert_eq!(
            e,
            Event::PushChallenge {
                challenge_id: "BBBBBBBBBBBBBBBBBBBBBB".into(),
                nonce: "CCCCCCCCCCCCCCCCCCCCCC".into(),
            }
        );
        assert_eq!(
            serde_json::to_value(PushTransport::UnifiedPush).unwrap(),
            json!("unifiedpush")
        );
        assert_eq!(
            serde_json::to_value(PushTransport::default()).unwrap(),
            json!("default")
        );
    }
}
