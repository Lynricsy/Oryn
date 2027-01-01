/** 界面状态（与协议无关）：当前打开的对话框、侧边栏（开关 / 收起）/ 右侧面板（标签、宽度、最大化、改动标签的未看签名）、Bot 主线「现场」列的开关、窄屏线程页的同级标签、搜索聚焦请求、各分区记住的路径、Desktop 面板的本机偏好。 */
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import type { Schemas } from "../api/client";
import type { Attachment } from "../lib/attachments";
import type { RunChanges } from "../lib/run-changes";
import {
	loadSectionPaths,
	SECTION_PATHS_KEY,
	type SectionId,
} from "../lib/sections";
import type { ReportKind } from "../lib/slash";
import type { TermView } from "../lib/term-view";
import {
	breakpointFor,
	RIGHT_COLUMN_AUTO_OPEN,
	readSegments,
	useBreakpoint,
	useViewportSegments,
} from "../lib/viewport";

export type DialogState =
	| { kind: "tree" }
	/** 原位回退（Esc Esc、`/branch`、`/rewind`、消息菜单「从这里回退…」）：在转录流里框选任意消息或工具调用，回到它或它之前。 */
	| { kind: "rewind"; startAt?: string }
	| { kind: "fork"; entryId?: string }
	/** 更换 orb 规格（M37 热换）：对象是线程当前的 orb。 */
	| { kind: "swapOrb" }
	| { kind: "keptOrbFiles"; orbId: string }
	| { kind: "report"; report: ReportKind }
	/** `query`：打开时预填搜索框（`/model <选择器>` 解析不出唯一模型时）。 */
	/** `checker`：直接打开「谁来查」那一边 */
	| { kind: "model"; query?: string; checker?: true }
	/** `file`：离线子 agent 的完整存档路径（按它打开存档，而不是按 id 查运行中的）。 */
	| { kind: "subagent"; id: string; file?: string }
	/** 后台任务详情。`key`：Core 重启后同一 id 复用时指定哪一次（`state/jobs.ts`）；只给 id 时取最近一次。 */
	| { kind: "job"; id: string; key?: string }
	/** `recordId`：打开时选中这个话题（解释卡的「在旁路提问里打开」） */
	| { kind: "btw"; recordId?: string }
	| { kind: "goal" }
	| { kind: "label"; entryId: string }
	| { kind: "labels" }
	| { kind: "rename" }
	| { kind: "debug" }
	| { kind: "attachments" }
	| { kind: "share" }
	| { kind: "export" }
	| { kind: "setupLog"; orbId: string; run: Schemas["OrbSetupRun"] };

const PANEL_TABS = [
	"info",
	"check",
	"changes",
	"files",
	"terminal",
	"artifacts",
	"portal",
	"desktop",
] as const;
export type PanelTab = (typeof PANEL_TABS)[number];

/** 窄屏线程页（compact / medium、非双段）的同级标签：对话（转录）与面板各标签并列。 */
export type ThreadTab = "agent" | PanelTab;

export const PANEL_WIDTH_KEY = "oryn.panel.width";
/** 三栏布局里用户开合右栏的选择（"1" / "0"）与停留的标签；没动过时没有值，按窗口宽度决定。 */
export const PANEL_OPEN_KEY = "oryn.panel.open";
export const PANEL_TAB_KEY = "oryn.panel.tab";
/** 下限保证四个标签与关闭 / 最大化按钮在一行里放得下（第五个 Portal 标签出现且放不下时，未选中的标签只显示图标）。 */
export const PANEL_MIN_WIDTH = 360;
const PANEL_DEFAULT_WIDTH = 420;

/** Space 右列：开合（"1" / "0"）与列宽，和线程页的右栏分开记；没动过时没有值。 */
export const SPACE_SIDE_OPEN_KEY = "oryn.spaceSide.open";
export const SPACE_SIDE_WIDTH_KEY = "oryn.spaceSide.width";
/** 右列里没有标签条，只要放得下线程卡片就行，下限比线程页的面板小。 */
export const SIDE_MIN_WIDTH = 280;
const SIDE_DEFAULT_WIDTH = 320;
/** Bot 对话与群聊右侧栏的默认宽度：台面和提问卡要这么宽才不挤。 */
const RAIL_DEFAULT_WIDTH = 360;
/** Bot 对话与群聊右侧栏的开合（"1" / "0"；没动过时没有值，按窗口宽度决定）与列宽，和 Space 的分开记。 */
export const BOT_SIDE_OPEN_KEY = "oryn.botSide.open";
export const BOT_SIDE_WIDTH_KEY = "oryn.botSide.width";

/** 面板宽度夹到 [min, 视口 70%]（视口过窄时下限优先）。 */
export function clampPanelWidth(
	width: number,
	viewport: number,
	min = PANEL_MIN_WIDTH,
	fallback = PANEL_DEFAULT_WIDTH,
): number {
	const max = Math.max(min, Math.floor(viewport * 0.7));
	if (!Number.isFinite(width)) return Math.min(fallback, max);
	return Math.round(Math.min(max, Math.max(min, width)));
}

const clampSide = (width: number, fallback = SIDE_DEFAULT_WIDTH) =>
	clampPanelWidth(width, viewportWidth(), SIDE_MIN_WIDTH, fallback);

const defaultBotSideOpen = () => viewportWidth() >= RIGHT_COLUMN_AUTO_OPEN;

