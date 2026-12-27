/**
 * 宿主适配（M6 计划 6.1）：同一套 Web UI 跑在浏览器里（web）或桌面壳的主窗口里（tauri，加载服务器自己的 Web UI）。
 * - 判定：壳的 initialization_script 写入 `window.__ORYN_HOST__ = {kind: "tauri", platform, version, bridge}`，
 *   且能取到 Tauri 的 `invoke`（`withGlobalTauri` 的 `__TAURI__.core.invoke`，退而取 `__TAURI_INTERNALS__.invoke`）。
 *   不依赖 `@tauri-apps/api`。
 * - web：前台 = 标签页可见；其余全部空操作，`desktop = null`——纯 Web 的行为与以前完全相同。
 * - tauri：壳经 `window.dispatchEvent(new CustomEvent("oryn:host", {detail}))` 推送事件（`visibility` / `navigate` /
 *   `update`；`launcher` 只给连接页）；前台 = 标签页可见且壳报告窗口可见（未隐藏 / 最小化）。
 *   发出即忘的命令（`ready` / `notify` / `setStatus` / `setLanguage` / `reauth` / `changeServer`）吞掉 invoke 的拒绝并
 *   `console.warn`，宿主异常不能把页面弄崩；`desktop.*` 里有返回值的方法把拒绝交给调用方（设置页显示错误）。
 * 桌面壳 bridge ≥ 18 另有 `localAgent` 事件（本机 Agent 状态变了），`desktop.localAgent` 非空。
 * `reauth` 每个页面只发一次：壳收到后总会把主窗口整页导航走（换取成功去 `/auth/app`，失败回连接页），
 * 同一次 401 经多个入口（请求钩子、`me` 查询、WS）报上来也只算一次，不会误触壳的「60 秒内 3 次」循环保护。
 * 兼容：以后新增宿主命令就把 `BRIDGE` 加一，调用新命令前比较 `__ORYN_HOST__.bridge`。
 * 移动壳（M7 计划 4.1，bridge ≥ 2 且 platform 为 android / ios）：`mobile` 非空、`desktop = null`；
 * 另有 `share`（系统分享已上传为附件）、`mobile`（推送状态变了）、`insets`（屏幕圆角与原生 inset 变了）三个事件；
 * 页面里的外链（`target="_blank"` 或跨源 http(s)）与 `window.open` 一律改经 `host_open_external` 交给系统浏览器。
 * 桌面壳 bridge ≥ 3 去掉了系统标题栏：`__ORYN_HOST__.chrome` 声明按钮布局，窗口操作与 `window` 事件见 `window-chrome.ts`。
 * 移动壳 bridge ≥ 8 且 platform 为 ios：`mobile.sink` / `mobile.tabBar` / `mobile.header` 非空。下沉侧栏的卡片开合是 WKWebView
 * 根滚动视图的横向滚动（`native-sink.ts`），原生按 `contentOffset` 跟随：原生底栏（系统 UITabBar 浮在 WebView 之上、右缘裁到
 * 卡片左缘，`native-tab-bar.ts`）与原生页头（`native-header.ts`）的位置都由原生自己算，网页只发 spec、遮挡与透明度。
 * 另有 `tabbar` 与 `header` 事件。壳在本页 `host_sink_set(true)` 生效前拒绝非空的底栏 / 页头 spec；
 * bridge ≤ 7 的壳（页头靠跨进程对时跟随）一律用网页页头与网页底栏。
 * iOS 壳另有 `rail` 事件（iPhone Duo 竖栏，iOS 27.1+）：系统把工具栏竖排在哪一侧、Oryn 竖栏的矩形与竖栏之外内容区的安全区，
 * 几何变了就发、页面就绪时重发一次（`rail.ts`）；旧壳不发，页面照旧。
 */

import type { IntakeTarget } from "../api/intake-queries";
import type { AssistantFile, Attachment } from "./attachments";

export type HostPlatform = "linux" | "macos" | "windows" | "android" | "ios";

export interface HostNotificationAvatar {
	kind: "thread" | "assistant" | "system";
	/** 单个字形（普通线程标题卡图标，或全局助手自定义字形）。 */
	icon?: string;
	/** 线程色（red / orange / yellow / green / teal / blue / purple / pink）。 */
	color?: string;
	/** 预栅格化好的 128×128 头像 PNG base64（不带 data: 前缀）。 */
	image?: string;
	/** 全局助手自定义头像内容的 8 位 SHA-256 摘要。 */
	hash?: string;
}

export interface HostNotification {
	id: string;
	title: string;
	body: string;
	/** 点击后打开的站内路径（如 `/t/<id>`）。 */
	path: string;
	/** 通知创建时间（毫秒），供移动端 MessagingStyle 显示。 */
	timestamp?: number;
	/** 通知发送者头像元数据。 */
	avatar?: HostNotificationAvatar;
}

export interface HostStatusItem {
	threadId: string;
	title: string;
	kind: "awaiting" | "unread";
}

/** 托盘面板里的一条线程（bridge ≥ 19）。 */
export interface HostPanelThread {
	threadId: string;
	title: string;
	/** 所属项目的名字。 */
	project?: string;
	/** 进行中的线程正在做什么（索引里的 `activity`）。 */
	activity?: string;
	updatedAt: number;
}

/** 托盘面板的分组（bridge ≥ 19）：各组已排好并截断，`workingCount` 是截断前的数量。 */
export interface HostPanelStatus {
	awaiting: HostPanelThread[];
	unread: HostPanelThread[];
	working: HostPanelThread[];
	/** 只在前三组都为空时有。 */
	recent: HostPanelThread[];
	workingCount: number;
	theme: "light" | "dark";
	accent: string;
}

export interface HostStatus {
	awaiting: number;
	unread: number;
	/** ≤5 条，先待处理后未读。 */
	items: HostStatusItem[];
	/** 托盘面板的分组（只交给 bridge ≥ 19 的桌面壳；旧壳忽略未知字段）。 */
	panel?: HostPanelStatus;
}

export interface DesktopSettings {
	shortcut: string;
	/** 快速提问小窗的快捷键：键不存在 = 旧壳（没有小窗）。 */
	quickShortcut?: string;
	/** 小窗空闲多少分钟后回到输入条（0 = 从不）：键不存在 = 旧壳。 */
	quickResetMinutes?: number;
	closeToTray: boolean;
	autoUpdate: boolean;
	/** 系统里是否登记了开机自启：键不存在 = 旧壳（不支持）；`null` = 读不到。 */
	autostart?: boolean | null;
	/** 由开机自启拉起时不显示主窗口（旧壳缺省）。 */
	startHidden?: boolean;
}

export type UpdateState =
	| "none"
	| "available"
	| "downloading"
	| "ready"
	| "error";

export interface DesktopInfo {
	version: string;
	settings: DesktopSettings;
	/** 快捷键注册失败的原因（解析失败、被占用、Wayland 下不可用）；成功时缺省或 null。 */
	shortcutError?: string | null;
	/** 快速提问快捷键注册失败的原因；成功时缺省或 null。 */
	quickShortcutError?: string | null;
	/** 读取或改动开机自启登记失败的原因；成功时缺省或 null。 */
	autostartError?: string | null;
	tokenStore: "keyring" | "file";
	update: {
		state: UpdateState;
		version?: string | null;
		error?: string | null;
	};
}

/**
 * 桌面壳托管的本机 Agent（bridge ≥ 18）：壳从所连服务器取同版本 orbd，作为绑定到本设备的 runner 运行。
 * `unsupported` 带 `reason`（`platform` = 这台电脑的系统或芯片没有构建；`server` = 服务器没有提供组件）；
 * `failed` 带 `message`（orbd 最后一行报错或请求错误）。
 */
