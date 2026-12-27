/**
 * 右侧面板（计划 M3 2.5）：标签 `Info | Changes | Files | Terminal`，orb 有 portal 时在终端之后追加 `Portal`（M4），
 * orb 有桌面（`orb.desktop`）时再追加 `Desktop`（M8，Profile 被占用或装载失败时带提醒点）。
 * Info 为原信息面板；其余按需加载。标签条可横向滚动，选中项下有一块滑动底板；放不下全部文字时只有选中项保留文字。
 * Terminal 标签在有终端等待用户（agent 的 `pty:true` 命令、会话要密码）时亮注意点；
 * Changes 标签在有未查看的新改动时亮 accent 小点。
 * Artifacts（M14）：线程有 artifact（或从转录卡片点开了一个）时在内容标签之后、Portal 之前出现，有没看过的新版本时亮 accent 小点。
 * 窄屏（M7 4.2）：`peer` 面板与转录是同级标签 `Agent | Changes | Files | Terminal | (Portal) | (Desktop) | Info`。
 * medium 宽度下标签条（`ThreadTabStrip`）同时用在转录页头下方；手机（compact）不常驻标签条，改由页头右上角的
 * 视图菜单（`ThreadViewMenu`）切换，面板页头是「返回对话 + 面板名 + 视图菜单」。Agent 标签在线程等你回答时亮注意点。
 * 桌面 App 无系统标题栏：标签条这一行是拖动区（标签、按钮本身除外），两端给窗口控件让位；有右侧自绘按钮时替掉关闭面板的 ×
 * （× 与页头的面板开关重复；关面板仍走页头开关与快捷键）。没有右侧自绘按钮的环境（macOS、浏览器、移动壳、Linux 左侧布局）仍有 ×。
 */
