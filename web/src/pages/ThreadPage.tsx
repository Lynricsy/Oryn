/**
 * 线程页：订阅线程；对话纸面里转录铺满，玻璃页头与玻璃输入坞绝对定位盖在其上（内容从玻璃下方透出），
 * 输入坞高度驱动转录底部留白；右侧面板（Info / Changes / Files / Terminal）是另一张纸面。
 * 三种布局：expanded 三栏（面板列可关、可最大化、可拖宽）；窄屏（compact / medium）转录与面板各标签是同级标签，
 * medium 在页头下方一行标签条，compact（手机）不占这一行、改由页头右上角的视图菜单切换；切到面板标签时转录纸面
 * 隐藏但保持挂载（滚动位置不丢）；折叠屏双段视口左段转录、右段面板常驻。
 * 页面主体是 `ThreadScreen`：Space 页与助手页以 `variant="coordinator"` 复用它（没有右面板与面板开关、页头由调用方给、
 * 输入区是协调档）。协调对话（`kind` 为 space / assistant）经 `/t/<id>` 打开时重定向到对应页面（通知与深链接仍指向 `/t/<id>`）。
 */

import {
	type CSSProperties,
	type KeyboardEvent,
	memo,
	type PointerEvent,
	type ReactNode,
	type RefObject,
	useCallback,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Navigate, useLocation, useNavigate, useParams } from "react-router";
import type { Schemas } from "../api/client";
import { useOwnerQuestions } from "../api/owner-question-queries";
import { useThreadChecks } from "../api/review-queries";
import { useSpaces } from "../api/space-queries";
import { BrowserRelayApprovalBanner } from "../components/BrowserRelayControl";
import {
	runChangesDialogSlot,
	runChangesSlot,
} from "../components/changes/RunChangesChip";
import { RunReviewDialog } from "../components/changes/RunReviewDialog";
import { TurnChangesCard } from "../components/changes/TurnChangesCard";
import { useTurnReviewMenu } from "../components/changes/turn-snapshot";
import { useRefreshSnapshots } from "../components/changes/turn-undo";
import { Composer } from "../components/composer/Composer";
import { DockAside } from "../components/composer/DockAside";
import {
	dockArrived,
	takeArrival,
	useDockMorph,
} from "../components/composer/DockTray";
import { FileDropOverlay, useFileDrop } from "../components/composer/FileDrop";
import { FoldedLead } from "../components/composer/LineDockParts";
import { ThinkingAura } from "../components/composer/ThinkingAura";
import { useLineDock } from "../components/composer/useLineDock";
import { DesktopLiveCard } from "../components/desktop/DesktopLiveCard";
import { NotFoundPage } from "../components/layout/NotFoundPage";
import { useNativePage } from "../components/layout/PageHeader";
import { useBeside, useBesideClick } from "../components/rail/beside";
import { useReturnMotion } from "../components/rail/rail-motion";
import { useRailFocus } from "../components/rail/use-rail-focus";
import { withChecks } from "../components/review/check-rows";
import { ReviewBroke } from "../components/review/ReviewBroke";
import { ReviewLines } from "../components/review/ReviewLines";
import { ThreadFileCommands } from "../components/search/ThreadFileCommands";
import { OwnerQuestions } from "../components/space/OwnerQuestions";
import { useArchiveThread } from "../components/thread/ArchiveDialog";
import { CompactThreadHeader } from "../components/thread/CompactThreadHeader";
import { ConfigCopiesBanner } from "../components/thread/ConfigCopies";
import { DeskBesideContext } from "../components/thread/DeskAskLine";
import {
	PlanProposalDialog,
	ThreadDialogs,
} from "../components/thread/Dialogs";
import { useDeskEntry } from "../components/thread/desk-entry";
import { EnvBanner } from "../components/thread/EnvBanner";
import { FindBar } from "../components/thread/FindBar";
import { useThreadFleet } from "../components/thread/fleet-hooks";
import { KeptCodeBanner } from "../components/thread/KeptCode";
import { LostAnswers } from "../components/thread/LostAnswers";
import {
	AboveEditorWidgets,
	BelowEditorWidgets,
} from "../components/thread/ModeBar";
import {
	OrbResizeCard,
	usePendingResizeCount,
} from "../components/thread/OrbResize";
import { QueueBar } from "../components/thread/QueueBar";
import { useQueueCount } from "../components/thread/queue-lanes";
import { RequestQueue } from "../components/thread/RequestQueue";
import {
	RewindDockBar,
	RewindTopPill,
	useRewindMode,
} from "../components/thread/RewindMode";
import { RewindNotice } from "../components/thread/RewindNotice";
import {
	RightPanel,
	ThreadTabStrip,
	ThreadViewMenu,
	useThreadTabs,
} from "../components/thread/RightPanel";
import { RunnerOfflineNotice } from "../components/thread/RunnerOfflineNotice";
import { rewindWithToast } from "../components/thread/rewind";
import { SideAskHost } from "../components/thread/SideAskCard";
import { StatusLine, useStatusView } from "../components/thread/StatusLine";
import {
	COMPACT_HEADER_VEIL,
	HEADER_VEIL,
	ThreadHeader,
} from "../components/thread/ThreadHeader";
import { UiRequestCard } from "../components/thread/UiRequestCard";
import { ToolsExpandContext } from "../components/transcript/active-tools";
import {
	TranscriptContext,
	type TranscriptContextValue,
	type TranscriptViewHost,
	TurnMenuContext,
} from "../components/transcript/context";
import { FleetContext } from "../components/transcript/fleet";
import { cancelPendingReveal } from "../components/transcript/reveal";
import { Transcript } from "../components/transcript/Transcript";
import { TurnFoldSlotContext } from "../components/transcript/TurnFoldLine";
import {
	TokenEnvContext,
	useTokenEnv,
} from "../components/transcript/token-env";
import { TurnTailContext } from "../components/transcript/turn-tail";
import { WorkingFooter } from "../components/transcript/WorkingFooter";
import { Sheet } from "../components/ui/data";
import { Icon } from "../components/ui/icons";
import { describeError, Spinner } from "../components/ui/primitives";
import { useRegisterActions } from "../lib/actions";
import { useBackGuard } from "../lib/back-guard";
import { assistantThreadPath, workThreadPath } from "../lib/bots";
import { DOUBLE_ESC_MS } from "../lib/composer";
import { useContextTarget } from "../lib/context-menu/registry";
import { anchorOf } from "../lib/context-menu/selection";
import { confirmDiscard } from "../lib/dialog-draft";
import { startFailed } from "../lib/env-banner";
import { useChatKey, useIntentKey } from "../lib/intent";
import { isPhone } from "../lib/landscape";
import { hasRegisteredUnsaved } from "../lib/leave-page";
import { NativeHeaderContext } from "../lib/native-header";
import { usePresence } from "../lib/presence";
import { parseTitleCard } from "../lib/title";
import { openThreadViewFrame, ViewFrameCache } from "../lib/view/frames";
import {
	useBreakpoint,
	useSafeTop,
	useViewportSegments,
} from "../lib/viewport";
import { realtime } from "../realtime/socket";
import { isThreadBusy, submitViewAnswer } from "../state/actions";
import { archiveToastId } from "../state/archive";
import {
	enqueueComposerFiles,
	getComposerDraft,
	insertIntoComposer,
	useComposerDraft,
} from "../state/composer-drafts";
import { closeSideAsk } from "../state/side-ask";
import { stopRun, useAutoContinuing } from "../state/stop-run";
import {
	leafBeforeWindow,
	loadEarlierEntries,
	loadEarlierUntilLeaf,
	TAIL_ENTRIES,
	useConnection,
	useIndex,
	useThread,
	useThreadGone,
} from "../state/stores";
import { terminalHub } from "../state/terminals";
import { dockPendingUi } from "../state/thread-reducer";
import { showToast } from "../state/toasts";
import { buildTranscript, buildTranscriptHistory } from "../state/transcript";
import { PANEL_MIN_WIDTH, uiStore, useUi } from "../state/ui";
import { returnWaiting, useCanReturn } from "../state/waiting";