export interface LocalAgentInfo {
	enabled: boolean;
	state: "unsupported" | "off" | "starting" | "running" | "failed";
	reason?: "platform" | "server";
	message?: string;
}

/** 系统文件夹选择框选中的目录：`path` 已换成正斜杠，`git` = 目录下有 `.git`。 */
export interface PickedFolder {
	path: string;
	git: boolean;
}

export interface LocalAgentHost {
	info(): Promise<LocalAgentInfo>;
	setEnabled(on: boolean): Promise<LocalAgentInfo>;
	/** 打开系统文件夹选择框；取消为 null。 */
	pickFolder(): Promise<PickedFolder | null>;
}

export interface DesktopHost {
	info(): Promise<DesktopInfo>;
	setSettings(patch: Partial<DesktopSettings>): Promise<DesktopInfo>;
	checkUpdate(): Promise<{ version: string; notes?: string | null } | null>;
	installUpdate(): Promise<void>;
	changeServer(): void;
	/** 本机 Agent（bridge ≥ 18）；旧壳为 null。 */
	localAgent: LocalAgentHost | null;
}

/**
 * 推送状态（壳归并后的视图，M7 计划 2.7）。bridge ≥ 9 的壳不再报 `unsupported`；旧壳仍可能报，页面的默认分支兜底。
 */
export type MobilePushState =
	| "disabled"
	| "permission_denied"
	| "no_distributor"
	| "registering"
	| "active"
	| "error";

/** 推送通道：UnifiedPush，或经官方推送网关的 FCM（Android gms 包）/ APNs（iOS）。 */
export type MobilePushChannel = "unifiedpush" | "fcm" | "apns";

/** `enablePush` 的通道选择（bridge ≥ 9）：`default` = 本包的默认通道；`unifiedpush` = 手动改用 UnifiedPush。 */
export type MobilePushTransport = "default" | "unifiedpush";

/** 四角半径（CSS px，取不到为 0）。 */
export interface CornerRadii {
	tl: number;
	tr: number;
	bl: number;
	br: number;
}

/** 原生容器加在 WebView 四周的 padding 或安全区四边距离（CSS px）。 */
export interface EdgeInsets {
	top: number;
	right: number;
	bottom: number;
	left: number;
}

/** 屏幕几何：物理屏幕圆角、WebView 外的原生 padding 与 WebView 内部需避让的安全区（`insets` 事件与 `MobileInfo` 同形）。 */
export interface DeviceGeometry {
	cornerRadii: CornerRadii;
	insets: EdgeInsets;
	/** 系统栏 + 刘海/挖孔安全区（Android edge-to-edge 时由壳上报；旧壳与 iOS 缺省）。 */
	safeArea?: EdgeInsets;
}

/** iPhone Duo 竖栏（壳的 `rail` 事件）：物理边、竖栏矩形（布局视口 CSS px，顶端已让开状态栏与相机）、竖栏之外内容区的安全区。 */
export interface RailGeometry {
	side: "left" | "right";
	frame: { x: number; y: number; width: number; height: number };
	safeArea: EdgeInsets;
}
export interface MobileInfo extends Partial<DeviceGeometry> {
	version: string;
	platform: "android" | "ios";
	tokenStore: "keystore" | "keychain";
	/** 系统 WebView 版本（取不到为空串）。 */
	webview: string;
	push: {
		state: MobilePushState;
		/** 当前推送通道；未启用时缺省。 */
		channel?: MobilePushChannel | null;
		/** 可切换到的另一通道（只有 gms 包有）。 */
		alt?: "unifiedpush" | "fcm" | null;
		distributor?: string | null;
		endpointHost?: string | null;
		/** 错误码（`gateway_*` 见 docs/protocol.md「官方推送网关」）或原生 / orynd 原样透传的错误。 */
		error?: string | null;
	};
}

/**
 * 分享从哪里来（M52）：`share` 系统分享面板；`text` Android 选中文字菜单；`open` 打开方式、拖到图标、「发送到」；
 * `service` macOS 服务菜单；`extension` iOS 扩展存下的待处理分享。
 */
export type ShareSource = "share" | "text" | "open" | "service" | "extension";

const SHARE_SOURCES: readonly ShareSource[] = [
	"share",
	"text",
	"open",
	"service",
	"extension",
];

/** 壳暂存、尚未上传的一个文件。 */
export interface ShareFile {
	name: string;
	mime: string;
	size: number;
}

/** 壳拒收或导入失败的一个文件（`reason` 是壳或服务端给的原因码 / 文本）。 */
export interface ShareRejected {
	name: string;
	reason: string;
}

/**
 * 系统分享进来的内容（M52 计划 2.2）。bridge ≥ 15 的壳先发元数据：`files` 还在壳的暂存里，页面选好落点后经
 * `host.intake.import` 按池导入，预填或放弃之后才 `host.intake.ack`。
 * 旧壳（bridge < 15，M7 计划 2.8）已把文件上传为附件，原样放在 `legacy` 里（此时 `files`、`rejected` 为空）。
 */
export interface ShareIntake {
	id: string;
	source: ShareSource;
	text: string | null;
	files: ShareFile[];
	rejected: ShareRejected[];
	/** Android 直达快捷方式、iOS 建议行、扩展里已选好的落点 */
	target?: { threadId: string };
	/** 仅 `extension`：扩展里选了落点但没发出时写下的话 */
	note?: string;
	/** 仅 `extension`：扩展投递过、没等到结果，这是开始投递的时刻（Unix 毫秒）；服务端可能已经收到。旧壳不带 */
	maybeSentAt?: number;
	legacy?: { attachments: Attachment[]; failed: ShareRejected[] };
}

/** 分享进来的文件上传到哪个池：工作线程的附件，或助手文件库（全局助手、Bot、Space）。 */
export type IntakePool = "attachments" | "library";

/** `host_share_import` 的结果：按池给出已上传的附件或库文件，以及没传上去的文件。 */
export interface HostShareImport {
	attachments?: Attachment[];
	files?: AssistantFile[];
	failed: ShareRejected[];
}

/** 分享进来的落点协作（移动壳 bridge ≥ 15；桌面壳 bridge ≥ 16）。 */
export interface HostIntake {
	/** 把这次分享的文件上传到给定的池（不带 threadId）；同一个 id 可以导入不止一次（换落点时）。拒绝原样交给调用方。 */
	import(id: string, pool: IntakePool): Promise<HostShareImport>;
	/** 预填完成或主人放弃之后调用：壳删掉暂存。 */
	ack(id: string): void;
	/** 把落点列表交给壳（Android 发布直达分享目标，iOS 写进分享扩展的快照并 donate 建议行；桌面壳无操作）。 */
	setTargets(targets: IntakeTarget[]): void;
}

/** 可接力的当前页面（Handoff）：`path` 是站内路径（含查询串），`title` 是给系统看的页面标题。 */
export interface HostActivity {
	path: string;
	title: string;
}

/** 交给系统分享面板的内容（`host.shareSheet`；页面入口见 `share-sheet.ts` 的 `openShareSheet`）。 */
export interface HostShareSheet {
	title?: string;
	text?: string;
	url?: string;
	files?: { name: string; blob: Blob }[];
	/** 触发按钮的视口矩形（CSS px） */
	anchor?: DOMRect;
}

/** `unsupported`：浏览器、旧壳（bridge < 14）、Linux 壳或原生调用失败，调用方打开自绘菜单。 */
export type HostShareSheetResult = "shared" | "dismissed" | "unsupported";