/** 同步读取，首帧就按上次的开合与列宽渲染。 */
export function loadSideColumns(): {
	spaceSideOpen: boolean;
	spaceSideWidth: number;
	botSideOpen: boolean;
	botSideWidth: number;
} {
	const bot = readKey(BOT_SIDE_OPEN_KEY);
	const width = readKey(SPACE_SIDE_WIDTH_KEY);
	const botWidth = readKey(BOT_SIDE_WIDTH_KEY);
	return {
		spaceSideOpen: readKey(SPACE_SIDE_OPEN_KEY) !== "0",
		spaceSideWidth: clampSide(width ? Number(width) : Number.NaN),
		botSideWidth: clampSide(
			botWidth ? Number(botWidth) : Number.NaN,
			RAIL_DEFAULT_WIDTH,
		),
		botSideOpen: bot === null ? defaultBotSideOpen() : bot === "1",
	};
}

function viewportWidth(): number {
	return typeof window === "undefined" ? 1280 : window.innerWidth;
}

/** 当前线程页布局：expanded 三栏、双段视口（左右两栏）、窄屏同级标签。 */
function threadLayout(): "expanded" | "dual" | "tabs" {
	if (typeof window !== "undefined" && readSegments(window)) return "dual";
	return breakpointFor(viewportWidth()) === "expanded" ? "expanded" : "tabs";
}

/** 侧栏此刻是盖在内容上的抽屉（手机的下沉侧栏、双段视口的悬浮抽屉），而不是占着一列。 */
export function sidebarCovers(): boolean {
	const layout = threadLayout();
	return (
		layout === "dual" ||
		(layout === "tabs" && breakpointFor(viewportWidth()) === "compact")
	);
}

function loadPanelWidth(): number {
	let stored = Number.NaN;
	try {
		const raw = globalThis.localStorage?.getItem(PANEL_WIDTH_KEY);
		if (raw) stored = Number(raw);
	} catch {
		// 隐私模式下 localStorage 不可用
	}
	return clampPanelWidth(
		Number.isFinite(stored) ? stored : PANEL_DEFAULT_WIDTH,
		viewportWidth(),
	);
}

/** 改动标签的签名（按线程）：`current` 是最近一次后台检查的结果，`seen` 是用户在改动标签看过的。 */
export interface ChangesSig {
	current: string;
	seen: string;
}

/** 有未查看的新改动：最新签名非空（有改动）且与看过的不同。 */
export function hasUnseenChanges(sig: ChangesSig | undefined): boolean {
	return !!sig && sig.current !== "" && sig.current !== sig.seen;
}

/**
 * 交给首屏输入框的提示：正文、（可选的）项目与执行位置（box 页「新线程」预选的 box / app，M23）。
 * 系统分享进来选了「新线程」（M52）时另带已上传的附件：首屏随之切到工作线程（附件进不了全局助手对话）。
 */
export interface HomeSeed {
	text: string;
	/** `null` = 明确选了「不选项目」；省略 = 沿用首页此刻的选择 */
	projectId?: string | null;
	executor?: Schemas["ThreadExecutorBox"];
	/** 从项目待办派发：建线程时带上，服务端把待办挂到新线程；只在同时给了 `projectId` 时有意义 */
	todoId?: string;
	/** Space 协调对话里的 `/new`：新线程加入这个 Space；首屏随之切到工作线程 */
	space?: { id: string; name: string; icon?: string };
	/** 已上传、尚未绑定的附件（系统分享进来的文件） */
	attachments?: Attachment[];
}

export const COLLAPSED_CARDS_KEY = "oryn.panel.collapsed";

/** 同步读取（store 创建时），首帧就按存储的收起状态渲染；非法值回落为全部展开。 */
export function loadCollapsedCards(): Record<string, boolean> {
	try {
		const raw = globalThis.localStorage?.getItem(COLLAPSED_CARDS_KEY);
		const parsed: unknown = raw ? JSON.parse(raw) : null;
		if (!parsed || typeof parsed !== "object" || Array.isArray(parsed))
			return {};
		return Object.fromEntries(
			Object.entries(parsed).filter(([, v]) => v === true),
		);
	} catch {
		return {};
	}
}

export const SIDEBAR_COLLAPSED_KEY = "oryn.sidebar.collapsed";

/** Desktop 面板（M8）的两项本机偏好（存 localStorage，所有线程共用）。剪贴板不自动同步，没有对应偏好。 */
export const DESKTOP_CONTROL_KEY = "oryn.desktop.control";
export const DESKTOP_SCALE_KEY = "oryn.desktop.scale";

/** 桌面画面的缩放：`follow` 远端分辨率跟随面板尺寸；`fit` 远端分辨率不变，本地等比缩放到面板里。 */
export type DesktopScale = "follow" | "fit";

function readKey(key: string): string | null {
	try {
		return globalThis.localStorage?.getItem(key) ?? null;
	} catch {
		return null;
	}
}

function writeKey(key: string, value: string | null) {
	try {
		if (value === null) globalThis.localStorage?.removeItem(key);
		else globalThis.localStorage?.setItem(key, value);
	} catch {
		// 隐私模式下静默
	}
}

const defaultPanelOpen = () => viewportWidth() >= RIGHT_COLUMN_AUTO_OPEN;

/** 右栏的开合与标签：用户动过的按上次的来，否则按窗口宽度、停在「信息」。 */
export function loadPanel(): { panelOpen: boolean; panelTab: PanelTab } {
	const open = readKey(PANEL_OPEN_KEY);
	const tab = readKey(PANEL_TAB_KEY);
	return {
		panelOpen: open === null ? defaultPanelOpen() : open === "1",
		panelTab: PANEL_TABS.find((x) => x === tab) ?? "info",
	};
}