/** 面板列收起 / 展开的时长，与左栏（AppShell）一致 */
export const PANEL_ANIM_MS = 260;
/** 查找条占的高度（px）：开着时转录顶部多留这么多 */
const FIND_BAR_H = 44;
/**
 * 面板列实际宽度：用户拖出的宽度（--pw），但给转录至少留 MAIN_MIN（窄窗口里面板开着时转录不被挤成一条）；
 * 实在放不下时面板最窄到 PANEL_FLOOR。100cqw 是线程页根（@container）的宽度，内外两层用同一个值，
 * 内层固定宽度、开合动画时不挤压面板内容。
 */
const PANEL_FLOOR = 300;
const MAIN_MIN = 360;
export const PANEL_W = `min(var(--pw), max(${PANEL_FLOOR}px, calc(100cqw - ${MAIN_MIN + 8}px)))`;
/** 窄屏同级标签条那一行的高度（px，medium）：转录顶部留白与页头纱都加上它。 */
export const TAB_ROW = 40;
/** 贴屏幕边缘表面的同心圆角（`index.css` 的 `.dc-*`）：纸面是 --sheet-r（macOS 26 壳里与窗口外框同心），托盘是 xl 圆角。 */
export const DC_SHEET_RIGHT =
	"dc-tr dc-br [--dc-r:var(--sheet-r)] [--dc-gap:0.5rem]";
export const DC_DOCK_BOTTOM =
	"dc-bl dc-br [--dc-r:var(--r-xl)] [--dc-gap:0.75rem]";

/** 面板左缘拖拽条：拖动改宽度（面板贴右缘，宽度 = 视口右缘 − 指针），方向键微调。 */
export function PanelResizer({
	width,
	min,
	onWidth,
}: {
	width: number;
	min: number;
	/** `persist` 为假是拖动途中 */
	onWidth: (width: number, persist: boolean) => void;
}) {
	const { t } = useTranslation();
	const onPointerDown = (e: PointerEvent<HTMLDivElement>) => {
		e.preventDefault();
		const el = e.currentTarget;
		el.setPointerCapture(e.pointerId);
		// 拖动期间关掉面板列的宽度过渡，按 rAF 合并宽度更新，松手后再落盘 localStorage
		const column = el.parentElement;
		column?.classList.add("is-resizing");
		let raf = 0;
		let pendingWidth: number | null = null;
		const move = (ev: globalThis.PointerEvent) => {
			pendingWidth = window.innerWidth - ev.clientX;
			if (raf) return;
			raf = requestAnimationFrame(() => {
				raf = 0;
				if (pendingWidth !== null) onWidth(pendingWidth, false);
			});
		};
		const up = () => {
			if (raf) {
				cancelAnimationFrame(raf);
				raf = 0;
			}
			if (pendingWidth !== null) onWidth(pendingWidth, true);
			column?.classList.remove("is-resizing");
			el.removeEventListener("pointermove", move);
			el.removeEventListener("pointerup", up);
			el.removeEventListener("pointercancel", up);
		};
		el.addEventListener("pointermove", move);
		el.addEventListener("pointerup", up);
		el.addEventListener("pointercancel", up);
	};
	const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
		const step = e.shiftKey ? 64 : 16;
		if (e.key === "ArrowLeft") onWidth(width + step, true);
		else if (e.key === "ArrowRight") onWidth(width - step, true);
		else return;
		e.preventDefault();
	};
	return (
		// biome-ignore lint/a11y/useSemanticElements: 可聚焦的分隔条（WAI-ARIA window splitter），<hr> 不能交互
		<div
			role="separator"
			aria-orientation="vertical"
			aria-label={t("rightPanel.resize")}
			aria-valuenow={width}
			aria-valuemin={min}
			tabIndex={0}
			className="absolute inset-y-0 -left-2 z-10 w-2 cursor-col-resize touch-none rounded-full hover:bg-accent/30 focus-visible:bg-accent/40"
			onPointerDown={onPointerDown}
			onKeyDown={onKeyDown}
		/>
	);
}

// 列宽拖动和进出场只更新面板列，不逐帧重渲染 ThreadScreen、输入坞及所有附属卡片。
const PanelColumn = memo(function PanelColumn({
	threadId,
	open,
	full,
	ref,
}: {
	threadId: string;
	open: boolean;
	full: boolean;
	ref: RefObject<HTMLDivElement | null>;
}) {
	const { mounted, shown } = usePresence(open, PANEL_ANIM_MS);
	const width = useUi((s) => (mounted ? s.panelWidth : 0));
	const close = useCallback(() => {
		uiStore.getState().closeBeside();
		uiStore.getState().setPanel(false);
	}, []);
	if (!mounted) return null;
	return (
		<div
			ref={ref}
			inert={!open}
			data-panel={shown ? "shown" : "collapsed"}
			className={`relative h-full min-w-0 transition-[width,margin-left] duration-[260ms] ease-out [&.is-resizing]:transition-none ${
				!shown
					? "ml-0 w-0 shrink-0"
					: full
						? "ml-2 flex-1"
						: "ml-2 w-[var(--pw-eff)] shrink-0"
			}`}
			style={{ "--pw": `${width}px`, "--pw-eff": PANEL_W } as CSSProperties}
		>
			{shown && !full && (
				<PanelResizer
					width={width}
					min={PANEL_MIN_WIDTH}
					onWidth={uiStore.getState().setPanelWidth}
				/>
			)}
			<div
				className={`h-full transition-opacity duration-[260ms] ease-out ${full ? "w-full" : "w-[var(--pw-eff)]"} ${shown ? "opacity-100" : "opacity-0"}`}
			>
				<Sheet inset className={`h-full ${DC_SHEET_RIGHT}`}>
					<RightPanel threadId={threadId} onClose={close} />
				</Sheet>
			</div>
		</div>
	);
});

/** 页头的布局参数（`ThreadScreen` 交给调用方给的页头）。 */
export interface ScreenHeaderLayout {
	/** 非 expanded 宽度时在页头左侧显示侧边栏开关 */
	sidebarToggle: boolean;
	/** 渐进模糊纱的高度 */
	veil: number;
	/** 页面铺到状态栏下面时的顶部安全区（px）：页头往下推这么多、纱从屏幕顶部盖起；缺省 0（页头在流里，壳已让出安全区） */
	safeTop?: number;
}

/** 输入坞里各张卡的引用环境：本项目仓库的 PR / issue 短号要知道是哪个仓库才点得开（转录与队列各有自己的一份）。 */
function DockTokenEnv({
	threadId,
	children,
}: {
	threadId: string;
	children: ReactNode;
}): ReactNode {
	const env = useTokenEnv(
		useIndex((s) => s.threads[threadId]?.projectId),
		false,
	);
	return <TokenEnvContext value={env}>{children}</TokenEnvContext>;
}

export function ThreadPage(): ReactNode {
	const { threadId = "" } = useParams();
	const kind = useIndex((s) => s.threads[threadId]?.kind);
	// 助手对话（通知里的 `/t/<id>` 也走这里）：专职 Bot 的主线落到 `/assistant/b/<botId>`
	const assistantPath = useIndex((s) => {
		const th = s.threads[threadId];
		return th?.kind === "assistant" ? assistantThreadPath(th) : undefined;
	});
	// 工作线程的规范地址：Bot 线程经 `/t/<id>`（通知、收件箱、命令面板）打开时落到派出它的 Bot 下，反之亦然
	const workPath = useIndex((s) => {
		const th = s.threads[threadId];
		// `kind` 缺省即工作线程
		return th && th.kind !== "assistant" && th.kind !== "space"
			? workThreadPath(th)
			: undefined;
	});
	const { pathname } = useLocation();
	const gone = useThreadGone(threadId);
	if (gone) return <NotFoundPage kind="thread" />;
	if (assistantPath) return <ChatRedirect pathname={assistantPath} />;
	if (kind === "space") return <SpaceChatRedirect threadId={threadId} />;
	if (workPath && pathname.replace(/\/$/, "") !== workPath)
		return <ChatRedirect pathname={workPath} />;
	return <ThreadScreen threadId={threadId} variant="thread" />;
}