/** 原生底栏的一项（iOS 26+，见 `native-tab-bar.ts`）。 */
export interface NativeTabBarItem {
	id: string;
	label: string;
	/** SF Symbol 名 / 单个字形 / PNG 的 base64（不带 data: 前缀）。 */
	icon: { symbol: string } | { glyph: string } | { image: string };
	badge?: "accent" | "warn" | "err";
}

/** 原生底栏的整份状态；只在内容变了时发。 */
export interface NativeTabBarSpec {
	items: NativeTabBarItem[];
	selected: string;
	/** 网页胶囊在布局视口里的矩形（CSS px）；原生底栏按它摆（左右对齐，高度取系统的）。 */
	frame: { x: number; y: number; width: number; height: number };
	dark: boolean;
	/** 选中项颜色 `#rrggbb`；null = 系统强调色。 */
	accent: string | null;
}

export interface NativeTabBarHost {
	/** 拒绝 = 原生底栏不可用，调用方退回网页底栏。 */
	set(spec: NativeTabBarSpec | null): Promise<void>;
	/** 网页内容（菜单、弹层、提示、软键盘）压在底栏位置上：原生隐藏、不接触摸，网页胶囊顶上。 */
	cover(covered: boolean): Promise<void>;
}

/** 下沉侧栏的根滚动跟随（iOS 且 bridge ≥ 8）。 */
export interface NativeSinkHost {
	/** `true`：原生按根滚动的 `contentOffset` 跟随，之后原生底栏 / 页头才允许接管；拒绝 = 不可用。 */
	set(on: boolean): Promise<void>;
	/** 原生根滚动视图开合：`animated` 时逐帧推进，否则一步落位。 */
	show(open: boolean, animated: boolean): Promise<void>;
}

/** orb 状态珠的画法（`OrbBead` 的各档 + `err` = 7px 错误色圆点）。 */
export type NativeOrb =
	| "booting"
	| "ready"
	| "working"
	| "freezing"
	| "frozen"
	| "stopped"
	| "deleted"
	| "failed"
	| "err";

/**
 * 五选一：SF Symbol / 字形方块 / 模板图方块（`bg`、`fg` 只配这两种）/ 纯色圆点 / orb 状态珠。颜色一律 `#rrggbb`。
 * `mask` 是白色字形、透明底的 PNG（base64，不带 data: 前缀），给系统字体画不了的 Nerd 字形用（见 `nerd-mask.ts`）。
 */
export interface NativeIcon {
	symbol?: string;
	glyph?: string;
	mask?: string;
	bg?: string;
	fg?: string;
	dot?: string;
	orb?: NativeOrb;
}

/** 一段「图形 + 文字」：标题胶囊第二行的一段、菜单行的说明行。 */
export interface NativeSeg {
	text: string;
	icon?: NativeIcon;
	tone?: "err";
}

export interface NativeMark {
	symbol: string;
	dim?: boolean;
}

export interface NativeMenuItem {
	/** 菜单内唯一；子项是 `<父 id>/<key>`。原生点击原样回传。 */
	id: string;
	label: string;
	icon?: NativeIcon;
	sub?: NativeSeg;
	hint?: string;
	/** 文字后的提醒点（视图菜单）。 */
	dot?: "accent" | "warn";
	pulse?: boolean;
	/** 给出即单选项；true 时右侧打勾。 */
	checked?: boolean;
	danger?: boolean;
	disabled?: boolean;
	/** 选中时原生把这段文字写进剪贴板（网页不再执行该项的 onSelect）。 */
	copy?: string;
	/** 一级子页（子项不能再有 children）。 */
	children?: NativeMenuItem[];
}

export interface NativeMenu {
	/** 读屏用的菜单名。 */
	label: string;
	/** 打开时是否压暗页面（标题菜单 true，视图菜单 false）。 */
	dim: boolean;
	/** 顶部宫格（常用操作）。 */
	quick: NativeMenuItem[];
	/** 浅底状态块。 */
	status: NativeMenuItem[];
	/** 其余分组，组间一条细线。 */
	groups: NativeMenuItem[][];
}

export interface NativeFrame {
	x: number;
	y: number;
	width: number;
	height: number;
}

/** 原生页头的整份内容（iOS 26+，见 `native-header.ts`）；只在内容变了时发。 */
export interface NativeHeaderSpec {
	/** 线程 id（只有侧栏钮的页是页名，如 `home`）：变了原生收起菜单；事件原样带回。 */
	key: string;
	dark: boolean;
	palette: {
		accent: string;
		brand: string;
		err: string;
		warn: string;
		good: string;
		frost: string;
	};
	/** 可调参数放在网页（改它不用发版）：遮罩不透明度、面板底色着色强度，均 0–1。 */
	tune: { scrim: number; tint: number };
	/** 读屏文案：子页的返回行、关闭区。 */
	text: { back: string; close: string };
	/** iPhone Duo 竖栏在时侧栏钮挪进竖栏：`null`（只有 bridge ≥ 13 的壳收，且此时一定有 title）。 */
	lead: { frame: NativeFrame; symbol: string; label: string } | null;
	/** 没有标题胶囊的页（首页：只有侧栏钮）为 `null`（不省略）。 */
	title: {
		frame: NativeFrame;
		text: string;
		icon?: NativeIcon;
		/** 有值时第二行只显示它（错误色）。 */
		error?: string;
		meta: NativeSeg[];
		marks: NativeMark[];
		/** 读屏读的整句。 */
		label: string;
		menu: NativeMenu;
		/**
		 * 一行的名字胶囊（Bot 主线页头，bridge ≥ 20）：名字 + 细竖线 + 状态（`meta` 至多 1 段，圆点呼吸）；
		 * 菜单面板居中挂在胶囊下方、宽度不随胶囊。缺省 = 两行标题胶囊。
		 */
		pill?: true;
	} | null;
	trail: {
		frame: NativeFrame;
		symbol: string;
		label: string;
		dot?: "accent" | "warn";
		menu: NativeMenu;
	} | null;
	/** 右上的工具胶囊（bridge ≥ 20，`NativeHeaderHost.hero`）：1–4 枚图标钮，点了发 `tool` 事件；没有时省略。 */
	tools?: { frame: NativeFrame; items: NativeTool[] };
}

/**
 * 工具钮里的圆形头像（bridge ≥ 21，`NativeHeaderHost.avatar`）四选一：`image` 是 `NATIVE_AVATAR_PX` 见方的 PNG
 * （base64，不带 data: 前缀）；`glyph` / `mask` 同 `NativeIcon`；`symbol` 是 SF Symbol。后三种原生画在品牌色浅底的圆里。
 */
export type NativeAvatar =
	| { image: string }
	| { glyph: string }
	| { mask: string }
	| { symbol: string };

/** 工具胶囊里的一枚图标钮：`on` = 开着（垫浅底）。 */
export interface NativeTool {
	id: string;
	/** SF Symbol 名；带 `avatar` 时是旧壳（bridge 20）的退路。 */
	symbol: string;
	label: string;
	on?: true;
	dot?: "accent" | "warn";
	/** 圆形头像（bridge ≥ 21）：有它时钮里画头像。 */
	avatar?: NativeAvatar;
	/** 头像右下角的小角标（SF Symbol），只配 `avatar`。 */
	badge?: string;
}

/** 页头控件层的透明度（水平位移与是否接触摸由原生按根滚动自己算）。 */
export interface NativeHeaderShow {
	alpha: number;
	/** 淡入淡出时长（整数毫秒）；0 = 立即。 */
	ms: number;
}