/** 同步读取 Desktop 偏好；非法值回落默认（可控制、缩放取默认 `fit`）。 */
export function loadDesktopPrefs(): {
	desktopControl: boolean;
	desktopScale: DesktopScale | null;
} {
	const scale = readKey(DESKTOP_SCALE_KEY);
	return {
		desktopControl: readKey(DESKTOP_CONTROL_KEY) !== "0",
		desktopScale: scale === "follow" || scale === "fit" ? scale : null,
	};
}

/** 同步读取（store 创建时），桌面端首帧就按存储的收起状态渲染。 */
function loadSidebarCollapsed(): boolean {
	try {
		return globalThis.localStorage?.getItem(SIDEBAR_COLLAPSED_KEY) === "1";
	} catch {
		return false;
	}
}

export interface UiState {
	dialog: DialogState | null;
	/** 侧边栏打开：medium 是推入式列、compact 是抽屉（不持久化）。 */
	sidebarOpen: boolean;
	/** expanded 布局下侧边栏收起（存 localStorage）。 */
	sidebarCollapsed: boolean;
	panelOpen: boolean;
	/** Bot 主线 expanded 布局右侧的「现场」列展开（存 localStorage）；窄屏标签与双段视口不看它。 */
	botSideOpen: boolean;
	setBotSide(open: boolean): void;
	botSideWidth: number;
	setBotSideWidth(width: number, persist?: boolean): void;
	/** Space 页 expanded 布局的右列（进度、笔记、定时、线程）展开与列宽（存 localStorage）；窄屏标签不看它。 */
	spaceSideOpen: boolean;
	setSpaceSide(open: boolean): void;
	spaceSideWidth: number;
	setSpaceSideWidth(width: number, persist?: boolean): void;
	/** 正在「查看过程」的主线（原始转录代替消息气泡）；null 时看聊天（不持久化）。 */
	processFor: string | null;
	setProcess(threadId: string | null): void;
	/** 正开着查找条的线程；null 时没开（不持久化）。 */
	findFor: string | null;
	setFind(threadId: string | null): void;
	/** 开着「我的提问」的线程 */
	questionsFor: string | null;
	setQuestions(threadId: string | null): void;
	panelTab: PanelTab;
	/** 窄屏线程页当前的同级标签（不持久化，换线程回到 agent）；非 agent 时与 `panelTab` 同步。 */
	threadTab: ThreadTab;
	/** expanded 布局下的面板列宽（px），所有标签共用。 */
	panelWidth: number;
	/** 面板占满内容区（转录列隐藏）。 */
	panelMax: boolean;
	/** 每次请求重新打开计划提案（`/plan-review`）时递增；PlanProposalDialog 据此从收起的胶囊回到对话框。 */
	planReviewNonce: number;
	reviewPlan(): void;
	/** 每个分区最近停留的站内路径（pathname + search）；存 sessionStorage（每个标签页 / 窗口各自一份，刷新保留）。 */
	sectionPaths: Partial<Record<SectionId, string>>;
	/** 记下某分区的路径：值没变不写；写 `SECTION_PATHS_KEY`，存储不可用时静默。 */
	noteSectionPath(section: SectionId, path: string): void;
	/** 侧栏里展开的定时折叠（按定时 id，不持久化）。 */
	expandedStacks: Record<string, boolean>;
	toggleStack(scheduleId: string): void;
	/** 侧栏里线程过多、被手动展开全部的分组（键 = 项目 id，无项目为 `""`，空间为 `space:<id>`；不持久化）。 */
	expandedSections: Record<string, boolean>;
	toggleSectionRows(key: string): void;
	/** 侧栏里收起了线程的空间（按 Space id，默认展开；不持久化）。 */
	collapsedSpaces: Record<string, boolean>;
	toggleSpace(spaceId: string): void;
	/**
	 * 手机整页侧栏里翻到的分区：只换侧栏，底下那段对话不动；收起侧栏后回到所在页面的分区。
	 * null = 跟着页面走（宽屏一直是）。
	 */
	phoneSection: SectionId | null;
	setPhoneSection(id: SectionId | null): void;
	/** 手机侧栏里手动展开、收起过的块；没动过的按有没有动静定 */
	openBlocks: Record<string, boolean>;
	setBlock(key: string, open: boolean): void;
	open(d: DialogState): void;
	close(): void;
	/** 只关 `dialog` 这一个：它的保存晚到时，打开着的可能已经是另一个。 */
	closeOnly(dialog: DialogState): void;
	setSidebar(open: boolean): void;
	setSidebarCollapsed(collapsed: boolean): void;
	/** 页头开关与 Ctrl/⌘+B：expanded 收起 / 展开，medium 推入 / 收回，compact 与双段视口开关抽屉。 */
	toggleSidebar(): void;
	/** 打开面板；窄屏同级标签布局下同时切到面板当前标签（终端、信息胶囊等入口在手机上也能直达）。 */
	setPanel(open: boolean): void;
	/** 从页头、工具卡等直达指定标签，不能先打开上一个面板再切换。 */
	openPanel(tab: PanelTab): void;
	/** 切面板标签；正在看面板标签（threadTab 非 agent）时同级标签跟着切。 */
	setPanelTab(tab: PanelTab): void;
	/** 当前线程没有选中的标签：退回「信息」，不改记住的选择 */
	dropPanelTab(): void;
	/** 切窄屏同级标签；非 agent 时同时切面板标签。 */
	setThreadTab(tab: ThreadTab): void;
	setPanelWidth(width: number, persist?: boolean): void;
	togglePanelMax(): void;
	changesSig: Record<string, ChangesSig>;
	/** 记录后台检查得到的改动签名；`seen` 为真或该线程首次记录时同时记为已看（只提示之后的新改动）。 */
	noteChanges(threadId: string, sig: string, seen: boolean): void;
	/** 用户正在看改动标签：最新签名记为已看。 */
	markChangesSeen(threadId: string): void;
	/** 信息面板里收起的卡片（按卡片 key，所有线程共用），存 localStorage。 */
	collapsedCards: Record<string, boolean>;
	toggleCard(key: string): void;
	/** Portal 标签里选中的端口（按线程，不持久化）；缺省 = 第一个 portal。 */
	portalPort: Record<string, number>;
	setPortalPort(threadId: string, port: number): void;
	/** Artifacts 标签里打开的 artifact（按线程，不持久化）；缺省 = 该线程最近更新的一个。 */
	artifactSel: Record<string, string>;
	/** 在线程的右面板里打开一个 artifact：记下选择、切到 Artifacts 标签并打开面板。 */
	openArtifact(threadId: string, artifactId: string): void;
	/**
	 * 打开的本轮改动回看（T02，按线程，不持久化）。数据是从已存转录算出的那一轮改动，
	 * 不随工作区变化；在 Changes 标签里时，关掉后回到相对基线的改动列表；`dialog` 的显示在弹层里。
	 */
	runReview: Record<string, RunReviewSel>;
	/** 打开某一轮的改动回看：记下数据；不是弹层时切到 Changes 标签并打开面板。 */
	openRunReview(threadId: string, sel: RunReviewSel): void;
	/** 进行中的回合有了新改动：只在打开的正是这一轮（`key` 相同）时换上新数据，不动面板。 */
	refreshRunReview(threadId: string, sel: RunReviewSel): void;
	/** 在工具改动记录与完整对比之间切换打开着的回看。 */
	setRunReviewCompare(threadId: string, compare: boolean): void;
	/** 打开撤回这几轮的清单（`turns` 旧到新）；从别处打开、没有回看着的一轮时，取消后关掉。 */
	openTurnUndo(threadId: string, turns: string[], sel?: RunReviewSel): void;
	/** 打开「按轮查看」。 */
	openTurnList(threadId: string): void;
	/** 离开撤回清单：回到回看或轮次列表，都没有时关掉。 */
	closeTurnUndo(threadId: string): void;
	/** 打开这一轮的交付面板；只打开，确认之后才发给 agent */
	openTurnShip(threadId: string, turn: string): void;
	closeTurnShip(threadId: string): void;
	/** 刚回退对话时离开的几轮（按线程，不持久化）；`seq` 是回退那一刻的末条，之后主人再发消息就不再提。 */
	rewound: Record<string, { turns: string[]; seq: number }>;
	setRewound(
		threadId: string,
		left: { turns: string[]; seq: number } | null,
	): void;
	closeRunReview(threadId: string): void;
	/** Files 标签待打开的文件（按线程，不持久化）：`n` 每次请求自增，同一路径再请求也会重新打开。 */
	fileSel: Record<string, { path: string; n: number; line?: number }>;
	/**
	 * 在线程的右面板里打开一个文件（绝对路径）：记下请求、切到 Files 标签并打开面板。给了 `line`（从 1 起）时以源码打开并跳到该行。
	 * `origin` 说明从哪里来（Files 标签据此给出「返回终端」等）；不给就清掉上一次的。正在临时预览的文件随之收起。
	 */
	openFile(
		threadId: string,
		path: string,
		line?: number,
		origin?: FileOrigin,
	): void;
	/** Files 标签里打开的文件从哪里来（按线程，不持久化）。 */
	fileOrigin: Record<string, FileOrigin>;
	clearFileOrigin(threadId: string): void;
	/**
	 * 右栏里临时预览的文件（快速打开里上下移动时），盖在原来的内容上面：不改面板开关、标签与已选文件，收起即恢复原样。
	 */
	filePreview: FilePreview | null;
	/** 右栏「检查」里看的是哪一遍；没选过就看最近一遍。`enter`：从左侧栏点进来，进了线程就打开它（只认一次）。 */
	reviewCheck: { threadId: string; checkId?: string; enter?: true } | null;
	enterReview(threadId: string): void;
	/** 这条线程是不是点审查行进来的；读过就清掉。 */
	takeEnterReview(threadId: string): boolean;
	setReviewCheck(threadId: string, checkId: string): void;
	/** 从别处点进这条线程时直接打开它的哪个面板；进入线程时读一次就清掉。 */
	enterPanel: { threadId: string; tab: PanelTab } | null;
	setEnterPanel(threadId: string, tab: PanelTab): void;
	takeEnterPanel(threadId: string): PanelTab | null;
	/**
	 * 对话旁边打开着的线程（`host` 是左边那段对话）：盖在右侧栏上面，不改右侧栏的开合与标签，关掉即恢复原样；窄屏盖住整页。
	 * 在右侧栏里打开别的内容、换对话时一并关掉。
	 */
	beside: { host: string; id: string } | null;
	openBeside(host: string, id: string): void;
	closeBeside(): void;
	/** 临时预览一个文件，`null` 收起。窄屏没有右栏、或右栏正显示有未保存改动的文件时不预览。 */
	previewFile(preview: FilePreview | null): void;
	/** 右栏 Files 标签正显示的文件有未保存的改动（按线程）。 */
	fileDirty: Record<string, true>;
	noteFileDirty(threadId: string, dirty: boolean): void;
	/** Files 标签处理完第 `n` 个待打开请求后清掉它（面板重新挂载时不再重放）；已被更新的请求取代时不动。 */
	clearFileSel(threadId: string, n: number): void;
	/** Artifacts 标签的版本签名（按线程，同 `changesSig`）：有没看过的新版本时标签亮点。 */
	artifactsSig: Record<string, ChangesSig>;
	/** 记录线程 artifact 列表的签名；`seen` 为真或首次记录时同时记为已看。 */
	noteArtifacts(threadId: string, sig: string, seen: boolean): void;
	/** 交给首屏输入框的一段提示（Artifacts 空态磁贴、把评论发给「新线程」…）：首页挂载时取走（不持久化）。 */
	homeSeed: HomeSeed | null;
	/** 记下要交给首屏的提示；调用方随后导航到 `/`。 */
	seedHome(seed: HomeSeed): void;
	/** 首页取走提示（同时清空）。 */
	takeHomeSeed(): HomeSeed | null;
	/** Desktop 面板向桌面发送键鼠（默认 true；false = 仅观看）。 */
	desktopControl: boolean;
	setDesktopControl(on: boolean): void;
	/** 缩放偏好；null = 取默认 `fit`。 */
	desktopScale: DesktopScale | null;
	setDesktopScale(scale: DesktopScale | null): void;
	/**
	 * 「重置界面布局」：本机布局偏好恢复默认并立刻生效——侧栏展开、右栏的开合与宽度回默认、信息卡片全部展开、
	 * Desktop 缩放回默认 `fit`。删掉对应的 localStorage 键（与首次打开时一样按默认渲染）；不动主题、壁纸、语言。
	 */
	resetLayout(): void;
}