import type { TFunction } from "i18next";
import {
	Component,
	lazy,
	memo,
	type ReactNode,
	type RefObject,
	Suspense,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { type Artifact, useThreadArtifacts } from "../../api/artifact-queries";
import { isChunkLoadError } from "../../lib/chunk-load";
import { host } from "../../lib/host";
import {
	nativeItems,
	SF_ICON,
	useNativeHeaderActive,
	useNativeHeaderAvailable,
	useNativeHeaderPart,
	useSlotFrame,
} from "../../lib/native-header";
import { contentTabs } from "../../lib/orb-features";
import { useRail, useRailActions } from "../../lib/rail";
import { focusKeys } from "../../lib/roving";
import { useBreakpoint, useViewportSegments } from "../../lib/viewport";
import { useThread } from "../../state/stores";
import { useTerminals } from "../../state/terminals";
import { dockPendingUi } from "../../state/thread-reducer";
import {
	hasUnseenChanges,
	type PanelTab,
	type ThreadTab,
	uiStore,
	useUi,
} from "../../state/ui";
import { type GitStatus, getGitStatus, readChangesRoot } from "../changes/git";
import { reviewTitle } from "../changes/review-title";
import { useWorkspaceActivity } from "../files/hooks";
import { NativePageHeader, useNativePage } from "../layout/PageHeader";
import {
	ChromeLead,
	ChromeTail,
	useChromeSides,
} from "../layout/WindowControls";
import { ReviewPanel } from "../review/ReviewPanel";
import { ROUND_GLASS, ROUND_GLASS_HIDDEN } from "../ui/glass";
import { Icon, type IconName } from "../ui/icons";
import {
	Button,
	ErrorText,
	IconButton,
	Menu,
	type MenuItem,
	tabClass,
} from "../ui/primitives";
import { Skeleton } from "../ui/QueryState";
import { InfoPanel } from "./InfoPanel";
import { useOrbOf } from "./ThreadHeader";

const ChangesPanel = lazy(() => import("../changes/ChangesPanel"));
const TurnReview = lazy(() => import("../changes/TurnReview"));
const FilesPanel = lazy(() => import("../files/FilesPanel"));
const FilePreviewPane = lazy(() => import("../files/FilePreviewPane"));
const TerminalPanel = lazy(() => import("../terminal/TerminalPanel"));
const PortalPanel = lazy(() => import("../portal/PortalPanel"));
const ArtifactPanel = lazy(() => import("../artifacts/ArtifactPanel"));
const DesktopPanel = lazy(() => import("../desktop/DesktopPanel"));

/**
 * 面板内容区出错时的提示：分块加载失败后同一 lazy 组件会一直沿用失败结果，恢复要整页重新加载。
 * 分块加载失败（多半是升级删掉了旧分块）时说明原因，不贴浏览器难懂的原文。
 */
function PanelCrash({ error }: { error: unknown }): ReactNode {
	const { t } = useTranslation();
	const chunk = isChunkLoadError(error);
	return (
		<div
			data-testid="panel-crash"
			className="flex flex-col items-start gap-2 p-4"
		>
			<p className="font-medium text-fg text-sm">
				{t(chunk ? "crash.chunkTitle" : "crash.title")}
			</p>
			{chunk ? (
				<p role="alert" className="text-muted text-sm">
					{t("crash.chunkBody")}
				</p>
			) : (
				<ErrorText error={error} />
			)}
			<Button size="sm" icon="refresh" onClick={() => window.location.reload()}>
				{t("crash.reload")}
			</Button>
		</div>
	);
}

/** 按需加载标签的局部错误边界：异常只替换面板内容区，不冒泡到顶层错误边界。由调用方以线程与标签作 `key` 复位。 */
class PanelBoundary extends Component<
	{ children: ReactNode },
	{ error: unknown; failed: boolean }
> {
	state = { error: null as unknown, failed: false };

	static getDerivedStateFromError(error: unknown) {
		return { error, failed: true };
	}

	render(): ReactNode {
		if (this.state.failed) return <PanelCrash error={this.state.error} />;
		return this.props.children;
	}
}

const TAB_ICON: Record<ThreadTab, IconName> = {
	agent: "message",
	info: "info",
	check: "checkSquare",
	changes: "diff",
	files: "folder",
	terminal: "terminal",
	artifacts: "shapes",
	portal: "globe",
	desktop: "monitor",
};

/** 改动标签后台检查的间隔（与 Changes 面板的后台轮询同频）。 */
export const CHANGES_CHECK_MS = 10_000;

/**
 * 改动签名：文件、状态与增删行数；不含暂存状态（暂存是用户自己的操作）。无改动为空串。
 * 后台检查用轻量状态（未跟踪文件没有行数、重命名显示为删除 + 新增），签名只在轻量结果之间比较。
 */
export function changesSignature(s: GitStatus): string {
	if (!s.repo || s.files.length === 0) return "";
	return s.files
		.map(
			(f) =>
				`${f.status}:${f.oldPath ?? ""}>${f.path}:${f.additions ?? "-"}:${f.deletions ?? "-"}`,
		)
		.sort()
		.join("\n");
}

/**
 * 「改动」标签是否有未查看的新改动。Changes 面板只在自己挂载时轮询，所以这里在其它标签下
 * 以轻量的后台请求（`bg=1`、`light=1`、默认范围 `all`：不读未跟踪文件、不做重命名检测；完整状态与行数
 * 只在打开改动面板时计算）低频检查：orb 就绪、文档可见时每 10s 一次，
 * agent 活动后 1s 防抖再查一次。正在看改动标签时不查（面板自己在拉），并把最新签名记为已看；
 * 离开改动标签后的第一次结果也记为已看。
 * 「最近在看改动的线程」放在模块级：窄屏同级标签下看改动的是面板里的标签条，离开后接手检查的是转录页头里新挂载的那一条。
 */
let viewedChanges: string | null = null;

function useUnseenChanges(
	threadId: string,
	orbId: string | undefined,
	viewing: boolean,
): boolean {
	const unseen = useUi((s) => hasUnseenChanges(s.changesSig[threadId]));
	const check = useRef<(() => void) | null>(null);

	useEffect(() => {
		if (!viewing) return;
		viewedChanges = threadId;
		uiStore.getState().markChangesSeen(threadId);
	}, [viewing, threadId]);

	useEffect(() => {
		if (!orbId || viewing) return;
		const ctl = new AbortController();
		let seen = viewedChanges === threadId;
		viewedChanges = null;
		let busy = false;
		const run = async (force: boolean) => {
			if (busy || (!force && !host.isForeground())) return;
			busy = true;
			try {
				const s = await getGitStatus(
					{
						orbId,
						threadId,
						root: readChangesRoot(threadId),
						scope: { scope: "all" },
					},
					true,
					ctl.signal,
					true,
				);
				if (ctl.signal.aborted) return;
				uiStore.getState().noteChanges(threadId, changesSignature(s), seen);
				seen = false;
			} catch {
				// 后台检查：orb 不可用、取消、超时都等下一次
			} finally {
				busy = false;
			}
		};
		void run(true);
		check.current = () => void run(false);
		const timer = setInterval(() => void run(false), CHANGES_CHECK_MS);
		return () => {
			ctl.abort();
			clearInterval(timer);
			check.current = null;
		};
	}, [threadId, orbId, viewing]);

	useWorkspaceActivity(orbId && !viewing ? threadId : undefined, () =>
		check.current?.(),
	);

	return !viewing && unseen;
}

/**
 * 带文字的标签内容实际占的宽度：最后一个标签的右边缘（相对 tablist，它是 offsetParent）加上右内边距，
 * 与同样含内边距的 clientWidth 对齐。
 */
function tabsWidth(list: HTMLElement): number {
	let right = 0;
	for (const tab of list.querySelectorAll<HTMLElement>('[role="tab"]'))
		right = Math.max(right, tab.offsetLeft + tab.offsetWidth);
	return right + (Number.parseFloat(getComputedStyle(list).paddingRight) || 0);
}

/**
 * 标签条放不下全部文字时只有选中的标签保留文字，其余只显示图标（保留 `aria-label` 与悬停提示）。
 * 带文字时量出标签内容本身的宽度（最后一个标签的右边缘，不是会被 flex 撑满的 tablist）并记住，之后按可用宽度
 * 与它比较；标签集合或语言变化时先回到带文字状态重新量。
 * `reserve`：此刻没显示、但切到别的标签就会出现的页头按钮宽度（信息标签下隐藏的「最大化」），
 * 按它出现时的宽度判断，免得切标签时文字忽隐忽现。
 */
function useCompactTabs(
	ref: RefObject<HTMLDivElement | null>,
	tabs: readonly ThreadTab[],
	lang: string,
	reserve: number,
): boolean {
	const sig = `${tabs.join(",")}|${lang}`;
	const [state, setState] = useState({ sig, compact: false });
	const compact = state.sig === sig && state.compact;
	const full = useRef(0);
	const current = useRef(compact);
	current.current = compact;
	useLayoutEffect(() => {
		const list = ref.current;
		if (!list) return;
		const measure = () => {
			// tablist 是 flex-1，scrollWidth 不小于 clientWidth；要量的是标签内容（offset* 不受横向滚动影响）
			if (!current.current) full.current = tabsWidth(list);
			const next = list.clientWidth - reserve + 1 < full.current;
			if (next !== current.current) {
				current.current = next;
				setState({ sig, compact: next });
			}
		};
		measure();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(measure);
		ro.observe(list);
		return () => ro.disconnect();
	}, [sig, ref, reserve]);
	return compact;
}

/**
 * 当前线程的标签集合：`peer`（窄屏同级标签）为 `agent … info`，否则为 `info …` 面板标签；
 * 内容标签按 orb 声明的特性筛（`contentTabs`，M11b），orb 有 portal 时在终端之后加 Portal，orb 有桌面时再加 Desktop。
 * `settled`：orb 已到（或线程确实没有 orb），此时不在 `tabs` 里的标签才算真的消失（服务停掉、orb 删除、
 * 换到没有它的线程、runner 没有该特性）；orb 还没到时为假，先不动。
 */
export function useThreadTabs(
	threadId: string,
	peer: boolean,
): {
	tabs: readonly ThreadTab[];
	settled: boolean;
} {
	const reviewed = useThread(
		threadId,
		(s) => (s.thread?.review?.state ?? "idle") !== "idle",
	);
	const orbId = useThread(threadId, (s) => s.thread?.orbId);
	const loaded = useThread(threadId, (s) => s.thread !== undefined);
	const orb = useOrbOf(threadId);
	const live = orb?.state !== "deleted";
	const hasPortal = live && (orb?.portals?.length ?? 0) > 0;
	const hasDesktop = live && orb?.desktop !== undefined;
	const content = contentTabs(live ? orb : undefined).join(",");
	// Artifacts 标签与 Portal 一样是条件标签：线程有 artifact，或刚从转录卡片点开了一个
	const artifacts = useThreadArtifacts(threadId);
	const picked = useUi((s) => s.artifactSel[threadId] !== undefined);
	const hasArtifacts = (artifacts.data?.length ?? 0) > 0 || picked;
	const tabs = useMemo(() => {
		const middle: PanelTab[] = [
			...(reviewed ? (["check"] as const) : []),
			...(content ? (content.split(",") as PanelTab[]) : []),
			...(hasArtifacts ? (["artifacts"] as const) : []),
			...(hasPortal ? (["portal"] as const) : []),
			...(hasDesktop ? (["desktop"] as const) : []),
		];
		return peer
			? (["agent", ...middle, "info"] as const)
			: (["info", ...middle] as const);
	}, [peer, content, hasArtifacts, hasPortal, hasDesktop, reviewed]);
	// artifact 列表还没回来时也不算「标签消失」
	return {
		tabs,
		settled: (orb !== undefined || (loaded && !orbId)) && !artifacts.isPending,
	};
}

/** 线程 artifact 列表的版本签名：任一 artifact 新建、删除或出了新版本都会变。 */
export function artifactsSignature(list: readonly Artifact[]): string {
	return list
		.map((a) => `${a.id}:${a.version}`)
		.sort()
		.join(",");
}

/**
 * 「Artifacts」标签是否有没看过的新版本：首次拿到列表记为基线；之后签名变了而标签不在显示时为真，
 * 切到该标签即记为已看。
 */
function useUnseenArtifacts(
	threadId: string,
	present: boolean,
	viewing: boolean,
): boolean {
	const list = useThreadArtifacts(threadId).data;
	const sig = useMemo(() => (list ? artifactsSignature(list) : null), [list]);
	useEffect(() => {
		if (sig !== null) uiStore.getState().noteArtifacts(threadId, sig, viewing);
	}, [threadId, sig, viewing]);
	const unseen = useUi((s) => hasUnseenChanges(s.artifactsSig[threadId]));
	return present && !viewing && unseen;
}

/** 一个标签上的提醒点：色调、是否脉动、悬停提示与测试 id。 */
interface TabDot {
	tone: "accent" | "warn";
	pulse: boolean;
	title: string;
	testId: string;
}

/**
 * 各标签的提醒点：Agent 在线程等你回答（有待回答的扩展 UI 请求或待批准的计划）、终端有等待输入、
 * 桌面 Profile 被占用或装载失败、改动有未查看的新改动。正在看的标签自己不亮（桌面除外）。
 * 改动的后台检查在这里发起，所以同一屏只能有一处调用（标签条或视图菜单其一）。
 */
function useTabDots(
	threadId: string,
	tabs: readonly ThreadTab[],
	shown: ThreadTab,
): Partial<Record<ThreadTab, TabDot>> {
	const { t } = useTranslation();
	const orbId = useThread(threadId, (s) => s.thread?.orbId);
	const attention = useTerminals(threadId, (s) => s.attention);
	const orb = useOrbOf(threadId);
	const profileStatus = orb?.desktop?.profile?.status;
	const deskAttention = profileStatus === "in_use" || profileStatus === "error";
	// orb 未就绪或没有「改动」标签（runner 没有 git）时不做后台检查。
	const unseen = useUnseenChanges(
		threadId,
		orb?.state === "ready" && tabs.includes("changes") ? orbId : undefined,
		shown === "changes",
	);
	const awaiting = useThread(
		threadId,
		(s) => dockPendingUi(s).length > 0 || s.planProposal !== null,
	);
	const unseenArtifacts = useUnseenArtifacts(
		threadId,
		tabs.includes("artifacts"),
		shown === "artifacts",
	);
	const dots: Partial<Record<ThreadTab, TabDot>> = {};
	if (awaiting && shown !== "agent")
		dots.agent = {
			tone: "accent",
			pulse: true,
			title: t("rightPanel.agentAttention"),
			testId: "agent-attention",
		};
	if (attention && shown !== "terminal")
		dots.terminal = {
			tone: "warn",
			pulse: true,
			title: t("rightPanel.attention"),
			testId: "terminal-attention",
		};
	if (deskAttention)
		dots.desktop = {
			tone: "warn",
			pulse: false,
			title: t("rightPanel.desktopAttention"),
			testId: "desktop-attention",
		};
	if (unseen)
		dots.changes = {
			tone: "accent",
			pulse: false,
			title: t("rightPanel.unseenChanges"),
			testId: "changes-unseen",
		};
	if (unseenArtifacts)
		dots.artifacts = {
			tone: "accent",
			pulse: false,
			title: t("rightPanel.unseenArtifacts"),
			testId: "artifacts-unseen",
		};
	return dots;
}

function Dot({ dot, className }: { dot: TabDot; className: string }) {
	return (
		<span
			data-testid={dot.testId}
			title={dot.title}
			className={`h-1.5 w-1.5 rounded-full ${dot.tone === "accent" ? "bg-accent" : "bg-warn"} ${dot.pulse ? "animate-pulse" : ""} ${className}`}
		/>
	);
}

/**
 * 线程标签条（tablist）：滑动底板、放不下时只留选中项文字、各标签提醒点（`useTabDots`）。
 * 只是标签本身（`flex-1`），所在行与两侧按钮由调用方放。
 * `reserve`：见 `useCompactTabs`。
 */
export function ThreadTabStrip({
	threadId,
	tabs,
	shown,
	onSelect,
	reserve = 0,
}: {
	threadId: string;
	tabs: readonly ThreadTab[];
	shown: ThreadTab;
	onSelect: (tab: ThreadTab) => void;
	reserve?: number;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const dots = useTabDots(threadId, tabs, shown);

	// 滑动底板：读选中标签的 offsetLeft/offsetWidth（相对可滚动的 tablist，随内容一起滚动）。
	// 首次定位与尺寸变化（窗口缩放、字体加载）直接到位，只有切换标签时滑动。
	const listRef = useRef<HTMLDivElement>(null);
	const compact = useCompactTabs(listRef, tabs, i18n.language, reserve);
	const plateRef = useRef<HTMLSpanElement>(null);
	const placed = useRef(false);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 标签（含增减与只显示图标）与语言变化后按钮位置 / 宽度改变，需要重新定位
	useLayoutEffect(() => {
		const list = listRef.current;
		const plate = plateRef.current;
		if (!list || !plate) return;
		const place = (animate: boolean) => {
			const el = list.querySelector<HTMLElement>(
				'[role="tab"][aria-selected="true"]',
			);
			if (!el) return;
			const left = el.offsetLeft;
			const width = el.offsetWidth;
			if (animate) el.scrollIntoView?.({ block: "nearest", inline: "nearest" });
			plate.style.transitionDuration = animate ? "" : "0ms";
			plate.style.translate = `${left}px`;
			plate.style.width = `${width}px`;
			plate.style.opacity = "1";
		};
		place(placed.current);
		placed.current = true;
		const settle = () => place(false);
		window.addEventListener("resize", settle);
		let ro: ResizeObserver | undefined;
		if (typeof ResizeObserver !== "undefined") {
			ro = new ResizeObserver(settle);
			for (const b of list.querySelectorAll('[role="tab"]')) ro.observe(b);
		}
		return () => {
			window.removeEventListener("resize", settle);
			ro?.disconnect();
		};
	}, [shown, tabs, compact, i18n.language]);

	return (
		// overflow-x-auto 让 tablist 在四个方向都裁剪到内边距盒：底板的 ring / 投影画在自身边框盒之外，
		// 贴着裁剪边时上下两条边与首尾标签的外侧圆角会被切成直边。`p-1` 给它们留出位置，`-m-1` 抵消占位，
		// `scroll-px-1` 让滚动到首尾标签时同样留出这段距离
		<div
			ref={listRef}
			role="tablist"
			onKeyDown={focusKeys}
			aria-label={t("rightPanel.label")}
			data-testid="thread-tabs"
			className="focus-inset relative -m-1 flex min-w-0 flex-1 scroll-px-1 items-center gap-px overflow-x-auto p-1 [scrollbar-width:none]"
		>
			<span
				ref={plateRef}
				aria-hidden
				className="absolute top-1 left-0 h-7 rounded-full bg-hover opacity-0 shadow-xs ring-1 ring-border transition-[translate,width] duration-200 ease-out"
			/>
			{tabs.map((id) => (
				<button
					key={id}
					type="button"
					role="tab"
					aria-selected={shown === id}
					aria-label={t(`rightPanel.tabs.${id}`)}
					title={
						compact && shown !== id ? t(`rightPanel.tabs.${id}`) : undefined
					}
					data-panel-tab={id}
					className={tabClass(shown === id)}
					onClick={() => onSelect(id)}
				>
					<Icon name={TAB_ICON[id]} size={14} aria-hidden />
					{(!compact || shown === id) && t(`rightPanel.tabs.${id}`)}
					{dots[id] && (
						<Dot dot={dots[id]} className="absolute top-1 right-0.5" />
					)}
				</button>
			))}
		</div>
	);
}

/** 视图菜单的菜单项：对话与各面板，当前视图打勾，有提醒的带点。 */
function viewItems(
	t: TFunction,
	tabs: readonly ThreadTab[],
	shown: ThreadTab,
	dots: Partial<Record<ThreadTab, TabDot>>,
): MenuItem[] {
	return tabs.map((id) => {
		const dot = dots[id];
		return {
			key: id,
			icon: TAB_ICON[id],
			checked: id === shown,
			attrs: { "data-view": id },
			label: (
				<span className="inline-flex items-center gap-2">
					{t(`rightPanel.tabs.${id}`)}
					{dot && <Dot dot={dot} className="inline-block" />}
				</span>
			),
			onSelect: () => uiStore.getState().setThreadTab(id),
			native: {
				label: t(`rightPanel.tabs.${id}`),
				...(dot && { dot: dot.tone, ...(dot.pulse && { pulse: true }) }),
			},
		};
	});
}

/**
 * 手机线程页的视图菜单（右上角四宫格按钮）：列出对话与各面板，当前视图打勾；任一别的视图有提醒点时按钮上也亮一个。
 * 取代 compact 下常驻的标签条，把那一行高度还给转录。`round`：转录页头的 44px 圆形玻璃钮（与侧栏开关、标题胶囊一组）；
 * 不带时是面板标签行里的普通图标钮。`round` 时它也是 iOS 原生页头的右钮（lib/native-header.ts）：登记 `trail` 部件，
 * 原生显示稳了就把自己换成透明（仍可命中）；不带 `round` 的那个什么都不登记。
 * `round` 且 iPhone Duo 竖栏在时（`useRail`）：登记进竖栏（`useRailActions`），页头里不画。
 */
export function ThreadViewMenu({
	threadId,
	tabs,
	shown,
	round = false,
}: {
	threadId: string;
	tabs: readonly ThreadTab[];
	shown: ThreadTab;
	round?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const dots = useTabDots(threadId, tabs, shown);
	const items = viewItems(t, tabs, shown, dots);
	const slotRef = useRef<HTMLButtonElement>(null);
	const nativeOn = useNativeHeaderAvailable();
	const frame = useSlotFrame(slotRef, round && nativeOn);
	const rail = useRail() !== null && round;
	const native = useNativeHeaderActive() && round && !rail;
	const pending = tabs.find((id) => id !== shown && dots[id]);
	useNativeHeaderPart(
		"trail",
		frame
			? {
					frame,
					label: t("rightPanel.views"),
					...(pending && { dot: dots[pending]?.tone }),
					menu: {
						label: t("rightPanel.views"),
						dim: false,
						quick: [],
						status: [],
						groups: [nativeItems(items)],
					},
					onSelect: (id) => {
						const tab = tabs.find((x) => x === id);
						if (tab) uiStore.getState().setThreadTab(tab);
					},
				}
			: null,
		round,
	);
	useRailActions(
		rail
			? [
					{
						id: "views",
						icon: "views",
						label: t("rightPanel.views"),
						...(pending && { dot: dots[pending]?.tone }),
						menu: items,
					},
				]
			: null,
	);
	if (rail) return null;
	return (
		<Menu
			items={items}
			trigger={(p) => (
				<button
					ref={slotRef}
					type="button"
					aria-label={t("rightPanel.views")}
					title={t("rightPanel.views")}
					data-testid="thread-view-menu"
					data-native-slot={round ? "trail" : undefined}
					aria-hidden={native || undefined}
					tabIndex={native ? -1 : undefined}
					className={
						native
							? ROUND_GLASS_HIDDEN
							: round
								? ROUND_GLASS
								: "relative inline-flex h-8 w-8 items-center justify-center rounded-md text-muted transition-colors duration-150 hover:bg-hover hover:text-fg"
					}
					{...p}
				>
					<Icon name="views" size={round ? 19 : 17} />
					{pending && (
						<span
							aria-hidden
							data-testid="view-menu-dot"
							className={`absolute ${round ? "top-2 right-2 h-2 w-2" : "top-1 right-1 h-1.5 w-1.5"} rounded-full ring-2 ring-[var(--panel)] ${dots[pending]?.tone === "warn" ? "bg-warn" : "bg-accent"}`}
						/>
					)}
				</button>
			)}
		/>
	);
}

/**
 * `peer`：窄屏线程页里与转录并列的面板（同级标签带 Agent，选 Agent 回到转录）；不能关闭、不能最大化。
 * medium 下标签条左侧放侧栏开关（转录页头此时隐藏）；手机（compact）下这一行是「返回对话 + 面板名 + 视图菜单」。
 * 不传 `onClose` 就没有关闭按钮（双段视口的右段常驻）；最大化只在 expanded 三栏里有。
 * memo：线程页因转录流式更新、侧栏开合重渲染时面板不跟着重算（调用方让 `onClose` 保持稳定）。
 */
export const RightPanel = memo(function RightPanel({
	threadId,
	onClose,
	peer = false,
}: {
	threadId: string;
	onClose?: () => void;
	peer?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const tab = useUi((s) => s.panelTab);
	const max = useUi((s) => s.panelMax);
	const bp = useBreakpoint();
	const segments = useViewportSegments();
	const orbId = useThread(threadId, (s) => s.thread?.orbId);
	const projectId = useThread(threadId, (s) => s.thread?.projectId);
	const { tabs, settled } = useThreadTabs(threadId, peer);
	// peer 模式下 threadTab 非 agent 时与 panelTab 同步，这里统一按 panelTab 显示；标签不在时先按信息标签显示
	const shown: PanelTab = tabs.includes(tab) ? tab : "info";
	// Changes 标签里打开了某一轮的改动回看（T02）时显示回看，关掉后回到相对基线的改动
	const runReview = useUi((s) => {
		const r = s.runReview[threadId];
		return r?.dialog ? undefined : r;
	});
	useEffect(() => {
		if (settled && !tabs.includes(tab)) uiStore.getState().dropPanelTab();
	}, [tab, tabs, settled]);
	const canMax = !peer && bp === "expanded" && !segments;
	const preview = useUi((s) =>
		s.filePreview?.threadId === threadId ? s.filePreview : null,
	);
	// 右栏本来收着、只为预览展开：不挂载原标签的内容（免得白白启动终端、桌面），直到真的打开右栏
	const panelOpen = useUi((s) => s.panelOpen);
	const previewOnly = useRef(false);
	if (!canMax || panelOpen) previewOnly.current = false;
	else if (preview) previewOnly.current = true;
	// 手机：不常驻标签条，用右上角视图菜单切换
	const viewMenu = peer && bp === "compact";
	// iOS 悬浮页头：返回、面板名与视图菜单交给它；桌面面板铺满整屏时由它自己那份登记
	const nativePage = useNativePage() && viewMenu;
	const [immersive, setImmersive] = useState(false);
	// 提醒点只由视图菜单画：`useTabDots` 同一屏只能有一处调用
	const views = viewItems(t, tabs, shown, {});
	// 手机上看某一轮：返回、标题与它的工具条合成这一行
	const reading =
		viewMenu &&
		shown === "changes" &&
		runReview &&
		!runReview.undo &&
		!runReview.ship &&
		!(runReview.list && runReview.turn === undefined)
			? runReview
			: undefined;
	const [bar, setBar] = useState<HTMLElement | null>(null);
	const title = reading
		? reviewTitle(reading, t)
		: t(`rightPanel.tabs.${shown}`);
	const back = () => {
		const ui = uiStore.getState();
		// 从「按轮查看」点进来的回到列表，其余回到对话
		if (reading?.list) return ui.openTurnList(threadId);
		ui.setThreadTab("agent");
		if (reading) ui.closeRunReview(threadId);
	};
	const nativeHeader = nativePage && (
		<NativePageHeader
			flow
			bleed={false}
			nav={{
				id: `${threadId}:panel`,
				title,
				glyph: (
					<Icon
						name={TAB_ICON[shown]}
						size={14}
						aria-hidden
						className="shrink-0 text-muted"
					/>
				),
				nativeIcon: { symbol: SF_ICON[TAB_ICON[shown]] ?? "circle" },
				back,
				menu: [views],
				trailing: (
					<ThreadViewMenu threadId={threadId} tabs={tabs} shown={shown} round />
				),
			}}
		/>
	);
	const sides = useChromeSides();

	return (
		<aside
			className="flex h-full w-full min-w-0 flex-col bg-panel"
			aria-label={t("rightPanel.label")}
		>
			{!immersive && nativeHeader}
			{!nativePage && (
				<div
					// 标签条这一行在窗口最上面：桌面 App 里空白处可拖动窗口
					data-window-drag={peer || sides.left || sides.right ? "" : undefined}
					className={`flex h-12 shrink-0 items-center gap-1 border-border border-b pr-2 ${peer ? "pl-2 sm:pl-3" : "pl-2.5"}`}
				>
					<ChromeLead />
					{viewMenu ? (
						<>
							<IconButton
								icon="back"
								label={t(
									reading?.list ? "runReview.back" : "rightPanel.backToAgent",
								)}
								onClick={back}
							/>
							<h2
								data-testid="peer-panel-title"
								className="flex min-w-0 flex-1 items-center gap-2 px-1 font-semibold text-sm"
							>
								<Icon
									name={TAB_ICON[shown]}
									size={15}
									aria-hidden
									className="shrink-0 text-muted"
								/>
								<span className="truncate">{title}</span>
							</h2>
							{reading && (
								<div ref={setBar} className="flex shrink-0 items-center" />
							)}
							<ThreadViewMenu threadId={threadId} tabs={tabs} shown={shown} />
						</>
					) : (
						<>
							{peer && (
								<IconButton
									icon="menu"
									label={t("nav.sidebar")}
									data-sidebar-toggle=""
									onClick={() => uiStore.getState().toggleSidebar()}
								/>
							)}
							<ThreadTabStrip
								threadId={threadId}
								tabs={tabs}
								shown={shown}
								onSelect={(id) =>
									peer
										? uiStore.getState().setThreadTab(id)
										: id !== "agent" && uiStore.getState().setPanelTab(id)
								}
								// 信息标签下不显示「最大化」（IconButton 32px + 间距 4px），按它在时的宽度判断；
								// Artifacts 标签的最大化在查看器工具条上，标签条不重复放
								reserve={
									canMax && (shown === "info" || shown === "artifacts") ? 36 : 0
								}
							/>
						</>
					)}
					{canMax && shown !== "info" && shown !== "artifacts" && (
						<IconButton
							icon={max ? "minimize" : "maximize"}
							size={14}
							label={max ? t("rightPanel.restore") : t("rightPanel.maximize")}
							active={max}
							onClick={() => uiStore.getState().togglePanelMax()}
						/>
					)}
					{onClose && !peer && !sides.right && (
						<IconButton
							icon="close"
							label={t("common.close")}
							onClick={onClose}
						/>
					)}
					<ChromeTail />
				</div>
			)}
			<div className="relative min-h-0 flex-1">
				{preview && orbId && (
					<div className="absolute inset-0 z-20 bg-panel">
						<PanelBoundary key={preview.path}>
							<Suspense fallback={null}>
								<FilePreviewPane preview={preview} orbId={orbId} />
							</Suspense>
						</PanelBoundary>
					</div>
				)}
				{previewOnly.current ? null : shown === "info" ? (
					<InfoPanel threadId={threadId} compact={viewMenu} />
				) : (
					// 按需加载的标签各自一层错误边界：分块加载失败（旧分块已随升级删除、网络瞬断）只落在面板里，
					// 转录、输入区与标签条照常可用；按线程与标签作 key，换标签 / 换线程即复位
					<PanelBoundary key={`${threadId}:${shown}`}>
						<Suspense
							fallback={
								<div className="p-3">
									<Skeleton variant="rows" count={5} />
								</div>
							}
						>
							{shown === "check" && <ReviewPanel threadId={threadId} />}
							{shown === "changes" &&
								(runReview ? (
									<TurnReview
										key={`${threadId}:${runReview.key}`}
										threadId={threadId}
										review={runReview}
										bar={reading && bar}
										onClose={() => uiStore.getState().closeRunReview(threadId)}
									/>
								) : (
									// 换线程即重建：根目录、范围（含所选 commit）与所选文件都属于该线程
									<ChangesPanel
										key={threadId}
										threadId={threadId}
										orbId={orbId}
									/>
								))}
							{shown === "files" && (
								<FilesPanel
									threadId={threadId}
									orbId={orbId}
									projectId={projectId}
								/>
							)}
							{shown === "terminal" && <TerminalPanel threadId={threadId} />}
							{shown === "artifacts" && (
								<ArtifactPanel threadId={threadId} canMax={canMax} />
							)}
							{shown === "portal" && (
								<PortalPanel threadId={threadId} orbId={orbId} />
							)}
							{shown === "desktop" && (
								<DesktopPanel
									threadId={threadId}
									orbId={orbId}
									pageHeader={nativeHeader || undefined}
									onImmersive={setImmersive}
									// 手机上桌面面板铺满整屏、自带页头，视图菜单放进它的页头
									viewMenu={
										viewMenu && (
											<ThreadViewMenu
												threadId={threadId}
												tabs={tabs}
												shown={shown}
											/>
										)
									}
								/>
							)}
						</Suspense>
					</PanelBoundary>
				)}
			</div>
		</aside>
	);
});