export type NativeMenuKind = "title" | "trail";

export interface NativeHeaderMenu {
	open: NativeMenuKind | null;
	/** 直接停在某个子页（父项 id）。 */
	page?: string;
}

export type NativeHeaderEvent =
	| { op: "lead"; key: string }
	| { op: "menu"; key: string; menu: NativeMenuKind | null }
	| { op: "select"; key: string; menu: NativeMenuKind; id: string }
	| { op: "tool"; key: string; id: string };

export interface NativeHeaderHost {
	/** 壳收名字胶囊（`title.pill`）与工具胶囊（`tools`）：bridge ≥ 20。旧壳会默默丢掉这两项，Bot 主线页头只能用网页页头。 */
	hero: boolean;
	/** 工具钮能画圆形头像与角标（`NativeTool.avatar` / `badge`）：bridge ≥ 21。旧壳丢掉这两项、只画 symbol。 */
	avatar: boolean;
	/** 应答 = 原生页头已经挂到窗口上；拒绝 = 不可用，调用方继续用网页页头。 */
	set(spec: NativeHeaderSpec | null): Promise<void>;
	show(show: NativeHeaderShow): Promise<void>;
	menu(menu: NativeHeaderMenu): Promise<void>;
}

/** 原生竖栏的一个页头操作：有 `menu` 的是系统菜单钮，没有的是普通钮。 */
export interface NativeRailAction {
	id: string;
	/** SF Symbol 名。 */
	symbol: string;
	label: string;
	/** 开着（如信息面板开着）：强调色。 */
	active?: boolean;
	dot?: "accent" | "warn";
	menu?: NativeMenu;
}

/**
 * iPhone Duo 原生竖栏的整份内容（iOS 27.1+，见 `native-rail.ts`）；只在内容变了时发。
 * 矩形不在这里：原生按系统竖排的那一列自己摆（与 `rail` 几何事件同一个矩形）。
 */
export interface NativeRailSpec {
	/** 页面键：变了原生收起开着的菜单；事件原样带回。 */
	key: string;
	dark: boolean;
	palette: NativeHeaderSpec["palette"];
	/** 网页内容（对话框、遮罩）压在竖栏上：原生隐藏、不接触摸。 */
	covered: boolean;
	/** 侧栏开关；`active` = 侧栏开着。 */
	lead: { label: string; active: boolean };
	/** 当前页头的操作（至多 4 个，从上到下）。 */
	actions: NativeRailAction[];
	/** 竖排的分区：与原生底栏同一组项。 */
	tabs: { label: string; items: NativeTabBarItem[]; selected: string };
}

/** 原生竖栏上的点按：侧栏开关、普通操作钮、菜单钮里的一项（`item` = 菜单项路径 id）、分区。 */
export type NativeRailTap =
	| { part: "lead"; key: string }
	| { part: "action"; key: string; id: string }
	| { part: "item"; key: string; id: string; item: string }
	| { part: "tab"; key: string; id: string };

export interface NativeRailHost {
	/** 应答 = 原生竖栏已经挂到窗口上；拒绝 = 不可用（iOS < 27.1），调用方继续画网页竖栏。 */
	set(spec: NativeRailSpec | null): Promise<void>;
}

/** 可替换图标的 id：`default` 与壳带的其它图标（见壳的 `mobile_logic::APP_ICONS`）。 */
export interface AppIconState {
	/** 系统是否允许换图标（iOS 总是 true，留给以后的平台）。 */
	supported: boolean;
	current: string;
	/** 本壳带的全部 id，默认在前；页面只显示自己认识的。 */
	options: string[];
}

export interface AppIconHost {
	get(): Promise<AppIconState>;
	/** 系统改完（并弹出系统提示）才应答；拒绝时图标没变。 */
	set(id: string): Promise<void>;
}

/** 健康数据（M57）在这台 iPhone 上的状态。 */
export interface HealthHostState {
	/** 有 HealthKit。 */
	available: boolean;
	/** 已为当前服务器开启同步。 */
	enabled: boolean;
}

export interface HealthHost {
	state(): Promise<HealthHostState>;
	/** 弹系统授权页并做首次同步；拒绝时也可能已经开启（只是首次同步失败），以 `state()` 为准。 */
	enable(): Promise<void>;
	disable(): Promise<void>;
	sync(): Promise<void>;
}

export interface MobileHost {
	info(): Promise<MobileInfo>;
	/** 健康数据（iOS 且 bridge ≥ 22）；其它情况为 null。 */
	health: HealthHost | null;
	/** 启用推送；`transport` 只在 `pushTransport` 为真（bridge ≥ 9）时传给壳，旧壳一律按缺省通道。 */
	enablePush(transport?: MobilePushTransport): Promise<MobileInfo>;
	disablePush(): Promise<MobileInfo>;
	openExternal(url: string): void;
	shareAck(id: string): void;
	setChrome(c: { dark: boolean; color: string }): void;
	openNotificationSettings(): void;
	/**
	 * 请系统把屏幕横过来、竖回去，锁着竖屏也转；`null` 还给系统（bridge ≥ 24）。更旧的壳为 null。
	 */
	setOrientation: ((to: "landscape" | "portrait" | null) => void) | null;
	/** 把全局助手自定义头像同步到原生共享缓存（供后台推送按 hash 零网络显示）。 */
	syncAssistantAvatar(a: { icon?: string; image?: string }): void;
	/** 清掉通知中心里已投递的系统通知：给 threadId 只清该线程的，不给清本应用全部（bridge ≥ 17；旧壳空操作）。 */
	clearNotifications(threadId?: string): void;
	changeServer(): void;
	pushTransport: boolean;
	/** 下沉侧栏的根滚动跟随（iOS 且 bridge ≥ 8）；其它情况为 null，卡片用网页手势。 */
	sink: NativeSinkHost | null;
	/** 原生底栏（iOS 且 bridge ≥ 8）；其它情况为 null，用网页底栏。 */
	tabBar: NativeTabBarHost | null;
	/** 原生页头（iOS 且 bridge ≥ 8）；其它情况为 null，用网页页头。 */
	header: NativeHeaderHost | null;
	/** iPhone Duo 原生竖栏（iOS 且 bridge ≥ 13）；其它情况为 null，竖排时画网页竖栏。 */
	rail: NativeRailHost | null;
	/** 可替换图标（iOS 且 bridge ≥ 6）；其它情况为 null，设置里不显示这一项。 */
	appIcon: AppIconHost | null;
}