export interface FilePreview {
	threadId: string;
	path: string;
	line?: number;
}

/** 打开的文件从哪里来（`UiState.fileOrigin`）。 */
export interface FileOrigin {
	/** 从终端（路径链接，或拿选中的报错去搜项目）来：返回时回到这个终端的这个位置 */
	terminal?: { id: string; view: TermView | null };
	/** 从项目镜像某个提交的搜索结果来：打开的仍是当前工作区的文件，要说明 */
	commit?: string;
}

/** 一轮改动回看（`UiState.runReview`）。 */
export interface RunReviewSel {
	/** 回合键（整轮折叠的 `fold.key`）。 */
	key: string;
	/** 回合开始时间（毫秒）。 */
	startedAt?: number;
	/** 线程工作目录（相对路径据此补全后打开文件）。 */
	cwd?: string;
	run: RunChanges;
	/** 快照接口用的回合 id：这一轮首条用户消息的 entryId；找不到时省略（没有对应的快照）。 */
	turn?: string;
	/** 看完整对比（回合首尾快照）而不是工具改动记录。 */
	compare?: boolean;
	/** 完整对比打开时先看的文件（`mount` 缺省 = 主仓库）；不给时由回看自己挑。 */
	file?: { mount?: string; path: string };
	/** 正在看撤回清单的几轮（回合 id，旧到新）；取消后回到原来的回看或轮次列表。 */
	undo?: string[];
	/** 正在看交付面板的那一轮（回合 id）。 */
	ship?: string;
	/** 按轮查看：各轮的列表，不是某一轮。 */
	list?: boolean;
	/** 显示在弹层（`RunReviewDialog`）里：这个对话没有可用的右栏 Changes 标签（协调对话、无 Git 的 runner）。 */
	dialog?: boolean;
}