/** 这里只规范化路径；事项等查询参数、锚点和通知导航的状态仍属于同一次打开。 */
function ChatRedirect({
	pathname,
	fallbackSearch = "",
}: {
	pathname: string;
	fallbackSearch?: string;
}): ReactNode {
	const { search, hash, state } = useLocation();
	const intentKey = useIntentKey();
	return (
		<Navigate
			to={{ pathname, search: search || fallbackSearch, hash }}
			state={intentKey ? state : undefined}
			replace
		/>
	);
}

/**
 * Space 聊天经 `/t/<id>` 打开：跳到所属 Space 页；找不到所属 Space 时照常显示线程。系统通知只带线程地址（同一线程只留最新
 * 一条），由 `latest` 翻到最近一条提问通知里的卡。
 */
function SpaceChatRedirect({ threadId }: { threadId: string }): ReactNode {
	const spaceOf = useIndex((s) => s.threads[threadId]?.spaceId);
	const spaces = useSpaces();
	const id =
		spaceOf ?? spaces.data?.spaces?.find((s) => s.threadId === threadId)?.id;
	if (id)
		return (
			<ChatRedirect
				pathname={`/space/${id}`}
				fallbackSearch="?question=latest"
			/>
		);
	// Space 列表还在路上：先不渲染（不订阅一个马上要离开的线程）
	if (spaces.isPending) return null;
	return <ThreadScreen threadId={threadId} variant="thread" />;
}

/** 线程页最近一次「进入」的线程与当前挂着的线程页数：区分真正切换线程与布局跨断点引起的重新挂载。 */
let shownThread: string | null = null;
let shownIntent: string | undefined;
let shownCount = 0;

/** 看着已归档的线程接着发消息，服务端会把它移出归档：说一声它回到了侧栏。 */
function UnarchivedToast({ threadId }: { threadId: string }): null {
	const { t } = useTranslation();
	const thread = useThread(threadId, (s) => s.thread);
	const archived = thread ? Boolean(thread.archivedAt) : undefined;
	const title = parseTitleCard(thread?.title ?? "").text;
	const was = useRef(archived);
	useEffect(() => {
		if (was.current && archived === false)
			showToast({
				id: archiveToastId(threadId),
				text: t("archive.returned", { title: title || t("thread.untitled") }),
			});
		was.current = archived;
	}, [archived, threadId, title, t]);
	return null;
}

/** 命令面板与快捷键共用页头和输入坞的操作入口。按线程挂载，切线程时归档确认也随之卸载。 */
const ThreadCommands = memo(function ThreadCommands({
	threadId,
}: {
	threadId: string;
}) {
	const { t } = useTranslation();
	const thread = useThread(threadId, (s) => s.thread);
	const busy = useThread(threadId, isThreadBusy);
	const autoContinuing = useAutoContinuing(threadId);
	const canReturn = useCanReturn(threadId);
	// 省略叶子时沿用末条；空串表示明确的空分支，不可分叉。
	const hasLeaf = useThread(threadId, (s) =>
		Boolean(s.leafEntryId ?? s.thread?.leafEntryId ?? s.entries.length),
	);
	const { archive, dialog } = useArchiveThread();
	const failed = (e: unknown) =>
		showToast({ text: describeError(e, t), tone: "err" });
	// 已保存工作区能发消息触发恢复，但换模型、中止和分叉都需要实际的 orb。
	useRegisterActions(
		thread && (thread.kind ?? "work") === "work" && !dialog
			? {
					switchModel: thread.orbId
						? () => {
								uiStore.getState().open({ kind: "model" });
							}
						: undefined,
					abortRun: canReturn
						? () => void returnWaiting(threadId)
						: thread.orbId && (busy || autoContinuing)
							? () => void stopRun(threadId, { type: "abort" })
							: undefined,
					fork:
						thread.orbId && hasLeaf
							? () => uiStore.getState().open({ kind: "fork" })
							: undefined,
					share: () => uiStore.getState().open({ kind: "share" }),
					export: () => uiStore.getState().open({ kind: "export" }),
					archive: thread.archivedAt
						? undefined
						: () => void archive(thread).catch(failed),
				}
			: {},
	);
	return dialog;
});

// 同级标签的订阅只在当前页头里挂一份；orb / artifact 更新时不牵动整张转录纸面。
const AgentViews = memo(function AgentViews({
	threadId,
	compact,
}: {
	threadId: string;
	compact: boolean;
}) {
	const { tabs } = useThreadTabs(threadId, true);
	return compact ? (
		<ThreadViewMenu threadId={threadId} tabs={tabs} shown="agent" round />
	) : (
		<ThreadTabStrip
			threadId={threadId}
			tabs={tabs}
			shown="agent"
			onSelect={(id) => uiStore.getState().setThreadTab(id)}
		/>
	);
});