export interface Host {
	readonly kind: "web" | "tauri";
	readonly platform: HostPlatform | null;
	/** 页面是否正被人看着：web = 标签页可见；tauri = 标签页可见且窗口未隐藏 / 最小化。 */
	isForeground(): boolean;
	onForegroundChange(cb: () => void): () => void;
	/** 系统从休眠 / 锁屏唤醒（桌面壳由原生事件推送；浏览器与旧壳无操作）。 */
	onWake(cb: () => void): () => void;
	onNavigate(cb: (path: string) => void): () => void;
	onUpdate(cb: () => void): () => void;
	/** 本机 Agent 的状态变了，调用方重取 `desktop.localAgent.info()`（仅桌面壳 bridge ≥ 18）。 */
	onLocalAgent(cb: () => void): () => void;
	/** 启动握手；返回壳里待开的路径（没有则 null）。web 下恒为 null。 */
	ready(lang: string, path: string): Promise<string | null>;
	notify(n: HostNotification): void;
	setStatus(s: HostStatus): void;
	setLanguage(lang: string): void;
	reauth(path: string): void;
	/** 系统分享进来的内容（移动壳；桌面壳 bridge ≥ 16 起也会触发：打开方式、拖到图标、「发送到」、服务菜单）。 */
	onShare(cb: (s: ShareIntake) => void): () => void;
	/** 推送状态变了，调用方重取 `mobile.info()`（仅移动壳）。 */
	onMobile(cb: () => void): () => void;
	/** 屏幕圆角 / inset 变了（旋转、折叠、软键盘；仅移动壳）。 */
	onInsets(cb: (g: DeviceGeometry) => void): () => void;
	/** 用户点了原生底栏的一项（仅 iOS 移动壳；点已选中项同样上报）。 */
	onTabBar(cb: (id: string) => void): () => void;
	/** iPhone Duo 竖栏几何变了（折叠、展开、转屏；null = 当前不竖排；仅 iOS 移动壳）。 */
	onRail(cb: (r: RailGeometry | null) => void): () => void;
	/** 原生页头上的点击（仅 iOS 移动壳；见 `native-header.ts`）。 */
	onHeader(cb: (e: NativeHeaderEvent) => void): () => void;
	/** 原生竖栏上的点按（仅 iOS 移动壳；见 `native-rail.ts`）。 */
	onRailTap(cb: (e: NativeRailTap) => void): () => void;
	/** 交给系统分享面板（壳 bridge ≥ 14；其它情况为 `unsupported`）。 */
	shareSheet(p: HostShareSheet): Promise<HostShareSheetResult>;
	/** 分享进来的按池导入、确认与落点同步（移动壳 bridge ≥ 15、桌面壳 bridge ≥ 16）；其它情况为 null，旧壳的分享走 `legacy`。 */
	intake: HostIntake | null;
	/**
	 * 当前可接力的页面（Handoff，壳 bridge ≥ 16；壳只在 iOS 与 macOS 上发布，其它平台空操作）；`null` = 当前页面不接力。
	 * 与上一次相同时不重发；浏览器与旧壳无操作。
	 */
	setActivity(a: HostActivity | null): void;
	desktop: DesktopHost | null;
	mobile: MobileHost | null;
}

/** 本页面实现的宿主协议版本（与壳 `host_ready` 返回的 `bridge` 对应；3 = 桌面自绘标题栏；4 = iOS 原生底栏；5 = iOS 原生页头；6 = iOS 可替换图标；7 = 原生底栏改系统 UITabBar；8 = 下沉侧栏改由根滚动驱动、原生按 contentOffset 跟随，原生底栏浮在 WebView 之上、右缘裁到卡片左缘，页头可只有侧栏钮；9 = 官方推送网关：`host_push_enable` 可带 `transport`，推送状态带 `alt`、通道含 `apns`、不再报 `unsupported`；10 = 移动端全局助手头像原生共享缓存同步 `host_sync_assistant_avatar`；11 = 桌面端开放 `host_open_external`、`host_open_external` 支持 `mailto:`/`tel:`，全平台统一外链打开；12 = 桌面端开机自启与启动时隐藏：settings 带 `autostart` / `startHidden`，`host_info` 带 `autostartError`；13 = iPhone Duo 原生竖栏 `host_rail_set` 与 `railtap` 事件；14 = 系统分享面板 `host_share_stage` / `host_share_sheet`；15 = 分享进来先发元数据、按池导入 `host_share_import`、落点同步 `host_intake_targets_set`，`host_share_ack` 改在预填或放弃之后；16 = 接力页面 `host_activity_set`，桌面壳也发 `share` 事件并开放分享进来的三个命令；17 = 移动端清除已投递通知 `host_clear_notifications`；18 = 桌面端本机 Agent：`host_local_agent` / `host_local_agent_set` / `host_pick_folder` 与 `localAgent` 事件；19 = 桌面快速提问小窗（`/quick` 页、只给小窗的 `host_quick` 与 `quick` 事件）、settings 带 `quickShortcut` / `quickResetMinutes`、`host_set_status` 带 `panel`（托盘面板的分组）。 */
export const BRIDGE = 19;
export const HOST_EVENT = "oryn:host";

export type Invoke = <T>(
	cmd: string,
	/** 对象参数，或原始字节（壳侧以 `tauri::ipc::Request` 读取，例如 `host_share_stage`） */
	args?: Record<string, unknown> | Uint8Array,
	options?: { headers?: Record<string, string> },
) => Promise<T>;

declare global {
	interface Window {
		__ORYN_HOST__?: {
			kind?: string;
			platform?: string;
			version?: string;
			bridge?: number;
			/** 桌面壳的标题栏布局（bridge ≥ 3，见 `window-chrome.ts`）。 */
			chrome?: unknown;
			/** 快速提问小窗的材质与圆角（只有小窗里有，bridge ≥ 19，见 `quick-host.ts`）。 */
			quick?: unknown;
		};
		__TAURI__?: { core?: { invoke?: Invoke } };
		__TAURI_INTERNALS__?: { invoke?: Invoke };
	}
}

/** 取 Tauri 的 invoke；不在壳里时为 null。 */
export function findInvoke(win: Window): Invoke | null {
	return win.__TAURI__?.core?.invoke ?? win.__TAURI_INTERNALS__?.invoke ?? null;
}

const PLATFORMS: readonly HostPlatform[] = [
	"linux",
	"macos",
	"windows",
	"android",
	"ios",
];

function tabVisible(win: Window): boolean {
	const doc = win.document as Document | undefined;
	return !doc || doc.visibilityState === "visible";
}

function onTabVisibility(win: Window, cb: () => void): () => void {
	const doc = win.document as Document | undefined;
	if (!doc) return () => {};
	doc.addEventListener("visibilitychange", cb);
	return () => doc.removeEventListener("visibilitychange", cb);
}

const noop = () => {};

function webHost(win: Window): Host {
	return {
		kind: "web",
		platform: null,
		isForeground: () => tabVisible(win),
		onForegroundChange: (cb) => onTabVisibility(win, cb),
		onWake: () => noop,
		onNavigate: () => noop,
		onUpdate: () => noop,
		onLocalAgent: () => noop,
		ready: async () => null,
		notify: noop,
		setStatus: noop,
		setLanguage: noop,
		reauth: noop,
		onShare: () => noop,
		onMobile: () => noop,
		onInsets: () => noop,
		onTabBar: () => noop,
		onRail: () => noop,
		onHeader: () => noop,
		onRailTap: () => noop,
		desktop: null,
		mobile: null,
		shareSheet: async () => "unsupported",
		intake: null,
		setActivity: noop,
	};
}

/** 一组回调；逐个调用，单个回调抛错不影响其它。 */
function listeners<A extends unknown[]>() {
	const set = new Set<(...args: A) => void>();
	return {
		add(cb: (...args: A) => void): () => void {
			set.add(cb);
			return () => set.delete(cb);
		},
		emit(...args: A) {
			let received = false;
			for (const cb of [...set]) {
				try {
					cb(...args);
					received = true;
				} catch (e) {
					console.warn("[host] listener failed", e);
				}
			}
			return received;
		},
	};
}

function num(v: unknown): number {
	return typeof v === "number" && Number.isFinite(v) && v > 0 ? v : 0;
}