/** 「按轮查看」：不是某一轮，没有自己的改动记录。 */
export const TURN_LIST: RunReviewSel = {
	key: "turns",
	list: true,
	run: { files: [], edits: 0, sig: "" },
};

/** `openFile` 的请求序号（见 `UiState.fileSel`）。 */
let fileSelSeq = 0;

// 把目标内容、面板和同级标签一起提交，避免订阅者启动错误面板的查询或终端会话。
// 入口可能在侧栏里（命令面板、内容搜索）：盖在内容上的抽屉随之收起。
function panelTarget(s: UiState, panelTab: PanelTab) {
	return {
		sidebarOpen: s.sidebarOpen && !sidebarCovers(),
		panelOpen: true,
		// 这两样盖在面板上面，不收掉就看不到要去的那一页
		beside: null,
		filePreview: null,
		panelTab,
		threadTab:
			s.threadTab !== "agent" || threadLayout() === "tabs"
				? panelTab
				: s.threadTab,
		panelMax: panelTab !== "info" && s.panelMax,
	};
}

/** 线程页有没有与转录并排的右栏（没有时不做临时预览）。 */
export function hasSidePanel(): boolean {
	return threadLayout() !== "tabs";
}

export const uiStore = createStore<UiState>((set, get) => ({
	dialog: null,
	sidebarOpen: false,
	sidebarCollapsed: loadSidebarCollapsed(),
	...loadPanel(),
	...loadSideColumns(),
	setBotSide: (botSideOpen) => {
		writeKey(BOT_SIDE_OPEN_KEY, botSideOpen ? "1" : "0");
		set({ botSideOpen });
	},
	setBotSideWidth: (width, persist = true) => {
		const botSideWidth = clampSide(width);
		if (persist) writeKey(BOT_SIDE_WIDTH_KEY, String(botSideWidth));
		set({ botSideWidth });
	},
	setSpaceSide: (spaceSideOpen) => {
		writeKey(SPACE_SIDE_OPEN_KEY, spaceSideOpen ? "1" : "0");
		set({ spaceSideOpen });
	},
	setSpaceSideWidth: (width, persist = true) => {
		const spaceSideWidth = clampSide(width);
		if (persist) writeKey(SPACE_SIDE_WIDTH_KEY, String(spaceSideWidth));
		set({ spaceSideWidth });
	},
	processFor: null,
	setProcess: (processFor) => set({ processFor }),
	findFor: null,
	setFind: (findFor) => set({ findFor }),
	questionsFor: null,
	setQuestions: (questionsFor) => set({ questionsFor }),
	threadTab: "agent",
	panelWidth: loadPanelWidth(),
	panelMax: false,
	planReviewNonce: 0,
	reviewPlan: () => set((s) => ({ planReviewNonce: s.planReviewNonce + 1 })),
	open: (dialog) => set({ dialog }),
	close: () => set((s) => (s.dialog ? { dialog: null } : s)),
	closeOnly: (dialog) =>
		set((s) => (s.dialog === dialog ? { dialog: null } : s)),
	setSidebar: (sidebarOpen) =>
		set((s) => (s.sidebarOpen === sidebarOpen ? s : { sidebarOpen })),
	sectionPaths: loadSectionPaths(),
	noteSectionPath: (section, path) => {
		const prev = get().sectionPaths;
		if (prev[section] === path) return;
		const sectionPaths = { ...prev, [section]: path };
		try {
			globalThis.sessionStorage?.setItem(
				SECTION_PATHS_KEY,
				JSON.stringify(sectionPaths),
			);
		} catch {
			// 隐私模式 / 配额满时只留在内存里
		}
		set({ sectionPaths });
	},
	expandedStacks: {},
	toggleStack: (id) =>
		set((s) => ({
			expandedStacks: { ...s.expandedStacks, [id]: !s.expandedStacks[id] },
		})),
	expandedSections: {},
	toggleSectionRows: (key) =>
		set((s) => ({
			expandedSections: {
				...s.expandedSections,
				[key]: !s.expandedSections[key],
			},
		})),
	collapsedSpaces: {},
	phoneSection: null,
	setPhoneSection: (phoneSection) =>
		set((s) => (s.phoneSection === phoneSection ? s : { phoneSection })),
	openBlocks: {},
	setBlock: (key, open) =>
		set((s) => ({ openBlocks: { ...s.openBlocks, [key]: open } })),
	toggleSpace: (id) =>
		set((s) => ({
			collapsedSpaces: { ...s.collapsedSpaces, [id]: !s.collapsedSpaces[id] },
		})),
	setSidebarCollapsed: (sidebarCollapsed) => {
		try {
			globalThis.localStorage?.setItem(
				SIDEBAR_COLLAPSED_KEY,
				sidebarCollapsed ? "1" : "0",
			);
		} catch {
			// 隐私模式下静默
		}
		set({ sidebarCollapsed });
	},
	toggleSidebar: () => {
		const s = get();
		// 双段视口里侧栏是抽屉（与 compact 相同），按开关抽屉处理
		if (threadLayout() === "expanded")
			s.setSidebarCollapsed(!s.sidebarCollapsed);
		else set({ sidebarOpen: !s.sidebarOpen });
	},
	setPanel: (panelOpen) =>
		set((s) =>
			panelOpen && threadLayout() === "tabs"
				? { panelOpen, threadTab: s.panelTab }
				: { panelOpen },
		),
	openPanel: (tab) => set((s) => panelTarget(s, tab)),
	dropPanelTab: () => {
		dropping = true;
		get().setPanelTab("info");
		dropping = false;
	},
	setPanelTab: (panelTab) =>
		set((s) => ({
			panelTab,
			threadTab: s.threadTab === "agent" ? "agent" : panelTab,
			// 最大化只对内容标签有意义
			panelMax: panelTab === "info" ? false : s.panelMax,
		})),
	// 一次发布同级标签和面板状态，避免订阅者先看到旧视图和新面板的组合。
	setThreadTab: (threadTab) =>
		set((s) => {
			if (s.threadTab === threadTab && !s.beside) return s;
			if (threadTab === "agent")
				return { threadTab, beside: null, panelMax: false };
			return {
				threadTab,
				beside: null,
				panelTab: threadTab,
				panelMax: threadTab === "info" ? false : s.panelMax,
			};
		}),
	setPanelWidth: (width, persist = true) => {
		const panelWidth = clampPanelWidth(width, viewportWidth());
		if (persist) {
			try {
				globalThis.localStorage?.setItem(PANEL_WIDTH_KEY, String(panelWidth));
			} catch {
				// 忽略
			}
		}
		set((s) => (s.panelWidth === panelWidth ? s : { panelWidth }));
	},
	togglePanelMax: () => set((s) => ({ panelMax: !s.panelMax })),
	changesSig: {},
	noteChanges: (threadId, sig, seen) =>
		set((s) => {
			const prev = s.changesSig[threadId];
			const next = { current: sig, seen: seen || !prev ? sig : prev.seen };
			if (prev && prev.current === next.current && prev.seen === next.seen)
				return s;
			return { changesSig: { ...s.changesSig, [threadId]: next } };
		}),
	markChangesSeen: (threadId) =>
		set((s) => {
			const prev = s.changesSig[threadId];
			if (!prev || prev.seen === prev.current) return s;
			return {
				changesSig: {
					...s.changesSig,
					[threadId]: { ...prev, seen: prev.current },
				},
			};
		}),
	collapsedCards: loadCollapsedCards(),
	toggleCard: (key) =>
		set((s) => {
			const collapsedCards = { ...s.collapsedCards };
			if (collapsedCards[key]) delete collapsedCards[key];
			else collapsedCards[key] = true;
			try {
				globalThis.localStorage?.setItem(
					COLLAPSED_CARDS_KEY,
					JSON.stringify(collapsedCards),
				);
			} catch {
				// 忽略
			}
			return { collapsedCards };
		}),
	portalPort: {},
	setPortalPort: (threadId, port) =>
		set((s) =>
			s.portalPort[threadId] === port
				? s
				: { portalPort: { ...s.portalPort, [threadId]: port } },
		),
	artifactSel: {},
	openArtifact: (threadId, artifactId) =>
		set((s) => ({
			...panelTarget(s, "artifacts"),
			artifactSel: { ...s.artifactSel, [threadId]: artifactId },
		})),
	runReview: {},
	openRunReview: (threadId, sel) =>
		set((s) => ({
			...(sel.dialog ? {} : panelTarget(s, "changes")),
			runReview: { ...s.runReview, [threadId]: sel },
		})),
	refreshRunReview: (threadId, sel) =>
		set((s) => {
			const cur = s.runReview[threadId];
			if (cur?.key !== sel.key || cur.run.sig === sel.run.sig) return s;
			// 回合 id 与正在看的视图是打开时定下的，不随改动记录更新
			const { turn, compare, undo } = cur;
			return {
				runReview: {
					...s.runReview,
					[threadId]: { ...sel, turn, compare, undo },
				},
			};
		}),
	openTurnUndo: (threadId, turns, sel) =>
		set((s) => {
			const from = sel ?? s.runReview[threadId] ?? TURN_LIST;
			return {
				...(from.dialog ? {} : panelTarget(s, "changes")),
				runReview: {
					...s.runReview,
					[threadId]: { ...from, undo: turns, ship: undefined },
				},
			};
		}),
	openTurnShip: (threadId, turn) =>
		set((s) => {
			const from = s.runReview[threadId] ?? TURN_LIST;
			// 没在看回看时关掉面板就回到「改动」，不落到轮次列表
			const back = s.runReview[threadId] ? from : { ...from, list: undefined };
			return {
				...(from.dialog ? {} : panelTarget(s, "changes")),
				runReview: {
					...s.runReview,
					[threadId]: { ...back, undo: undefined, ship: turn },
				},
			};
		}),
	closeTurnShip: (threadId) =>
		set((s) => {
			const cur = s.runReview[threadId];
			if (!cur?.ship) return s;
			const { [threadId]: _, ...rest } = s.runReview;
			const { ship: __, ...back } = cur;
			return {
				runReview:
					back.turn || back.list ? { ...rest, [threadId]: back } : rest,
			};
		}),
	openTurnList: (threadId) =>
		uiStore.getState().openRunReview(threadId, TURN_LIST),
	closeTurnUndo: (threadId) =>
		set((s) => {
			const cur = s.runReview[threadId];
			if (!cur?.undo) return s;
			const { [threadId]: _, ...rest } = s.runReview;
			const { undo: __, ...back } = cur;
			return {
				runReview:
					back.turn || back.list ? { ...rest, [threadId]: back } : rest,
			};
		}),
	rewound: {},
	setRewound: (threadId, left) =>
		set((s) => {
			const { [threadId]: _, ...rest } = s.rewound;
			return { rewound: left ? { ...rest, [threadId]: left } : rest };
		}),
	setRunReviewCompare: (threadId, compare) =>
		set((s) => {
			const cur = s.runReview[threadId];
			return cur
				? { runReview: { ...s.runReview, [threadId]: { ...cur, compare } } }
				: s;
		}),
	closeRunReview: (threadId) =>
		set((s) => {
			if (!s.runReview[threadId]) return s;
			const { [threadId]: _, ...rest } = s.runReview;
			return { runReview: rest };
		}),
	fileSel: {},
	openFile: (threadId, path, line, origin) => {
		// 序号全局递增：清掉请求后再打开同一文件，n 也不会与 FileBrowser 已处理过的重复
		fileSelSeq += 1;
		const sel =
			line === undefined
				? { path, n: fileSelSeq }
				: { path, n: fileSelSeq, line };
		set((s) => {
			const { [threadId]: _, ...origins } = s.fileOrigin;
			return {
				...panelTarget(s, "files"),
				fileSel: { ...s.fileSel, [threadId]: sel },
				fileOrigin: origin ? { ...origins, [threadId]: origin } : origins,
			};
		});
	},
	fileOrigin: {},
	clearFileOrigin: (threadId) =>
		set((s) => {
			if (!s.fileOrigin[threadId]) return s;
			const { [threadId]: _, ...rest } = s.fileOrigin;
			return { fileOrigin: rest };
		}),
	filePreview: null,
	reviewCheck: null,
	setReviewCheck: (threadId, checkId) =>
		set({ reviewCheck: { threadId, checkId } }),
	beside: null,
	openBeside: (host, id) =>
		set((s) => ({
			sidebarOpen: s.sidebarOpen && !sidebarCovers(),
			beside: { host, id },
		})),
	closeBeside: () => set((s) => (s.beside ? { beside: null } : s)),
	enterPanel: null,
	setEnterPanel: (threadId, tab) => set({ enterPanel: { threadId, tab } }),
	takeEnterPanel: (threadId) => {
		const at = get().enterPanel;
		if (!at) return null;
		set({ enterPanel: null });
		return at.threadId === threadId ? at.tab : null;
	},
	enterReview: (threadId) => set({ reviewCheck: { threadId, enter: true } }),
	takeEnterReview: (threadId) => {
		const at = get().reviewCheck;
		if (!at?.enter) return false;
		set({ reviewCheck: null });
		return at.threadId === threadId;
	},
	previewFile: (preview) =>
		set((s) =>
			preview && (!hasSidePanel() || s.fileDirty[preview.threadId])
				? s
				: { filePreview: preview },
		),
	fileDirty: {},
	noteFileDirty: (threadId, dirty) =>
		set((s) => {
			if (dirty === (s.fileDirty[threadId] ?? false)) return s;
			const { [threadId]: _, ...rest } = s.fileDirty;
			return { fileDirty: dirty ? { ...rest, [threadId]: true } : rest };
		}),
	clearFileSel: (threadId, n) =>
		set((s) => {
			if (s.fileSel[threadId]?.n !== n) return s;
			const { [threadId]: _, ...rest } = s.fileSel;
			return { fileSel: rest };
		}),
	artifactsSig: {},
	noteArtifacts: (threadId, sig, seen) =>
		set((s) => {
			const prev = s.artifactsSig[threadId];
			const next = { current: sig, seen: seen || !prev ? sig : prev.seen };
			if (prev && prev.current === next.current && prev.seen === next.seen)
				return s;
			return { artifactsSig: { ...s.artifactsSig, [threadId]: next } };
		}),
	homeSeed: null,
	seedHome: (homeSeed) => set({ homeSeed }),
	takeHomeSeed: () => {
		const seed = get().homeSeed;
		if (seed) set({ homeSeed: null });
		return seed;
	},
	...loadDesktopPrefs(),
	setDesktopControl: (desktopControl) => {
		writeKey(DESKTOP_CONTROL_KEY, desktopControl ? "1" : "0");
		set({ desktopControl });
	},
	setDesktopScale: (desktopScale) => {
		writeKey(DESKTOP_SCALE_KEY, desktopScale);
		set({ desktopScale });
	},
	resetLayout: () => {
		for (const key of [
			SIDEBAR_COLLAPSED_KEY,
			PANEL_WIDTH_KEY,
			COLLAPSED_CARDS_KEY,
			DESKTOP_SCALE_KEY,
			SPACE_SIDE_OPEN_KEY,
			SPACE_SIDE_WIDTH_KEY,
			BOT_SIDE_OPEN_KEY,
		])
			writeKey(key, null);
		set({
			...loadSideColumns(),
			panelOpen: defaultPanelOpen(),
			panelTab: "info",
			sidebarCollapsed: false,
			panelWidth: clampPanelWidth(PANEL_DEFAULT_WIDTH, viewportWidth()),
			collapsedCards: {},
			desktopScale: null,
		});
		// 恢复默认本身不算用户的选择（下面的订阅刚把它记了下来）
		writeKey(PANEL_OPEN_KEY, null);
		writeKey(PANEL_TAB_KEY, null);
	},
}));

