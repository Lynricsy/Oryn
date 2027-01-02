/**
 * 虚拟滚动转录（@tanstack/react-virtual，动态测量高度）。
 * 贴底跟随：用户停在底部时随新内容自动滚动；上翻后停止跟随并显示「回到底部」。
 * 页头与输入坞以玻璃盖在转录上方：`insetTop` / `insetBottom` 走 virtualizer 的
 * `paddingStart` / `paddingEnd`（不给滚动容器加 CSS padding，否则会破坏贴底判断），
 * 同时写成滚动容器的 scroll-padding，让键盘聚焦与 scrollIntoView 落在两块覆盖层之间。
 * 左缘只有一条锚线：agent 头像（回合起点内容上方单独一行）与其余一切左对齐的块共用；用户气泡靠右。
 */
import { useQuery } from "@tanstack/react-query";
import {
	elementScroll,
	measureElement,
	useVirtualizer,
	type VirtualItem,
	type Virtualizer,
} from "@tanstack/react-virtual";
import {
	memo,
	type ReactNode,
	type RefObject,
	useCallback,
	useContext,
	useEffect,
	useImperativeHandle,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { api, type Schemas, unwrap } from "../../api/client";
import { useMainSpeech } from "../../api/main-messages-queries";
import { asyncFrameOf } from "../../lib/async-jobs";
import {
	resolveAskThread,
	useContextTarget,
} from "../../lib/context-menu/registry";
import { anchorOf } from "../../lib/context-menu/selection";
import {
	ircMessageKey,
	ircNoticeMessage,
	isGuidedGoalKickoff,
	parseIrcCustomMessage,
} from "../../lib/custom-messages";
import { motionAllowed } from "../../lib/motion";
import {
	doneReading,
	keepsReading,
	type ReadingPlace,
	readingPlace,
} from "../../lib/reload-place";
import { RowRevealedContext } from "../../lib/reveal-open";
import {
	type ModelSourceRecord,
	type RoleFace,
	resolveTurnRole,
	type SourceTrail,
	trailOf,
} from "../../lib/turn-role";
import { shipText } from "../../lib/turn-ship";
import {
	ROOM_DONE_EVENT,
	ROOM_EVENT,
	type RoomEvent,
} from "../../lib/use-expand";
import { parseViewReceipt } from "../../lib/view/answer";
import { useBreakpoint, useCoarsePointer } from "../../lib/viewport";
import { patchComposerDraft } from "../../state/composer-drafts";
import type { JsonRecord } from "../../state/message-builder";
import { getThreadStore, useIndex, useThread } from "../../state/stores";
import { activeBranch, type TranscriptItem } from "../../state/transcript";
import { toolFacts } from "../../tool-render/facts";
import { askAnswered } from "../../tool-render/util";
import { Markdown } from "../markdown/Markdown";
import type { RewindTranscriptState } from "../thread/RewindMode";
import { setComposerText } from "../thread/rewind";
import { Badge } from "../ui/data";
import { IdentityAvatar } from "../ui/IdentityAvatar";
import { Icon, type IconName } from "../ui/icons";
import { ModelLogo } from "../ui/ModelLogo";
import { Spinner } from "../ui/primitives";
import { CornerLevel } from "../ui/ThinkingDial";
import { AdvisorFollowUp } from "./AdvisorFollowUp";
import { AsideCard } from "./AsideCard";
import {
	ActiveToolCallsContext,
	activeToolCallIds,
	NO_ACTIVE_TOOL_CALLS,
	peekActiveToolCalls,
	trackActiveToolCalls,
} from "./active-tools";
import {
	BotBubble,
	CardMessage,
	FailedRow,
	TimeRow,
	TypingBubble,
} from "./BubbleMessage";
import {
	type BubbleRow,
	bubbleGaps,
	bubbleRowOf,
	bubbleRows,
	bubbleRuns,
	tailStreaming,
} from "./bubble-rows";
import { CompactionCard } from "./CompactionLine";
import { IrcMessageCard } from "./CustomMessages";
import {
	AwaitingReplyContext,
	BubbleModeContext,
	type TurnIdentities,
	useTranscriptContext,
} from "./context";
import { ArrivalLog, EnterArmedContext, INTRO_MS } from "./entrance";
import { FoldGapLine, FoldSegmentLine, FoldShutLine } from "./FoldSegmentLine";
import {
	type FoldSegment,
	LIVE_SEGMENTS,
	type SegmentLine,
	SHORT_STEPS,
	segmentLines,
} from "./fold-segments";
import { NO_FACES, speakerName, useThreadIdentities } from "./identities";
import { LiveCard, LiveLatestContext } from "./LiveCard";
import {
	assistantEdges,
	BranchSummaryCard,
	type FlowKind,
	flowGap,
	GAP_FLOW,
	GAP_PROC,
	MemoMessageView,
	summarizeTurn,
	ToolCard,
	type TurnUsage,
	TypingDots,
	toolResultLike,
	UserBubble,
} from "./MessageView";
import { isAutoMessage, type MainlineTools } from "./mainline";
import { isMediaWork } from "./media-work";
import { describeModeChange } from "./mode-change";
import { type KnownModel, modelLabel } from "./model-label";
import { MD_SIZE, NoticeLine } from "./NoticeLine";
import {
	removePendingPrompts,
	usePendingPrompts,
	waitingPendingPrompts,
} from "./pending-prompt";
import { QuestionList } from "./QuestionList";
import { QuoteBar, QuoteChip, useQuoteSelection } from "./quote-selection";
import { type ModelRetry, type RetryView, retryErrors } from "./retry-errors";
import { cancelPendingReveal, findRevealHit, registerRevealer } from "./reveal";
import { transcriptSelection } from "./selection-context";
import { TouchRail } from "./TouchRail";
import { TurnFoldLine } from "./TurnFoldLine";
import { type RailHandle, scrollbarWidth, TurnRail } from "./TurnRail";
import { TokenEnvContext, useTokenEnv } from "./token-env";
import {
	customOf,
	type FoldCall,
	foldTurns,
	isAgentRow,
	isTurnBreak,
	type LatestTurn,
	latestTurnOf,
	liveTailKey,
	type TurnFold,
} from "./turn-fold";
import {
	aheadTurn,
	isQuestion,
	type OutlineTurn,
	RAIL_LEAD,
	RAIL_MIN_SCREENS,
	RAIL_MIN_TURNS,
	type RailTurn,
	railTurns,
	withOutline,
} from "./turn-rail";
import {
	HoldRowContext,
	type TurnTail,
	TurnTailContext,
	turnTails,
} from "./turn-tail";
import { UserText } from "./UserText";

/** 滚轮 / 键盘 / 触摸之后多久内的滚动算作用户在翻动（含平滑滚动的余程）。 */
const INTENT_MS = 600;
/** 往上翻的按键（Shift+空格另判）。 */
const UP_KEYS: Record<string, true> = {
	ArrowUp: true,
	PageUp: true,
	Home: true,
};
/** 往下翻的按键（不带 Shift 的空格另判）。 */
const DOWN_KEYS: Record<string, true> = {
	ArrowDown: true,
	PageDown: true,
	End: true,
};
/** 用户朝同一方向连续翻过多少像素才报告阅读方向（`onReadDirection`），过滤手指的细小抖动。 */
const READ_TRAVEL = 24;
/** 同一批到达的几行逐行入场的间隔（ms）。 */
const ENTER_STAGGER_MS = 90;
/** 顶部「加载更早的消息」按钮占的高度（px）。 */
const EARLIER_H = 44;
/** 视口上下各多挂几行（虚拟列表 overscan），滚动时边缘不露白。 */
const OVERSCAN = 6;
/** 输入坞撤走一行（手机上的状态行）的高度，留一点余量 */
const DOCK_LINE = 48;
const ESTIMATED_ROW_HEIGHT = 96;
/** 定位条目后描边的时长与寻找工具卡的最多帧数。 */
const REVEAL_MS = 2400;
const REVEAL_TRIES = 30;
/** 跟随新内容的平滑滚动：指数逼近的时间常数（ms），约 3τ 追平；流式增长读起来是连续的滑动而不是逐行跳。 */
const FOLLOW_TAU = 90;
/** 隔得比这短的滚轮是同一次滑动 */
const WHEEL_GAP_MS = 500;
/** 主人刚往上翻，跟随先让这么多帧 */
const YIELD_FRAMES = 10;
/** 「回到底部」从很远处出发时先跳到离底 (1 + JUMP_LEAD) 屏处，再滑完最后一段。 */
const JUMP_LEAD = 0.6;
/** 跳到某一问：近处滑过去的时长；「回到刚才」留多久 */
const JUMP_MS = 220;
/** 按住一行时离哪里算：`question` 离页头底边，`view` 离视口顶边 */
type RowEdge = "question" | "view";
const NO_TURNS: readonly RailTurn[] = [];
/** 离开各线程时看到哪一条（只在本次打开期间记着） */
const leftAt = new Map<string, number>();
const SEEN_SETTLE_MS = 600;
const BACK_MS = 10_000;
/** 越过滚动上限后，多久没有滚动事件才算回弹已停、可以把位置拉回上限（ms）。 */
const OVERSCROLL_IDLE_MS = 150;
/** 定位描边：警示色细线，不改变布局（outline 不占位）。 */
const REVEAL_RING = [
	"outline-2",
	"outline-offset-4",
	"outline-warn",
	"rounded-md",
];

const META_ICON: Record<string, IconName> = {
	mode_change: "list",
	title_change: "edit",
	ttsr_injection: "bolt",
};

function MetaLine({
	entry,
	prevMode,
	detail,
}: {
	entry: JsonRecord;
	prevMode?: JsonRecord;
	/** 可展开看的正文（注入规则行：注入给模型的规则原文） */
	detail?: string;
}) {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	let text = "";
	switch (entry.type) {
		case "mode_change": {
			const d = describeModeChange(entry, prevMode);
			text = t(d.key, d.params ?? {});
			break;
		}
		case "ttsr_injection":
			text = t("transcript.meta.ttsr", {
				rules: Array.isArray(entry.injectedRules)
					? entry.injectedRules.join(", ")
					: "",
			});
			break;
		case "title_change":
			text = t("transcript.meta.title", { title: String(entry.title ?? "") });
			break;
		case "reset_boundary":
			text = t("transcript.contextCleared");
			break;
		default:
			text = t("transcript.unknownEntry", { type: String(entry.type ?? "") });
	}
	const icon = META_ICON[String(entry.type)] ?? "info";
	const head = (
		<>
			<span
				aria-hidden
				className="inline-grid h-[18px] w-[18px] shrink-0 place-items-center rounded bg-inset text-muted"
			>
				<Icon name={icon} size={11} />
			</span>
			<span className="min-w-0 truncate">{text}</span>
		</>
	);
	if (!detail)
		return (
			<div className="flex min-w-0 items-center gap-2 py-0.5 text-2xs text-faint">
				{head}
			</div>
		);
	return (
		<div className="min-w-0 py-0.5">
			<button
				type="button"
				className="group/fold flex w-full min-w-0 items-center gap-2 text-left text-2xs text-faint hover:text-muted"
				onClick={() => setOpen((v) => !v)}
				aria-expanded={open}
			>
				{head}
				<FoldChevron open={open} />
			</button>
			{open && (
				<div
					className={`mt-1.5 border-border border-l-2 pl-3 text-muted ${MD_SIZE}`}
				>
					<Markdown text={detail} />
				</div>
			)}
		</div>
	);
}

/** 缓存 custom_message 包装对象，避免每次渲染构造新字面量击穿 MemoMessageView。 */
const customMessageCache = new WeakMap<object, JsonRecord>();
function customMessageOf(entry: object): JsonRecord {
	let cached = customMessageCache.get(entry);
	if (!cached) {
		cached = { ...(entry as JsonRecord), role: "custom" };
		customMessageCache.set(entry, cached);
	}
	return cached;
}

type FirstUnsent = "start_mode_refused" | "start_returned" | null;
/** 首条消息没有发出的 notice（按 notices 数组引用缓存，避免每次流式 delta 线性扫描）。 */
const firstUnsentCache = new WeakMap<readonly unknown[], FirstUnsent>();
function firstUnsent(notices: readonly { detail?: unknown }[]): FirstUnsent {
	const cached = firstUnsentCache.get(notices);
	if (cached !== undefined) return cached;
	let res: FirstUnsent = null;
	for (const { detail } of notices) {
		const code =
			typeof detail === "object" && detail !== null && "code" in detail
				? detail.code
				: undefined;
		if (code === "start_mode_refused" || code === "start_returned") res = code;
	}
	firstUnsentCache.set(notices, res);
	return res;
}

/** 主线发言口径还没到时的显示行。 */
const NO_ROWS: readonly BubbleRow[] = [];

/** 不折叠（主线气泡、Rewind 预览）。 */
const NO_FOLDS: readonly TurnFold[] = [];

/** 主线气泡自己有失败行；Rewind 里每条失败都是可以选中的目标：都不合并。 */
const NO_RETRIES: RetryView = {
	lines: new Map(),
	merged: new Set(),
	recovered: new Set(),
};

/** 没有宿主要用回合末尾，或这里不放（主线气泡、Rewind 预览、只读页）。 */
const NO_TAILS: ReadonlyMap<number, TurnTail> = new Map();

const MERGED_ERROR: JsonRecord = { role: "assistant", content: [] };

const EMPTY_LIVE_TOOLS: Record<
	string,
	import("../../state/thread-reducer").LiveTool
> = {};

function ItemView({
	item,
	turn,
	turnStart,
	latest,
	retry,
	tail,
}: {
	item: BubbleRow;
	turn?: TurnUsage;
	/** 这一行是某一轮的末尾（见 `turn-tail.ts`）。 */
	tail?: TurnTail;
	turnStart: boolean;
	/** 线程里最新的已结束回合（只给它的脚注行）。 */
	latest?: LatestTurn;
	/** 挂在这一行的连续失败（见 `retry-errors.ts`）。 */
	retry?: ModelRetry;
}): ReactNode {
	const { t } = useTranslation();
	switch (item.kind) {
		case "say":
			return <BotBubble row={item} />;
		case "card":
			return <CardMessage row={item} />;
		case "time":
			return <TimeRow at={item.at} />;
		case "failed":
			return <FailedRow row={item} />;
		case "live":
			return <LiveCard row={item} />;
		case "session_divider":
			return (
				<div className="flex items-center gap-3 py-2">
					<div className="h-px flex-1 bg-border" />
					<Badge icon="chats">{t("transcript.newSession")}</Badge>
					<div className="h-px flex-1 bg-border" />
				</div>
			);
		case "message":
			return (
				<MemoMessageView
					message={item.message}
					entryId={item.entryId}
					live={item.live}
					endedBlocks={item.endedBlocks}
					thinkingClock={item.thinkingClock}
					turn={turn}
					turnStart={turnStart}
					reaction={item.reaction}
					reacts={item.reacts}
					latest={latest}
					retry={retry}
					tail={tail}
				/>
			);
		case "tool":
			return <ToolCard toolCallId={item.toolCallId} name={item.toolName} />;
		case "compaction":
			return <CompactionCard entry={item.entry} />;
		case "branch_summary":
			return <BranchSummaryCard entry={item.entry} />;
		case "custom_message":
			return (
				<MemoMessageView
					message={customMessageOf(item.entry)}
					entryId={item.entryId}
					live={false}
				/>
			);
		case "meta":
			return (
				<MetaLine
					entry={item.entry}
					prevMode={item.prevMode}
					detail={item.detail}
				/>
			);
		case "aside":
			return <AsideCard id={item.asideId} />;
		case "notice": {
			// omp 的 IRC 实时提示带着整条记录：解析出收发双方与正文，与落盘的 IRC 消息同一张卡片
			const irc =
				item.notice.kind === "irc_message"
					? ircNoticeMessage(item.notice.detail)
					: null;
			const parsed = irc && parseIrcCustomMessage(irc);
			return parsed ? (
				<IrcMessageCard parsed={parsed} id={ircMessageKey(irc) ?? undefined} />
			) : (
				<NoticeLine notice={item.notice} />
			);
		}
	}
}

function FoldChevron({ open }: { open: boolean }): ReactNode {
	return (
		<Icon
			name="chevronRight"
			size={12}
			className={`shrink-0 text-ghost transition-transform duration-150 group-hover/fold:text-faint ${open ? "rotate-90" : ""}`}
		/>
	);
}

function isUserRow(item: BubbleRow): boolean {
	return item.kind === "message" && item.message.role === "user";
}

/**
 * 能认领「发送中」气泡的行：user 消息，以及主人发起的自定义消息（`attribution: "user"`）——
 * `/skill:<name>` 在 Core 里写成 `custom_message{customType:"skill-prompt", attribution:"user"}`（在途时是 role=custom 的消息），
 * 不产生 user 行；不算它的话，从首页用技能开线程时气泡永远停在「发送中」。
 */
function claimsPendingPrompt(item: BubbleRow): boolean {
	if (item.kind === "custom_message") return item.entry.attribution === "user";
	if (item.kind !== "message") return false;
	return (
		item.message.role === "user" ||
		(item.message.role === "custom" && item.message.attribution === "user")
	);
}

/** 虚拟列表与入场记录的行键：接替在途消息的条目沿用在途时的行键，原地交接、不按估高重挂载。 */
function rowKeyOf(row: BubbleRow): string {
	return ("rowKey" in row && row.rowKey) || row.key;
}

/** 主人亲手发的 user 消息：右侧气泡、让出头像列；自动消息（`isAutoMessage`）铺满正文列，不放用户头像。 */
function isOwnerRow(item: BubbleRow): boolean {
	if (item.kind !== "message" || item.message.role !== "user") return false;
	// 历史条目的 message 对象引用不变，流式输出时不逐条重新拆正文
	let owner = ownerMessages.get(item.message);
	if (owner === undefined) {
		owner = !isAutoMessage(item);
		ownerMessages.set(item.message, owner);
	}
	return owner;
}
const ownerMessages = new WeakMap<object, boolean>();

/** 模型 / 思考级别切换行：回合头的模型胶囊与思考角标、输入坞已经显示了它们，不单独成行（主线折叠展开时同样）。 */
function isSwitchRow(item: BubbleRow): boolean {
	return (
		item.kind === "meta" &&
		(item.entry.type === "model_change" ||
			item.entry.type === "thinking_level_change")
	);
}

/** 回合的模型（第一条带模型字段的助手消息），用于头像行的身份文字。 */
export interface TurnModel {
	model: string;
	provider: string;
	/** 该回合开始时生效的思考级别（此前最近一条 thinking_level_change）；前面没有这类条目时省略 */
	thinking?: string;
}

/**
 * 已结束回合的用量汇总，以回合最后一条助手消息对象为键。历史条目的 message 对象在流式增量之间引用不变
 * （buildTranscript 只重建 item 外壳），命中缓存即复用同一个 TurnUsage，历史行的 memo 不被打破；
 * 回合内消息列表有任何一项换了对象（重新拉取、尾回合刚结束）才重算。
 */
const turnUsageCache = new WeakMap<JsonRecord, TurnUsage>();

function cachedTurnUsage(messages: readonly JsonRecord[]): TurnUsage {
	const tail = messages[messages.length - 1] as JsonRecord;
	const hit = turnUsageCache.get(tail);
	if (
		hit &&
		hit.messages.length === messages.length &&
		hit.messages.every((m, i) => m === messages[i])
	)
		return hit;
	const usage = summarizeTurn(messages);
	turnUsageCache.set(tail, usage);
	return usage;
}

export interface TurnLayout {
	starts: Set<number>;
	userStarts: Set<number>;
	footers: Map<number, TurnUsage>;
	models: Map<number, TurnModel>;
	trails: Map<number, SourceTrail>;
	openStart: number | undefined;
	/** 行里出现过 thinking_level_change：没出现过时各回合的级别就是会话当前级别 */
	thinkingSeen: boolean;
	/** 不渲染的行（模型 / 思考级别切换），照常参与上面的推导 */
	hidden: Set<number>;
}

/**
 * 按回合（以用户消息 / 会话分隔为界）切分：每个回合的第一条 agent 行在内容上方单独放一行头像
 * （`models` 给出该回合的模型，作为头像旁的身份文字；`trails` 是同一条消息挂的模型来源轨迹，回合头据此定 role）；
 * 回合最后一行是已结束的助手消息时，在它下面挂整回合的累计用量脚注（回合仍在进行时不挂）。
 * 连续的主人消息只有第一条放用户头像（`userStarts`）；自动消息不放，也不占掉其后主人消息的头像。
 * `openStart` 是最后一个助手回合的起点，且其后再没有用户消息 / 会话分隔（线程工作中时就是正在进行的回合）。
 * `hidden` 是模型 / 思考级别切换行：回合头的模型胶囊与思考角标、输入坞已经显示了它们，单独成行只是噪音；
 * 行照常参与上面的推导（各回合的思考级别取自其中的 thinking_level_change），只是不渲染。
 * 已结束回合的汇总走 `cachedTurnUsage`，引用保持不变。
 */
export function layoutTurns(items: readonly BubbleRow[]): TurnLayout {
	const starts = new Set<number>();
	const userStarts = new Set<number>();
	const footers = new Map<number, TurnUsage>();
	const models = new Map<number, TurnModel>();
	const trails = new Map<number, SourceTrail>();
	let messages: JsonRecord[] = [];
	let last = -1;
	let start = -1;
	let openStart: number | undefined;
	const close = () => {
		const tail = items[last];
		if (tail?.kind === "message" && !tail.live && messages.length > 0)
			footers.set(last, cachedTurnUsage(messages));
		messages = [];
		last = -1;
	};
	let level: string | undefined;
	let thinkingSeen = false;
	const hidden = new Set<number>();
	items.forEach((it, i) => {
		if (isSwitchRow(it)) hidden.add(i);
		if (it.kind === "meta" && it.entry.type === "thinking_level_change") {
			// thinkingLevel 是实际生效的具体级别；auto 模式下它缺省时退回 configured
			const v = it.entry.thinkingLevel ?? it.entry.configured;
			level = typeof v === "string" && v ? v : undefined;
			thinkingSeen = true;
		}
		if (isUserRow(it)) {
			const prev = items[i - 1];
			if (isOwnerRow(it) && (prev === undefined || !isOwnerRow(prev)))
				userStarts.add(i);
			close();
			openStart = undefined;
			return;
		}
		// 会话分隔以及用户触发的 /skill: 都是回合边界：其后的助手正文另起一个回合（带头像）
		if (isTurnBreak(it)) {
			close();
			openStart = undefined;
			return;
		}
		if (!isAgentRow(it)) return;
		if (last < 0) {
			starts.add(i);
			openStart = i;
			start = i;
		}
		last = i;
		if (it.kind !== "message") return;
		messages.push(it.message);
		const { model, provider } = it.message;
		if (!models.has(start) && typeof model === "string" && model) {
			const prov = typeof provider === "string" ? provider : "";
			models.set(start, {
				model,
				provider: prov,
				...(level ? { thinking: level } : {}),
			});
			if (it.trail) trails.set(start, it.trail);
		}
	});
	close();
	return {
		starts,
		userStarts,
		footers,
		models,
		trails,
		openStart,
		thinkingSeen,
		hidden,
	};
}

/** 回合边界（用户气泡、会话分隔、提示行等非 agent 行）上下的间距。 */
const GAP_TURN = 16;

/** 回合头像行与回合第一块内容之间的距离：头像是这一回合的题头，贴着内容用近档。 */
const AVATAR_GAP = GAP_PROC;

/** `insetBottom` 里输入坞上方的留白（ThreadPage 传 `dockH + 16`）；据此找到托盘顶边。 */
const DOCK_GAP = 16;

/** 行首 / 行尾的节奏类别；`turn` 是不属于 agent 过程流的行。 */
type Edge = FlowKind | "turn";

function rowEdges(item: BubbleRow, hasFooter: boolean): [Edge, Edge] {
	if (item.kind === "tool") return ["proc", "proc"];
	if (item.kind === "message" && item.message.role === "assistant")
		return assistantEdges(item.message, item.live, hasFooter);
	return ["turn", "turn"];
}

/** 段落行（或「中间还有 N 段」）和它所在的回合。 */
interface FoldLineAt {
	fold: TurnFold;
	line: SegmentLine<FoldCall>;
}

function toggled(set: ReadonlySet<string>, key: string): ReadonlySet<string> {
	const next = new Set(set);
	if (!next.delete(key)) next.add(key);
	return next;
}

/** 收起后没留下任何块的助手消息。 */
function emptied(row: BubbleRow | undefined): boolean {
	return (
		row?.kind === "message" &&
		row.message.role === "assistant" &&
		Array.isArray(row.message.content) &&
		row.message.content.length === 0
	);
}

/** 一段从什么时候开始：它第一条消息的时间。 */
function startOf(
	rows: readonly BubbleRow[],
	segment: FoldSegment<FoldCall>,
): number | undefined {
	for (const i of segment.rows) {
		const row = rows[i];
		const at = row?.kind === "message" ? row.message.timestamp : undefined;
		if (typeof at === "number") return at;
	}
	return undefined;
}

/** 段落行一行挨一行；前面是展开的内容时才隔开。回合首行的上边距是整个回合的，不动。 */
function lineGaps(
	gaps: number[],
	lines: ReadonlyMap<number, FoldLineAt>,
	hidden: ReadonlySet<number>,
	starts: ReadonlyMap<number, TurnFold>,
): number[] {
	for (const i of lines.keys()) {
		if (starts.has(i)) continue;
		let above = i - 1;
		while (above >= 0 && hidden.has(above) && !lines.has(above)) above--;
		gaps[i] = hidden.has(above) || starts.has(above) ? 0 : GAP_PROC;
	}
	return gaps;
}

/**
 * 每行的上边距：由上一行行尾与本行行首的类别决定（见 MessageView 的 `flowGap`），
 * 与消息内块之间的间距同一规则，虚拟行之间不再叠加各自的内边距。
 * 回合起点行以头像行开头，它的上一行必然是回合边界（用户气泡、分隔线、提示行）或列表开头，
 * 所以按 `GAP_TURN` / `GAP_FLOW` 取值，与行首块的类别无关。
 * `hidden` 里的行不渲染：上边距为 0，也不改变下一行看到的「上一行」。
 */
export function rowGaps(
	items: readonly BubbleRow[],
	footers: ReadonlyMap<number, TurnUsage>,
	hidden: ReadonlySet<number>,
): number[] {
	let prev: Edge | null = null;
	return items.map((it, i) => {
		if (hidden.has(i)) return 0;
		const [first, last] = rowEdges(it, footers.has(i));
		const gap =
			prev === null
				? GAP_FLOW
				: prev === "turn" || first === "turn"
					? GAP_TURN
					: flowGap(prev, first);
		prev = last;
		return gap;
	});
}

/** 末行仍是同一条流式助手消息时，正文变化只可能通过首块类别影响它的上边距。
 * 逐行核对历史引用，不用首尾抽样：中间可能有翻页、分支替换或折叠展开。 */
function sameLiveLayout(
	prev: readonly BubbleRow[],
	rows: readonly BubbleRow[],
) {
	if (prev.length !== rows.length) return false;
	const last = rows.length - 1;
	const a = prev[last];
	const b = rows[last];
	if (
		a?.kind !== "message" ||
		b?.kind !== "message" ||
		!a.live ||
		!b.live ||
		a.message.role !== "assistant" ||
		b.message.role !== "assistant" ||
		rowKeyOf(a) !== rowKeyOf(b) ||
		a.message.model !== b.message.model ||
		a.message.provider !== b.message.provider ||
		a.trail !== b.trail ||
		rowEdges(a, false)[0] !== rowEdges(b, false)[0]
	)
		return false;
	for (let i = 0; i < last; i++) if (prev[i] !== rows[i]) return false;
	return true;
}

interface RowLayout {
	turns: TurnLayout;
	gaps: number[];
	getItemKey: (i: number) => string;
}

/** 气泡模式没有回合头、用量脚注与隐藏行。 */
const EMPTY_TURNS: TurnLayout = {
	starts: new Set(),
	userStarts: new Set(),
	footers: new Map(),
	models: new Map(),
	trails: new Map(),
	openStart: undefined,
	thinkingSeen: false,
	hidden: new Set(),
};

function rowLayout(rows: readonly BubbleRow[], bubbles: boolean): RowLayout {
	const turns = bubbles ? EMPTY_TURNS : layoutTurns(rows);
	return {
		turns,
		gaps: bubbles
			? bubbleGaps(rows)
			: rowGaps(rows, turns.footers, turns.hidden),
		// 键函数换引用会让虚拟列表重新估算整列。仅在所有行键不变时复用。
		getItemKey: (i: number) => {
			const row = rows[i];
			return row ? rowKeyOf(row) : "__footer__";
		},
	};
}

/** 气泡行的间距只看各行的种类：行键与种类逐行不变（流式中只是正文在长）时沿用上次布局。 */
function sameBubbleLayout(
	prev: readonly BubbleRow[],
	rows: readonly BubbleRow[],
): boolean {
	if (prev.length !== rows.length) return false;
	for (let i = 0; i < rows.length; i++) {
		const a = prev[i] as BubbleRow;
		const b = rows[i] as BubbleRow;
		if (a !== b && (a.kind !== b.kind || rowKeyOf(a) !== rowKeyOf(b)))
			return false;
	}
	return true;
}

/** 每个虚拟列表只保留最近一次布局；渲染仍然读当前 rows。`bubbles`：主线的消息气泡模式。 */
export function createRowLayout(): (
	rows: readonly BubbleRow[],
	bubbles?: boolean,
) => RowLayout {
	let prev: readonly BubbleRow[] | undefined;
	let prevBubbles = false;
	let layout: RowLayout | undefined;
	return (rows: readonly BubbleRow[], bubbles = false) => {
		if (
			!prev ||
			!layout ||
			bubbles !== prevBubbles ||
			(prev !== rows &&
				!(bubbles ? sameBubbleLayout(prev, rows) : sameLiveLayout(prev, rows)))
		) {
			layout = rowLayout(rows, bubbles);
			prev = rows;
			prevBubbles = bubbles;
		}
		return layout;
	};
}

/** 已发出、尚未作为 user 条目出现的消息（客户端暂存，对应的 user 行到达即清除）。 */
function PendingPrompt({ text }: { text: string }) {
	const { t } = useTranslation();
	// 主线气泡模式不放头像，也不让出头像列
	const bubbles = useContext(BubbleModeContext);
	// 视图作答的回执（M33）：与转录里的回执一样显示（小标 + 去掉 JSON 围栏的正文）
	const receipt = parseViewReceipt(text);
	return (
		<div
			className={`tx-enter-user flex flex-col items-end gap-1 pb-3 ${bubbles ? "" : "pr-10"}`}
		>
			{receipt && <Badge icon="views">{t("view.receipt.badge")}</Badge>}
			<span className="sr-only">{t("transcript.you")}</span>
			<UserBubble avatar={!bubbles} dim>
				<UserText text={receipt?.display ?? shipText(text, t) ?? text} />
			</UserBubble>
			<span className="inline-flex items-center gap-1 text-2xs text-faint">
				<Icon name="clock" size={11} aria-hidden />
				{t("transcript.sending")}
			</span>
		</div>
	);
}

/** 只读且没给身份（旧分享页、其它只读视图）：一律默认品牌标，不读任何设置。 */
const DEFAULT_IDENTITIES: TurnIdentities = {
	faces: NO_FACES,
	fallbackKind: "default",
};

/**
 * 回合头的身份来源：上下文给了就用（分享页）；只读且没给 → 默认；否则读站内设置。只读时一个设置请求都不发。
 * - 助手对话（R4）：身份表为空，每个回合头都是全局助手（名字、头像留空时为「全局助手」与 sparkle）；
 * - 普通对话（R5）：设了头像的 role、没设头像的内置 role（默认字形），回落为默认 Agent 身份。
 */
function useTurnIdentities(): TurnIdentities {
	const { threadId, readOnly, identities } = useTranscriptContext();
	const mine = useThreadIdentities(threadId, !identities && !readOnly);
	return identities ?? (readOnly ? DEFAULT_IDENTITIES : mine);
}

/**
 * 回合头像行：身份头像 → 名字（有才显示）→ 模型品牌 logo（与输入坞模型胶囊同款）→ 该回合模型的短名（淡色，悬停给完整 id）；
 * 消息里没有模型信息时只放头像（与名字）。身份 = 会话来源记录判定出的 role（`face`），否则回落身份（见 `lib/turn-role.ts`）。
 */
function TurnHead({
	working,
	model,
	thinking,
	known,
	face,
	identities,
	source,
}: {
	working: boolean;
	model?: TurnModel;
	/** 该回合的思考级别；不知道时省略（不画角标） */
	thinking?: string;
	known?: KnownModel;
	face?: RoleFace;
	identities: TurnIdentities;
	/** 生效来源记录的 `source`；没有记录时不出现在 DOM 上。 */
	source?: ModelSourceRecord["source"];
}): ReactNode {
	const { t } = useTranslation();
	// 助手消息的 model 是原始模型 id（可能自带 `qwen/` 这类命名空间），provider 单独给出
	const label = model
		? modelLabel({ id: model.model, provider: model.provider }, known)
		: null;
	const kind = face ? "role" : identities.fallbackKind;
	const name = speakerName(face, identities, t);
	return (
		<div
			className="flex h-7 min-w-0 items-center gap-2"
			style={{ marginBottom: AVATAR_GAP }}
			data-turn-identity={kind}
			data-role={face?.role}
			data-turn-source={source}
		>
			<IdentityAvatar
				identity={face ?? identities.fallback?.avatar}
				of={face ? "role" : kind === "assistant" ? "assistant" : "agent"}
				size={28}
				working={working}
				glyph={face?.glyph}
			/>
			{name && (
				<span
					data-testid="turn-name"
					className="max-w-[40%] shrink-0 truncate font-medium text-fg text-sm"
				>
					{name}
				</span>
			)}
			{model && label && (
				// 模型放在胶囊里（同首页的模型胶囊），思考级别画成胶囊右下角的角标
				<span
					data-testid="turn-model"
					className="relative flex h-6 min-w-0 items-center gap-1.5 rounded-full border border-border bg-panel/70 px-2.5 font-medium text-muted text-xs"
					title={label.full}
				>
					<ModelLogo
						model={model.model}
						provider={model.provider || undefined}
						size={14}
						className="shrink-0"
					/>
					<span className="min-w-0 truncate">{label.short}</span>
					{thinking && <CornerLevel level={thinking} />}
				</span>
			)}
		</div>
	);
}

/**
 * 这一下归谁滚。经过的块（代码、表格、长输出）自己还能往那边滚，就归它；
 * 滚到头了才轮到对话 `talk`。对话不满一屏时翻不动，谁也不归
 */
function takesScroll(
	talk: HTMLElement,
	from: EventTarget | null,
	dir: "up" | "down",
): Element | null {
	for (
		let at = from instanceof Element ? from : null;
		at && at !== talk;
		at = at.parentElement
	) {
		const range = at.scrollHeight - at.clientHeight;
		if (range <= 1) continue;
		const { overflowY, overscrollBehaviorY } = getComputedStyle(at);
		if (overflowY !== "auto" && overflowY !== "scroll") continue;
		const room = dir === "up" ? at.scrollTop : range - at.scrollTop;
		if (room >= 1 || overscrollBehaviorY !== "auto") return at;
	}
	return talk.scrollHeight - talk.clientHeight > 1 ? talk : null;
}

/** 离行首多远。按排版位置算，不受展开收起动画的位移影响 */
function topIn(node: HTMLElement, row: Element): number {
	let top = 0;
	for (let at: Element | null = node; at !== row; ) {
		if (!(at instanceof HTMLElement)) break;
		top += at.offsetTop;
		at = at.offsetParent;
	}
	return top;
}

/** 从一行往里找正在看的第一块：整块都在 `edge` 下面的最先那块；没有就取压着 `edge` 的最里层 */
function firstBelow(row: HTMLElement, edge: number): HTMLElement {
	let at = row;
	for (;;) {
		let next: HTMLElement | undefined;
		for (const child of at.children) {
			if (!(child instanceof HTMLElement)) continue;
			const box = child.getBoundingClientRect();
			if (box.height === 0 || box.bottom <= edge) continue;
			// 头像、浮动按钮这类脱离排版的块不跟着内容走
			const { position } = getComputedStyle(child);
			if (position !== "static" && position !== "relative") continue;
			if (box.top >= edge) return child;
			next = child;
			break;
		}
		if (!next) return at;
		at = next;
	}
}

/**
 * memo：线程页因页头 / 面板 / 侧栏开合等与转录无关的状态重渲染时（每次 260ms 开合的第一帧），不必重算整段虚拟列表；
 * 条目变化时 `items` 换引用照常更新。调用方须让 `footer`、回调保持稳定（useMemo / useCallback）。
 */
export const Transcript = memo(function Transcript({
	items,
	intentKey,
	footer,
	insetTop = 0,
	insetBottom = 0,
	dockLine = false,
	startAtTop = false,
	onReadDirection,
	onAtBottom,
	latestRef,
	trayTop: trayTopOverride,
	windowStart = 0,
	onLoadEarlier,
	fillingEarlier = false,
	mainline = false,
	rewind,
	onHiddenReveal,
	busy,
	findHits,
	questionsOpen = false,
	onQuestions,
	topCovered = false,
}: {
	items: TranscriptItem[];
	/** 显式打开这条对话：同一线程每次打开也要重新贴底；普通路由、快照分享页不传。 */
	intentKey?: string;
	/** 这份转录自己是否在跑：子会话给自己的状态，不借主线程的；缺省按线程状态判断。 */
	busy?: boolean;
	footer?: ReactNode;
	/** 顶部被玻璃页头覆盖的高度（px）。 */
	insetTop?: number;
	/** 底部被玻璃输入坞覆盖的高度（px）：输入坞高度 + `DOCK_GAP` 留白（ThreadPage 传入 `dockH + 16`）。 */
	insetBottom?: number;
	/** 输入坞上方正有状态行；和 `insetBottom` 是同一次量的 */
	dockLine?: boolean;
	/** 从开头读起（快照分享页）：不贴底，内容增长时不跟随，直到读者自己滚到底。 */
	startAtTop?: boolean;
	/**
	 * 用户的阅读方向：`back` = 离开底部往上翻历史（同向连续翻过 READ_TRAVEL），`forward` = 往下翻回来或回到底部。
	 * 只认用户的滚动（滚轮 / 触摸 / 按键 / 拖滚动条），测高补偿与跟随新内容的程序滚动不报告；回到底部除外。
	 */
	onReadDirection?: (dir: "back" | "forward") => void;
	/** 停在底部与否；变化时报告 */
	onAtBottom?: (at: boolean) => void;
	/** 给外面用的「回到最新」 */
	latestRef?: RefObject<(() => void) | null>;
	/** 输入坞托盘顶边离底部的距离（px），「回到底部」悬在它上方；默认按 `insetBottom` 推算。输入坞收成胶囊时托盘比留白矮，由调用方给出。 */
	trayTop?: number;
	/**
	 * 尾部窗口起点（M19 尾部订阅，`thread.snapshot.windowStart`）：seq ≤ 它的条目尚未加载，大于 0 时顶部显示
	 * 「加载更早的消息」。与 `items` 同一次渲染给出：它前移的那次提交里保持阅读位置。
	 */
	windowStart?: number;
	/** 加载更早的一页；条目并入后保持阅读位置不动。 */
	onLoadEarlier?: () => Promise<void>;
	/** 线程页正在自动往前补页（活动分支在窗口之前）。 */
	fillingEarlier?: boolean;
	/** 主线对话：按消息气泡显示（`bubble-rows.ts`），只有发给主人的消息出行。 */
	mainline?: boolean;
	/** 原位 Rewind 模式状态：框选当前目标、弱化后续条目、支持单击选中与自动滚动定位。 */
	rewind?: RewindTranscriptState;
	/** 查找条开着时的命中（条目序号）：滚动条上只标它们 */
	findHits?: readonly number[] | null;
	/** 「我的提问」开没开着；没有 `onQuestions` 时（分享页）不提供 */
	questionsOpen?: boolean;
	onQuestions?: (open: boolean) => void;
	/** 顶上已有别的浮层（连接提示、「返回聊天」）：提问条让开 */
	topCovered?: boolean;
	/** 主线：要定位的条目在聊天里没有对应的消息（草稿、工具、自动来料）；线程页据此切到「查看过程」。 */
	onHiddenReveal?: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const hasEarlier = windowStart > 0;
	const { threadId, readOnly, toolResults, liveTools, interruptedTools } =
		useTranscriptContext();
	const pending = usePendingPrompts(threadId);
	// 对应的 user 消息到了的不再画，避免同一句话出现两次
	const pendingPrompts = useMemo(() => {
		if (!pending.length) return pending;
		// 访谈由 Core 合成的 developer 消息启动，不能拿之后的首个访谈回答抵掉它。
		const guided = pending[0]?.startMode === "guided-goal";
		if (
			guided &&
			!items.some(
				(it) => it.kind === "message" && isGuidedGoalKickoff(it.message),
			)
		)
			return pending;
		return waitingPendingPrompts(
			guided ? pending.slice(1) : pending,
			items.filter(claimsPendingPrompt).map((it) => it.seq),
		);
	}, [pending, items]);
	// 全部到了才一并丢掉暂存（逐条丢会让后面的气泡再认领一次前面的 user 行）
	useEffect(() => {
		if (pending.length > 0 && pendingPrompts.length === 0)
			removePendingPrompts(
				threadId,
				pending.map((p) => p.id),
			);
	}, [pending, pendingPrompts, threadId]);
	// 开场模式被 Core 拒绝（服务端 notice 的 code = start_mode_refused）：首条任务没有发出，
	// 收回「发送中」气泡（建线程时记下的那条，afterSeq 为 0），把任务放回输入框
	const unsent = useThread(threadId, (s) => firstUnsent(s.notices));
	useEffect(() => {
		if (!unsent || readOnly) return;
		const first = pending.filter((p) => p.afterSeq === 0);
		if (first.length === 0) return;
		removePendingPrompts(
			threadId,
			first.map((p) => p.id),
		);
		// 被主人取回的，服务端已把正文放在输入框上方
		if (unsent === "start_mode_refused")
			setComposerText(threadId, first.map((p) => p.text).join("\n\n"));
	}, [unsent, readOnly, pending, threadId]);
	// 显示行：主线只显示消息（气泡行），其余转录原样
	const oldestTs = useMemo(() => {
		for (const it of items)
			if (it.kind === "message" && typeof it.message.timestamp === "number")
				return it.message.timestamp;
		return undefined;
	}, [items]);
	const speech = useMainSpeech(threadId, mainline, oldestTs);
	// 气泡行按工具结果认出发言是否送达、派出的线程与定时；仅在主线模式下订阅 liveTools
	const agentRunning = useThread(threadId, (s) => s.running);
	const mainlineLiveTools = useThread(threadId, (s) =>
		mainline ? s.liveTools : EMPTY_LIVE_TOOLS,
	);
	const tools = useMemo<MainlineTools>(
		() => ({
			result: (id) => {
				const live = mainlineLiveTools[id] ?? liveTools?.[id];
				return toolResults.get(id) ?? (live?.ended ? live.result : undefined);
			},
			interrupted: (id) =>
				!agentRunning || (interruptedTools?.has(id) ?? false),
		}),
		[toolResults, mainlineLiveTools, liveTools, interruptedTools, agentRunning],
	);
	// 发言口径还没到时主线不出行，免得闪出草稿
	const rows = useMemo<readonly BubbleRow[]>(
		() =>
			mainline ? (speech ? bubbleRows(items, speech, tools) : NO_ROWS) : items,
		[mainline, items, speech, tools],
	);
	const [layout] = useState(createRowLayout);
	const { turns, gaps, getItemKey } = layout(rows, mainline);
	// 气泡在同一方连发里的位置（行容器的 data-run，样式据此收小串内相接的角）
	const runs = useMemo(
		() => (mainline ? bubbleRuns(rows) : undefined),
		[mainline, rows],
	);
	// 同一个定时只在最新提到它的实况卡里出现
	const liveLatest = useMemo(() => {
		const out = new Map<string, string>();
		if (mainline)
			for (const row of rows)
				if (row.kind === "live")
					for (const s of row.schedules) out.set(s.id, row.key);
		return out;
	}, [mainline, rows]);
	const identities = useTurnIdentities();
	// 线程工作中时，只有正在进行的那个助手回合的头像闪（历史回合一律静止）。
	// 状态以线程索引为准；不在索引里的线程（分享页）取线程 store 自己的摘要
	const indexState = useIndex((s) => s.threads[threadId]?.state);
	const ownState = useThread(threadId, (s) => s.thread?.state);
	const working = busy ?? (indexState ?? ownState) === "working";
	// 用户气泡药丸的渲染环境（当前仓库、模型显示名）；分享页不读项目列表与模型目录
	const tokenEnv = useTokenEnv(
		useIndex((s) => (readOnly ? undefined : s.threads[threadId]?.projectId)),
		!readOnly,
	);
	const liveStart = working ? turns.openStart : undefined;
	const [atBottom, setAtBottom] = useState(true);
	const stick = useRef(!startAtTop);
	// 按住正在看的内容：主人往上翻着看时为假。回到底部恢复跟随时 `atBottom` 会变，随那次渲染放开；
	// 从顶部看的快照本来就不跟随，不按住
	const pinned = stick.current || startAtTop;
	// 当前一批工具调用默认展开：模型开始下一批调用或回合结束（不再 working）时收起，收起过的不再自动展开（见 active-tools.ts）。
	// Rewind 模式下的行是预览（搜索过滤、不折叠主线、兄弟分支），只读不记账；线程不再 working 与预览无关，照常全部收起
	const trackedTools = useRef<ReadonlySet<string>>(NO_ACTIVE_TOOL_CALLS);
	const shownTools = useRef<ReadonlySet<string>>(NO_ACTIVE_TOOL_CALLS);
	const [retiredTools] = useState(() => new Set<string>());
	const rewinding = rewind !== undefined;
	const activeTools = useMemo(() => {
		const candidate = working ? activeToolCallIds(rows) : NO_ACTIVE_TOOL_CALLS;
		if (rewinding && working) {
			shownTools.current = peekActiveToolCalls(
				shownTools.current,
				candidate,
				retiredTools,
			);
			return shownTools.current;
		}
		const next = trackActiveToolCalls(
			trackedTools.current,
			// 主人往上翻着看时不收正在读的卡：新的一批照常展开，旧的等回到底部或回合结束再收
			working && !pinned
				? new Set([...trackedTools.current, ...candidate])
				: candidate,
			retiredTools,
		);
		trackedTools.current = next;
		shownTools.current = next;
		return next;
	}, [working, pinned, rows, rewinding, retiredTools]);
	// 整轮折叠（T01）：过程收成回合头下的一行，点开看全部；主线气泡与 Rewind 预览不折。
	// 停下等主人确认（awaiting_input）的回合仍在进行：只收最近几步之前的，折叠行带「等你确认」
	const turnOpen =
		working ||
		(busy === undefined && (indexState ?? ownState) === "awaiting_input");
	const openTurn = turnOpen ? turns.openStart : undefined;
	const retries = useMemo(
		() =>
			mainline || rewinding ? NO_RETRIES : retryErrors(rows, turns.starts),
		[mainline, rewinding, rows, turns.starts],
	);
	// 进行中的回合从哪一行起展开：贴底跟随时随新的一批往后走；主人往上翻着看时按住，正在看的卡不会突然收起
	const liveHold = useRef<{ turn: string; tail?: string } | null>(null);
	const openRow = openTurn === undefined ? undefined : rows[openTurn];
	const heldTail =
		!pinned && openRow && liveHold.current?.turn === rowKeyOf(openRow)
			? liveHold.current.tail
			: undefined;
	const folds = useMemo(
		() =>
			mainline || rewinding
				? NO_FOLDS
				: foldTurns(rows, turns.starts, openTurn, rowKeyOf, {
						tail: heldTail,
						hasResult: (id) => toolResults.has(id),
						answered: (id) => askAnswered(toolResultLike(toolResults.get(id))),
						isWork: (call) =>
							isMediaWork(
								call.name,
								call.args,
								toolResultLike(toolResults.get(call.id)),
							),
						recovered: retries.recovered,
					}),
		[
			mainline,
			rewinding,
			rows,
			turns.starts,
			openTurn,
			heldTail,
			toolResults,
			retries.recovered,
		],
	);
	useLayoutEffect(() => {
		if (openTurn === undefined || !openRow) liveHold.current = null;
		else if (pinned || liveHold.current?.turn !== rowKeyOf(openRow))
			liveHold.current = {
				turn: rowKeyOf(openRow),
				tail: liveTailKey(rows, openTurn, rowKeyOf),
			};
	}, [rows, openTurn, openRow, pinned]);
	const foldsRef = useRef(folds);
	foldsRef.current = folds;
	// 主人点开的回合（按回合首行的行键）；进行中的回合结束时自动收起
	const [openFolds, setOpenFolds] = useState<ReadonlySet<string>>(
		() => new Set(),
	);
	// 长回合点开后的样子：点开的段（`seg:…`）、铺开全部卡片的回合（`all:…`）、列出中间各段的回合（`gap:…`）
	const [foldParts, setFoldParts] = useState<ReadonlySet<string>>(
		() => new Set(),
	);
	// 主人手动开合：暂停贴底跟随，以刚点的折叠行（或更正前的顾问标记）为阅读锚点（记下它在视口里的位置），测高与滚动补偿之后把它放回原处，
	// 展开的过程从它下面长出、不把它推出视口。主人自己滚动时放下锚点，滚回底部恢复跟随
	// 跳到某一问之后也用它：`row` 时按行号算，把那句提问按在页头下面，上下内容陆续测高时都不漂
	const foldAnchor = useRef<{ key: string; top: number; row?: RowEdge } | null>(
		null,
	);
	// 正在滑向某一问（`holdRow`）；滑的途中经过底部附近也不恢复跟随
	const jumpTween = useRef(0);
	/** 放下「正在翻到没加载的那一问」 */
	const cancelSeek = useRef(() => {});
	/** 别处要接管滚动位置时调用：停下还没滑完的跳转 */
	const cancelJump = useCallback(() => {
		cancelAnimationFrame(jumpTween.current);
		jumpTween.current = 0;
	}, []);
	useEffect(() => cancelJump, [cancelJump]);
	// 高级滚动条（`TurnRail`）
	const rail = useRef<RailHandle | null>(null);
	const passSeen = useRef(() => {});
	const rowTarget = useRef(
		(_key: string, _top: number, _edge: RowEdge): number | null => null,
	);
	const foldHead = useCallback((key: string) => {
		for (const node of scrollRef.current?.querySelectorAll<HTMLElement>(
			"[data-fold-key]",
		) ?? [])
			if (node.dataset.foldKey === key) return node;
		return null;
	}, []);
	const foldLineTop = useCallback(
		(key: string) => foldHead(key)?.getBoundingClientRect().top ?? null,
		[foldHead],
	);
	const foldOpen = useCallback(
		(key: string) => {
			const head = foldHead(key);
			const button = head?.matches("[aria-expanded]")
				? head
				: head?.querySelector("[aria-expanded]");
			return button?.getAttribute("aria-expanded") === "true";
		},
		[foldHead],
	);
	const keepFoldAnchor = useCallback(() => {
		const anchor = foldAnchor.current;
		const el = scrollRef.current;
		if (!anchor || !el) return;
		if (anchor.row) {
			const to = rowTarget.current(anchor.key, anchor.top, anchor.row);
			if (to !== null && Math.abs(el.scrollTop - to) > 0.5) el.scrollTop = to;
			return;
		}
		const top = foldLineTop(anchor.key);
		if (top !== null && Math.abs(top - anchor.top) > 0.5)
			el.scrollTop += top - anchor.top;
	}, [foldLineTop]);
	const holdFold = useCallback(
		(key: string, auto = false) => {
			const top = foldLineTop(key);
			cancelJump();
			if (top === null) return;
			if (!auto) {
				tapped.current = key;
				if (foldOpen(key)) opened.current.delete(key);
				else opened.current.add(key);
			}
			// 几张一起在收：按住最上面那一行。下面的正在往上补，按住它会把上面的推下去
			if (
				folding.current === 0 ||
				!foldAnchor.current ||
				top < foldAnchor.current.top
			)
				foldAnchor.current = { key, top };
			followed.current ||= stick.current;
			resume.current = false;
			stick.current = false;
			// 点按本身不是滚动：空格激活折叠行时冒泡上来的「往下翻」不算主人接手
			intentUntil.current = 0;
			pulling.current = false;
			forwardUntil.current = 0;
			cancelAnimationFrame(glide.current);
			glide.current = 0;
		},
		[foldLineTop, foldOpen, cancelJump],
	);
	const toggleFold = useCallback(
		(key: string) => {
			holdFold(key);
			const fold = foldsRef.current.find((f) => f.key === key);
			// 每次点开都从按段看起；进行中的段已经全列在下面时，点开就是看卡片
			setFoldParts((prev) => {
				const next = new Set(prev);
				next.delete(`all:${key}`);
				next.delete(`gap:${key}`);
				if (
					fold?.live &&
					fold.settledAt < 0 &&
					fold.segments().length <= LIVE_SEGMENTS
				)
					next.add(`all:${key}`);
				return next;
			});
			setOpenFolds((prev) => toggled(prev, key));
		},
		[holdFold],
	);
	const toggleSegment = useCallback(
		(key: string) => {
			holdFold(key);
			setFoldParts((prev) => toggled(prev, key));
		},
		[holdFold],
	);
	/** 列出中间收着的段：按住点的那一处，它的第一段就在原位 */
	const openGaps = useCallback(
		(key: string, at: string) => {
			holdFold(at);
			setFoldParts((prev) => new Set(prev).add(`gap:${key}`));
		},
		[holdFold],
	);
	const toggleAll = useCallback(
		(key: string) => {
			holdFold(key);
			setFoldParts((prev) => toggled(prev, `all:${key}`));
		},
		[holdFold],
	);
	/** 在长过程末尾收起：按住下面那段答复，不跟着过程一起被拉走 */
	const shutFold = useCallback(
		(key: string, row: string) => {
			const el = scrollRef.current;
			const line = foldLineTop(`shut:${key}`);
			holdFold(`shut:${key}`);
			if (el && line !== null)
				foldAnchor.current = {
					key: row,
					top: line - el.getBoundingClientRect().top,
					row: "view",
				};
			setOpenFolds((prev) => toggled(prev, key));
		},
		[foldLineTop, holdFold],
	);
	const liveKey =
		openTurn !== undefined && rows[openTurn]
			? rowKeyOf(rows[openTurn] as BubbleRow)
			: undefined;
	const [seenLiveKey, setSeenLiveKey] = useState(liveKey);
	if (seenLiveKey !== liveKey) {
		setSeenLiveKey(liveKey);
		if (seenLiveKey !== undefined && openFolds.has(seenLiveKey)) {
			const next = new Set(openFolds);
			next.delete(seenLiveKey);
			setOpenFolds(next);
		}
		// 点开过的段也一起收好：顾问或后台任务再让这一轮动起来时，不把旧过程重新铺开
		const ended = folds.find((f) => f.key === seenLiveKey);
		if (ended && foldParts.size > 0) {
			const next = new Set(foldParts);
			for (const s of ended.segments()) next.delete(s.key);
			if (next.size < foldParts.size) setFoldParts(next);
		}
	}
	// 收起的回合：整行不画的并入隐藏行，只留保留块的行换成裁过的消息，间距按显示的内容重算
	const foldView = useMemo(() => {
		const at = new Map<number, TurnFold>();
		const hidden = new Set(turns.hidden);
		const followUps = new Map<number, JsonRecord[]>();
		const lines = new Map<number, FoldLineAt>();
		const views = new Map<string, "segments" | "all">();
		const shut = new Map<number, string>();
		let shown: BubbleRow[] | null = null;
		const show = (i: number, message: JsonRecord) => {
			const row = rows[i];
			if (row?.kind !== "message") return;
			shown ??= [...rows];
			shown[i] = { ...row, message };
		};
		for (const fold of folds) {
			at.set(fold.start, fold);
			const open = openFolds.has(fold.key);
			const all = foldParts.has(`all:${fold.key}`);
			const segments = open || fold.live ? fold.segments() : [];
			const long = fold.live
				? segments.length > LIVE_SEGMENTS || fold.settledAt >= 0
				: fold.calls.length > SHORT_STEPS && segments.length > 1;
			if (open && long) views.set(fold.key, all ? "all" : "segments");
			// 铺得长时在答复上面再给一个收起；只有几行段落时折叠行就在眼前
			if (
				open &&
				long &&
				!fold.live &&
				fold.answered &&
				(all ||
					foldParts.has(`gap:${fold.key}`) ||
					segments.some((s) => foldParts.has(s.key)))
			)
				shut.set(fold.end, fold.key);
			// 短回合点开直接是原来的卡
			if (open && (all || !(long || fold.live))) continue;
			/** 收着的过程里照样整行显示的：点开的段；点开回合时还有不属于任何一段的行 */
			const full = new Set<number>();
			if (open || fold.live) {
				const listed = open
					? segments
					: segments.filter((s) => s.start > fold.settledAt);
				const at = segmentLines(listed, {
					live: fold.live && !open,
					gapsOpen: foldParts.has(`gap:${fold.key}`),
					isOpen: (key) => foldParts.has(key),
					marked: (call) => {
						const result = toolResultLike(toolResults.get(call.id));
						if (!result) return false;
						if (result.isError || asyncFrameOf(result.details)) return true;
						return (
							(toolFacts({ name: call.name, args: call.args, result }).counts
								.agentsFailed ?? 0) > 0
						);
					},
				});
				for (const [i, line] of at) {
					lines.set(i, { fold, line });
					if (line.kind === "segment" && line.open)
						for (const r of line.segment.rows) full.add(r);
				}
				if (open) {
					const inside = new Set(segments.flatMap((s) => s.rows));
					for (const i of [...fold.hidden, ...fold.trimmed.keys()])
						if (!inside.has(i)) full.add(i);
				}
			}
			for (const i of fold.hidden) if (!full.has(i)) hidden.add(i);
			for (const [i, message] of fold.trimmed)
				if (!full.has(i)) show(i, message);
			for (const [i, advisors] of fold.followUps) {
				const away = advisors
					.filter((a) => !full.has(a))
					.map((a) => customOf(rows[a]))
					.filter((m) => m !== undefined);
				if (away.length > 0) followUps.set(i, away);
			}
		}
		// 并进别的行的失败不画；回合首行还要承载回合头，只清空内容
		for (const i of retries.merged)
			if (turns.starts.has(i)) show(i, MERGED_ERROR);
			else hidden.add(i);
		if (!shown && hidden.size === turns.hidden.size)
			return {
				at,
				rows,
				hidden: turns.hidden,
				gaps,
				followUps,
				lines,
				views,
				shut,
			};
		const view = shown ?? rows;
		return {
			at,
			rows: view,
			hidden,
			gaps: lineGaps(rowGaps(view, turns.footers, hidden), lines, hidden, at),
			followUps,
			lines,
			views,
			shut,
		};
	}, [
		folds,
		openFolds,
		foldParts,
		rows,
		turns,
		gaps,
		retries.merged,
		toolResults,
	]);
	const hasTail = useContext(TurnTailContext) !== null;
	const tails = useMemo(
		() =>
			!hasTail || mainline || rewinding || readOnly
				? NO_TAILS
				: turnTails(
						rows,
						turns.footers,
						openTurn,
						(row) => isUserRow(row) || isTurnBreak(row),
						cachedTurnUsage,
					),
		[hasTail, mainline, rewinding, readOnly, rows, turns.footers, openTurn],
	);
	const sessionModel = useThread(threadId, (s) => s.state?.model);
	const sessionThinking = useThread(threadId, (s) => s.state?.thinkingLevel);
	// 回合已开始、agent 还没有任何输出（最后一个回合边界之后没有 agent 行）：末尾先画回合头 + 跃动的三点，
	// 取代 WorkingFooter 的「工作中」行；第一条 agent 行到达后由那一行自己的回合头在同一位置接替
	const running = useThread(threadId, (s) => s.running);
	const agentExited = useThread(threadId, (s) => s.agentStatus === "exited");
	// 最新的已结束回合（T16）：脚注常显「复制 / 重新生成」；工作中、只读页、主线、Rewind 预览不显示
	const latest = useMemo(
		() =>
			readOnly || turnOpen || running || mainline || rewinding
				? undefined
				: latestTurnOf(rows, turns.footers),
		[readOnly, turnOpen, running, mainline, rewinding, rows, turns.footers],
	);
	// 主线：工作中、发言口径已到、最后一条消息不在流式时显示「正在输入」气泡
	const awaiting = mainline
		? running && !agentExited && speech !== undefined && !tailStreaming(rows)
		: running && !agentExited && turns.openStart === undefined;
	// 还没有助手消息可取模型：用会话当前模型（即将开始的回合就跑它）
	const awaitingModel = useMemo<TurnModel | undefined>(
		() =>
			sessionModel?.id
				? { model: sessionModel.id, provider: sessionModel.provider ?? "" }
				: undefined,
		[sessionModel],
	);
	const entries = useThread(threadId, (s) => s.entries);
	const leafEntryId = useThread(threadId, (s) => s.leafEntryId);
	const startTrail = useThread(threadId, (s) => s.startTrail);
	// 待回复回合头的 role：与即将到来的助手消息同一条轨迹（活动分支末端），接替时脸不跳
	const awaitingTrail = useMemo(
		() =>
			awaiting
				? trailOf(activeBranch(entries, leafEntryId), startTrail)
				: undefined,
		[awaiting, entries, leafEntryId, startTrail],
	);
	const scrollRef = useRef<HTMLDivElement>(null);
	// 用户向上阅读的意图：滚轮 / 键盘 / 触摸之后 INTENT_MS 内，或手指往上翻着、滚动条按着时画面往上走。
	// 只有它能让转录退出跟随；测高补偿、程序写 scrollTop 等非用户滚动不改变跟随状态
	const intentUntil = useRef(0);
	// 往下翻的意图（只用于报告阅读方向，不影响跟随）
	const forwardUntil = useRef(0);
	/** 鼠标正按在对话里：滑着的页面先停住，否则按下和松开落在不同的东西上，不算点击 */
	const pressing = useRef(false);
	const dragging = useRef(false);
	const touchY = useRef<number | null>(null);
	// 手指在往上翻：按着时一直算，松手后再算 INTENT_MS。画面卡住时滚动事件晚到，intentUntil 可能早过了
	const pullUntil = useRef(0);
	// 最后一次操作是往上翻，之后程序还没动过位置：此时画面往上走就是主人翻的，隔多久都算。
	// 机器忙时滚动事件会晚到，只看 intentUntil 会把它当成程序在滚，又拉回底部、卡片也不收
	const pulling = useRef(false);
	/** 跟随写到的位置，滚动事件还没报。主人这时往上翻，两段会并成一个事件，要从这里算起 */
	const wrote = useRef(0);
	/** 往上翻之后跟随已经让了几帧：等晚到的滚动事件，数画面不数时间，机器越慢等得越久 */
	const yielded = useRef(0);
	const lastTop = useRef(0);
	/** 上次滚动或测高后的滚动上限 */
	const lastMax = useRef(0);
	/** 正在看的第一块内容：所在行与它离行首多远。上面的图片晚到、把它往下推时照这个补回来 */
	const reading = useRef<{
		row: HTMLElement;
		node: HTMLElement;
		index: number;
		top: number;
	} | null>(null);
	// 同一方向连续翻过的距离（换方向清零），超过 READ_TRAVEL 报告一次
	const travel = useRef({ dir: 0, px: 0 });
	const onReadRef = useRef(onReadDirection);
	onReadRef.current = onReadDirection;
	/** 到了最底下：收起的卡片放回来，往上翻的距离从头算 */
	const landedRef = useRef(() => {
		travel.current = { dir: 0, px: 0 };
		onReadRef.current?.("forward");
	});
	const count = rows.length + 1; // 末尾一项放 footer（工作中指示等）
	// 行高变了（测高、展开收起、流式增长）：虚拟列表在 ResizeObserver 回调里直接改写行的 top 与总高
	// （directDomUpdates，同一帧生效、不经 React 重渲染；只有可见范围变了才重渲染），贴底跟随在这里接上
	const onResize = useRef(() => {});
	const lastTotal = useRef(0);
	// 行挂载时的同步测高（measureElement 作行的 ref，在提交阶段逐行调用）：虚拟列表测完一行就写它的 top 与总高，
	// 下一行再读 offsetHeight 便要重新布局，首屏挂载与并入更早一页时逐行强制同步布局。改为先读后写：
	// 本次提交里第一个要读 DOM 的行把同批挂上的兄弟行一并读完（只布局一次），其余行取读好的值；
	// 测高引起的总高变化攒到提交末尾只贴底一次。ResizeObserver 回报与已测过的行照旧
	const rowHeights = useRef<Map<Element, number> | null>(null);
	const measuringRows = useRef(false);
	const resizeQueued = useRef(false);
	// 首屏分帧挂载：条目首次到达的那次提交只挂视口内的行（它们的排版、Markdown 解析与绘制已占满一帧），
	// 视口外的 overscan 行推迟到下一帧另起一个任务再挂；此后照常带 overscan。在这之前滚动，可见范围照样跟着滚动位置取。
	// 切回有缓存的线程时，虚拟列表初始高度为零会把整屏 Markdown 留到布局阶段同步挂载。
	// 用视口高度预排最后一屏，让 React 在导航期间可中断地渲染；提交时由实际容器尺寸校正。
	// 已有翻页窗口时，挂载后可能马上恢复历史阅读位置，沿用实测范围和两侧预加载。
	// 短列表也预排，但保留全部预加载行，避免折叠行初测为零时漏掉同坐标的前几行。
	const [initialRect] = useState(() => {
		if (!rows.length || startAtTop || rewind || hasEarlier) return;
		const height = window.innerHeight;
		return { width: 0, height };
	});
	const [overscanDone, setOverscanDone] = useState(
		rows.length > 0 &&
			(!initialRect ||
				count <=
					Math.ceil(initialRect.height / ESTIMATED_ROW_HEIGHT) + OVERSCAN),
	);
	const deferOverscan =
		rows.length > 0 && !overscanDone && !startAtTop && !rewind;
	useEffect(() => {
		if (!deferOverscan) return;
		const frame = requestAnimationFrame(() => setOverscanDone(true));
		return () => cancelAnimationFrame(frame);
	}, [deferOverscan]);
	// 收起一步、状态行撤走之后下面不够补：正在看的不动，底下先留白。新内容先填这块，翻到看不见它时撤掉
	const [slack, setSlack] = useState(0);
	/** 正在收、排版还没变矮的那些，一共多高 */
	const folding = useRef(0);
	const [dockWas, setDockWas] = useState({ insetBottom, dockLine });
	if (dockWas.insetBottom !== insetBottom || dockWas.dockLine !== dockLine) {
		setDockWas({ insetBottom, dockLine });
		const shrunk = dockWas.insetBottom - insetBottom;
		const el = scrollRef.current;
		// 手机上停下来时状态行撤走：对话不跟着往下掉，空出的那一行留着。同一次提交里就补上，浏览器来不及夹回。
		// 删草稿、收起别的也会让输入坞变矮，那些照常贴底
		const gone = dockWas.dockLine && !dockLine;
		if (el && gone && shrunk > 0 && shrunk <= DOCK_LINE) {
			// 正在收的那些马上也要变矮，它们的高度不能算作富余
			const rest =
				el.scrollHeight - el.clientHeight - el.scrollTop - folding.current;
			const short = Math.min(el.scrollTop, shrunk - rest);
			if (short > 0) setSlack(slack + Math.ceil(short));
		}
	}
	const slackNow = useRef(0);
	slackNow.current = slack;
	/** 开合之前正贴着底跟随，之后主人没自己滚过 */
	const followed = useRef(false);
	/** 主人点开、还没合上的那几张。正看着，新内容再多也不能把它们推走 */
	const opened = useRef(new Set<string>());
	/** 收起留了白：新内容填满以后接着跟。有点开着的就不跟 */
	const resume = useRef(false);
	/** 收起以后内容有多高：长过它才算来了新内容，才接着跟 */
	const calmH = useRef(0);
	/** 正在收的是主人自己点的：他看着那一行，没有新内容就不动。自己收起的（想完了、跑完了）收完就接着跟 */
	const byHand = useRef(false);
	/** 主人刚点的那一行 */
	const tapped = useRef<string | null>(null);
	/** 返回还剩多少留白 */
	const trimSlack = useRef((_grow: number): number => 0);
	const virtualizer = useVirtualizer({
		count,
		...(initialRect && { initialRect }),
		getScrollElement: () => scrollRef.current,
		estimateSize: () => ESTIMATED_ROW_HEIGHT,
		// 替上方的行补位置不是主人在滚：不算进下一次滚动事件走的距离
		scrollToFn: (offset, options, v) => {
			const el = v.scrollElement;
			const from = el?.scrollTop ?? 0;
			elementScroll(offset, options, v);
			// 补位置（含总高跟上后的补写）不带 behavior，跳到某一行的都带
			if (el && options.behavior === undefined) {
				lastTop.current += el.scrollTop - from;
				wrote.current += el.scrollTop - from;
			}
		},
		overscan: deferOverscan ? (initialRect ? 1 : 0) : OVERSCAN,
		paddingStart: insetTop + (hasEarlier ? EARLIER_H : 0),
		paddingEnd: insetBottom + slack,
		getItemKey,
		directDomUpdates: true,
		directDomUpdatesMode: "position",
		measureElement: (el, entry, v) => {
			// 正在看的那块和整行长得不一样多（图片在它上面、回复还在下面长）：先只按它挪动的距离补，剩下的不补
			const at = reading.current;
			const index = v.indexFromElement(el);
			const was = v.itemSizeCache.get(v.options.getItemKey(index));
			if (
				was !== undefined &&
				at?.index === index &&
				at.node.isConnected &&
				!stick.current &&
				!foldAnchor.current &&
				jumpTween.current === 0
			) {
				const size = measureElement(el, entry, v);
				const moved = topIn(at.node, at.row) - at.top;
				if (Math.abs(moved) > 1 && moved !== size - was)
					v.resizeItem(index, was + moved);
				return size;
			}
			if (
				entry ||
				v.itemSizeCache.has(v.options.getItemKey(v.indexFromElement(el)))
			)
				return measureElement(el, entry, v);
			let batch = rowHeights.current;
			if (!batch) {
				batch = new Map();
				rowHeights.current = batch;
				for (const row of el.parentElement?.children ?? [])
					if (row instanceof HTMLElement && row.hasAttribute("data-index"))
						batch.set(row, row.offsetHeight);
			}
			return batch.get(el) ?? measureElement(el, entry, v);
		},
		onChange: (v) => {
			const size = v.getTotalSize();
			rail.current?.paint();
			if (size === lastTotal.current) return;
			lastTotal.current = size;
			if (measuringRows.current) resizeQueued.current = true;
			// 通知之后虚拟列表还会补写一次：上方行的补偿先前被旧总高截住时，总高一长它就按那个位置重写。
			// 下方的行也长了时那里还不到底，所以等它写完（微任务，仍在这一帧绘制之前）再贴底或放回折叠行
			else queueMicrotask(() => onResize.current());
		},
	});
	// 本次提交随后会重写 scrollTop（贴底直接到底、并入更早一页后恢复阅读位置）：测高不必逐行补偿滚动位置，
	// 逐行补偿还要读滚动上限，又是每行一次强制布局
	const repositioning = useRef(false);
	// 行变高时要不要补位置：正在看的那块被往下推了才补。写入由虚拟列表做：总高没跟上时它会补写，
	// iPhone 上手指按着、惯性还在走时先挪行、停下再写，不打断滑动
	const pushesReading = useCallback(
		(
			row: VirtualItem,
			_delta: number,
			v: Virtualizer<HTMLDivElement, Element>,
		): boolean => {
			const at = reading.current;
			const offset = v.scrollOffset ?? 0;
			const first = !v.itemSizeCache.has(row.key);
			if (
				!at?.node.isConnected ||
				stick.current ||
				foldAnchor.current ||
				jumpTween.current !== 0 ||
				(first && row.index >= at.index)
			)
				// 同虚拟列表自己的规则
				return first
					? row.start < offset
					: row.end <= offset && v.scrollDirection !== "backward";
			if (row.index !== at.index) return row.index < at.index;
			const top = topIn(at.node, at.row);
			const pushed = Math.abs(top - at.top) > 1;
			at.top = top;
			return pushed;
		},
		[],
	);
	virtualizer.shouldAdjustScrollPositionOnItemSizeChange = pushesReading;
	const measureRow = useCallback(
		(el: HTMLDivElement | null) => {
			measuringRows.current = true;
			if (repositioning.current)
				virtualizer.shouldAdjustScrollPositionOnItemSizeChange = () => false;
			try {
				virtualizer.measureElement(el);
			} finally {
				measuringRows.current = false;
				virtualizer.shouldAdjustScrollPositionOnItemSizeChange = pushesReading;
			}
		},
		[virtualizer, pushesReading],
	);

	// 贴底跟随：snap 直接到底；follow 平滑追到底（逐帧指数逼近，每帧重读目标，内容边长边追）；
	// jump（「回到底部」）远处先跳近再滑。用户一接手（滚轮 / 触摸 / 拖滚动条）、退出跟随或选区暂停就停下。
	// 挂载后 INTRO_MS 内、离底超过一屏（首轮补发、切换线程）一律直接到位。
	const glide = useRef(0);
	const touching = useRef(false);
	const [mountedAt] = useState(() => performance.now());
	// 最近一次滚动事件的时刻：判断回弹是否还在走
	const lastScrollAt = useRef(0);
	// 越界拉回的待检定时器
	const reclaim = useRef(0);
	// 元素停在自己的滚动上限之外（scrollTop > scrollHeight − clientHeight）：WebKit 回弹期间布局缩短（一批卡片收起）
	// 时不把位置钳回新上限，这时写 scrollTop 会被丢弃并把回弹冻在原处，此后没有滚动事件，视口停在最新内容下方的空白里。
	// 回弹还在走（仍有滚动事件、手指或滚动条按着）时不写，静止 OVERSCROLL_IDLE_MS 后仍越界才拉回上限；
	// 这一写仍被丢弃时，由下一次内容变化的 scrollToEnd 再来
	const pullBack = useCallback(() => {
		if (reclaim.current) return;
		const check = () => {
			reclaim.current = 0;
			const el = scrollRef.current;
			if (!el || !stick.current || hold.current) return;
			const max = Math.max(0, el.scrollHeight - el.clientHeight);
			if (el.scrollTop - max <= 1) return;
			if (
				touching.current ||
				dragging.current ||
				performance.now() - lastScrollAt.current < OVERSCROLL_IDLE_MS
			) {
				reclaim.current = window.setTimeout(check, OVERSCROLL_IDLE_MS);
				return;
			}
			el.scrollTop = max;
		};
		check();
	}, []);
	const scrollToEnd = useCallback(
		(mode: "snap" | "follow" | "jump" = "snap") => {
			const el = scrollRef.current;
			if (!el) return;
			const view = el.clientHeight;
			const left = el.scrollHeight - view - el.scrollTop;
			// 越过上限不算到位，也不能照常写（见 pullBack）
			if (left < -1) {
				pullBack();
				return;
			}
			// 松开时会补上
			if (mode === "follow" && pressing.current) return;
			if (
				mode === "follow" &&
				pulling.current &&
				yielded.current < YIELD_FRAMES
			) {
				if (glide.current) return;
				glide.current = requestAnimationFrame(() => {
					glide.current = 0;
					yielded.current++;
					if (stick.current && !hold.current) scrollToEnd("follow");
				});
				return;
			}
			const smooth =
				mode !== "snap" &&
				motionAllowed() &&
				(mode === "jump" ||
					(left <= view && performance.now() - mountedAt >= INTRO_MS));
			if (!smooth) {
				cancelAnimationFrame(glide.current);
				glide.current = 0;
				pulling.current = false;
				el.scrollTop = el.scrollHeight;
				wrote.current = el.scrollTop;
				return;
			}
			if (left > view) {
				el.scrollTop = el.scrollHeight - view * (1 + JUMP_LEAD);
				wrote.current = el.scrollTop;
			}
			if (glide.current) return;
			let last = performance.now();
			let shown = last;
			const tick = (now: number) => {
				glide.current = 0;
				const frame = now - shown;
				shown = now;
				const el = scrollRef.current;
				if (
					!el ||
					!stick.current ||
					hold.current ||
					touching.current ||
					pressing.current ||
					dragging.current
				)
					return;
				// 往上翻的操作没让对话动（在别处滚、已经到顶）：等它过去再接着跟
				if (now < intentUntil.current) {
					last = now;
					glide.current = requestAnimationFrame(tick);
					return;
				}
				if (pulling.current && yielded.current < YIELD_FRAMES) {
					scrollToEnd("follow");
					return;
				}
				// 高刷屏（120Hz/240Hz）下将贴底滑行节流至 ~60Hz：兼顾流畅度，并把页头纱与输入坞的模糊重算降到 1/4
				const elapsed = now - last;
				if (elapsed < 14) {
					glide.current = requestAnimationFrame(tick);
					return;
				}
				const rest = el.scrollHeight - el.clientHeight - el.scrollTop;
				if (rest <= 0.5) {
					if (rest < -1) pullBack();
					// 内容长了又缩回原处时没有滚动事件，到底由这里报
					else landedRef.current();
					return;
				}
				// 一帧卡久了按实际过去的时间走，一步就到底附近，不会越过去；平常的帧一步最多算 48ms
				const dt = Math.max(0, frame > 48 ? elapsed : Math.min(48, elapsed));
				last = now;
				const step = rest * (1 - Math.exp(-dt / FOLLOW_TAU));
				pulling.current = false;
				// 每步至少 1px（小数滚动位置会被取整到设备像素，太小的步子走不动）
				el.scrollTop =
					rest - step < 1 ? el.scrollHeight : el.scrollTop + Math.max(1, step);
				wrote.current = el.scrollTop;
				glide.current = requestAnimationFrame(tick);
			};
			glide.current = requestAnimationFrame(tick);
		},
		[mountedAt, pullBack],
	);
	useEffect(
		() => () => {
			cancelAnimationFrame(glide.current);
			clearTimeout(reclaim.current);
		},
		[],
	);

	// 引用回复：转录里有选区时暂停贴底跟随（stick 不变），选区没了再补一次贴底
	const hold = useRef(false);
	const onHold = useCallback(
		(held: boolean) => {
			hold.current = held;
			if (!held && stick.current) scrollToEnd("follow");
		},
		[scrollToEnd],
	);
	// 留白的量：让现在的滚动位置刚好还在范围内。`delta` 是马上要变矮的高度；0 表示只减不加
	trimSlack.current = (delta) => {
		const el = scrollRef.current;
		if (!el) return 0;
		const content = virtualizer.getTotalSize() - slackNow.current;
		const need =
			el.scrollTop <= 0
				? 0
				: Math.ceil(
						el.scrollTop + el.clientHeight - (content - folding.current),
					);
		const next = Math.max(
			0,
			delta > 0 ? need : Math.min(slackNow.current, need),
		);
		if (next !== slackNow.current) setSlack(next);
		if (!resume.current || folding.current > 0) return next;
		const bare = content - insetRef.current;
		const grown = bare - calmH.current;
		calmH.current = Math.min(calmH.current, bare);
		if (next > 0) return next;
		// 不到半行的差别是取整，不是新内容。底下还有没露出来的，也接着跟：新内容和收起挤在同一次更新里时，收起那一刻的
		// 高度已经算上了它；还没收完这一轮就停了，过程收成一行，总高反而变矮。等「又长高」就再也等不到
		const below = need < -1 && (!byHand.current || grown <= -8);
		if (grown < 8 && !below) return next;
		resume.current = false;
		foldAnchor.current = null;
		stick.current = true;
		return next;
	};
	const contentRef = useRef<HTMLDivElement>(null);
	// 内层尺寸容器：总高由虚拟列表直接写（directDomUpdates）
	const setContentEl = useCallback(
		(el: HTMLDivElement | null) => {
			contentRef.current = el;
			virtualizer.containerRef(el);
		},
		[virtualizer],
	);
	const selection = useQuoteSelection({
		rootRef: scrollRef,
		contentRef,
		enabled: !readOnly,
		insetTop,
		onHold,
		onQuote: (text) => patchComposerDraft(threadId, { quote: { text } }),
		// 不传 quote：胶囊的引用仍走上面的 onQuote
		describe: (dom) =>
			transcriptSelection(dom, {
				storeThreadId: threadId,
				askThreadId: resolveAskThread(scrollRef.current),
				fallback: anchorOf(dom, 0, 0),
			}),
	});
	// 右键 / 菜单键：转录里的选区交给旁路提问（AI 动作归哪个线程由外层页面登记）
	const ctxRef = useContextTarget<HTMLDivElement>({
		selection: (sel, req) =>
			transcriptSelection(sel, {
				storeThreadId: threadId,
				askThreadId: req.askThreadId,
				quote: readOnly
					? undefined
					: (text) => patchComposerDraft(threadId, { quote: { text } }),
				fallback: anchorOf(null, req.x, req.y),
			}),
	});
	// 合并 ref 要稳定：内联回调每次渲染都会先置 null 再挂上，子组件的 layout effect 会读到空的滚动容器
	const veilIdleRef = useRef<boolean | null>(null);
	const syncVeilIdle = useCallback((el: HTMLDivElement | null) => {
		if (!el) return;
		const sheet = el.closest(".sheet");
		if (!(sheet instanceof HTMLElement)) return;
		const idle = el.scrollTop <= 1;
		if (veilIdleRef.current === idle) return;
		veilIdleRef.current = idle;
		if (idle) sheet.dataset.veilIdle = "";
		else delete sheet.dataset.veilIdle;
	}, []);
	const setScrollEl = useCallback(
		(el: HTMLDivElement) => {
			const off = new AbortController();
			const { signal } = off;
			scrollRef.current = el;
			ctxRef(el);
			syncVeilIdle(el);
			// 点开、收起一张卡：那一行留在原处，内容从它下面长出
			el.addEventListener(
				"click",
				(e) => {
					const row = (e.target as Element).closest<HTMLElement>(
						"button[data-fold-key]",
					);
					if (row?.dataset.foldKey) holdFold(row.dataset.foldKey);
				},
				{ capture: true, signal },
			);
			el.addEventListener(
				ROOM_EVENT,
				(e) => {
					const { delta, frame } = (e as RoomEvent).detail;
					e.preventDefault();
					// 没人点、自己收的（想完了、命令跑完了）：正跟着底时也先按住这一行，不然会追着留白把整段推上去；
					// 新内容把留白填满以后接着跟
					const key = (
						frame.querySelector<HTMLElement>("[data-fold-key]") ??
						frame.parentElement?.querySelector<HTMLElement>("[data-fold-key]")
					)?.dataset.foldKey;
					if (stick.current && key) holdFold(key, true);
					byHand.current = key !== undefined && key === tapped.current;
					tapped.current = null;
					folding.current += delta;
					resume.current =
						followed.current && ![...opened.current].some(foldOpen);
					calmH.current =
						virtualizer.getTotalSize() -
						slackNow.current -
						folding.current -
						insetRef.current;
					trimSlack.current(delta);
				},
				{ signal },
			);
			el.addEventListener(
				ROOM_DONE_EVENT,
				(e) => {
					const { delta, frame } = (e as RoomEvent).detail;
					// 排版刚变：马上重新量这一行，后面的行同一帧到位；等 ResizeObserver 会晚一帧，下面的先弹回去再上来
					const row = frame.closest<HTMLElement>("[data-index]");
					if (row)
						virtualizer.resizeItem(Number(row.dataset.index), row.offsetHeight);
					// 总高隔一帧才写完，之后再算留白
					requestAnimationFrame(() =>
						requestAnimationFrame(() => {
							folding.current -= delta;
							if (trimSlack.current(0) === 0 && stick.current && !hold.current)
								scrollToEnd("follow");
						}),
					);
				},
				{ signal },
			);
			// 依赖换了或卸载时摘干净：叠两份的话，收起的高度和留白都按两倍算
			return () => {
				off.abort();
				scrollRef.current = null;
				ctxRef(null);
			};
		},
		[ctxRef, syncVeilIdle, holdFold, foldOpen, virtualizer, scrollToEnd],
	);
	// 手机与触屏：系统选区菜单盖在选区附近，入口改放在输入坞上方
	const bp = useBreakpoint();
	const coarse = useCoarsePointer();
	const quoteBar = selection.quote !== null && (bp === "compact" || coarse);
	// 往上翻到离顶部不到一屏时自动加载更早的一页（与顶部按钮同一入口）；loadEarlier 在下面定义
	const loadEarlierRef = useRef<() => void>(() => {});
	const insetTopRef = useRef(insetTop);
	insetTopRef.current = insetTop;
	const markReading = useCallback(() => {
		const el = scrollRef.current;
		if (!el || stick.current) {
			reading.current = null;
			return;
		}
		const edge = el.scrollTop + insetTopRef.current;
		const row = virtualizer.getVirtualItems().find((r) => r.end > edge);
		if (!row) {
			reading.current = null;
			return;
		}
		const node = virtualizer.elementsCache.get(row.key);
		if (!(node instanceof HTMLElement)) return;
		// 已经变高、还没量到：这时记的是推下去之后的位置，留着上一次的
		if (reading.current && Math.abs(node.offsetHeight - row.size) > 1) return;
		const first = firstBelow(
			node,
			el.getBoundingClientRect().top + insetTopRef.current,
		);
		reading.current = {
			row: node,
			node: first,
			index: row.index,
			top: topIn(first, node),
		};
	}, [virtualizer]);
	const onScroll = useCallback(() => {
		const el = scrollRef.current;
		if (!el) return;
		syncVeilIdle(el);
		rail.current?.paint();
		const top = el.scrollTop;
		const now = performance.now();
		lastScrollAt.current = now;
		const max = el.scrollHeight - el.clientHeight;
		const delta =
			top -
			(pulling.current
				? Math.max(lastTop.current, wrote.current)
				: lastTop.current);
		wrote.current = 0;
		const movedUp = delta < -1;
		lastTop.current = top;
		lastMax.current = max;
		if (movedUp) passSeen.current();
		const bottom = max - top < 48;
		// 主人在往上翻。内容变矮时浏览器把位置收到新的底，那不算
		const leaving =
			max - top > 1 &&
			((delta < 0 &&
				(pulling.current ||
					(now < intentUntil.current &&
						intentUntil.current > forwardUntil.current))) ||
				((dragging.current || now < pullUntil.current) && movedUp));
		// 折叠行锚点：主人自己滚动就放下；否则（测高补偿等非用户滚动）把折叠行放回原处，到底也不恢复跟随
		if (foldAnchor.current) {
			if (
				leaving ||
				now < intentUntil.current ||
				now < forwardUntil.current ||
				dragging.current ||
				touching.current
			) {
				foldAnchor.current = null;
				followed.current = false;
				resume.current = false;
				opened.current.clear();
			} else keepFoldAnchor();
		}
		if (
			jumpTween.current !== 0 &&
			(leaving ||
				now < intentUntil.current ||
				now < forwardUntil.current ||
				dragging.current ||
				touching.current)
		)
			cancelJump(); // 途中主人自己滚了：停在他滚到的地方
		if (leaving || now < intentUntil.current || now < forwardUntil.current)
			cancelSeek.current();
		if (jumpTween.current !== 0) stick.current = false;
		else if (bottom && !foldAnchor.current) {
			// 离底不远也算翻开了：只有往下翻回来或真到了底才重新跟随，否则内容一长又被拉下去
			if (max - top <= 1 || (delta > 1 && !leaving)) stick.current = true;
			else if (leaving) stick.current = false;
		} else if (leaving || (delta < 0 && now < intentUntil.current)) {
			// 没往上走就不算翻开：往底下滑着时来了滚轮，随后这次滚动是自己滑的那一步
			stick.current = false;
		} else if (stick.current && !hold.current) scrollToEnd("follow");
		// 主人自己往上翻、留白已经看不见了：撤掉。还没收完时总高是旧的，先减去
		if (
			!foldAnchor.current &&
			slackNow.current > 0 &&
			max - folding.current - top >= slackNow.current
		) {
			setSlack(0);
		}
		setAtBottom(stick.current || bottom);
		markReading();
		if (
			movedUp &&
			top < el.clientHeight &&
			!earlierFailedRef.current &&
			// 拖着分段滚动条时不翻页：内容一长滑块就对不上指针，松手再补
			!rail.current?.dragging &&
			(leaving || now < intentUntil.current || dragging.current)
		)
			loadEarlierRef.current();

		const report = onReadRef.current;
		// 触控板慢慢翻，一次可能只走一像素，也算；离底头一像素还算贴底，先记进距离
		const nudge = pulling.current && delta < 0 && delta >= -1 && max - top > 0;
		// 到了最底下、跟着最新内容，就要报，否则恢复了跟随、卡片还收着。不看这一次往哪边动：
		// 一像素一像素滚回来的算；追的时候内容还在长、最后一行收走，被浏览器往回收到底的也算
		const landed = max - top <= 1 && (delta > 0 || (stick.current && !nudge));
		if (!report || (Math.abs(delta) <= 1 && !landed && !leaving && !nudge))
			return;
		const dir = Math.sign(delta);
		const user =
			leaving ||
			nudge ||
			dragging.current ||
			now < (dir < 0 ? intentUntil.current : forwardUntil.current);
		if (landed || (bottom && dir > 0)) {
			// 回到底部（含「回到底部」按钮与跟随新内容）：输入区属于这里
			landedRef.current();
			return;
		}
		// 离底不远也算翻开：PageUp 的动画被补位置打断时只走几十像素
		if (!user || (stick.current && !nudge)) return;
		const prev = travel.current;
		travel.current =
			prev.dir === dir
				? { dir, px: prev.px + Math.abs(delta) }
				: { dir, px: Math.abs(delta) };
		if (travel.current.px >= READ_TRAVEL) {
			travel.current = { dir, px: 0 };
			report(dir < 0 ? "back" : "forward");
		}
	}, [scrollToEnd, syncVeilIdle, keepFoldAnchor, cancelJump, markReading]);

	// 只观察、不拦截（被动监听）：哪些滚动出自用户往上 / 往下翻的动作
	useEffect(() => {
		const el = scrollRef.current;
		if (!el) return;
		const markUp = () => {
			intentUntil.current = performance.now() + INTENT_MS;
			pulling.current = true;
			yielded.current = 0;
		};
		const markDown = () => {
			forwardUntil.current = performance.now() + INTENT_MS;
			pulling.current = false;
		};
		/** 上一次滚轮归里面的哪一块、什么时刻 */
		let block: Element | null = null;
		let blockAt = Number.NEGATIVE_INFINITY;
		const onWheel = (e: WheelEvent) => {
			if (e.deltaY === 0) return;
			const dir = e.deltaY < 0 ? "up" : "down";
			const taker = takesScroll(el, e.target, dir);
			if (taker !== el) {
				block = taker;
				blockAt = e.timeStamp;
				return;
			}
			if (dir === "up") markUp();
			else markDown();
			// 还在同一块里、惯性没走完：浏览器多半不会接着滚对话，跟随不必一帧帧地等
			if (
				e.timeStamp - blockAt < WHEEL_GAP_MS &&
				e.target instanceof Node &&
				block?.contains(e.target)
			) {
				blockAt = e.timeStamp;
				yielded.current = YIELD_FRAMES;
			}
		};
		const onKey = (e: KeyboardEvent) => {
			if (UP_KEYS[e.key] || (e.key === " " && e.shiftKey)) {
				if (takesScroll(el, e.target, "up") === el) markUp();
			} else if (DOWN_KEYS[e.key] || e.key === " ") {
				if (takesScroll(el, e.target, "down") === el) markDown();
			}
		};
		const onPageKey = (e: KeyboardEvent) => {
			const at = e.target;
			// 被面板盖住的对话不动
			if (e.defaultPrevented || el.closest("[inert]")) return;
			if (at === document.body || (at instanceof Node && el.contains(at)))
				onKey(e);
		};
		// 一次手势归谁滚，浏览器在第一下就定了，中途滚到头也不换
		let ours: boolean | null = null;
		const onTouchStart = (e: TouchEvent) => {
			touchY.current = e.touches[0]?.clientY ?? null;
			touching.current = true;
			ours = null;
			pullUntil.current = 0;
			// 跟随刚写的位置可能还没报滚动事件：从按下的地方算起，否则那一段会抵掉往上翻的距离
			lastTop.current = el.scrollTop;
		};
		const onTouchEnd = () => {
			touching.current = false;
			if (pullUntil.current === Number.POSITIVE_INFINITY)
				pullUntil.current = performance.now() + INTENT_MS;
			// 按着时跟随停着。没翻对话的（只按着、在块里滚），把这期间长出来的补上
			if (!ours && stick.current && !hold.current && !foldAnchor.current)
				scrollToEnd("follow");
		};
		const onTouchMove = (e: TouchEvent) => {
			const y = e.touches[0]?.clientY;
			if (y === undefined) return;
			// 手指往下拖 = 内容往上翻；手指往上推 = 往下翻
			const moved = touchY.current === null ? 0 : y - touchY.current;
			if (Math.abs(moved) > 2)
				ours ??= takesScroll(el, e.target, moved > 0 ? "up" : "down") === el;
			if (ours && moved > 2) {
				markUp();
				pullUntil.current = Number.POSITIVE_INFINITY;
			} else if (ours && moved < -2) {
				markDown();
				pullUntil.current = 0;
			}
			touchY.current = y;
		};
		const onPointerDown = (e: PointerEvent) => {
			// 直接按在滚动容器上（而不是某一行里）= 拖滚动条
			if (e.target === el) dragging.current = true;
			else if (e.pointerType === "mouse" && e.button === 0 && !e.ctrlKey)
				pressing.current = true;
		};
		const onPointerUp = () => {
			dragging.current = false;
			if (!pressing.current) return;
			pressing.current = false;
			// 等这次点击派发完：点开了东西就停在那里，不再跟
			requestAnimationFrame(() => {
				if (stick.current && !hold.current && !foldAnchor.current)
					scrollToEnd("follow");
			});
		};
		const passive = { passive: true };
		el.addEventListener("wheel", onWheel, passive);
		// 焦点不在任何控件上（点过空白处、刚打开）时，翻页键照样滚对话
		window.addEventListener("keydown", onPageKey);
		el.addEventListener("touchstart", onTouchStart, passive);
		el.addEventListener("touchmove", onTouchMove, passive);
		el.addEventListener("touchend", onTouchEnd, passive);
		el.addEventListener("touchcancel", onTouchEnd, passive);
		el.addEventListener("pointerdown", onPointerDown);
		window.addEventListener("pointerup", onPointerUp);
		window.addEventListener("pointercancel", onPointerUp);
		// 按住链接、图片拖走时 WebKit 只发 dragend；按着切走窗口的，松开在别处
		window.addEventListener("dragend", onPointerUp);
		window.addEventListener("blur", onPointerUp);
		return () => {
			el.removeEventListener("wheel", onWheel);
			window.removeEventListener("keydown", onPageKey);
			el.removeEventListener("touchstart", onTouchStart);
			el.removeEventListener("touchmove", onTouchMove);
			el.removeEventListener("touchend", onTouchEnd);
			el.removeEventListener("touchcancel", onTouchEnd);
			el.removeEventListener("pointerdown", onPointerDown);
			window.removeEventListener("pointerup", onPointerUp);
			window.removeEventListener("pointercancel", onPointerUp);
			window.removeEventListener("dragend", onPointerUp);
			window.removeEventListener("blur", onPointerUp);
		};
	}, [scrollToEnd]);

	// 内容增长（新条目 / 流式增量 / 输入坞变高）时，贴底则跟随；行高重测走上面的 onResize。
	// 输入坞变高（多行输入、软键盘）直接贴底：滑动的那几帧里最新内容会被输入坞盖住
	onResize.current = () => {
		const el = scrollRef.current;
		const spare =
			slackNow.current > 0 || resume.current ? trimSlack.current(0) : 0;
		if (foldAnchor.current && el) {
			keepFoldAnchor();
			// 位置没变就没有滚动事件：展开后离了底，由这里亮出「回到底部」
			setAtBottom(el.scrollHeight - el.scrollTop - el.clientHeight < 48);
		} else if (stick.current && !hold.current && !rewind) {
			// 长出来的先填留白，没填满就不用动
			if (spare === 0) scrollToEnd("follow");
		} else if (!stick.current && el) {
			lastMax.current = el.scrollHeight - el.clientHeight;
			setAtBottom(lastMax.current - el.scrollTop < 48);
			markReading();
		}
	};
	// 提交末尾（行位置与总高已写好）：丢掉本次读好的行高，行测高攒下的总高变化在这里贴底一次
	useLayoutEffect(() => {
		rowHeights.current = null;
		if (!resizeQueued.current) return;
		resizeQueued.current = false;
		onResize.current();
	});
	const lastInset = useRef(insetBottom);
	const insetRef = useRef(insetBottom);
	insetRef.current = insetBottom;
	// biome-ignore lint/correctness/useExhaustiveDependencies: items 与 insetBottom 变化即需要重新贴底
	useLayoutEffect(() => {
		const shrunk = lastInset.current - insetBottom;
		lastInset.current = insetBottom;
		if (!stick.current || hold.current || rewind) return;
		if (slackNow.current > 0 && trimSlack.current(0) > 0) return;
		scrollToEnd(shrunk === 0 ? "follow" : "snap");
	}, [items, insetBottom, scrollToEnd, rewind]);

	// 向前翻页（顶部按钮、往上翻到顶附近、定位早于窗口的条目）：退出跟随，条目并入后阅读位置不动（见下）
	const [loadingEarlier, setLoadingEarlier] = useState(false);
	// 上一次没加载出来：按钮写明并可重试；滚动不再自动重发，免得服务端出错时一直请求
	const [failedAt, setFailedAt] = useState<number>();
	const earlierFailed = failedAt === windowStart;
	const earlierFailedRef = useRef(false);
	earlierFailedRef.current = earlierFailed;
	// 在途时不再发（定位早于窗口的条目时，重试会反复要求翻页）
	const earlierBusy = useRef(false);
	const loadEarlier = useCallback(() => {
		if (!onLoadEarlier || !hasEarlier || earlierBusy.current) return;
		earlierBusy.current = true;
		stick.current = false;
		setLoadingEarlier(true);
		setFailedAt(undefined);
		onLoadEarlier()
			.catch(() => setFailedAt(windowStart))
			.finally(() => {
				earlierBusy.current = false;
				setLoadingEarlier(false);
			});
	}, [onLoadEarlier, hasEarlier, windowStart]);
	loadEarlierRef.current = loadEarlier;
	// 更早的条目并入（窗口起点前移；不论谁翻的页：这里、原位 Rewind、活动叶补页）且没在贴底跟随时，保持距底距离，
	// 内容从上方长出。距底距离在渲染时读（DOM 还是并入前的），本次提交的布局 effect 写回 scrollTop
	const shownWindow = useRef(windowStart);
	const restore = useRef<number | null>(null);
	useLayoutEffect(() => {
		shownWindow.current = windowStart;
		const fromBottom = restore.current;
		const el = scrollRef.current;
		restore.current = null;
		if (fromBottom === null || !el) return;
		el.scrollTop = el.scrollHeight - fromBottom;
		// 滚动事件要晚一步才到：先对齐虚拟列表记的偏移，否则随后挂上的行测高时，它按旧偏移加补偿写回，阅读位置就跳了
		virtualizer.scrollOffset = el.scrollTop;
	}, [windowStart, virtualizer]);

	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在挂载时定一次起始位置
	useEffect(() => {
		if (startAtTop) return;
		stick.current = true;
		scrollToEnd();
	}, [scrollToEnd]);

	// 定位某条条目（分享前的密钥扫描命中、命令面板的对话内容命中）：滚到所在显示行居中、退出跟随，并短暂描边该行
	// 或对应工具卡；主线气泡模式下滚到由它出的第一条消息并整行描边。目标早于尾部窗口（M19）时向前翻一页，
	// 本次返回 false，由 revealWhenReady 的下一次重试在条目并入后定位
	const [revealed, setRevealed] = useState<{
		/** 显示行的 key */
		key: string;
		toolCallId?: string;
	} | null>(null);
	const jumpToEnd = useCallback(
		(mode: "jump" | "snap") => {
			cancelJump();
			cancelSeek.current();
			stick.current = true;
			foldAnchor.current = null;
			followed.current = false;
			resume.current = false;
			opened.current.clear();
			setSlack(0);
			intentUntil.current = 0;
			pulling.current = false;
			pullUntil.current = 0;
			setAtBottom(true);
			scrollToEnd(mode);
		},
		[scrollToEnd, cancelJump],
	);
	useImperativeHandle(latestRef, () => () => jumpToEnd("jump"), [jumpToEnd]);
	useEffect(() => onAtBottom?.(atBottom), [onAtBottom, atBottom]);
	rowTarget.current = (key, top, edge) => {
		const row = rows.findIndex((r) => rowKeyOf(r) === key);
		const start = virtualizer.measurementsCache[row]?.start;
		if (start === undefined) return null;
		// 提问停在页头下面：算上这一行自己的上间距，页头变高（打开查找条）也跟着走
		return edge === "question"
			? start + (foldView.gaps[row] ?? 0) - insetTop - top
			: start - top;
	};
	// 页头变高变矮（打开、关掉查找条）：按住的那句提问跟着挪
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在页头高度变化时对齐一次
	useLayoutEffect(() => {
		if (foldAnchor.current?.row) keepFoldAnchor();
	}, [insetTop]);
	// 前面还没加载的提问：目录接口一次给全（只在开窗时取）
	const transcriptRev = useThread(threadId, (s) => s.transcriptRev);
	// 切到别的分支：已加载的开头换了一条，又不是翻进来一页（翻页时原来的开头还在）
	const firstItem = items[0]?.key;
	const branch = useRef({ id: 0, start: windowStart, first: firstItem });
	if (branch.current.first !== firstItem) {
		const { id, start, first } = branch.current;
		const prepended =
			first === undefined ||
			(windowStart < start && items.some((x) => x.key === first));
		branch.current = {
			id: prepended ? id : id + 1,
			start: windowStart,
			first: firstItem,
		};
	}
	const outline = useQuery({
		// 往前翻页不重取：同一分支的目录一次就给全了；转录重放、切分支才换一份
		queryKey: ["thread-outline", threadId, transcriptRev, branch.current.id],
		queryFn: ({ signal }) =>
			unwrap<Schemas["ThreadOutline"]>(
				api.GET("/api/v1/threads/{id}/outline", {
					params: { path: { id: threadId } },
					signal,
				}),
			),
		enabled: !readOnly && !rewind && windowStart > 0,
		staleTime: Number.POSITIVE_INFINITY,
		// 离开线程就丢：下次打开时可能已经换了分支、多了提问
		gcTime: 0,
	}).data?.turns;
	const railMay = !rewind;
	/** 触屏与手机不放细条，用把手和提问条（`TouchRail`） */
	const touchRail = coarse || bp === "compact";
	// 实时分享没有线程状态：末行是流式消息也算正在写
	const writing = working || rows.at(-1)?.kind === "live";
	const questions = useMemo(() => {
		if (!railMay) return NO_TURNS;
		const turns = railTurns(rows, rowKeyOf, isOwnerRow, writing, items);
		return outline ? withOutline(turns, outline, windowStart) : turns;
	}, [railMay, rows, items, writing, outline, windowStart]);
	// 短对话不用：够 4 问、够 3 屏才换上；换上之后内容缩短也不换回去，免得滚动条变来变去
	const railFits =
		questions.length - (isQuestion(questions[0]) ? 0 : 1) >= RAIL_MIN_TURNS;
	const [railLong, setRailLong] = useState(false);
	useLayoutEffect(() => {
		const view = virtualizer.scrollRect?.height;
		if (!railFits || railLong || !view) return;
		if (virtualizer.getTotalSize() >= view * RAIL_MIN_SCREENS)
			setRailLong(true);
	});
	const guided = railFits && railLong;
	const railOn = guided && !touchRail;
	// 「上次看到这里」：离开（换线程、切走窗口）时看到哪一条；回来后底下多出超过一屏才标，翻过它或又发了消息就撤
	const lastSeq = items.findLast((x) => x.kind === "message")?.seq ?? 0;
	const [seen, setSeen] = useState<number | null>(null);
	const seenOffset = useCallback(
		(seq: number): number | null => {
			const row = rowsRef.current.findIndex((r) => "seq" in r && r.seq > seq);
			return virtualizer.measurementsCache[row]?.start ?? null;
		},
		[virtualizer],
	);
	useEffect(() => {
		if (readOnly) return;
		let settled = false;
		const leave = () => {
			if (!settled) return;
			const view = virtualizer.scrollRect?.height ?? 0;
			const at = virtualizer.getVirtualItemForOffset(
				lastTop.current + view - insetRef.current,
			);
			const list = rowsRef.current;
			for (
				let i = stick.current ? list.length - 1 : (at?.index ?? -1);
				i >= 0;
				i--
			) {
				const row = list[i];
				if (!row || !("seq" in row)) continue;
				leftAt.set(threadId, Math.max(row.seq, leftAt.get(threadId) ?? 0));
				return;
			}
		};
		const arrive = () => {
			settled = true;
			const seq = leftAt.get(threadId);
			const view = virtualizer.scrollRect?.height;
			const start = seq === undefined || !view ? null : seenOffset(seq);
			setSeen(
				seq !== undefined &&
					start !== null &&
					view &&
					virtualizer.getTotalSize() -
						insetRef.current -
						slackNow.current -
						start >
						view
					? seq
					: null,
			);
		};
		const onVisible = () => (document.hidden ? leave() : arrive());
		// 打开线程时补发的条目稍后才到：到齐、测过高再看
		const timer = setTimeout(arrive, SEEN_SETTLE_MS);
		document.addEventListener("visibilitychange", onVisible);
		return () => {
			clearTimeout(timer);
			document.removeEventListener("visibilitychange", onVisible);
			leave();
		};
	}, [threadId, readOnly, virtualizer, seenOffset]);
	const seenRow = useMemo(
		() =>
			seen === null ? -1 : rows.findIndex((r) => "seq" in r && r.seq > seen),
		[rows, seen],
	);
	passSeen.current = () => {
		if (seen === null) return;
		const start = virtualizer.measurementsCache[seenRow]?.start;
		if (start !== undefined && lastTop.current + insetTop <= start)
			setSeen(null);
	};
	const lastAsk = questions.at(-1)?.key;
	// biome-ignore lint/correctness/useExhaustiveDependencies: 主人又发了一条就撤掉标记
	useEffect(() => setSeen(null), [lastAsk]);
	const waiting = (indexState ?? ownState) === "awaiting_input";
	const railMarkSource = useMemo(
		() => ({ waiting, seen, hits: findHits ?? null, lastSeq }),
		[waiting, seen, findHits, lastSeq],
	);
	/** 跳转前停在哪里：起点行与它离视口顶边多远 */
	const [back, setBack] = useState<{ key: string; top: number } | null>(null);
	useEffect(() => {
		if (!back) return;
		const timer = setTimeout(() => setBack(null), rewinding ? 0 : BACK_MS);
		return () => clearTimeout(timer);
	}, [back, rewinding]);
	/** 把某一行放到离视口顶边（提问：离页头）`top` 处并按住；近处滑过去，远处直接到位 */
	const holdRow = useCallback(
		(key: string, top: number, edge: RowEdge) => {
			const el = scrollRef.current;
			const goal = rowTarget.current(key, top, edge);
			if (!el || goal === null) return;
			stick.current = false;
			intentUntil.current = 0;
			pulling.current = false;
			forwardUntil.current = 0;
			cancelAnimationFrame(glide.current);
			glide.current = 0;
			cancelJump();
			foldAnchor.current = null;
			const land = () => {
				jumpTween.current = 0;
				const to = rowTarget.current(key, top, edge);
				// 最后一两问短，够不到页头下面：就是到了最新，照常跟随
				if (to !== null && to >= el.scrollHeight - el.clientHeight - 1) {
					jumpToEnd("snap");
					return;
				}
				foldAnchor.current = { key, top, row: edge };
				keepFoldAnchor();
				setAtBottom(el.scrollHeight - el.scrollTop - el.clientHeight < 48);
			};
			const from = el.scrollTop;
			const far = Math.abs(goal - from) > el.clientHeight * 1.5;
			if (far || !motionAllowed()) {
				land();
				return;
			}
			const began = performance.now();
			const step = (now: number) => {
				const p = Math.min(1, Math.max(0, (now - began) / JUMP_MS));
				const to = rowTarget.current(key, top, edge);
				if (p >= 1 || to === null) {
					land();
					return;
				}
				el.scrollTop = from + (to - from) * (1 - (1 - p) ** 3);
				jumpTween.current = requestAnimationFrame(step);
			};
			jumpTween.current = requestAnimationFrame(step);
		},
		[keepFoldAnchor, jumpToEnd, cancelJump],
	);
	// 跳到还没加载的提问：画面停在原处，一页页翻到了再过去；途中主人自己滚了就算了
	const [seek, setSeek] = useState<{ turn: RailTurn; failed?: true } | null>(
		null,
	);
	const seeking = useRef(false);
	seeking.current = seek !== null;
	cancelSeek.current = () => {
		if (seeking.current) setSeek(null);
	};
	useEffect(() => {
		if (!seek || seek.failed) return;
		if (rewinding) setSeek(null);
		else if (seek.turn.seq > windowStart) {
			setSeek(null);
			holdRow(seek.turn.key, RAIL_LEAD, "question");
		} else if (earlierFailed) setSeek({ ...seek, failed: true });
		else if (!loadingEarlier) loadEarlier();
	}, [
		seek,
		rewinding,
		windowStart,
		earlierFailed,
		loadingEarlier,
		loadEarlier,
		holdRow,
	]);
	// 主人点了刷新：回到刷新前顶上那一条，还没加载就先翻到；跟着最新的不用管
	const [place, setPlace] = useState(() =>
		readOnly ? null : readingPlace(threadId),
	);
	useLayoutEffect(() => {
		if (!place || rows.length === 0 || !virtualizer.scrollRect?.height) return;
		if (place.seq <= windowStart) {
			if (!earlierFailed) {
				if (!loadingEarlier) loadEarlier();
				return;
			}
		}
		doneReading(threadId);
		setPlace(null);
		const row = rows.findLast((r) => "seq" in r && r.seq <= place.seq);
		if (row) holdRow(rowKeyOf(row), place.top, "view");
	});
	const readingAt = useRef<() => ReadingPlace | null>(() => null);
	readingAt.current = () => {
		const el = scrollRef.current;
		if (!el || stick.current) return null;
		const at = virtualizer.getVirtualItemForOffset(el.scrollTop + insetTop);
		for (let i = at?.index ?? -1; i >= 0; i--) {
			const row = rows[i];
			const start = virtualizer.measurementsCache[i]?.start;
			if (row && "seq" in row && start !== undefined)
				return { seq: row.seq, top: start - el.scrollTop };
		}
		return null;
	};
	useEffect(
		() =>
			readOnly ? undefined : keepsReading(threadId, () => readingAt.current()),
		[threadId, readOnly],
	);
	const seekTo = useCallback((turn: RailTurn) => {
		// 点之前那一下滚动的余程不算「途中又滚了」
		intentUntil.current = 0;
		pulling.current = false;
		forwardUntil.current = 0;
		setFailedAt(undefined);
		setSeek({ turn });
	}, []);
	const jumpToQuestion = useCallback(
		(turn: RailTurn, keyboard: boolean) => {
			const el = scrollRef.current;
			if (!el) return;
			cancelPendingReveal();
			const at = el.scrollTop;
			const top = virtualizer.getVirtualItemForOffset(at + insetTop);
			const row = top && rowsRef.current[top.index];
			setBack(
				keyboard || !row || stick.current
					? null
					: { key: rowKeyOf(row), top: top.start - at },
			);
			if (turn.row < 0) {
				seekTo(turn);
				return;
			}
			setSeek(null);
			holdRow(turn.key, RAIL_LEAD, "question");
		},
		[holdRow, insetTop, virtualizer, seekTo],
	);
	const dragTo = useCallback(
		(top: number) => {
			const el = scrollRef.current;
			if (!el) return;
			cancelJump();
			cancelSeek.current();
			cancelPendingReveal();
			cancelAnimationFrame(glide.current);
			glide.current = 0;
			foldAnchor.current = null;
			dragging.current = true;
			pulling.current = false;
			stick.current = top >= el.scrollHeight - el.clientHeight - 1;
			el.scrollTop = top;
		},
		[cancelJump],
	);
	const dragEnd = useCallback((movedUp: boolean) => {
		dragging.current = false;
		// 另一根按在正文上的手指不算在滚：松手后的对齐不能被它打断
		touching.current = false;
		pullUntil.current = 0;
		const el = scrollRef.current;
		if (
			movedUp &&
			el &&
			!stick.current &&
			el.scrollTop < el.clientHeight &&
			!earlierFailedRef.current
		)
			loadEarlierRef.current();
	}, []);
	const toNewest = useCallback(() => {
		cancelPendingReveal();
		jumpToEnd("snap");
	}, [jumpToEnd]);
	const openList = onQuestions && (() => onQuestions(true));
	const pickQuestion = (o: OutlineTurn) => {
		onQuestions?.(false);
		const turn = questions.find((x) => x.seq === o.seq);
		if (turn || o.seq <= windowStart) {
			jumpToQuestion(turn ?? aheadTurn(o), false);
			return;
		}
		// 主线气泡把连着的两句并成一段：目录里是两问，直接找那一行
		const row = rows.findIndex((r) => "seq" in r && r.seq === o.seq);
		const at = rows[row];
		if (at) jumpToQuestion({ ...aheadTurn(o), key: rowKeyOf(at), row }, false);
	};
	// Alt+↑ / ↓：上一问、下一问。正在写的输入框、编辑器与终端里归它们自己
	useEffect(() => {
		if (!railOn) return;
		const onKey = (e: KeyboardEvent) => {
			if (!e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
			if (e.key !== "ArrowUp" && e.key !== "ArrowDown") return;
			const el = e.target instanceof Element ? e.target : null;
			if (e.defaultPrevented || e.isComposing) return;
			// 对话被面板盖住时不动它
			if (scrollRef.current?.closest("[inert]")) return;
			if (el?.closest(".xterm, .cm-editor, [contenteditable], select")) return;
			const field = el?.closest<HTMLInputElement>("input, textarea");
			if (field && field.value !== "") return;
			if (document.querySelector("[role=dialog]")) return;
			e.preventDefault();
			rail.current?.step?.(e.key === "ArrowUp" ? -1 : 1);
		};
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, [railOn]);
	// 首次挂载已贴底。同一线程再次打开时，取消旧选区的暂停及定位工具卡的逐帧滚动。
	const lastIntent = useRef(intentKey);
	const resetSelection = selection.reset;
	useLayoutEffect(() => {
		if (!intentKey || lastIntent.current === intentKey) return;
		lastIntent.current = intentKey;
		setRevealed(null);
		resetSelection();
		jumpToEnd("snap");
	}, [intentKey, resetSelection, jumpToEnd]);
	// 刚展开收起过、没再滚动就发了消息：不再按住那一行，跟到自己刚发的这条
	const lastSent = useMemo(() => {
		const row = rows.findLast(isOwnerRow);
		return row && rowKeyOf(row);
	}, [rows]);
	useLayoutEffect(() => {
		if (lastSent !== undefined && foldAnchor.current && !foldAnchor.current.row)
			jumpToEnd("snap");
	}, [lastSent, jumpToEnd]);
	const itemsRef = useRef(items);
	itemsRef.current = items;
	const rowsRef = useRef(rows);
	rowsRef.current = rows;
	const mainlineRef = useRef(mainline);
	mainlineRef.current = mainline;
	const hiddenRevealRef = useRef(onHiddenReveal);
	hiddenRevealRef.current = onHiddenReveal;
	useEffect(
		() =>
			registerRevealer(threadId, (target) => {
				cancelSeek.current();
				const state = getThreadStore(threadId).getState();
				const list = itemsRef.current;
				const hit = findRevealHit(list, state.entries, target);
				const item = hit ? list[hit.index] : undefined;
				const bubbles = mainlineRef.current;
				const index = !item
					? null
					: bubbles
						? bubbleRowOf(rowsRef.current, item.key)
						: hit?.index;
				const row =
					index === null || index === undefined
						? undefined
						: rowsRef.current[index];
				if (!hit || !item) {
					if (target.seq <= state.windowStart) loadEarlierRef.current();
					return false;
				}
				if (index === null || index === undefined || !row) {
					// 聊天里没有这条：交给线程页切到「查看过程」，revealWhenReady 的重试在那边命中
					if (bubbles) hiddenRevealRef.current?.();
					return false;
				}
				// 目标在收起的回合里：先展开那一轮，工具卡才会挂上
				const fold = bubbles
					? undefined
					: foldsRef.current.find(
							(f) =>
								(index >= f.start && index <= f.end) ||
								f.hidden.includes(index),
						);
				if (fold)
					setOpenFolds((prev) =>
						prev.has(fold.key) ? prev : new Set(prev).add(fold.key),
					);
				const segment = fold?.segments().find((s) => s.rows.includes(index));
				if (segment)
					setFoldParts((prev) =>
						prev.has(segment.key) ? prev : new Set(prev).add(segment.key),
					);
				cancelJump();
				cancelSeek.current();
				stick.current = false;
				foldAnchor.current = null;
				setAtBottom(false);
				pulling.current = false;
				virtualizer.scrollToIndex(index, { align: "center" });
				setRevealed(
					bubbles
						? { key: row.key }
						: { key: row.key, toolCallId: hit.toolCallId },
				);
				return true;
			}),
		[threadId, virtualizer, cancelJump],
	);
	useEffect(() => {
		if (!revealed) return;
		// 工具卡；只描边整行时为空
		const id = revealed.toolCallId;
		const selector =
			id && `[data-tool-call-id="${id.replace(/["\\]/g, "\\$&")}"]`;
		let card: HTMLElement | null = null;
		let frame = 0;
		let tries = 0;
		// 工具卡在行挂载、测高之后才在 DOM 里：逐帧找，最多 REVEAL_TRIES 帧
		const findCard = () => {
			if (!selector) return;
			card = scrollRef.current?.querySelector<HTMLElement>(selector) ?? null;
			if (card) {
				card.scrollIntoView?.({ block: "center" });
				card.classList.add(...REVEAL_RING);
			} else if (++tries < REVEAL_TRIES)
				frame = requestAnimationFrame(findCard);
		};
		frame = requestAnimationFrame(findCard);
		const timer = setTimeout(() => setRevealed(null), REVEAL_MS);
		return () => {
			cancelAnimationFrame(frame);
			clearTimeout(timer);
			card?.classList.remove(...REVEAL_RING);
		};
	}, [revealed]);

	// 原位 Rewind 模式：选中目标变化或 Ctrl+O 批量展开/收起后，把该行滚到页头与输入坞正中，避免被玻璃覆盖层遮挡
	const rewindSelectedKey = rewind?.selectedKey ?? null;
	const rewindScrollNonce = rewind?.scrollNonce ?? 0;
	useEffect(() => {
		if (!rewindSelectedKey) return;
		const scroll = () => {
			const idx = rowsRef.current.findIndex((r) => r.key === rewindSelectedKey);
			if (idx < 0) return;
			// 跳到某一问时按住的那一行放开，否则这里的定位会被拉回去
			cancelJump();
			foldAnchor.current = null;
			stick.current = false;
			setAtBottom(false);
			pulling.current = false;
			virtualizer.scrollToIndex(idx, { align: "center" });
		};
		scroll();
		if (rewindScrollNonce === 0) return;
		// 工具卡展开后虚拟列表需要下一帧完成 ResizeObserver 重测，再居中一次确保不偏出视口
		let id = requestAnimationFrame(() => {
			id = requestAnimationFrame(scroll);
		});
		return () => cancelAnimationFrame(id);
	}, [rewindSelectedKey, rewindScrollNonce, virtualizer, cancelJump]);

	// 入场动画（entrance.ts）：挂载后 INTRO_MS 内不启用。助手消息由块级入场负责（MessageView 的 FlowBlock）；
	// 待发气泡换成真实 user 行是交接，气泡早已在场，不再入场
	const armed = performance.now() - mountedAt >= INTRO_MS;
	const [log] = useState(() => new ArrivalLog<BubbleRow>(rowKeyOf));
	const hadPending = useRef(false);
	log.note(
		rows,
		armed,
		(row) =>
			row.kind !== "live" &&
			!(row.kind === "message" && row.message.role === "assistant") &&
			!(claimsPendingPrompt(row) && hadPending.current),
		performance.now(),
	);
	useEffect(() => {
		hadPending.current = pendingPrompts.length > 0;
	});

	// 可见范围按本次提交后的滚动位置取（同一提交的 layout effect 会把 scrollTop 写到那里）：贴底时内容一下长出
	// 一屏以上（打开线程的首轮补发）随后必定直接到底；并入更早一页后恢复距底距离。否则先按旧位置挂上并测量一批
	// 随即被换掉的行（首轮是开头几行，翻页是新并入的最早几行），到位后再换一批
	const view = virtualizer.scrollRect?.height ?? initialRect?.height;
	const following = stick.current && !hold.current && !rewind;
	const el = scrollRef.current;
	restore.current =
		windowStart < shownWindow.current && !following && el
			? el.scrollHeight - el.scrollTop
			: null;
	repositioning.current = false;
	if (view) {
		const total = virtualizer.getTotalSize();
		if (restore.current !== null) {
			virtualizer.scrollOffset = Math.max(0, total - restore.current);
			repositioning.current = true;
		} else if (
			following &&
			((initialRect && deferOverscan) ||
				total - view - (virtualizer.scrollOffset ?? 0) > view)
		) {
			virtualizer.scrollOffset = Math.max(0, total - view);
			repositioning.current = true;
		}
	}
	const virtualItems = virtualizer.getVirtualItems();
	const rendered = useMemo(() => {
		const now = performance.now();
		// 同一批到达的几行（一次并入多条消息）依次错开入场，像一条条发来
		let batchAt: number | undefined;
		let batchIdx = 0;
		return virtualItems.map((v) => {
			const item = v.index < rows.length ? rows[v.index] : undefined;
			const turn = turns.footers.get(v.index);
			const fold = foldView.at.get(v.index);
			const foldOpen = fold !== undefined && openFolds.has(fold.key);
			const followUp = foldView.followUps.get(v.index);
			const segment = foldView.lines.get(v.index);
			const gapKey = segment?.line.kind === "gap" ? segment.line.key : "";
			const shut = foldView.shut.get(v.index);
			/** 本行收着、没有留下的内容：段落行下面不留空 */
			const bare =
				foldView.hidden.has(v.index) || emptied(foldView.rows[v.index]);
			// 会话分隔线、自动消息与 agent 各块都铺满正文列；主人的用户气泡右侧让出头像列（pr-10，气泡模式不放头像）
			const userRow = item !== undefined && isOwnerRow(item);
			const botRow = item?.kind === "say" || item?.kind === "card";
			const entering =
				item === undefined ||
				item.kind === "live" ||
				!log.entering(rowKeyOf(item), now)
					? ""
					: userRow
						? "tx-enter-user"
						: botRow
							? "tx-enter-bot"
							: "tx-enter";
			// 只给主线气泡错峰：别的行的入场没有 fill-mode both，延迟期间会先露出再跳回透明；
			// 减少动效时动画压成 1ms 但延迟仍在，气泡会被藏一段，所以一并不错峰
			let enterDelay: number | undefined;
			if (
				mainline &&
				(userRow || botRow) &&
				entering &&
				item &&
				motionAllowed()
			) {
				const at = log.arrivedAt(rowKeyOf(item));
				batchIdx = at !== undefined && at === batchAt ? batchIdx + 1 : 0;
				batchAt = at;
				if (batchIdx > 0) enterDelay = batchIdx * ENTER_STAGGER_MS;
			}
			const rowEntryId =
				item?.kind === "message" ||
				item?.kind === "custom_message" ||
				item?.kind === "say" ||
				item?.kind === "card"
					? item.entryId
					: undefined;
			const rowLive =
				(item?.kind === "message" && item.live) ||
				((item?.kind === "say" || item?.kind === "card") && item.streaming);
			const rewindSelected = Boolean(
				rewind && item && rewind.selectedKey === item.key,
			);
			const rewindSelectable = Boolean(
				rewind && item && rewind.selectableKeys.has(item.key),
			);
			const rewindDropped = Boolean(
				rewind && item && rewind.droppedKeys.has(item.key),
			);
			return (
				<div
					key={v.key}
					data-index={v.index}
					data-kind={item?.kind}
					data-role={
						item?.kind === "message"
							? String(item.message.role)
							: botRow
								? "assistant"
								: undefined
					}
					data-entry-id={rowEntryId}
					data-run={runs?.[v.index]}
					data-live={rowLive ? "1" : undefined}
					data-rewind-selected={rewindSelected ? "1" : undefined}
					data-rewind-dropped={rewindDropped ? "1" : undefined}
					ref={measureRow}
					// 行内菜单（消息操作）会溢出到相邻行：悬停 / 聚焦时把本行抬到兄弟行之上；
					// 行是 inline-size 容器：助手正文的表格按行宽（100cqw）伸出正文列
					className={`tx-row @container absolute left-0 w-full px-3 focus-within:z-10 hover:z-10 sm:px-5 ${rewindSelected ? "z-10" : ""}`}
					style={{
						// 纵向位置（top）由虚拟列表直接写，不经 React
						// 行间距只来自本行上边距（见 rowGaps）；末尾的 footer 行再留一点底
						paddingTop: item ? foldView.gaps[v.index] : GAP_FLOW,
						paddingBottom: item ? 0 : 6,
					}}
				>
					{/* biome-ignore lint/a11y/noStaticElementInteractions: Rewind 模式允许点击任意转录行移动选中框，键盘由 RewindMode 全局接管 */}
					{/* biome-ignore lint/a11y/useKeyWithClickEvents: 键盘导航由 RewindMode 全局窗口监听接管 */}
					<div
						onClick={
							rewindSelectable && item
								? () => rewind?.onPick(item.key)
								: undefined
						}
						className={`group/row relative mx-auto max-w-[var(--conv-max-w)] ${entering} ${userRow && !mainline ? "pr-10" : ""} ${rewindSelectable ? "cursor-pointer" : ""} ${rewindDropped ? "opacity-45 transition-opacity duration-150" : ""} ${revealed && !revealed.toolCallId && item?.key === revealed.key ? REVEAL_RING.join(" ") : ""}`}
						style={
							enterDelay === undefined
								? undefined
								: { animationDelay: `${enterDelay}ms` }
						}
					>
						{rewindSelected && (
							<div
								aria-hidden
								data-testid="rewind-outline"
								className="pointer-events-none absolute -inset-x-2.5 -inset-y-1.5 rounded-md border-[1.5px] border-accent border-dashed bg-accent-soft/35"
							>
								{rewind?.badge && (
									<span className="absolute -top-2.5 right-2 rounded-full border border-accent/40 bg-panel px-2 py-px font-medium text-2xs text-accent-ink">
										{rewind.badge}
									</span>
								)}
							</div>
						)}
						{!rewindSelected && rewindSelectable && (
							<div
								aria-hidden
								className="pointer-events-none absolute -inset-x-2.5 -inset-y-1.5 rounded-md border border-transparent border-dashed transition-colors duration-150 group-hover/row:border-border-strong"
							/>
						)}
						{turns.starts.has(v.index) && (
							// 回合起点：头像单独占一行，放在本行（回合首行）内部，不另占虚拟行
							<TurnHead
								working={liveStart === v.index}
								model={turns.models.get(v.index)}
								// 行里没有 thinking_level_change 时，各回合的级别就是会话当前级别
								thinking={
									turns.models.get(v.index)?.thinking ??
									(turns.thinkingSeen ? undefined : sessionThinking)
								}
								known={sessionModel}
								face={resolveTurnRole(
									turns.models.get(v.index),
									turns.trails.get(v.index),
									identities.faces,
								)}
								identities={identities}
								source={turns.trails.get(v.index)?.record?.source}
							/>
						)}
						{fold && (
							// 整轮折叠行：挂在回合头下面，收起时本行其余内容只剩保留块（没有时行里只剩它，不留下边距）
							<div
								data-fold-key={fold.key}
								style={{
									marginBottom: !turn && bare ? 0 : GAP_PROC,
								}}
							>
								<TurnFoldLine
									fold={fold}
									open={foldOpen}
									onToggle={toggleFold}
									view={foldView.views.get(fold.key)}
									onView={toggleAll}
								/>
							</div>
						)}
						{segment && (
							// 段落行：挂在这一段的第一行上面，点开后原来的卡片从它下面长出来
							<div
								className="tx-enter @container/fold"
								data-fold-key={
									segment.line.kind === "segment"
										? segment.line.segment.key
										: segment.line.key
								}
								style={{ marginBottom: !turn && bare ? 0 : GAP_PROC }}
							>
								{segment.line.kind === "segment" ? (
									<FoldSegmentLine
										segment={segment.line.segment}
										live={segment.fold.live}
										open={segment.line.open}
										onToggle={toggleSegment}
										startedAt={startOf(rows, segment.line.segment)}
									/>
								) : (
									<FoldGapLine
										segments={segment.line.segments}
										steps={segment.line.steps}
										onOpen={() => openGaps(segment.fold.key, gapKey)}
									/>
								)}
							</div>
						)}
						{shut !== undefined && item && (
							<div
								data-fold-key={`shut:${shut}`}
								style={{ marginBottom: GAP_PROC }}
							>
								<FoldShutLine onShut={() => shutFold(shut, rowKeyOf(item))} />
							</div>
						)}
						{item ? (
							// 模型 / 思考级别切换行、收起的过程行：保留虚拟行（行号不变），不画内容
							foldView.hidden.has(v.index) ? null : (
								<RowRevealedContext.Provider
									value={
										revealed !== null &&
										!revealed.toolCallId &&
										item.key === revealed.key
									}
								>
									{followUp && (
										<AdvisorFollowUp
											messages={followUp}
											anchorKey={`note:${rowKeyOf(item)}`}
											onToggle={holdFold}
										/>
									)}
									<ItemView
										item={foldView.rows[v.index] ?? item}
										turn={turn}
										turnStart={
											turns.starts.has(v.index) || turns.userStarts.has(v.index)
										}
										latest={latest?.index === v.index ? latest : undefined}
										retry={retries.lines.get(v.index)}
										tail={tails.get(v.index)}
									/>
								</RowRevealedContext.Provider>
							)
						) : (
							<>
								{pendingPrompts.map((p) => (
									<PendingPrompt key={p.id} text={p.text} />
								))}
								{awaiting && mainline && (
									<div data-testid="awaiting-turn" style={{ paddingTop: 4 }}>
										<TypingBubble />
									</div>
								)}
								{awaiting && !mainline && (
									// 补足到回合边界的间距（行自带 GAP_FLOW），头像行与接替它的回合首行落在同一高度
									<div
										data-testid="awaiting-turn"
										className="tx-enter"
										style={{ paddingTop: GAP_TURN - GAP_FLOW }}
									>
										<TurnHead
											working
											model={awaitingModel}
											thinking={sessionThinking}
											known={sessionModel}
											face={resolveTurnRole(
												awaitingModel,
												awaitingTrail,
												identities.faces,
											)}
											identities={identities}
											source={awaitingTrail?.record?.source}
										/>
										<TypingDots />
									</div>
								)}
								<AwaitingReplyContext.Provider value={awaiting}>
									{footer}
								</AwaitingReplyContext.Provider>
							</>
						)}
					</div>
				</div>
			);
		});
	}, [
		virtualItems,
		log,
		rows,
		mainline,
		footer,
		measureRow,
		turns,
		foldView,
		openFolds,
		toggleFold,
		toggleSegment,
		toggleAll,
		openGaps,
		shutFold,
		holdFold,
		latest,
		tails,
		retries.lines,
		runs,
		pendingPrompts,
		liveStart,
		sessionModel,
		sessionThinking,
		identities,
		awaiting,
		awaitingModel,
		awaitingTrail,
		revealed,
		rewind,
	]);

	// 「回到底部」是悬在托盘顶边上方 8px 的独立小圆钮；输入坞整体独立悬浮，不遮罩、不淡出周围正文
	const trayTop = trayTopOverride ?? Math.max(0, insetBottom - DOCK_GAP);

	return (
		<TokenEnvContext.Provider value={tokenEnv}>
			<div className="relative min-h-0 flex-1">
				{/* 关掉浏览器自带的滚动锚定：行变高时总高要晚一步，它在底部附近只能补到旧的底，内容就跳了；由 onResize 补。
			    只拦纵向的滚动链：横向要能传到根滚动（iOS 下沉侧栏的原生滚动模式靠它拖开卡片）。
			    精确指针（桌面触控板）连纵向回弹也关掉：macOS WebKit 回弹中写 scrollTop 会被丢弃并冻住回弹，贴底跟随会停进空白（见 pullBack）；触屏保留原生回弹 */}
				<div
					ref={setScrollEl}
					onScroll={onScroll}
					className={`h-full overflow-y-auto [overflow-anchor:none] ${coarse ? "overscroll-y-contain" : "overscroll-y-none"} ${railOn ? "[scrollbar-width:none] [&::-webkit-scrollbar]:hidden" : ""}`}
					style={{
						// 换成分段滚动条后原来那条不占宽度了，用同样宽的内边距补上，正文不挪动
						paddingRight: railOn ? scrollbarWidth() : undefined,
						scrollPaddingTop: insetTop,
						scrollPaddingBottom: insetBottom,
					}}
					data-testid="transcript"
					data-ask-keys=""
				>
					{/* 纵向 overflow: clip：滚动范围只由虚拟列表写的总高决定。展开体收起的 FLIP（lib/use-expand.ts）会把仍是完整排版高度的卡片
				    整张往下平移，平移出的部分会撑高 scrollHeight；贴底跟随追着它滚进最新内容下方的空白（长卡收起时整屏变空）。
				    可见部分始终在原排版范围内，裁剪不吃掉内容；横向保持 visible */}
					<div ref={setContentEl} className="relative w-full overflow-y-clip">
						{hasEarlier && (
							<div
								className="absolute left-0 flex w-full items-center justify-center"
								style={{ top: insetTop, height: EARLIER_H }}
							>
								<button
									type="button"
									disabled={loadingEarlier || fillingEarlier}
									onClick={loadEarlier}
									className="glass rounded-full px-3 py-1 text-muted text-sm hover:text-fg disabled:opacity-60"
								>
									{loadingEarlier || fillingEarlier
										? t("transcript.loadingEarlier")
										: earlierFailed
											? t("transcript.loadEarlierFailed")
											: t("transcript.loadEarlier")}
								</button>
							</div>
						)}
						<ActiveToolCallsContext.Provider value={activeTools}>
							<EnterArmedContext.Provider value={armed}>
								<BubbleModeContext.Provider value={mainline}>
									<LiveLatestContext.Provider value={liveLatest}>
										<HoldRowContext.Provider value={holdFold}>
											{rendered}
										</HoldRowContext.Provider>
									</LiveLatestContext.Provider>
								</BubbleModeContext.Provider>
							</EnterArmedContext.Provider>
						</ActiveToolCallsContext.Provider>
						{rewind?.emptyFilterText && rows.length === 0 && (
							<div
								data-testid="rewind-empty-filter"
								className="flex items-center justify-center px-4 text-center text-muted text-sm"
								style={{ paddingTop: insetTop + 48 }}
							>
								{rewind.emptyFilterText}
							</div>
						)}
						{selection.quote && !quoteBar && (
							<QuoteChip
								quote={selection.quote}
								onTake={selection.take}
								onExplain={selection.explain}
							/>
						)}
					</div>
				</div>
				{guided && touchRail && (
					<TouchRail
						scrollRef={scrollRef}
						virtualizer={virtualizer}
						turns={questions}
						partial={hasEarlier && !outline}
						insetTop={insetTop}
						insetBottom={insetBottom}
						trayTop={trayTop}
						onJump={jumpToQuestion}
						onDrag={dragTo}
						onDragEnd={dragEnd}
						onEnd={toNewest}
						onList={openList}
						covered={topCovered}
						handle={rail}
					/>
				)}
				{questionsOpen && onQuestions && (
					<QuestionList
						threadId={threadId}
						version={`${transcriptRev}:${branch.current.id}`}
						current={rail.current?.seq() ?? null}
						onPick={pickQuestion}
						onClose={() => onQuestions(false)}
					/>
				)}
				{railOn && (
					<TurnRail
						scrollRef={scrollRef}
						virtualizer={virtualizer}
						turns={questions}
						partial={hasEarlier && !outline}
						marks={railMarkSource}
						insetTop={insetTop}
						insetBottom={insetBottom}
						onJump={jumpToQuestion}
						onDrag={dragTo}
						onDragEnd={dragEnd}
						onEnd={toNewest}
						onList={openList}
						handle={rail}
					/>
				)}
				{quoteBar && selection.quote && (
					<QuoteBar
						quote={selection.quote}
						bottom={trayTop + 8}
						onTake={selection.take}
						onExplain={selection.explain}
						onDismiss={selection.dismiss}
					/>
				)}
				{seek && !quoteBar && (
					<div
						role="status"
						data-testid="rail-seek"
						className="glass pop-in absolute left-1/2 z-20 ml-6 inline-flex h-7 items-center gap-1.5 rounded-full px-3 text-muted text-xs"
						style={{ bottom: trayTop + 8 }}
					>
						{seek.failed ? (
							<button
								type="button"
								className="hover:text-fg"
								onClick={() => seekTo(seek.turn)}
							>
								{t("transcript.rail.seekFailed")}
							</button>
						) : (
							<>
								<Spinner size={11} />
								{t("transcript.rail.seeking")}
							</>
						)}
					</div>
				)}
				{back && !seek && guided && !quoteBar && (
					<button
						type="button"
						data-testid="rail-back"
						className="glass pop-in absolute left-1/2 z-20 ml-6 inline-flex h-7 items-center gap-1 rounded-full px-3 text-muted text-xs hover:text-fg"
						style={{ bottom: trayTop + 8 }}
						onClick={() => {
							holdRow(back.key, back.top, "view");
							setBack(null);
						}}
					>
						<Icon name="undo" size={12} />
						{t("transcript.rail.back")}
					</button>
				)}
				{!atBottom && !quoteBar && !rewind && (
					<button
						type="button"
						aria-label={t("transcript.jumpToEnd")}
						title={t("transcript.jumpToEnd")}
						className="glass pop-in absolute left-1/2 z-20 inline-grid h-7 w-7 -translate-x-1/2 place-items-center rounded-full text-muted hover:text-fg"
						style={{ bottom: trayTop + 8 }}
						onClick={() => jumpToEnd("jump")}
						// 按钮刚好冒在鼠标底下：滚轮照样滚对话
						onWheel={(e) => {
							const el = scrollRef.current;
							if (!el || e.ctrlKey) return;
							el.dispatchEvent(new WheelEvent("wheel", e.nativeEvent));
							el.scrollTop += e.deltaY * (e.deltaMode === 1 ? 16 : 1);
						}}
					>
						<Icon name="arrowDown" size={14} />
					</button>
				)}
			</div>
		</TokenEnvContext.Provider>
	);
});