/** 解析 `insets` 事件 / `MobileInfo` 里的屏幕几何；全部缺失时为 null，单项缺省按 0。 */
export function parseGeometry(v: unknown): DeviceGeometry | null {
	if (!v || typeof v !== "object") return null;
	const o = v as {
		cornerRadii?: unknown;
		insets?: unknown;
		safeArea?: unknown;
	};
	const r = (o.cornerRadii ?? null) as Record<string, unknown> | null;
	const i = (o.insets ?? null) as Record<string, unknown> | null;
	const s = (o.safeArea ?? null) as Record<string, unknown> | null;
	const hasR = Boolean(r && typeof r === "object");
	const hasI = Boolean(i && typeof i === "object");
	const hasS = Boolean(s && typeof s === "object");
	if (!hasR && !hasI && !hasS) return null;
	const res: DeviceGeometry = {
		cornerRadii: {
			tl: num(r?.tl),
			tr: num(r?.tr),
			bl: num(r?.bl),
			br: num(r?.br),
		},
		insets: {
			top: num(i?.top),
			right: num(i?.right),
			bottom: num(i?.bottom),
			left: num(i?.left),
		},
	};
	if (hasS) {
		res.safeArea = {
			top: num(s?.top),
			right: num(s?.right),
			bottom: num(s?.bottom),
			left: num(s?.left),
		};
	}
	return res;
}

/** 解析 `rail` 事件：边或矩形缺失、矩形为空时为 null（当前不竖排）。 */
export function parseRail(v: unknown): RailGeometry | null {
	if (!v || typeof v !== "object") return null;
	const o = v as { side?: unknown; frame?: unknown; safeArea?: unknown };
	if (o.side !== "left" && o.side !== "right") return null;
	const f = (o.frame ?? null) as Record<string, unknown> | null;
	const s = (o.safeArea ?? null) as Record<string, unknown> | null;
	if (!f || typeof f !== "object") return null;
	const frame = {
		x: num(f.x),
		y: num(f.y),
		width: num(f.width),
		height: num(f.height),
	};
	if (frame.width === 0 || frame.height === 0) return null;
	return {
		side: o.side,
		frame,
		safeArea: {
			top: num(s?.top),
			right: num(s?.right),
			bottom: num(s?.bottom),
			left: num(s?.left),
		},
	};
}

function menuKind(v: unknown): NativeMenuKind | null {
	return v === "title" || v === "trail" ? v : null;
}

/** 解析 `header` 事件：`key` 必须是字符串；`select` 要有菜单种类与字符串 `id`、`tool` 要有字符串 `id`，否则整条丢弃。 */
export function parseHeaderEvent(v: unknown): NativeHeaderEvent | null {
	if (!v || typeof v !== "object") return null;
	const o = v as Record<string, unknown>;
	const key = o.key;
	if (typeof key !== "string") return null;
	if (o.op === "lead") return { op: "lead", key };
	if (o.op === "menu") return { op: "menu", key, menu: menuKind(o.menu) };
	if (o.op === "select") {
		const menu = menuKind(o.menu);
		return menu && typeof o.id === "string"
			? { op: "select", key, menu, id: o.id }
			: null;
	}
	if (o.op === "tool")
		return typeof o.id === "string" ? { op: "tool", key, id: o.id } : null;
	return null;
}

/** 解析 `railtap` 事件：`key` 必须是字符串；除 lead 外要有字符串 `id`，item 还要有字符串 `item`，否则整条丢弃。 */
export function parseRailTap(v: unknown): NativeRailTap | null {
	if (!v || typeof v !== "object") return null;
	const o = v as Record<string, unknown>;
	const key = o.key;
	if (typeof key !== "string") return null;
	if (o.part === "lead") return { part: "lead", key };
	if (typeof o.id !== "string") return null;
	if (o.part === "action" || o.part === "tab")
		return { part: o.part, key, id: o.id };
	if (o.part === "item" && typeof o.item === "string")
		return { part: "item", key, id: o.id, item: o.item };
	return null;
}

/** 解析一组 `{name, reason}`（壳拒收的、导入失败的）；畸形项丢弃。 */
export function parseRejected(v: unknown): ShareRejected[] {
	return Array.isArray(v)
		? v.flatMap((f) =>
				f && typeof f === "object" && typeof f.name === "string"
					? [{ name: f.name as string, reason: String(f.reason ?? "") }]
					: [],
			)
		: [];
}

/** 解析 `share` 事件：带 `attachments` 的是旧壳（bridge < 15）的形状，放进 `legacy`；其余按新形状读，缺 id 整条丢弃。 */
export function parseShare(v: unknown): ShareIntake | null {
	if (!v || typeof v !== "object") return null;
	const o = v as Record<string, unknown>;
	if (typeof o.id !== "string" || !o.id) return null;
	const text = typeof o.text === "string" && o.text ? o.text : null;
	if (Array.isArray(o.attachments))
		return {
			id: o.id,
			source: "share",
			text,
			files: [],
			rejected: [],
			legacy: {
				attachments: o.attachments.filter(
					(a) => a && typeof a === "object" && typeof a.id === "string",
				) as Attachment[],
				failed: parseRejected(o.failed),
			},
		};
	const files: ShareFile[] = Array.isArray(o.files)
		? o.files.flatMap((f) =>
				f && typeof f === "object" && typeof f.name === "string"
					? [
							{
								name: f.name as string,
								mime:
									typeof f.mime === "string" && f.mime
										? f.mime
										: "application/octet-stream",
								size: num(f.size),
							},
						]
					: [],
			)
		: [];
	const target = o.target as { threadId?: unknown } | null | undefined;
	const threadId =
		target && typeof target === "object" && typeof target.threadId === "string"
			? target.threadId
			: "";
	return {
		id: o.id,
		source: SHARE_SOURCES.find((s) => s === o.source) ?? "share",
		text,
		files,
		rejected: parseRejected(o.rejected),
		...(threadId ? { target: { threadId } } : {}),
		...(typeof o.note === "string" && o.note ? { note: o.note } : {}),
		...(typeof o.maybeSentAt === "number"
			? { maybeSentAt: o.maybeSentAt }
			: {}),
	};
}

/** 链接是否该交给系统浏览器：新窗口目标、跨源 `http(s)`、修饰键/中键打开，或新壳（bridge ≥ 11）下的 `mailto:`/`tel:`。 */
export function externalHref(
	a: HTMLAnchorElement,
	win: Window,
	opts: { forceNew?: boolean; allowMailTel?: boolean } = {},
): string | null {
	const raw = a.getAttribute("href");
	if (!raw || raw.startsWith("#")) return null;
	let url: URL;
	try {
		url = new URL(raw, win.location.href);
	} catch {
		return null;
	}
	if (
		opts.allowMailTel &&
		(url.protocol === "mailto:" || url.protocol === "tel:")
	)
		return url.href;
	const web = url.protocol === "http:" || url.protocol === "https:";
	if (!web) return null;
	const target =
		a.getAttribute("target") ??
		a.ownerDocument?.querySelector("base[target]")?.getAttribute("target") ??
		"";
	if (
		opts.forceNew ||
		target === "_blank" ||
		url.origin !== win.location.origin
	)
		return url.href;
	return null;
}

/** 从鼠标事件定位最近的 `a[href]`（兼容 Shadow DOM 与 `Text` 节点 target）。 */
function findEventAnchor(e: MouseEvent): HTMLAnchorElement | null {
	if (typeof e.composedPath === "function") {
		for (const n of e.composedPath()) {
			if (
				n &&
				typeof n === "object" &&
				"nodeType" in n &&
				(n as Node).nodeType === 1 &&
				(n as Element).tagName?.toUpperCase() === "A" &&
				(n as Element).hasAttribute("href")
			) {
				return n as HTMLAnchorElement;
			}
		}
	}
	const t = e.target as Node | null;
	const el = (t?.nodeType === 1 ? t : t?.parentElement) as Element | null;
	return (el?.closest?.("a[href]") as HTMLAnchorElement | null) ?? null;
}