/** 当前线程没有这个标签而退回「信息」时为真：不是用户换的，不改记住的标签。 */
let dropping = false;

// 只记三栏布局里的开合与标签：手机、平板的同级标签每次进线程都从对话开始
uiStore.subscribe((s, prev) => {
	const opened = s.panelOpen !== prev.panelOpen;
	const switched = s.panelTab !== prev.panelTab;
	if ((!opened && !switched) || threadLayout() !== "expanded") return;
	if (opened) writeKey(PANEL_OPEN_KEY, s.panelOpen ? "1" : "0");
	if (switched && !dropping) writeKey(PANEL_TAB_KEY, s.panelTab);
});

/**
 * 实际生效的缩放：有偏好用偏好，否则一律 `fit`。
 * 默认不跟随面板：远端分辨率随面板尺寸变化会让 agent 面对窄小、频繁变动的桌面，坐标与布局都不稳定。
 */
export function useDesktopScale(): DesktopScale {
	return useUi((s) => s.desktopScale) ?? "fit";
}

export function useUi<T>(selector: (s: UiState) => T): T {
	return useStore(uiStore, selector);
}

/**
 * 页头左上角的侧栏开关是否显示：非 expanded 时总在（开抽屉 / 推入列），双段视口里侧栏是抽屉也总在，
 * expanded 时只在侧栏收起后出现。
 */
export function useSidebarToggleShown(): boolean {
	const bp = useBreakpoint();
	const segments = useViewportSegments();
	const collapsed = useUi((s) => s.sidebarCollapsed);
	return bp !== "expanded" || segments !== null || collapsed;
}

/**
 * 侧栏此刻是否占着屏幕左上角：expanded 的列展开、medium 的推入列打开、compact 的下沉侧栏打开（双段视口的悬浮抽屉不算）。
 * 桌面 App 无系统标题栏时，左侧的窗口控件（红绿灯 / 左侧自绘按钮）这时由侧栏顶部承载，否则由页头承载。
 */
export function useSidebarShown(enabled = true): boolean {
	const bp = useBreakpoint();
	const segments = useViewportSegments();
	return useUi(
		(s) =>
			enabled &&
			segments === null &&
			(bp === "expanded" ? !s.sidebarCollapsed : s.sidebarOpen),
	);
}