/** 线程、协调对话共用的对话页。从头补发时只收最近 {@link TAIL_ENTRIES} 条，更早的在转录顶部逐页加载。 */
export function ThreadScreen({
	threadId,
	variant,
	space,
	header,
	edgeRight = true,
	subheader,
	disabled = false,
	dockNotice,
	mainline = false,
	deferSubscribe = false,
	hidden = false,
	beside = variant === "thread",
	headerVeil: headerVeilOverride,
}: {
	threadId: string;
	/** `coordinator`：协调对话（Space 聊天、助手对话）——没有右面板与面板开关，页头由 `header` 给，输入区为协调档 */
	variant: "thread" | "coordinator";
	/** Space 协调对话所属的 Space（输入区的 `#` 引用、项目级密钥与 `/new` 用它的项目） */
	space?: Schemas["Space"];
	header?: (layout: ScreenHeaderLayout) => ReactNode;
	/** 纸面是不是屏幕最右侧的表面（Space 页右侧还有一列时为 false） */
	edgeRight?: boolean;
	/** 页头下方一行（40px，同级标签条的位置），如 Space 页窄屏的「聊天 | 线程」标签 */
	subheader?: ReactNode;
	/** 输入区不可用（协调宿主不可用时只读浏览） */
	disabled?: boolean;
	/** 输入坞托盘里、输入区之上的一节提示 */
	dockNotice?: ReactNode;
	/** 主线对话（M19）：转录用主线模式（自动来料与沉默的回合折叠、「在新对话中继续」） */
	mainline?: boolean;
	/** 外层布局还定不下来（如主线身份要等索引，定下后会重新挂载本组件）：先不订阅，免得首窗补发两遍 */
	deferSubscribe?: boolean;
	/** 外层（Space / 助手窄屏切到相邻标签）把当前线程页切到了 inert 隐藏面 */
	hidden?: boolean;
	/** 点对话里的线程在旁边打开（`uiStore.beside`）：由有右侧栏的页面画那一层，协调对话由外层页面给 */
	beside?: boolean;
	/** 页头纱的高度（px），给了就取代缺省值（主线的头像页头更高） */
	headerVeil?: number;
}): ReactNode {
	const coordinator = variant === "coordinator";
	const intentKey = useIntentKey();
	const chatKey = useChatKey();
	const { t } = useTranslation();
	const bp = useBreakpoint();
	const safeTop = useSafeTop();
	const segments = useViewportSegments();
	const dual = segments !== null && !coordinator;
	// 手机横过来看放大的桌面时，视口宽到够排三栏：仍按同级标签排，不然桌面换地方要重连
	const deskHeld =
		useUi(
			(s) =>
				s.panelMax && s.threadTab === "desktop" && s.panelTab === "desktop",
		) && isPhone();
	const expanded = bp === "expanded" && !dual && !deskHeld;
	// 窄屏只关心是否切走，面板内部换标签由 RightPanel 自己处理。
	const peer = !expanded && !dual && !coordinator;
	const besideId = useBeside(threadId);
	const onThreadLink = useBesideClick(threadId, beside);
	const onAgent = useUi((s) => !peer || s.threadTab === "agent");
	/** 窄屏上面板或旁边打开的线程盖住了对话 */
	const covered = peer && (!onAgent || besideId !== null);
	// 手机、平板上面板盖住对话：按返回先回到对话，再按才离开线程
	useBackGuard(
		covered && !hidden,
		() => {
			const ui = uiStore.getState();
			if (besideId !== null) return ui.closeBeside();
			// 桌面放大着：先收回
			if (ui.panelMax && ui.panelTab === "desktop") return ui.togglePanelMax();
			const back = () => uiStore.getState().setThreadTab("agent");
			// 面板里有没保存的内容（artifact 编辑）：回到对话会卸掉它，先问
			if (!hasRegisteredUnsaved()) back();
			else void confirmDiscard(t).then((ok) => ok && back());
		},
		threadId,
	);
	// 临时预览文件时右栏即使收着也先展开，收起预览后回到原样
	const showPanelColumn = useUi(
		(s) =>
			expanded &&
			!coordinator &&
			(s.panelOpen ||
				s.filePreview?.threadId === threadId ||
				s.beside?.host === threadId),
	);
	const panelTab = useUi((s) =>
		dual || (showPanelColumn && (s.panelOpen || s.filePreview))
			? s.panelTab
			: null,
	);
	const panelMax = useUi((s) => showPanelColumn && s.panelMax);
	const dialog = useUi((s) => s.dialog);
	const closeDialog = useCallback(() => {
		if (dialog) uiStore.getState().closeOnly(dialog);
	}, [dialog]);
	// 主线「查看过程」：原始转录代替消息气泡；离开或换线程时回到聊天
	const process = useUi((s) => mainline && s.processFor === threadId);
	useEffect(
		() => () => {
			if (uiStore.getState().processFor === threadId)
				uiStore.getState().setProcess(null);
		},
		[threadId],
	);
	// 转录是 memo 的：回调保持稳定
	const showProcess = useCallback(
		() => uiStore.getState().setProcess(threadId),
		[threadId],
	);
	const conn = useConnection((s) => s.status);
	const failedToStart = useThread(threadId, (s) => startFailed(s.thread));
	const entries = useThread(threadId, (s) => s.entries);
	const leaf = useThread(threadId, (s) => s.leafEntryId);
	const liveMessage = useThread(threadId, (s) => s.liveMessage);
	const landing = useThread(threadId, (s) => s.landing);
	const rowKeys = useThread(threadId, (s) => s.rowKeys);
	const liveTools = useThread(threadId, (s) => s.liveTools);
	const liveToolOrder = useThread(threadId, (s) => s.liveToolOrder);
	const notices = useThread(threadId, (s) => s.notices);
	const asideRows = useThread(threadId, (s) => s.asideRows);
	// 正文里提到的后台任务 / 子 agent 渲染成带状态的芯片（transcript/fleet.tsx）
	const fleet = useThreadFleet(threadId);
	// 视图的阻塞请求（M33）不进输入坞，由转录里对应的视图作答
	const pendingUi = useThread(threadId, dockPendingUi);
	const plan = useThread(threadId, (s) => s.planProposal);
	const snapshotReceived = useThread(threadId, (s) => s.snapshotReceived);
	// 快照已到、补发的条目还没到：转录为空时同样显示加载中，不先画一个空线程
	const awaitingReplay = useThread(threadId, (s) => s.awaitingReplay);
	const running = useThread(threadId, (s) => s.running);
	const windowStart = useThread(threadId, (s) => s.windowStart);
	const startTrail = useThread(threadId, (s) => s.startTrail);
	const hasEarlier = windowStart > 0;
	const loadEarlier = useCallback(
		() => loadEarlierEntries(threadId),
		[threadId],
	);
	// 活动分支大半落在尾窗之前（回退到很早的位置后重订阅）：向前补页直到够看；失败时留给「加载更早」
	const leafBefore = useThread(threadId, leafBeforeWindow);
	const [filling, setFilling] = useState(false);
	useEffect(() => {
		if (!leafBefore) return;
		let alive = true;
		setFilling(true);
		loadEarlierUntilLeaf(threadId)
			.catch(() => {})
			.finally(() => {
				if (alive) setFilling(false);
			});
		return () => {
			alive = false;
			setFilling(false);
		};
	}, [threadId, leafBefore]);
	// 没有 orb 的线程只读；工作区已保存（M39）的除外：发消息即触发恢复，消息恢复后下发
	const orbGone = useThread(
		threadId,
		(s) => s.snapshotReceived && !s.thread?.orbId && !s.thread?.workspace,
	);
	const kind = useIndex((s) => s.threads[threadId]?.kind);
	const loadedKind = useThread(threadId, (s) => s.thread?.kind);
	// Space 的聊天也可能以普通线程页打开（所属 Space 找不到时），所以不只看 `space`
	const spaceReply =
		space !== undefined || kind === "space" || loadedKind === "space";
	const composerDisabled = disabled || (orbGone && !coordinator);
	// 协调对话里只有走助手文件库的（全局助手、Space）能收附件，与 Composer 的 canAttach 同一判断
	const canAttach =
		(!coordinator || kind === "assistant" || kind === "space") &&
		!composerDisabled;

	useEffect(() => {
		if (!threadId || deferSubscribe) return;
		// 先挂终端跟踪再订阅：快照到达时 terminalHub 已就位
		const detach = terminalHub.attach(threadId);
		const unsub = realtime.subscribe(threadId, { tail: TAIL_ENTRIES });
		return () => {
			detach();
			unsub();
		};
	}, [threadId, deferSubscribe]);
	// 被外层标签切走时（手机上停在 Space 的「线程」）不算正在看：放开焦点、留着订阅，期间的回复照常通知
	useEffect(() => {
		if (!threadId || deferSubscribe || hidden) return;
		realtime.focus(threadId);
		return () => realtime.focus(null);
	}, [threadId, deferSubscribe, hidden]);

	// 切换线程（或从别处进入线程）时关闭上一线程的对话框，窄屏回到对话标签。布局跨断点（如手机 ↔ 平板）时外壳换了
	// 一套结构，线程页会在同一次提交里卸载再挂载：同一线程不算进入，打开的对话框与当前标签保持不变
	useEffect(() => {
		shownCount++;
		const ui = uiStore.getState();
		if (shownThread !== threadId) {
			ui.close();
			closeSideAsk();
			// 同时关掉旁边打开的线程
			ui.setThreadTab("agent");
			const tab = ui.takeEnterPanel(threadId);
			if (tab) ui.openPanel(tab);
			shownThread = threadId;
		}
		return () => {
			shownCount--;
			// 卸载与重新挂载的 effect 在同一轮里先后执行；之后仍没有线程页挂着才算离开
			queueMicrotask(() => {
				if (shownCount === 0) {
					shownThread = null;
					shownIntent = undefined;
					closeSideAsk();
				}
			});
		};
	}, [threadId]);

	// 排在上面那段之后：它把窄屏切回对话，这里再切到桌面
	useDeskEntry(threadId, !coordinator && !hidden);
	const rewind = useRewindMode({
		threadId,
		entries,
		leafEntryId: leaf,
		active: dialog?.kind === "rewind",
		startAt: dialog?.kind === "rewind" ? dialog.startAt : undefined,
		hasEarlier,
		onLoadEarlier: loadEarlier,
		onClose: closeDialog,
	});
	// 通知可以指向已挂载的同一线程。只消费一次，不因用户后来重开面板或跨断点重挂而再切回。
	useLayoutEffect(() => {
		if (!chatKey || shownIntent === chatKey) return;
		shownIntent = chatKey;
		// 打开的就是其中一条消息时，定位还要继续
		if (intentKey) cancelPendingReveal();
		const ui = uiStore.getState();
		ui.closeBeside();
		if (!coordinator) {
			ui.setThreadTab("agent");
			if (ui.panelOpen && ui.panelMax) ui.togglePanelMax();
			if (ui.takeEnterReview(threadId)) ui.openPanel("check");
		}
		if (ui.dialog?.kind === "rewind") rewind.cancel();
	}, [threadId, chatKey, intentKey, coordinator, rewind.cancel]);
	const leafEntryId = rewind.active ? rewind.previewLeafId : leaf;
	// 历史段只随条目、叶子、行键、提示与轨迹初值变化；流式批次只换在途消息 / 运行中工具，只重算叠加层
	const history = useMemo(
		() =>
			buildTranscriptHistory({
				entries,
				leafEntryId,
				rowKeys,
				notices,
				startTrail,
				asideRows,
				windowStart,
			}),
		[
			entries,
			leafEntryId,
			rowKeys,
			notices,
			startTrail,
			asideRows,
			windowStart,
		],
	);
	const model = useMemo(
		() =>
			buildTranscript(
				{
					entries,
					leafEntryId,
					liveMessage,
					landing,
					rowKeys,
					liveTools,
					liveToolOrder,
					notices,
				},
				history,
			),
		[
			history,
			entries,
			leafEntryId,
			liveMessage,
			landing,
			rowKeys,
			liveTools,
			liveToolOrder,
			notices,
		],
	);
	const reviewed = useThread(
		threadId,
		(s) => (s.thread?.review?.state ?? "idle") !== "idle",
	);
	const checks = useThreadChecks(threadId, reviewed && !coordinator);
	const transcriptItems = useMemo(() => {
		const keys = rewind.visibleRowKeys;
		if (!keys)
			return reviewed
				? withChecks(model.items, checks, windowStart > 0)
				: model.items;
		return model.items.filter((it) => keys.has(it.key));
	}, [model.items, rewind.visibleRowKeys, reviewed, checks, windowStart]);
	// 转录是 memo 的：footer 每次新建元素会让它跟着页面的每次重渲染重算
	const transcriptFooter = useMemo(
		() => <WorkingFooter threadId={threadId} brief={!mainline} />,
		[threadId, mainline],
	);
	// HTML 视图帧（M33）：按 toolCallId 缓存，离开线程时统一关帧
	const viewFrames = useMemo(
		() =>
			new ViewFrameCache((toolCallId) =>
				openThreadViewFrame(threadId, toolCallId),
			),
		[threadId],
	);
	useEffect(() => () => viewFrames.closeAll(), [viewFrames]);
	const view: TranscriptViewHost = useMemo(
		() => ({
			answers: model.viewAnswers,
			submit: (toolCallId, answer, text) =>
				submitViewAnswer(threadId, toolCallId, answer, text),
			openFrame: (toolCallId, fresh) => viewFrames.get(toolCallId, fresh),
			compose: (text) => insertIntoComposer(threadId, text),
		}),
		[model.viewAnswers, threadId, viewFrames],
	);
	const navigate = useNavigate();
	const turnMenu = useTurnReviewMenu(threadId, !coordinator);
	useRefreshSnapshots(threadId);
	// 不把易变的 liveTools / subagents 放进 TranscriptContext：ToolCard 各自按 toolCallId 原子订阅，避免单条工具更新穿透全屏转录行
	const ctx: TranscriptContextValue = useMemo(
		() => ({
			threadId,
			toolResults: model.toolResults,
			toolEmbeds: model.toolEmbeds,
			interruptedTools: model.interruptedTools,
			sessionFiles: model.sessionFiles,
			openSubagent: (id) => uiStore.getState().open({ kind: "subagent", id }),
			forkFrom: (entryId) => uiStore.getState().open({ kind: "fork", entryId }),
			rewindTo: (entryId) => rewindWithToast(threadId, entryId),
			openRewind: (entryId) =>
				uiStore.getState().open({ kind: "rewind", startAt: entryId }),
			labelEntry: (entryId) =>
				uiStore.getState().open({ kind: "label", entryId }),
			// 协调对话没有右面板：artifact 在整页查看器里打开
			openArtifact: (id) =>
				coordinator
					? navigate(`/artifacts/${id}`)
					: uiStore.getState().openArtifact(threadId, id),
			spaceReply,
			view,
		}),
		[
			threadId,
			model.toolResults,
			model.toolEmbeds,
			model.interruptedTools,
			model.sessionFiles,
			coordinator,
			spaceReply,
			view,
			navigate,
		],
	);

	// 手机不常驻标签条（视图菜单在页头右上角）；medium 仍是页头下方一行标签条
	const tabRow = peer && bp !== "compact";
	// 手机线程页头是悬浮的三件式（侧栏钮 / 标题胶囊 / 视图钮，比宽页头高）；协调对话的页头由调用方给，仍是 48px
	const compactHeader = bp === "compact" && !dual && !header;
	const headerVeil =
		headerVeilOverride ?? (compactHeader ? COMPACT_HEADER_VEIL : HEADER_VEIL);
	const topInset = tabRow || subheader ? headerVeil + TAB_ROW : headerVeil;
	const panelFull =
		showPanelColumn &&
		panelMax &&
		panelTab !== null &&
		panelTab !== "info" &&
		besideId === null;
	// 并排看桌面时不放预览卡；同级面板盖住输入坞时只暂停连接，卡片仍占位，转录底部留白不变。
	const desktopShown = panelTab === "desktop";
	// 临时预览的文件也盖在桌面上面
	const previewing = useUi((s) => s.filePreview?.threadId === threadId);
	const deskBeside =
		desktopShown && !panelFull && besideId === null && !previewing;
	/** 转录被面板标签、最大化面板或外层相邻标签挡住（保持挂载、仍参与布局，见下面纸面的注释）。 */
	const away = hidden || panelFull || covered;
	const nativePage = useNativePage();
	const returning = useReturnMotion(covered, peer, threadId);
	// 同级面板自己让出顶部安全区，切换时不改 main 的高度和虚拟列表的 paddingStart。
	// 协调对话被外层标签切走时仍把安全区交回外壳；expanded 和双段也由外壳处理。
	const bleed = !expanded && !dual && !hidden;
	const bleedTop = bleed ? safeTop : 0;
	const rootElRef = useRef<HTMLDivElement | null>(null);
	const paneRef = useRef<HTMLDivElement>(null);
	const panelRef = useRef<HTMLDivElement>(null);
	useRailFocus(showPanelColumn, paneRef, panelRef);
	useLayoutEffect(() => {
		const main = rootElRef.current?.closest("main");
		if (!main) return;
		if (!bleed) return;
		main.dataset.safeBleed = "";
		return () => {
			delete main.dataset.safeBleed;
		};
	}, [bleed]);
	const firstUi = pendingUi[0];
	// 回退在途（switch_leaf 未应答）时到来的待答请求：多是重答已答 Ask 的表单，挂到回退条旁边作答
	const reanswer = rewind.active && rewind.busy ? firstUi : undefined;
	// 在对话中查找：开着时不再登记动作，再按一次 Ctrl/⌘+F 就是浏览器自己的查找
	const finding = useUi((s) => s.findFor === threadId) && !coordinator;
	const [findHits, setFindHits] = useState<readonly number[] | null>(null);
	const closeFind = useCallback(() => uiStore.getState().setFind(null), []);
	useRegisterActions({
		findInThread:
			coordinator || finding || away || rewind.active || dialog
				? undefined
				: () => uiStore.getState().setFind(threadId),
	});
	const listing = useUi((s) => s.questionsFor === threadId);
	const setQuestions = useCallback(
		(open: boolean) => uiStore.getState().setQuestions(open ? threadId : null),
		[threadId],
	);
	useEffect(() => () => setQuestions(false), [setQuestions]);
	// 回退有自己的一套键盘与选择，不看对话时也没有地方跳
	const questionsOpen = listing && !rewind.active && !away;
	useEffect(() => {
		if (listing && !questionsOpen) setQuestions(false);
	}, [listing, questionsOpen, setQuestions]);
	// 进入回退（另有一套键盘与行选择）、离开线程时收起
	useEffect(() => {
		if (rewind.active) closeFind();
	}, [rewind.active, closeFind]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: threadId 变化即离开了上一个线程
	useEffect(() => closeFind, [threadId, closeFind]);

	// 输入坞高度 → 转录底部留白，最后一条消息不被玻璃托盘遮住；手机上往上翻历史时收成一条胶囊
	const collapsible = bp === "compact" && !dual;
	const queued = useQueueCount(threadId);
	const resizing = usePendingResizeCount(threadId);
	const asked =
		useOwnerQuestions().some((q) => q.threadId === threadId) && coordinator;
	const bodyRef = useRef<HTMLDivElement>(null);
	const latestRef = useRef<(() => void) | null>(null);
	const [atBottom, setAtBottom] = useState(true);
	/** 有要主人决定的卡片 */
	const deciding =
		pendingUi.length > 0 || Boolean(plan) || resizing > 0 || asked;
	const {
		dockRef,
		trayRef,
		dockH,
		statusOn,
		measure,
		foldedH,
		line,
		folded,
		unfold,
		onReadDirection,
	} = useLineDock({
		resetKey: threadId,
		collapsible,
		deciding,
		hold: rewind.active,
	});
	/** 手机往上翻：输入框之上的各节都收着（电脑上只收等着回答的卡片） */
	const asideFolded = folded && collapsible;
	const status = useStatusView(threadId, {
		watching: atBottom && !away && !rewind.active,
		cardsFolded: folded && deciding,
		desktopFolded: asideFolded && !coordinator && !desktopShown && !away,
	});
	// 主线平时没有状态行，只在卡片收起时用它写在等什么、点了放回来
	const statusShown =
		(!mainline || (folded && deciding)) && !rewind.active && status.shown;
	// biome-ignore lint/correctness/useExhaustiveDependencies: 状态行出现、撤走时量一次
	useLayoutEffect(measure, [statusShown, measure]);
	// omp 带回草稿（会话树跳转、set_editor_text）时展开，免得字填进了看不见的输入框
	const editorText = useThread(threadId, (s) => s.editorText);
	useEffect(() => {
		if (editorText) unfold(true);
	}, [editorText, unfold]);
	// 引用回复带进输入区时同样展开：引用条与光标都在托盘里
	const quote = useComposerDraft(threadId, (d) => d.quote);
	useEffect(() => {
		if (quote) unfold(true);
	}, [quote, unfold]);
	// 模型选择器开在展开的输入框里（主线的在页头）
	const pickingModel = useUi((s) => s.dialog?.kind === "model") && !mainline;
	useEffect(() => {
		if (pickingModel && collapsible) unfold(true);
	}, [pickingModel, collapsible, unfold]);
	// 首条消息过渡（DockTray）：挂载即告诉过渡新状态已就绪；变形期间托盘挂 view-transition-name，
	// 结束后在有键盘鼠标的设备上把焦点交给输入框（触屏不抢焦点，免得软键盘收起又弹出）
	const morph = useDockMorph();
	const arrival = useRef(false);
	useLayoutEffect(() => {
		if (takeArrival()) arrival.current = true;
		dockArrived();
	}, []);
	useEffect(() => {
		if (!arrival.current || morph !== "idle") return;
		arrival.current = false;
		if (!window.matchMedia?.("(pointer: fine)").matches) return;
		const el = dockRef.current?.querySelector("textarea");
		if (!el || document.activeElement === el) return;
		el.focus({ preventScroll: true });
		el.setSelectionRange(el.value.length, el.value.length);
	}, [morph, dockRef]);

	// 退出原位 Rewind 后，在精细指针设备上把焦点还给输入区（方便直接编辑回退回来的草稿或继续输入）
	const wasRewinding = useRef(false);
	useEffect(() => {
		const prev = wasRewinding.current;
		wasRewinding.current = rewind.active;
		if (prev && !rewind.active) {
			if (!window.matchMedia?.("(pointer: fine)").matches) return;
			requestAnimationFrame(() =>
				dockRef.current
					?.querySelector("textarea")
					?.focus({ preventScroll: true }),
			);
		}
	}, [rewind.active, dockRef]);

	// 全局双击 Esc（焦点在转录区 / 页面空白处，且空闲、输入区草稿为空、无对话框或弹层）：
	// 同样进入原位 Rewind，框选最后一个可 rewind 对象（输入框聚焦时的双击 Esc 由 Composer 自己处理）
	const globalEscAt = useRef<number | null>(null);
	useEffect(() => {
		const onKeyDown = (e: globalThis.KeyboardEvent) => {
			if (e.isComposing || e.key !== "Escape") {
				globalEscAt.current = null;
				return;
			}
			if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) {
				globalEscAt.current = null;
				return;
			}
			const target = e.target;
			if (
				target instanceof HTMLElement &&
				(target.tagName === "TEXTAREA" ||
					target.tagName === "INPUT" ||
					target.tagName === "SELECT" ||
					target.isContentEditable)
			) {
				globalEscAt.current = null;
				return;
			}
			if (
				away ||
				composerDisabled ||
				running ||
				dialog !== null ||
				plan ||
				firstUi ||
				document.querySelector("[data-floating]")
			) {
				globalEscAt.current = null;
				return;
			}
			if (getComposerDraft(threadId).text.trim() !== "") {
				globalEscAt.current = null;
				return;
			}
			const now = Date.now();
			if (
				globalEscAt.current !== null &&
				now - globalEscAt.current <= DOUBLE_ESC_MS
			) {
				e.preventDefault();
				e.stopPropagation();
				globalEscAt.current = null;
				uiStore.getState().open({ kind: "rewind" });
				return;
			}
			globalEscAt.current = now;
		};
		window.addEventListener("keydown", onKeyDown);
		return () => window.removeEventListener("keydown", onKeyDown);
	}, [threadId, away, composerDisabled, running, dialog, plan, firstUi]);

	// 线程页里 AI 动作（旁路提问）归这个线程；协调对话里服务端只放行 Space 的，全局助手没有。
	// 转录、文件等子区域各自认领选区；落在别处的选区只给最基本的上下文
	const ctxRef = useContextTarget<HTMLDivElement>({
		askThreadId: coordinator && !spaceReply ? null : threadId,
		selection: (sel, req) => ({
			threadId: req.askThreadId,
			text: sel.text,
			before: "",
			after: "",
			source: { kind: "other" },
			anchor: anchorOf(sel, req.x, req.y),
		}),
	});
	const fileDrop = useFileDrop({
		enabled: canAttach && !rewind.active,
		onFiles: (files) => {
			unfold();
			enqueueComposerFiles(threadId, files);
		},
	});

	const setRootRef = useCallback(
		(el: HTMLDivElement | null) => {
			rootElRef.current = el;
			ctxRef(el);
		},
		[ctxRef],
	);

	return (
		<div
			ref={setRootRef}
			// 只有并排列的 PANEL_W 用 100cqw。窄屏不让整页的样式解析延迟到布局阶段。
			className={`relative flex h-full min-w-0 flex-1 ${expanded && !coordinator ? "@container" : ""}`}
		>
			{/*
			 * 对话纸面不做圆角裁剪（overflow-visible）：Chromium 里圆角 overflow 裁剪的后代 backdrop-filter 上的 mask-image
			 * 会被忽略，页头渐进模糊就成了整条硬切的色带。圆角裁剪只给转录（下面的 morph-late 层），页头纱与输入坞渐隐各自收角。
			 * 外层只管布局：最大化面板或窄屏切到面板标签时「切走」（保持挂载），双段视口里固定为左段宽。
			 * 切走不用 display:none：那会让 react-virtual 把在屏行测成 0、总高缩水，恢复显示时滚动偏移被钳住、
			 * 再被测高补偿推走（M7 A9：阅读位置漂移几百到上千像素）。同级标签切走只透明且 inert，仍在正常流里，
			 * 面板覆盖其上；只有最大化和外层相邻标签需要让出位置。行高与滚动偏移原样保留，贴底照常跟随。
			 */}
			<div
				ref={paneRef}
				data-testid="transcript-pane"
				data-pane={dual ? "primary" : undefined}
				inert={away}
				className={`flex h-full min-w-0 ${dual ? "" : "flex-1"} ${hidden || panelFull ? "absolute inset-0" : "relative"} ${away ? "pointer-events-none opacity-0" : returning}`}
				style={dual ? { width: segments.left, flex: "none" } : undefined}
				{...fileDrop.bind}
			>
				<Sheet
					inset={expanded}
					// expanded 下面板列没开时转录是最右侧纸面，右上 / 右下角离屏幕边 8px（壳的 p-2）
					className={`relative flex h-full min-w-0 flex-1 flex-col overflow-visible ${expanded && !showPanelColumn && edgeRight ? DC_SHEET_RIGHT : ""}`}
				>
					<FileDropOverlay active={fileDrop.dragging} />
					<TranscriptContext.Provider value={ctx}>
						<FleetContext.Provider value={fleet}>
							{/* morph-late：首条消息过渡时，气泡与「正在启动 agent…」在托盘走完约六成时淡入 */}
							<div
								onClickCapture={onThreadLink}
								className={`morph-late flex min-h-0 flex-1 flex-col overflow-hidden ${expanded ? "rounded-[calc(var(--sheet-r)-1px)]" : ""} ${expanded && !showPanelColumn && edgeRight ? "dc-tr dc-br [--dc-r:calc(var(--sheet-r)_-_1px)] [--dc-gap:calc(0.5rem_+_1px)]" : ""}`}
							>
								{(!snapshotReceived || awaitingReplay) &&
								entries.length === 0 ? (
									<div className="flex flex-1 items-center justify-center text-muted">
										<Spinner size={18} />
									</div>
								) : (
									<ToolsExpandContext.Provider value={rewind.toolsExpand}>
										{/* 整轮折叠行上的本轮改动芯片（T02）：在右栏 Changes 标签里回看，协调对话没有右栏，开在弹层 */}
										<TurnFoldSlotContext.Provider
											value={
												coordinator ? runChangesDialogSlot : runChangesSlot
											}
										>
											{/* 回合「⋯」菜单里的完整对比（T02）：没有工具改动、不出芯片的回合也能打开 */}
											<TurnMenuContext.Provider value={turnMenu}>
												{/* 回答末尾的本轮改动卡；协调对话没有工作区，不放 */}
												<TurnTailContext.Provider
													value={coordinator ? null : TurnChangesCard}
												>
													<Transcript
														// 每个线程一份虚拟列表：行键（e<seq>、live-<n>）只在线程内唯一，切到已缓存的线程时
														// 不能沿用上一线程的测高缓存、入场记录与贴底状态；聊天与「查看过程」切换即重挂、回到底部
														key={`${threadId}:${process ? "process" : "chat"}`}
														intentKey={intentKey}
														findHits={findHits}
														questionsOpen={questionsOpen}
														onQuestions={setQuestions}
														topCovered={conn !== "open" || process}
														items={transcriptItems}
														footer={
															rewind.active ? undefined : transcriptFooter
														}
														insetTop={
															topInset +
															bleedTop +
															(rewind.active ? 32 : finding ? FIND_BAR_H : 0)
														}
														insetBottom={dockH + 16}
														dockLine={statusOn}
														onReadDirection={onReadDirection}
														onAtBottom={setAtBottom}
														latestRef={latestRef}
														trayTop={
															folded && foldedH > 0 ? foldedH : undefined
														}
														mainline={mainline && !process && !rewind.active}
														onHiddenReveal={mainline ? showProcess : undefined}
														rewind={rewind.transcript}
														windowStart={windowStart}
														onLoadEarlier={loadEarlier}
														fillingEarlier={filling}
													/>
												</TurnTailContext.Provider>
											</TurnMenuContext.Provider>
										</TurnFoldSlotContext.Provider>
									</ToolsExpandContext.Provider>
								)}
							</div>
						</FleetContext.Provider>
					</TranscriptContext.Provider>
					<div
						className="absolute inset-x-0 top-0 z-30"
						data-safe-bleed={bleed ? "" : undefined}
					>
						{header ? (
							header({
								sidebarToggle: !expanded,
								veil: topInset,
								safeTop: bleedTop,
							})
						) : compactHeader ? (
							// 标题栏按线程重建：改到一半的标题、打开的定时等不带到另一个线程
							// 切到面板标签后 iOS 原生页头由面板那份登记，这份让出
							<NativeHeaderContext.Provider value={!(nativePage && away)}>
								<CompactThreadHeader
									key={threadId}
									threadId={threadId}
									veil={topInset}
									safeTop={bleedTop}
									visible={!away}
									viewMenu={
										peer &&
										!covered && <AgentViews threadId={threadId} compact />
									}
								/>
							</NativeHeaderContext.Provider>
						) : (
							<ThreadHeader
								key={threadId}
								threadId={threadId}
								sidebarToggle={!expanded}
								veil={topInset}
								safeTop={bleedTop}
								infoBeside={panelTab === "info" && besideId === null}
							/>
						)}
						{subheader && (
							<div className="veil-host relative flex h-10 items-center px-2 sm:px-3">
								{subheader}
							</div>
						)}
						{/* 同级标签条只在看转录时挂载：切到面板标签后由面板自己的标签条接手（改动的后台检查只跑一份）；
						    手机的视图菜单同理 */}
						{tabRow && !covered && (
							<div className="veil-host relative flex h-10 items-center px-2 sm:px-3">
								<AgentViews threadId={threadId} compact={false} />
							</div>
						)}
					</div>
					{conn !== "open" && (
						<div
							className="pointer-events-none absolute inset-x-0 z-20 flex justify-center px-3"
							style={{ top: topInset + bleedTop - 8 }}
						>
							<div className="glass flex items-center gap-2 rounded-full px-3 py-1 text-muted text-xs">
								<Spinner size={11} />
								{t(`connection.${conn}`)}
							</div>
						</div>
					)}
					<RewindTopPill ctrl={rewind} top={topInset + bleedTop - 4} />
					{finding && !rewind.active && (
						<FindBar
							key={threadId}
							threadId={threadId}
							paneRef={paneRef}
							onHits={setFindHits}
							top={topInset + bleedTop - 8}
							onClose={closeFind}
						/>
					)}
					{process && !rewind.active && (
						<div
							className="pointer-events-none absolute inset-x-0 z-20 flex justify-center px-3"
							style={{ top: topInset + bleedTop - 4 }}
						>
							<button
								type="button"
								data-testid="process-pill"
								className="glass pointer-events-auto inline-flex h-8 items-center gap-1.5 rounded-full px-3 text-fg text-xs"
								onClick={() => uiStore.getState().setProcess(null)}
							>
								<Icon name="chevronLeft" size={12} aria-hidden />
								{t("mainline.process.back")}
							</button>
						</div>
					)}
					<div
						ref={dockRef}
						// 输入坞整体独立悬浮：外层透明、不遮罩、不晕染，只有托盘本身是玻璃；
						// 底部间距取安全区与「软键盘 + 12px」的大者，避免手势条安全区再叠加 12px 留白显得底部过空
						className="pointer-events-none absolute inset-x-0 bottom-0 z-20 px-3 pb-[max(var(--safe-bottom),calc(var(--kb-inset)+0.75rem))] sm:px-5"
					>
						<div className="relative mx-auto w-full max-w-[var(--conv-max-w)]">
							{/*
							 * 一整块玻璃托盘：各节透明无边框，节间只有发丝线；不裁剪，命令菜单要伸出去。
							 * compact 下托盘离屏幕左右 12px（px-3）、底部按安全区或键盘留白，底部两角跟屏幕圆角同心；
							 * 输入框平时一行、点进去展开；往上翻历史时各节收成一行（data-dock="folded"），见 useLineDock
							 */}
							<div
								ref={trayRef}
								data-testid="dock-tray"
								onClickCapture={onThreadLink}
								data-dock={
									collapsible ? (folded ? "folded" : "open") : undefined
								}
								data-cards={folded && !collapsible ? "folded" : undefined}
								className={`glass glass-dock pointer-events-auto mx-auto rounded-xl ${collapsible ? DC_DOCK_BOTTOM : ""} ${morph === "dock" ? "dock-morphing" : ""}`}
							>
								{rewind.active && <RewindDockBar ctrl={rewind} />}
								{reanswer && (
									// 回退确认已答 Ask 时 Core 先推重答表单、作答后才应答 switch_leaf：正文此时隐藏且 inert，
									// 表单放在回退条下面；`data-rewind-ui` 让回退的全局键盘把表单里的按键交给表单
									<div
										data-rewind-ui=""
										className="border-[var(--glass-line)] border-t"
									>
										<DockTokenEnv threadId={threadId}>
											<UiRequestCard
												key={reanswer.id}
												threadId={threadId}
												req={reanswer}
												queued={pendingUi.length - 1}
											/>
										</DockTokenEnv>
									</div>
								)}
								{folded && collapsible && !rewind.active && !statusShown && (
									<FoldedLead
										threadId={threadId}
										bodyRef={bodyRef}
										onUnfold={() => unfold()}
									/>
								)}
								<div
									ref={bodyRef}
									inert={rewind.active}
									className={
										rewind.active
											? "hidden"
											: "dock-body divide-y divide-[var(--glass-line)]"
									}
								>
									{plan && (
										<div data-dock-decision="">
											<PlanProposalDialog
												key={`plan:${threadId}`}
												threadId={threadId}
												proposal={plan}
											/>
										</div>
									)}
									{firstUi && !reanswer && (
										<div data-dock-decision="">
											<DockTokenEnv threadId={threadId}>
												<DeskBesideContext.Provider value={deskBeside}>
													<RequestQueue
														key={`ui:${threadId}`}
														threadId={threadId}
														reqs={pendingUi}
													/>
												</DeskBesideContext.Provider>
											</DockTokenEnv>
										</div>
									)}
									{coordinator && (
										// 作废的提问还有写过的字可取回，没有待答的也要画
										<div data-dock-decision="" className="empty:hidden">
											<DockTokenEnv threadId={threadId}>
												<OwnerQuestions threadId={threadId} />
											</DockTokenEnv>
										</div>
									)}
									{!coordinator && (
										<div data-dock-decision="" className="empty:hidden">
											<OrbResizeCard
												threadId={threadId}
												held={firstUi !== undefined || Boolean(plan)}
											/>
										</div>
									)}
									{!coordinator && (
										<BrowserRelayApprovalBanner
											key={`relay-apr:${threadId}`}
											threadId={threadId}
										/>
									)}
									{!firstUi && <ReviewBroke threadId={threadId} />}
									<DockAside
										key={`aside:${threadId}`}
										crowded={deciding || (collapsible && !line)}
										queued={queued}
										notices={
											<>
												<LostAnswers threadId={threadId} />
												{/* 协调对话没有自己的环境可管，但启动失败时同样要给出原因与「重试」 */}
												{(!coordinator || failedToStart) && (
													<EnvBanner
														key={`env:${threadId}`}
														threadId={threadId}
													/>
												)}
												{dockNotice}
												{!coordinator && (
													<>
														<RunnerOfflineNotice threadId={threadId} />
														<KeptCodeBanner
															key={`kept-code:${threadId}`}
															threadId={threadId}
														/>
														<ConfigCopiesBanner
															key={`cfg:${threadId}`}
															threadId={threadId}
														/>
														<RewindNotice
															key={`rewound:${threadId}`}
															threadId={threadId}
														/>
													</>
												)}
											</>
										}
										// 排队消息的 id 只在线程内唯一，编辑到一半的正文不能带到另一个线程
										queue={
											<QueueBar key={`queue:${threadId}`} threadId={threadId} />
										}
									>
										{!coordinator && !desktopShown && (
											<DesktopLiveCard
												key={`live:${threadId}`}
												threadId={threadId}
												paused={asideFolded || away}
											/>
										)}
										<ReviewLines
											threadId={threadId}
											bodyRef={bodyRef}
											phone={collapsible}
											folded={folded}
											off={coordinator}
											working={statusShown && status.status !== null}
										>
											{(lead) =>
												statusShown && (
													<StatusLine
														key={`status:${threadId}`}
														threadId={threadId}
														view={status}
														bodyRef={bodyRef}
														folded={asideFolded}
														lead={lead}
														onLatest={() => latestRef.current?.()}
														onUnfold={() => unfold()}
													/>
												)
											}
										</ReviewLines>
										<AboveEditorWidgets threadId={threadId} />
									</DockAside>
									<Composer
										key={`composer:${threadId}`}
										threadId={threadId}
										disabled={composerDisabled}
										coordinator={coordinator}
										space={space}
										dropHandledByParent
										mainline={mainline}
										onSent={() => latestRef.current?.()}
										line={line}
										folded={folded}
										status={mainline ? undefined : statusShown}
										onOpen={() => unfold(true)}
									/>
									<BelowEditorWidgets threadId={threadId} />
								</div>
								{/* 选中 max / persistent 时沿托盘放一次光（叠在最上层，不接点击） */}
								<ThinkingAura key={`aura:${threadId}`} threadId={threadId} />
							</div>
						</div>
					</div>
				</Sheet>
			</div>
			{covered && (
				<Sheet
					inset={false}
					// iOS 悬浮页头自己让出顶部安全区
					className={`absolute inset-0 min-w-0 ${nativePage && besideId === null ? "" : "pt-safe"}`}
				>
					<RightPanel threadId={threadId} peer />
				</Sheet>
			)}
			{dual && (
				// 双段视口右段：隔着铰链常驻，不能关闭、不能最大化、不能拖宽
				<div
					data-pane="secondary"
					className="h-full min-w-0"
					style={{ marginLeft: segments.gap, flex: 1 }}
				>
					<Sheet inset={false} className="h-full">
						<RightPanel threadId={threadId} />
					</Sheet>
				</div>
			)}
			{expanded && !coordinator && (
				<PanelColumn
					threadId={threadId}
					ref={panelRef}
					open={showPanelColumn}
					full={panelFull}
				/>
			)}
			{!coordinator && !hidden && (
				<ThreadFileCommands key={`files:${threadId}`} threadId={threadId} />
			)}
			{!coordinator &&
				!away &&
				snapshotReceived &&
				!composerDisabled &&
				!dialog && <ThreadCommands key={threadId} threadId={threadId} />}
			{!hidden && (
				<UnarchivedToast key={`back:${threadId}`} threadId={threadId} />
			)}
			<ThreadDialogs threadId={threadId} />
			<RunReviewDialog threadId={threadId} panel={!coordinator} />
			<SideAskHost threadId={threadId} />
		</div>
	);
}