/**
 * 接管主框架外链：捕获期 `click` + 中键 `auxclick`（`a[href]` 且新窗口、跨源或修饰键 → 系统浏览器）与 `window.open`。
 * 同源普通左键链接与 `download` 链接不拦（前者走 SPA 路由，后者由原生下载监听处理）。
 */
function installExternalLinks(
	win: Window,
	openExternal: (url: string) => void,
	allowMailTel: boolean,
): void {
	const onClick = (ev: Event) => {
		const e = ev as MouseEvent;
		if (e.defaultPrevented) return;
		const aux = e.type === "auxclick";
		if (aux ? e.button !== 1 : e.button !== 0) return;
		const a = findEventAnchor(e);
		if (!a || a.hasAttribute("download")) return;
		const href = externalHref(a, win, {
			forceNew: aux || e.ctrlKey || e.metaKey || e.shiftKey,
			allowMailTel,
		});
		if (!href) return;
		e.preventDefault();
		openExternal(href);
	};
	win.document?.addEventListener("click", onClick, true);
	win.document?.addEventListener("auxclick", onClick, true);
	win.open = ((u?: string | URL) => {
		if (u !== undefined && u !== "") {
			try {
				const parsed = new URL(String(u), win.location.href);
				const ok =
					parsed.protocol === "http:" ||
					parsed.protocol === "https:" ||
					(allowMailTel &&
						(parsed.protocol === "mailto:" || parsed.protocol === "tel:"));
				if (ok) openExternal(parsed.href);
			} catch {
				// 非法地址：忽略
			}
		}
		return null;
	}) as Window["open"];
}

/**
 * 旧桌面壳（bridge ≤ 10，没有 `host_open_external` 权限）的降级防护：
 * 不抢占已带 `_blank` 的链接（继续走旧壳 `on_new_window`），但把无 `_blank` 的跨源 `http(s)` 链接改写为
 * `window.open(href, "_blank", "noopener")`，避免直接在客户端主窗口内导航。
 */
function installLegacyDesktopCrossOriginGuard(win: Window): void {
	win.document?.addEventListener(
		"click",
		(ev) => {
			const e = ev as MouseEvent;
			if (e.defaultPrevented || e.button !== 0) return;
			const a = findEventAnchor(e);
			if (!a || a.hasAttribute("download")) return;
			if (a.getAttribute("target") === "_blank") return;
			const href = externalHref(a, win);
			if (!href) return;
			e.preventDefault();
			win.open(href, "_blank", "noopener");
		},
		true,
	);
}

/** 移动壳的宿主命令；外链拦截由 `tauriHost` 统一安装。 */
function mobileHost(
	invoke: Invoke,
	call: <T>(
		cmd: string,
		args?: Record<string, unknown>,
	) => Promise<T | undefined>,
	openExternal: (url: string) => void,
	native: boolean,
	appIcon: boolean,
	pushTransport: boolean,
	syncAvatar: boolean,
	clearDelivered: boolean,
	rail: boolean,
	hero: boolean,
	avatar: boolean,
	health: boolean,
	orientation: boolean,
): MobileHost {
	return {
		info: () => invoke<MobileInfo>("host_mobile_info"),
		health: health
			? {
					state: () => invoke<HealthHostState>("host_health_state"),
					enable: () => invoke<void>("host_health_enable"),
					disable: () => invoke<void>("host_health_disable"),
					sync: () => invoke<void>("host_health_sync"),
				}
			: null,
		enablePush: (transport) =>
			pushTransport && transport
				? invoke<MobileInfo>("host_push_enable", { transport })
				: invoke<MobileInfo>("host_push_enable"),
		disablePush: () => invoke<MobileInfo>("host_push_disable"),
		openExternal,
		shareAck: (id) => {
			void call("host_share_ack", { id });
		},
		setChrome: ({ dark, color }) => {
			void call("host_set_chrome", { dark, color });
		},
		openNotificationSettings: () => {
			void call("host_open_notification_settings");
		},
		setOrientation: orientation
			? (to) => {
					void call("host_orientation_set", { to });
				}
			: null,
		syncAssistantAvatar: ({ icon, image }) => {
			if (!syncAvatar) return;
			void call("host_sync_assistant_avatar", {
				icon: icon || null,
				image: image || null,
			});
		},
		clearNotifications: (threadId) => {
			if (!clearDelivered) return;
			void call("host_clear_notifications", { threadId: threadId ?? null });
		},
		changeServer: () => {
			void call("host_change_server");
		},
		pushTransport,
		// 用 invoke 不用 call：拒绝要交给调用方退回网页手势 / 底栏 / 页头
		sink: native
			? {
					set: (on) => invoke<void>("host_sink_set", { on }),
					show: (open, animated) =>
						invoke<void>("host_sink_show", { open, animated }),
				}
			: null,
		tabBar: native
			? {
					set: (spec) => invoke<void>("host_tab_bar_set", { spec }),
					cover: (covered) => invoke<void>("host_tab_bar_cover", { covered }),
				}
			: null,
		header: native
			? {
					hero,
					avatar,
					set: (spec) => invoke<void>("host_header_set", { spec }),
					show: (show) => invoke<void>("host_header_show", { show }),
					menu: (menu) => invoke<void>("host_header_menu", { menu }),
				}
			: null,
		rail: rail
			? { set: (spec) => invoke<void>("host_rail_set", { spec }) }
			: null,
		appIcon: appIcon
			? {
					get: () => invoke<AppIconState>("host_app_icon_get"),
					set: (id) => invoke<void>("host_app_icon_set", { id }),
				}
			: null,
	};
}

function tauriHost(win: Window, invoke: Invoke): Host {
	const meta = win.__ORYN_HOST__;
	const platform = PLATFORMS.find((p) => p === meta?.platform) ?? null;
	/** 壳报告的窗口可见性；`host_ready` 返回前按可见处理。 */
	let visible = true;
	let visibilityRevision = 0;
	let lastIntent = -1;
	let reauthRequested = false;
	const foreground = listeners<[]>();
	const wake = listeners<[]>();
	const navigate = listeners<[string]>();
	const update = listeners<[]>();
	const localAgent = listeners<[]>();
	const share = listeners<[ShareIntake]>();
	const mobileChanged = listeners<[]>();
	const insets = listeners<[DeviceGeometry]>();
	const tabBar = listeners<[string]>();
	const rail = listeners<[RailGeometry | null]>();
	const header = listeners<[NativeHeaderEvent]>();
	const railTap = listeners<[NativeRailTap]>();
	const bridge = meta?.bridge ?? 0;
	const isMobile =
		(platform === "android" || platform === "ios") && bridge >= 2;
	const setVisible = (v: boolean) => {
		if (v === visible) return;
		visible = v;
		foreground.emit();
	};

	win.addEventListener(HOST_EVENT, (ev) => {
		const d = (ev as CustomEvent<unknown>).detail as {
			type?: unknown;
			visible?: unknown;
			path?: unknown;
			intentSeq?: unknown;
			share?: unknown;
			cornerRadii?: unknown;
			insets?: unknown;
			id?: unknown;
		} | null;
		if (!d || typeof d !== "object") return;
		if (d.type === "visibility" && typeof d.visible === "boolean") {
			visibilityRevision++;
			setVisible(d.visible);
		} else if (d.type === "wake") wake.emit();
		else if (d.type === "navigate" && typeof d.path === "string") {
			// 只有路由接收器确实接手才确认；卸载中的文档让壳保留目标给新页面。
			const seq = d.intentSeq;
			if (typeof seq === "number" && seq <= lastIntent) {
				ev.preventDefault();
			} else if (navigate.emit(d.path)) {
				if (typeof seq === "number") lastIntent = seq;
				ev.preventDefault();
			}
		} else if (d.type === "update") update.emit();
		else if (!isMobile && d.type === "localAgent") localAgent.emit();
		else if (d.type === "share") {
			const s = parseShare(d.share);
			if (s) share.emit(s);
		} else if (isMobile && d.type === "mobile") mobileChanged.emit();
		else if (isMobile && d.type === "insets") {
			const g = parseGeometry(d);
			if (g) insets.emit(g);
		} else if (isMobile && d.type === "tabbar" && typeof d.id === "string")
			tabBar.emit(d.id);
		else if (isMobile && d.type === "rail") rail.emit(parseRail(d));
		else if (isMobile && d.type === "header") {
			const e = parseHeaderEvent(d);
			if (e) header.emit(e);
		} else if (isMobile && d.type === "railtap") {
			const e = parseRailTap(d);
			if (e) railTap.emit(e);
		}
	});

	/** 发出即忘：拒绝只记日志。 */
	const call = async <T>(
		cmd: string,
		args?: Record<string, unknown>,
	): Promise<T | undefined> => {
		try {
			return await invoke<T>(cmd, args);
		} catch (e) {
			console.warn(`[host] ${cmd} failed`, e);
			return undefined;
		}
	};
	/** 上一次交给壳的接力页面（`undefined` = 还没发过），相同的不重发。 */
	let activityKey: string | undefined;
	const openExternal = (url: string) => {
		void call("host_open_external", { url });
	};
	if (isMobile || bridge >= 11) {
		installExternalLinks(win, openExternal, bridge >= 11);
	} else {
		installLegacyDesktopCrossOriginGuard(win);
	}

	return {
		kind: "tauri",
		platform,
		isForeground: () => tabVisible(win) && visible,
		onForegroundChange: (cb) => {
			const offTab = onTabVisibility(win, cb);
			const offWin = foreground.add(cb);
			return () => {
				offTab();
				offWin();
			};
		},
		onWake: (cb) => wake.add(cb),
		onNavigate: (cb) => navigate.add(cb),
		onUpdate: (cb) => update.add(cb),
		onLocalAgent: (cb) => localAgent.add(cb),
		ready: async (lang, path) => {
			const revision = visibilityRevision;
			const r = await call<{
				bridge?: number;
				visible?: boolean;
				pendingPath?: string | null;
				intentSeq?: number;
			}>("host_ready", { bridge: BRIDGE, lang, path, navigationAck: true });
			if (revision === visibilityRevision && typeof r?.visible === "boolean")
				setVisible(r.visible);
			if (r?.pendingPath && typeof r.intentSeq === "number") {
				if (r.intentSeq <= lastIntent) return null;
				lastIntent = r.intentSeq;
			}
			return r?.pendingPath || null;
		},
		notify: (notification) => {
			void call("host_notify", { notification });
		},
		setStatus: (status) => {
			void call("host_set_status", { status });
		},
		setLanguage: (lang) => {
			void call("host_set_language", { lang });
		},
		reauth: (path) => {
			if (reauthRequested) return;
			reauthRequested = true;
			// 壳收到后会整页导航到 /auth/app 或回连接页；若 IPC 失败或极少数情况下页面仍在，放开锁允许重试，避免永久卡在转圈屏
			const timer = setTimeout(() => {
				reauthRequested = false;
			}, 15_000);
			void (async () => {
				try {
					await invoke<void>("host_reauth", { path });
				} catch (e) {
					clearTimeout(timer);
					reauthRequested = false;
					console.warn("[host] host_reauth failed", e);
				}
			})();
		},
		onShare: (cb) => share.add(cb),
		onMobile: (cb) => mobileChanged.add(cb),
		onInsets: (cb) => insets.add(cb),
		onTabBar: (cb) => tabBar.add(cb),
		onRail: (cb) => rail.add(cb),
		onHeader: (cb) => header.add(cb),
		onRailTap: (cb) => railTap.add(cb),
		shareSheet: async (p) => {
			if (bridge < 14) return "unsupported";
			try {
				// 文件先逐个暂存进壳的私有缓存目录，换回 token；分享面板只认本批 token
				const files: string[] = [];
				for (const f of p.files ?? []) {
					const bytes = new Uint8Array(await f.blob.arrayBuffer());
					const r = await invoke<{ token: string }>("host_share_stage", bytes, {
						headers: {
							"x-oryn-name": encodeURIComponent(f.name),
							"x-oryn-mime": f.blob.type || "application/octet-stream",
						},
					});
					files.push(r.token);
				}
				const a = p.anchor;
				return await invoke<"shared" | "dismissed">("host_share_sheet", {
					title: p.title || null,
					text: p.text || null,
					url: p.url || null,
					files,
					anchor: a ? { x: a.x, y: a.y, w: a.width, h: a.height } : null,
				});
			} catch (e) {
				console.warn("[host] share sheet failed", e);
				return "unsupported";
			}
		},
		// 移动壳 bridge 15 起、桌面壳 bridge 16 起（S4）才有分享进来；bridge 15 的桌面壳权限表里没有这几个命令
		intake:
			bridge >= (isMobile ? 15 : 16)
				? {
						// 用 invoke 不用 call：导入失败要交给选择页逐个列出
						import: (id, pool) =>
							invoke<HostShareImport>("host_share_import", { id, pool }),
						ack: (id) => {
							void call("host_share_ack", { id });
						},
						setTargets: (targets) => {
							void call("host_intake_targets_set", { targets });
						},
					}
				: null,
		setActivity: (activity) => {
			if (bridge < 16) return;
			const key = activity ? `${activity.path}\n${activity.title}` : "";
			if (key === activityKey) return;
			activityKey = key;
			void call("host_activity_set", { activity });
		},
		mobile: isMobile
			? mobileHost(
					invoke,
					call,
					openExternal,
					platform === "ios" && bridge >= 8,
					platform === "ios" && bridge >= 6,
					bridge >= 9,
					bridge >= 10,
					bridge >= 17,
					platform === "ios" && bridge >= 13,
					platform === "ios" && bridge >= 20,
					platform === "ios" && bridge >= 21,
					platform === "ios" && bridge >= 22,
					bridge >= 24,
				)
			: null,
		desktop: isMobile
			? null
			: {
					info: () => invoke<DesktopInfo>("host_info"),
					setSettings: (patch) =>
						invoke<DesktopInfo>("host_set_settings", { patch }),
					checkUpdate: async () =>
						(await invoke<{ version: string; notes?: string | null } | null>(
							"host_check_update",
						)) ?? null,
					installUpdate: async () => {
						await invoke<unknown>("host_install_update");
					},
					changeServer: () => {
						void call("host_change_server");
					},
					localAgent:
						bridge >= 18
							? {
									info: () => invoke<LocalAgentInfo>("host_local_agent"),
									setEnabled: (enabled) =>
										invoke<LocalAgentInfo>("host_local_agent_set", { enabled }),
									pickFolder: async () =>
										(await invoke<PickedFolder | null>("host_pick_folder")) ??
										null,
								}
							: null,
				},
	};
}

/** 按注入的 window 判定宿主（测试可传假 window）。 */
export function createHost(win: Window): Host {
	const invoke = findInvoke(win);
	if (win.__ORYN_HOST__?.kind === "tauri" && invoke)
		return tauriHost(win, invoke);
	return webHost(win);
}

/** 当前页面的宿主（非浏览器环境下按 web 处理）。 */
export const host: Host = createHost(
	typeof window === "undefined" ? ({} as Window) : window,
);
