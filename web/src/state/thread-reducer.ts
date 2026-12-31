/**
 * 线程视图 reducer（纯函数）：已复制条目 + 实时叠加层 + agent 侧状态（计划 C4「实时缓冲」与「客户端渲染规则」）。
 *
 * - 条目（entries）是持久真相，按 `seq` upsert。
 * - 叠加层只保存尚未被条目覆盖的在途消息与运行中工具：
 *   消息在提交帧（`oryn_entry_committed`）报出的条目 id 入库后清除；工具按 `toolCallId` 匹配 `toolResult` 条目后清除。
 * - `live.reset`：丢弃叠加层，直到下一个 `message_start` 之前只按条目渲染。
 * - 覆盖 omp 全部 33 种会话事件与非会话帧；不认识的帧进调试面板，不丢弃。
 */
import type {
	AgentStatus,
	Entry,
	Orb,
	Schemas,
	Thread,
	WsEntries,
	WsThreadSnapshot,
} from "../api/client";
import { asyncFrameOf } from "../lib/async-jobs";
import type { ContextBreakdown } from "../lib/context-segments";
import {
	filterUnmatchedOptimistic,
	type OptimisticAttachmentMeta,
} from "../lib/queue-message";
import { EMPTY_TRAIL, type SourceTrail, windowTrailAt } from "../lib/turn-role";
import { viewAwaitCallId } from "../lib/view/answer";
import type {
	ExtensionUiRequest,
	ImageContent,
	RpcAvailableSlashCommand,
	RpcBtwHistoryRecord,
	RpcGetQueueResult,
	RpcLoopModeState,
	RpcPlanProposalFrame,
	RpcPromptResultFrame,
	RpcQueuedMessage,
	SessionState,
} from "../omp/types";
import { isRecord } from "../tool-render/util";
import {
	applyMessageUpdate,
	applyMessageUpdateBatch,
	endLiveMessage,
	frameAt,
	type JsonRecord,
	type LiveMessage,
	startLiveMessage,
} from "./message-builder";
import { type TurnView, trackTurn, UNKNOWN_TURN } from "./running-turn";

const NO_ENTRIES: readonly Entry[] = Object.freeze([]);

/** omp `RpcAgentEvent` 联合里的全部 33 种会话事件。 */
export const SESSION_EVENT_TYPES = [
	"agent_start",
	"agent_end",
	"turn_start",
	"turn_end",
	"message_start",
	"message_update",
	"message_end",
	"tool_execution_start",
	"tool_execution_update",
	"tool_stream_update",
	"tool_execution_end",
	"auto_compaction_start",
	"auto_compaction_end",
	"manual_compaction_start",
	"manual_compaction_end",
	"auto_retry_start",
	"auto_retry_end",
	"cache_warming_start",
	"cache_warming_end",
	"retry_fallback_applied",
	"retry_fallback_succeeded",
	"model_changed",
	"config_warnings_changed",
	"advisor_cost_changed",
	"advisor_yielded",
	"ttsr_triggered",
	"todo_reminder",
	"todo_auto_clear",
	"irc_message",
	"notice",
	"thinking_level_changed",
	"goal_updated",
	"queue_update",
] as const;

/** 记住最近这么多个移走的排队消息：只有正开着的标注器要看。 */
const MAX_QUEUE_REMOVED = 200;

/** 已知但界面不消费的非会话帧（语音、听写、宿主工具等）；记为已识别，不进调试面板。终端帧由 socket 直接交给 `terminalHub`，不经 reducer。 */
const IGNORED_FRAME_TYPES: Record<string, true> = {
	ready: true,
	response: true,
	rpc_chunk: true,
	live_phase: true,
	live_levels: true,
	live_transcript: true,
	live_end: true,
	dictation_state: true,
	dictation_transcript: true,
	dictation_end: true,
	host_dictation_state: true,
	host_dictation_text: true,
	host_dictation_notice: true,
	host_dictation_download: true,
	host_tool_call: true,
	host_tool_cancel: true,
	host_uri_request: true,
	host_uri_cancel: true,
	model_catalog_update: true,
	subagent_event: true,
};

export type OmpFrame = { type: string } & JsonRecord;

export interface LiveTool {
	toolCallId: string;
	toolName: string;
	args?: unknown;
	intent?: string;
	partialResult?: unknown;
	/**
	 * 调用返回之后后台任务按同一 toolCallId 推来的最新一帧（带 `details.async`）。只收返回之后的：返回前的
	 * 进度帧比调用结果旧，不能拿来替换结果（卡片用法见 `withJobFrame`）。
	 */
	jobFrame?: unknown;
	streamUpdate?: unknown;
	result?: unknown;
	isError?: boolean;
	ended: boolean;
	/** 开始执行的时刻（服务端时钟，见 `frameAt`）；不知道时缺失，不拿打开页面的时刻顶替。 */
	startedAt?: number;
}

export interface SubagentLive {
	key: string;
	index: number;
	id?: string;
	agent?: string;
	description?: string;
	task?: string;
	status?: string;
	parentToolCallId?: string;
	/** 嵌套派发时派出它的子 agent 的 registry id；根上缺失。 */
	parentSubagentId?: string;
	sessionFile?: string;
	progress?: JsonRecord;
	/** 与 progress 同一帧的原始压缩位置，由 subagentProgress 一起解析。 */
	compactionBoundaries?: unknown;
	/** 本页收到它最后一帧的时刻（epoch ms）；快照重放出来、时刻未知的缺失（见 `replayedSubagents`）。 */
	updatedAt?: number;
	/**
	 * 这次运行的起跑时刻，在本机时间线上（收到进度帧的时刻减去 Core 给的 `durationMs`），与本机时钟准不准无关；
	 * 没收到过带时长的实时进度帧时缺失。
	 */
	startedAt?: number;
}

export type NoticeLevel = "info" | "warning" | "error";

/** 内联提示的种类（决定显示的标签文案）。 */
export type NoticeKind =
	| "notify"
	| "open_url"
	| "compaction"
	| "compaction_done"
	| "compaction_skipped"
	| "retry_failed"
	| "cache_warming_start"
	| "cache_warming_end"
	| "retry_fallback_applied"
	| "retry_fallback_succeeded"
	| "config_warnings_changed"
	| "ttsr_triggered"
	| "todo_reminder"
	| "irc_message"
	| "notice"
	| "prompt_error"
	| "extension_error"
	| "command_output"
	| "rpc_frame_error";

/** 转录内联提示（瞬态，不落库）。 */
export interface Notice {
	key: string;
	/** 到达时线程的 lastSeq：渲染时插在该序号之后。 */
	afterSeq: number;
	kind: NoticeKind;
	level: NoticeLevel;
	text: string;
	detail?: unknown;
	ts: number;
}

export interface QueueSnapshot {
	steering: string[];
	followUp: string[];
	liveSteered: number;
}

export type QueueLane = "steering" | "followUp";

export interface AsideRow {
	id: string;
	afterSeq: number;
}

function asideRowOf(a: Schemas["ThreadAside"]): AsideRow {
	return { id: a.id, afterSeq: a.afterSeq };
}

/** 本地乐观排队项：用户在忙时发出 steer / follow_up 后立刻在输入坞上方展示，待权威 `queue_update` 接管。 */
export interface OptimisticQueuedMessage {
	id: string;
	lane: QueueLane;
	text: string;
	images?: ImageContent[];
	attachments?: OptimisticAttachmentMeta[];
	/** 提交时刻该 lane 已存在的权威条目 id，防止旧权威项吞掉同正文的新乐观项。 */
	baselineIds?: string[];
	/** 提交时刻该 lane 已存在的权威条目数（旧版纯字符串帧回退用）。 */
	baselineCount?: number;
	timestamp: number;
	/** 命令已应答但尚未被权威帧消解时为真；后续权威帧、用户消息落盘或回合结束会清理它。 */
	settled?: boolean;
	/**
	 * 暂存的消息及其原因。`offline` = 断网时发出、还在本页，恢复连接后按先后发出，之前可以 `cancel`。其余由服务端暂存：`swap` = orb 搬迁（M37）期间发出，显示「搬迁完成后发送」；`restore` = 工作区已保存
	 * （M39）时发出、随即触发恢复，显示「恢复后发送」。不会出现在权威队列里，命令应答（放出并下发）后按普通乐观项清理；
	 * 应答超时或断线时服务端仍持有它，标为 settled，等 user 条目落盘或回合结束清理。
	 */
	held?: HeldReason;
	cancel?: () => void;
}

export type HeldReason = "swap" | "restore" | "offline";

export interface CompactionStatus {
	kind: "auto" | "manual";
	reason?: string;
	action?: string;
	mode?: string;
	/** 自动压缩开始时的 `noticeSeq`：序号更大的提示是这次压缩期间到的。 */
	noticeSeq?: number;
}

export interface RetryStatus {
	attempt: number;
	maxAttempts: number;
	delayMs: number;
	errorMessage: string;
}

export interface DebugFrame {
	key: string;
	ts: number;
	source: string;
	frame: unknown;
}

export interface ThreadViewState {
	threadId: string;
	thread?: Thread;
	orb?: Orb;
	agentStatus: AgentStatus;
	/** agent 还没就绪就退出过，控制面那边会接着重试（磁盘停顿时可能要好几分钟）；就绪后清除。 */
	startSlow: boolean;
	/** 当前回合（停止据此绑定，见 `running-turn.ts`） */
	turn: TurnView;
	entries: Entry[];
	/** 可续传游标：已并入本地的最大条目 seq（不取服务端补发目标）。 */
	lastSeq: number;
	/**
	 * 快照要求整段换掉转录（从头补发、`fullReplay`）而补发的条目还没到：`entries` 暂留换掉之前的旧条目（没有时为空，
	 * 线程页显示加载中），首条补发的 `entries` 消息（可能是零条的收尾消息）或向前翻页落地时一并丢弃，切换线程时不会先闪一下空白。
	 */
	awaitingReplay: boolean;
	/** 服务端转录版本（`thread.snapshot.transcriptRev`）；未知为 null。重订阅时带上，不一致则服务端全量重放。 */
	transcriptRev: number | null;
	/**
	 * 带 `tail` 订阅的补发窗口起点（`thread.snapshot.windowStart`，M19）：seq ≤ windowStart 的条目尚未加载，
	 * 经 REST `before` 向前翻页；0 = 没有开窗或已加载到最早一条。
	 */
	windowStart: number;
	/**
	 * 窗口之前活动分支上的来源轨迹条目（`thread.snapshot.windowTrail`）：向前翻页后按新的 `windowStart` 重新截取。
	 * 没有开窗时为空。
	 */
	windowTrail: readonly Entry[];
	/** 已加载条目之前的来源轨迹（`windowTrailAt(windowTrail, windowStart)`）：回合头 role 判定从它起步。 */
	startTrail: SourceTrail;
	leafEntryId?: string;
	liveMessage: LiveMessage | null;
	/**
	 * 被下一条 `message_start` 顶替、落盘条目还没到的已结束消息（按到达顺序）。帧与条目经两条路送达
	 * （stdout 与会话文件 tail），助手刚说完就紧跟注入消息（顾问建议、迟到诊断等）时，条目往往晚于新消息的帧；
	 * 留在这里继续渲染，条目到了再接替，转录不会先塌掉一整条再长回来。
	 */
	landing: LiveMessage[];
	/**
	 * 条目 seq → 它接替的在途消息行键（`LiveMessage.rowKey`）。虚拟列表按行键缓存测得的高度：换成 `e<seq>` 会按估高重挂载，
	 * 读到上方时视口被测高补偿整段推走；沿用在途行键则原地交接。
	 */
	rowKeys: Record<number, string>;
	/** 下一条在途消息的行键序号（`live-<n>`）：只增不减，快照与转录重置也不回绕，保证与 `rowKeys` 里沿用的旧键不撞。 */
	liveSerial: number;
	liveTools: Record<string, LiveTool>;
	liveToolOrder: string[];
	/** `live.reset` 之后、下一个 `message_start` 之前为真。 */
	liveSuppressed: boolean;
	/** 已见 `agent_start` 且尚无终结的 `agent_end`。 */
	running: boolean;
	state: SessionState | null;
	/**
	 * 回合进行中按帧拉取的 `get_context_report` 分项（与同一次拉取写回的 `state.contextUsage` 成对）；
	 * 其 `usedTokens` 不等于当前 `state.contextUsage.tokens` 时已过时，由信息面板自行重取。
	 */
	contextBreakdown: ContextBreakdown | null;
	queue: QueueSnapshot | null;
	/** 最近一次 `queue_update`（新版对象格式）或 `get_queue` 结果（带 id，可编辑 / 移动 / 删除）。 */
	queueItems: RpcGetQueueResult | null;
	/** 主人（在任何一处）从排队区移走的消息 id：离开了排队区、但不是被 agent 读走的 */
	queueRemoved: readonly string[];
	/** 已发出、等待服务端 `queue_update` 接管的本地乐观排队项。 */
	optimisticQueue: OptimisticQueuedMessage[];
	pendingUi: ExtensionUiRequest[];
	/** 快照带来的、最近被受理的作答：确认刷新前提交的回答有没有送达 */
	answeredUi: readonly { requestId: string; key?: string }[];
	statuses: Record<string, string>;
	widgets: Record<
		string,
		{ lines: string[]; placement: "aboveEditor" | "belowEditor" }
	>;
	planProposal: RpcPlanProposalFrame | null;
	/** 控制面受理了、还没写给 agent 的消息（见 `waiting.ts`） */
	waiting: readonly Schemas["WaitingMessage"][];
	subagents: Record<string, SubagentLive>;
	notices: Notice[];
	/** 旁问的内容，按 id；回答按增量变化，卡片各自订阅。 */
	asides: Record<string, Schemas["ThreadAside"]>;
	/** 旁问在转录里的位置：只在多出一条时换引用，回答变化不重算历史行。 */
	asideRows: readonly AsideRow[];
	compaction: CompactionStatus | null;
	retry: RetryStatus | null;
	/** 最近一次 orb 从非 ready 恢复到 ready 的递增代数（供缓存的只读 RPC 在解冻后刷新）。 */
	orbResumeRev: number;
	/** 活动快照（get_subagents / get_jobs）该重取的次数：live.reset、每份 thread.snapshot、agent 转为就绪、orb 恢复时递增。 */
	activityRev: number;
	/** 最近一次得知 agent 进程结束的本地时刻（毫秒，0 = 没有）：不晚于它取到的活动快照来自已结束的进程，作废。 */
	procEndedAt: number;
	commands: RpcAvailableSlashCommand[] | null;
	btw: Record<string, RpcBtwHistoryRecord>;
	/** btw topic 的展示顺序：与 Core `get_btw_history` 和 TUI 一致，按 createdAt 新的在前（同时刻按 id 升序）。 */
	btwOrder: string[];
	loopMode: RpcLoopModeState | null;
	/** 最近一次 get/set_vibe_mode 的结果；未知为 null。 */
	vibeEnabled: boolean | null;
	lastPromptResult: RpcPromptResultFrame | null;
	/** omp 侧 `set_editor_text` 请求；nonce 变化时输入区应用之。 */
	editorText: { text: string; prepend: boolean; nonce: number } | null;
	/** 下一条用户消息的预测（`oryn_composer_prediction`），按可能性从高到低；空数组表示无预测。是否显示由输入区按草稿决定。 */
	composerPrediction: string[];
	snapshotReceived: boolean;
	debug: DebugFrame[];
	noticeSeq: number;
}

const MAX_NOTICES = 200;
const MAX_DEBUG = 200;
/** Core 换下一种压缩方法时，结束帧说明的固定结尾（Smolscan 用短的那句）；帧里没有单独的字段，认不出来就仍按失败显示。 */
const TRYING_NEXT_COMPACTION =
	/; trying the next (?:preferred compaction )?method\.$/;

/** 需要弹出对话框并等待应答的 UI 请求方法。 */
export const DIALOG_UI_METHODS: Record<string, true> = {
	select: true,
	confirm: true,
	input: true,
	editor: true,
	ask: true,
	askDialog: true,
	form: true,
};

export function initialThreadState(threadId: string): ThreadViewState {
	return {
		threadId,
		agentStatus: "none",
		startSlow: false,
		turn: UNKNOWN_TURN,
		entries: [],
		lastSeq: 0,
		awaitingReplay: false,
		transcriptRev: null,
		...windowFields(0, NO_ENTRIES),
		liveMessage: null,
		landing: [],
		rowKeys: {},
		liveSerial: 0,
		liveTools: {},
		liveToolOrder: [],
		liveSuppressed: false,
		running: false,
		state: null,
		contextBreakdown: null,
		queue: null,
		queueItems: null,
		queueRemoved: [],
		optimisticQueue: [],
		answeredUi: [],
		pendingUi: [],
		statuses: {},
		widgets: {},
		planProposal: null,
		waiting: [],
		subagents: {},
		notices: [],
		asides: {},
		asideRows: [],
		compaction: null,
		retry: null,
		orbResumeRev: 0,
		activityRev: 0,
		procEndedAt: 0,
		commands: null,
		btw: {},
		btwOrder: [],
		loopMode: null,
		vibeEnabled: null,
		lastPromptResult: null,
		editorText: null,
		composerPrediction: [],
		snapshotReceived: false,
		debug: [],
		noticeSeq: 0,
	};
}

function str(v: unknown): string | undefined {
	return typeof v === "string" ? v : undefined;
}

function num(v: unknown): number | undefined {
	return typeof v === "number" && Number.isFinite(v) ? v : undefined;
}

function pushNotice(
	s: ThreadViewState,
	kind: NoticeKind,
	level: NoticeLevel,
	text: string,
	detail?: unknown,
	now = Date.now(),
): ThreadViewState {
	const n = s.noticeSeq + 1;
	const notice: Notice = {
		key: `n${n}`,
		afterSeq: s.lastSeq,
		kind,
		level,
		text,
		detail,
		ts: now,
	};
	const notices = [...s.notices, notice];
	if (notices.length > MAX_NOTICES)
		notices.splice(0, notices.length - MAX_NOTICES);
	return { ...s, notices, noticeSeq: n };
}

/**
 * 压缩完成。写了压缩条目的方法由那一条说明，这里不再插提示，免得同一次压缩显示两行。
 * Spotlight / Shake 只裁剪工具输出、不写压缩条目，要靠提示告诉主人：自动时不带 `result`，
 * 手动时 `result` 是临时拼的，方法写在 `details.method`。
 */
function compactionDone(s: ThreadViewState, f: JsonRecord): ThreadViewState {
	const result = isRecord(f.result) ? f.result : undefined;
	const method = isRecord(result?.details) ? result.details.method : undefined;
	return result && method !== "spotlight" && method !== "shake"
		? s
		: pushNotice(s, "compaction_done", "info", "", f);
}

function pushDebug(
	s: ThreadViewState,
	source: string,
	frame: unknown,
): ThreadViewState {
	const n = s.noticeSeq + 1;
	const debug = [...s.debug, { key: `d${n}`, ts: Date.now(), source, frame }];
	if (debug.length > MAX_DEBUG) debug.splice(0, debug.length - MAX_DEBUG);
	return { ...s, debug, noticeSeq: n };
}

/** btw topic 按 createdAt 新的在前排序（同时刻按 id 升序），与 Core 的历史顺序一致。 */
function btwOrderOf(btw: Record<string, RpcBtwHistoryRecord>): string[] {
	return Object.values(btw)
		.sort((a, b) => b.createdAt - a.createdAt || a.id.localeCompare(b.id))
		.map((r) => r.id);
}

/**
 * 叠加层的工具只由 `tool_execution_start`（`ended: false`）开。没见过 start 的帧里，只收后台任务在调用结束后按原 toolCallId
 * 继续推的进度（`details.async`，Core `onDetachedToolUpdate`）：记进 `liveTools` 给任务视图（`mergeJobs`）取输出尾巴与终态，
 * 但不进 `liveToolOrder`，调用不在已加载的条目里时也不会在转录末尾开一张运行中的卡。其余的（`live.reset` 丢掉 start 的调用
 * 等）一律丢弃：开出来的卡等不到结果，会一直显示运行中（与服务端 `Live` 的槽位同一规则）。
 */
function setTool(
	s: ThreadViewState,
	id: string,
	patch: Partial<LiveTool> & { toolName?: string },
): ThreadViewState {
	const prev = s.liveTools[id];
	const detached =
		!prev &&
		patch.ended !== false &&
		isRecord(patch.partialResult) &&
		asyncFrameOf(patch.partialResult.details) !== null;
	if (!prev && patch.ended !== false && !detached) return s;
	const tool: LiveTool = {
		toolCallId: id,
		toolName: patch.toolName ?? prev?.toolName ?? "tool",
		ended: false,
		...prev,
		...patch,
	};
	const liveToolOrder =
		prev || detached ? s.liveToolOrder : [...s.liveToolOrder, id];
	return { ...s, liveTools: { ...s.liveTools, [id]: tool }, liveToolOrder };
}

function removeTools(s: ThreadViewState, ids: Set<string>): ThreadViewState {
	if (ids.size === 0) return s;
	let changed = false;
	const liveTools = { ...s.liveTools };
	for (const id of ids) {
		if (liveTools[id]) {
			delete liveTools[id];
			changed = true;
		}
	}
	// 父工具清除时一并清掉其子 agent
	let subagents = s.subagents;
	for (const [k, sub] of Object.entries(s.subagents)) {
		if (sub.parentToolCallId && ids.has(sub.parentToolCallId)) {
			if (subagents === s.subagents) subagents = { ...s.subagents };
			delete subagents[k];
			changed = true;
		}
	}
	if (!changed) return s;
	return {
		...s,
		liveTools,
		liveToolOrder: s.liveToolOrder.filter((id) => liveTools[id]),
		subagents,
	};
}

export function messageOf(entry: Entry): JsonRecord | null {
	const p = entry.payload;
	if (entry.type !== "message" || !isRecord(p) || !isRecord(p.message))
		return null;
	return p.message;
}

/**
 * 该条目是否接替了叠加层里的在途消息：只认提交帧（`oryn_entry_committed`）报给该消息的条目 id，且条目在主会话文件里
 * （`file` 不含 `/`，与 `transcript.ts` 的 `isMainFile` 同一规则；那边反向 import 本文件，这里内联）。
 */
export function entryCoversMessage(
	entry: Entry,
	live: Pick<LiveMessage, "entryId">,
): boolean {
	return (
		live.entryId !== undefined &&
		entry.entryId === live.entryId &&
		!entry.file.includes("/")
	);
}

/** 该条目若是 toolResult，返回其 toolCallId。 */
export function toolResultIdOf(entry: Entry): string | undefined {
	const m = messageOf(entry);
	if (m?.role !== "toolResult") return undefined;
	return str(m.toolCallId);
}

/** 该条目落定了主会话的哪次调用：叠加层里的工具都属于主会话，子 agent 会话里编号相同的结果不算。 */
function mainToolResultIdOf(entry: Entry): string | undefined {
	return entry.file.includes("/") ? undefined : toolResultIdOf(entry);
}

export function strictlyOrdered(entries: Entry[], prev = -Infinity): boolean {
	for (const e of entries) {
		if (e.seq <= prev) return false;
		prev = e.seq;
	}
	return true;
}

/** 持久段按 seq 排序；交接行键仍要按原到达顺序处理，不能原地排 incoming。 */
function mergedEntries(entries: Entry[], incoming: Entry[]): Entry[] {
	const ordered = strictlyOrdered(incoming);
	const sorted = ordered
		? incoming
		: incoming.toSorted((a, b) => a.seq - b.seq);
	// 纯追加与原来一样保留批内同 seq 的到达顺序。
	if ((sorted[0]?.seq ?? 0) > (entries.at(-1)?.seq ?? 0))
		return entries.concat(sorted);

	// 前插和重叠页都要消解两侧的重复 seq，后到的覆盖先到的。
	if (
		ordered &&
		(sorted.at(-1)?.seq ?? 0) < (entries[0]?.seq ?? 0) &&
		strictlyOrdered(entries)
	)
		return sorted.concat(entries);

	const out: Entry[] = [];
	let i = 0;
	let j = 0;
	let old = entries[i];
	let fresh = sorted[j];
	for (;;) {
		let next: Entry;
		if (old && (!fresh || old.seq <= fresh.seq)) {
			next = old;
			old = entries[++i];
		} else if (fresh) {
			next = fresh;
			fresh = sorted[++j];
		} else break;
		if (out.at(-1)?.seq === next.seq) out[out.length - 1] = next;
		else out.push(next);
	}
	return out;
}

/** 合并一批条目（按 seq upsert，保持有序），并清除被覆盖的叠加层。 */
export function mergeEntries(
	s: ThreadViewState,
	incoming: Entry[],
): ThreadViewState {
	if (incoming.length === 0) return s;
	const entries = mergedEntries(s.entries, incoming);
	// 历史回放通常没有叠加层。后台工具可不在 liveToolOrder 中，子 agent 也可单独存在。
	if (
		!s.liveMessage &&
		s.landing.length === 0 &&
		Object.keys(s.liveTools).length === 0 &&
		Object.keys(s.subagents).length === 0
	)
		return { ...s, entries };
	let toolIds: Set<string> | undefined;
	// 条目按落盘顺序到达：盖住第 i 条在途消息时，它之前的已结束消息要么已被盖住，要么不会再落盘，一并清掉
	const inflight = s.liveMessage ? [...s.landing, s.liveMessage] : s.landing;
	let covered = -1;
	let rowKeys: Record<number, string> | null = null;
	for (const e of incoming) {
		for (let i = inflight.length - 1; i > covered; i--) {
			const m = inflight[i];
			if (m && entryCoversMessage(e, m)) {
				covered = i;
				rowKeys ??= { ...s.rowKeys };
				rowKeys[e.seq] = m.rowKey;
				break;
			}
		}
		const tid = mainToolResultIdOf(e);
		if (tid) {
			toolIds ??= new Set();
			toolIds.add(tid);
		}
	}
	const next = {
		...s,
		entries,
		landing: covered >= 0 ? s.landing.slice(covered + 1) : s.landing,
		liveMessage: covered >= s.landing.length ? null : s.liveMessage,
		rowKeys: rowKeys ?? s.rowKeys,
	};
	return toolIds ? removeTools(next, toolIds) : next;
}

/**
 * 提交帧（`oryn_entry_committed`）：在途消息 `messageId` 已落盘为条目 `entryId`。条目还没到（常见顺序）就给消息记上
 * `entryId`，由 `mergeEntries` 交接；条目已先到就立即交接，规则与 `mergeEntries` 相同——条目按落盘顺序到达，
 * 它之前的已结束消息要么已被接替，要么不会再落盘，一并清掉。消息已不在叠加层（被 `live.reset` 清掉、被
 * 快照重建）时什么都不做。
 */
function applyEntryCommitted(
	s: ThreadViewState,
	messageId: string | undefined,
	entryId: string | undefined,
): ThreadViewState {
	if (!messageId || !entryId) return s;
	const inflight = s.liveMessage ? [...s.landing, s.liveMessage] : s.landing;
	let i = inflight.length - 1;
	while (i >= 0 && inflight[i]?.messageId !== messageId) i--;
	const m = inflight[i];
	if (!m) return s;
	const tagged = { ...m, entryId };
	let entry: Entry | undefined;
	for (let j = s.entries.length - 1; j >= 0 && !entry; j--) {
		const e = s.entries[j];
		if (e && entryCoversMessage(e, tagged)) entry = e;
	}
	const isLive = i >= s.landing.length;
	if (!entry)
		return isLive
			? { ...s, liveMessage: tagged }
			: { ...s, landing: s.landing.map((l, j) => (j === i ? tagged : l)) };
	return {
		...s,
		landing: s.landing.slice(i + 1),
		liveMessage: isLive ? null : s.liveMessage,
		rowKeys: { ...s.rowKeys, [entry.seq]: m.rowKey },
	};
}

/**
 * 应用一批条目。游标只推进到实际并入的最大 seq：补发分批时若在中途断线，
 * 重连后的 `afterSeq` 不会越过尚未收到的批次。
 */
export function applyEntries(
	s: ThreadViewState,
	msg: Pick<WsEntries, "entries" | "leafEntryId">,
): ThreadViewState {
	const next = mergeEntries(dropStaleEntries(s), msg.entries);
	// 更早页可能先于补发到达，不能用已合并数组的末条来推进续传游标。
	let lastSeq = next.lastSeq;
	for (const e of msg.entries) if (e.seq > lastSeq) lastSeq = e.seq;
	const optimisticQueue =
		next.optimisticQueue.some((o) => o.settled) &&
		msg.entries.some((e) => messageOf(e)?.role === "user")
			? next.optimisticQueue.filter((o) => !o.settled)
			: next.optimisticQueue;
	return {
		...next,
		lastSeq,
		leafEntryId: msg.leafEntryId ?? next.leafEntryId,
		optimisticQueue,
	};
}

/** 补发的条目到了：丢弃快照暂留的旧条目（见 `awaitingReplay`）。 */
function dropStaleEntries(s: ThreadViewState): ThreadViewState {
	if (!s.awaitingReplay) return s;
	return { ...s, entries: [], rowKeys: {}, awaitingReplay: false };
}

/**
 * 并入更早的一页条目（REST `entries?before=`，M19）。`lastSeq` 不变（续传游标只看补发进度）；
 * `windowStart` 更新为页内最小 seq 减一，翻到头（`hasMore` 为假）时置 0。
 */
export function prependEntries(
	s: ThreadViewState,
	page: { entries: Entry[]; hasMore: boolean },
): ThreadViewState {
	const next = mergeEntries(dropStaleEntries(s), page.entries);
	let windowStart = 0;
	if (page.hasMore && page.entries.length > 0) {
		let min = Infinity;
		for (const e of page.entries) min = Math.min(min, e.seq);
		windowStart = min - 1;
	}
	return { ...next, ...windowFields(windowStart, s.windowTrail) };
}

/** 窗口三项：起点、窗口前的来源轨迹条目与由它们算出的轨迹初值；起点为 0 时一并清空。 */
function windowFields(
	windowStart: number,
	windowTrail: readonly Entry[],
): Pick<ThreadViewState, "windowStart" | "windowTrail" | "startTrail"> {
	if (windowStart <= 0)
		return { windowStart: 0, windowTrail: NO_ENTRIES, startTrail: EMPTY_TRAIL };
	return {
		windowStart,
		windowTrail,
		startTrail: windowTrailAt(windowTrail, windowStart),
	};
}

/** `transcript.reset`：服务端重写了转录，丢弃本地条目，随后以 `afterSeq=0` 重新订阅。 */
export function applyTranscriptReset(
	s: ThreadViewState,
	transcriptRev: number,
): ThreadViewState {
	return {
		...s,
		entries: [],
		lastSeq: 0,
		awaitingReplay: false,
		transcriptRev,
		...windowFields(0, NO_ENTRIES),
		rowKeys: {},
	};
}

/** `plan.resolved`：计划提案已被任一客户端处理。 */
export function applyPlanResolved(s: ThreadViewState): ThreadViewState {
	return s.planProposal ? { ...s, planProposal: null } : s;
}

interface ParsedQueueLane {
	texts: string[];
	/** 当且仅当该路所有元素均为带 id 的对象（或为空数组）时非空；旧版纯字符串数组时为 null。 */
	items: RpcQueuedMessage[] | null;
}

function parseQueueLane(raw: unknown): ParsedQueueLane {
	if (!Array.isArray(raw)) return { texts: [], items: null };
	if (raw.length === 0) return { texts: [], items: [] };
	const texts: string[] = [];
	const items: RpcQueuedMessage[] = [];
	let allObjects = true;
	for (const x of raw) {
		if (typeof x === "string") {
			texts.push(x);
			allObjects = false;
			continue;
		}
		if (isRecord(x) && typeof x.text === "string") {
			texts.push(x.text);
			if (typeof x.id === "string" && x.id) {
				const images = Array.isArray(x.images)
					? (x.images as ImageContent[])
					: undefined;
				items.push({
					id: x.id,
					text: x.text,
					...(images && images.length > 0 ? { images } : {}),
					editable: x.editable === true,
					timestamp: num(x.timestamp) ?? 0,
				});
			} else {
				allObjects = false;
			}
		}
	}
	return { texts, items: allObjects ? items : null };
}

function queueFrom(frame: JsonRecord): QueueSnapshot {
	const steering = parseQueueLane(frame.steering);
	const followUp = parseQueueLane(frame.followUp);
	return {
		steering: steering.texts,
		followUp: followUp.texts,
		liveSteered: num(frame.liveSteered) ?? 0,
	};
}

/** 新版 omp `queue_update` 直接携带 `SessionQueuedMessage[]`（带 id / editable），无需再等 `get_queue`。 */
function queueItemsFrom(frame: JsonRecord): RpcGetQueueResult | null {
	const steering = parseQueueLane(frame.steering);
	const followUp = parseQueueLane(frame.followUp);
	if (steering.items === null || followUp.items === null) return null;
	return { steering: steering.items, followUp: followUp.items };
}

/** 权威 `queue_update` 到达后，仅用新出现的权威项（按正文 + 附件身份）消解乐观项，避免旧项误删在途消息。 */
function reconcileOptimisticQueue(
	optimistic: readonly OptimisticQueuedMessage[],
	authoritative: QueueSnapshot,
	authoritativeItems: RpcGetQueueResult | null,
): OptimisticQueuedMessage[] {
	if (optimistic.length === 0) return [];
	const steering = filterUnmatchedOptimistic(
		optimistic.filter((o) => o.lane === "steering"),
		authoritativeItems?.steering ?? null,
		authoritative.steering,
		{ dropSettled: true },
	);
	const followUp = filterUnmatchedOptimistic(
		optimistic.filter((o) => o.lane === "followUp"),
		authoritativeItems?.followUp ?? null,
		authoritative.followUp,
		{ dropSettled: true },
	);
	if (steering.length === 0 && followUp.length === 0) return [];
	const keepIds = new Set([
		...steering.map((o) => o.id),
		...followUp.map((o) => o.id),
	]);
	return optimistic.filter((o) => keepIds.has(o.id));
}

/** 帧在路上的快慢会让每帧算出的起跑时刻差几百毫秒；差得不多就沿用上一次的，读数才不会来回跳。 */
const START_JITTER_MS = 2000;

function subagentStart(
	prev: number | undefined,
	progress: JsonRecord,
	now: number,
): number | undefined {
	const ms = num(progress.durationMs);
	if (ms === undefined || ms < 0) return prev;
	const at = now - ms;
	return prev !== undefined && Math.abs(at - prev) < START_JITTER_MS
		? prev
		: at;
}

function upsertSubagent(
	s: ThreadViewState,
	payload: unknown,
	kind: "lifecycle" | "progress",
): ThreadViewState {
	if (!isRecord(payload)) return s;
	const index = num(payload.index) ?? 0;
	// 按 id 区分：`index` 只是在所属 task 调用里的序号，嵌套派发的子 agent 会与根上的同号（progress 帧的 id 在 `progress.id`）
	const id =
		str(payload.id) ??
		(isRecord(payload.progress) ? str(payload.progress.id) : undefined);
	const key = id ?? String(index);
	const prev = s.subagents[key];
	const now = Date.now();
	const progress =
		kind === "progress" && isRecord(payload.progress)
			? payload.progress
			: undefined;
	const sub: SubagentLive = {
		key,
		index,
		...prev,
		// 每一帧都刷新：信息面板按它判断子 agent 结束（或复活后再结束）多久了
		updatedAt: now,
		startedAt: progress
			? subagentStart(prev?.startedAt, progress, now)
			: prev?.startedAt,
		id: id ?? prev?.id,
		agent: str(payload.agent) ?? prev?.agent,
		description: str(payload.description) ?? prev?.description,
		task: str(payload.task) ?? prev?.task,
		parentToolCallId: str(payload.parentToolCallId) ?? prev?.parentToolCallId,
		parentSubagentId: str(payload.parentSubagentId) ?? prev?.parentSubagentId,
		sessionFile: str(payload.sessionFile) ?? prev?.sessionFile,
		status:
			kind === "lifecycle"
				? (str(payload.status) ?? prev?.status)
				: (prev?.status ?? "started"),
		progress: progress ?? prev?.progress,
		compactionBoundaries: progress
			? payload.compactionBoundaries
			: prev?.compactionBoundaries,
	};
	return { ...s, subagents: { ...s.subagents, [key]: sub } };
}

function handleUiRequest(
	s: ThreadViewState,
	frame: JsonRecord,
): ThreadViewState {
	const req = frame as unknown as ExtensionUiRequest;
	switch (req.method) {
		case "cancel":
			return {
				...s,
				pendingUi: s.pendingUi.filter((r) => r.id !== req.targetId),
			};
		case "notify":
			return pushNotice(s, "notify", req.notifyType ?? "info", req.message);
		case "setStatus": {
			const statuses = { ...s.statuses };
			if (req.statusText) statuses[req.statusKey] = req.statusText;
			else delete statuses[req.statusKey];
			return { ...s, statuses };
		}
		case "setWidget": {
			const widgets = { ...s.widgets };
			if (req.widgetLines && req.widgetLines.length > 0) {
				widgets[req.widgetKey] = {
					lines: req.widgetLines,
					placement: req.widgetPlacement ?? "aboveEditor",
				};
			} else delete widgets[req.widgetKey];
			return { ...s, widgets };
		}
		case "setTitle":
			// 标题由控制面随 session_info_update 同步到线程，这里不处理
			return s;
		case "setWorkingMessage":
		case "setPanel":
			// 扩展改 TUI 的「工作中」文案与页眉 / 页脚面板，Web 没有对应界面，不处理
			return s;
		case "customView":
			// 扩展自绘视图：只在 terminal_configure.nativeCustom 开启时发出，Oryn 不开启
			return s;
		case "searchSelect":
			// 边输入边查询的选择框：只在 set_ask_dialog{searchSelect: true} 时发出，Oryn 不开启
			return s;
		case "set_editor_text":
			return {
				...s,
				editorText: {
					text: req.text,
					prepend: req.prepend === true,
					nonce: (s.editorText?.nonce ?? 0) + 1,
				},
			};
		case "open_url":
			return pushNotice(s, "open_url", "info", req.instructions ?? req.url, {
				url: req.launchUrl ?? req.url,
			});
		default:
			if (DIALOG_UI_METHODS[req.method]) {
				if (s.pendingUi.some((r) => r.id === req.id)) return s;
				return { ...s, pendingUi: [...s.pendingUi, req] };
			}
			return pushDebug(s, "frame", frame);
	}
}

/** 新回合或压缩开始：发送前的那次压缩已经执行或不再欠着，标记立即撤下（回合结束重取 state 再给出新的判定）。 */
function withoutPendingCompaction(
	state: ThreadViewState["state"],
): ThreadViewState["state"] {
	return state?.pendingColdCompaction
		? { ...state, pendingColdCompaction: null }
		: state;
}

/** 应用一条实时 omp 帧。 */
export function applyFrame(
	s: ThreadViewState,
	frame: OmpFrame,
): ThreadViewState {
	const f = frame as JsonRecord;
	switch (frame.type) {
		// ---- 会话事件（33 种） ----
		case "agent_start":
			// 新一轮开始：上一轮的输入预测作废
			return {
				...s,
				state: withoutPendingCompaction(s.state),
				running: true,
				lastPromptResult: null,
				composerPrediction: [],
			};
		case "agent_end":
			// isTerminal === false：仍有续跑或异步投递
			return f.isTerminal !== false
				? {
						...s,
						running: false,
						retry: null,
						optimisticQueue: s.optimisticQueue.filter((o) => !o.settled),
					}
				: s;
		case "turn_start":
		case "turn_end":
			return s;
		case "message_start": {
			// 被顶替的上一条：已结束、可能进转录（toolResult 不渲染）、还没被已入库条目接替的留到 landing
			const prev = s.liveMessage;
			const landing =
				prev?.ended &&
				prev.role !== "toolResult" &&
				(prev.entryId === undefined ||
					!s.entries.some((e) => entryCoversMessage(e, prev)))
					? [...s.landing, prev]
					: s.landing;
			return {
				...s,
				liveMessage: startLiveMessage(f, `live-${s.liveSerial}`),
				liveSerial: s.liveSerial + 1,
				landing,
				liveSuppressed: false,
			};
		}
		case "message_update":
		case "message_end": {
			if (s.liveSuppressed) return s;
			// 没有 message_start 就到的增量 / 结束帧：按本帧开一条，同样占一个行键序号
			const live = s.liveMessage ?? startLiveMessage(f, `live-${s.liveSerial}`);
			return {
				...s,
				liveMessage:
					frame.type === "message_end"
						? endLiveMessage(live, f)
						: applyMessageUpdate(live, f),
				liveSerial: s.liveMessage ? s.liveSerial : s.liveSerial + 1,
			};
		}
		case "tool_execution_start": {
			const id = str(f.toolCallId);
			if (!id) return s;
			return setTool(s, id, {
				toolName: str(f.toolName),
				args: f.args,
				intent: str(f.intent),
				startedAt: frameAt(f),
				ended: false,
			});
		}
		case "tool_execution_update": {
			const id = str(f.toolCallId);
			if (!id) return s;
			const patch: Partial<LiveTool> = {
				toolName: str(f.toolName),
				partialResult: f.partialResult,
			};
			if (f.args !== undefined) patch.args = f.args;
			// 调用已返回（或本页没见过它的 start，只能是返回后的后台帧；结果入库清掉槽位后由这种帧新建的槽位
			// 没有 ended，靠已有的 jobFrame 认出）：记为任务的最新一帧
			const prev = s.liveTools[id];
			if (
				(!prev || prev.ended || prev.jobFrame !== undefined) &&
				isRecord(f.partialResult) &&
				asyncFrameOf(f.partialResult.details) !== null
			)
				patch.jobFrame = f.partialResult;
			return setTool(s, id, patch);
		}
		case "tool_stream_update": {
			const id = str(f.toolCallId);
			if (!id) return s;
			return setTool(s, id, {
				toolName: str(f.toolName),
				streamUpdate: f.update,
			});
		}
		case "tool_execution_end": {
			const id = str(f.toolCallId);
			if (!id) return s;
			return setTool(s, id, {
				toolName: str(f.toolName),
				result: f.result,
				isError: f.isError === true,
				ended: true,
			});
		}
		case "auto_compaction_start":
			return {
				...s,
				state: withoutPendingCompaction(s.state),
				compaction: {
					kind: "auto",
					reason: str(f.reason),
					action: str(f.action),
					noticeSeq: s.noticeSeq,
				},
			};
		case "auto_compaction_end": {
			const next = {
				...s,
				state: withoutPendingCompaction(s.state),
				compaction: null,
			};
			if (f.aborted === true)
				return pushNotice(
					next,
					"compaction",
					"warning",
					str(f.errorMessage) ?? "",
					f,
				);
			const error = str(f.errorMessage);
			if (error) {
				// 换下一种方法时 Core 会先发一条同文的通知，再发这个结束帧：只留通知那一行。
				// 只认这次压缩开始之后到的压缩通知：更早的同文通知说的是上一次，不能顶替这次的失败
				const last = s.notices.at(-1);
				const startedAt = s.compaction?.noticeSeq;
				if (
					startedAt !== undefined &&
					s.noticeSeq > startedAt &&
					last?.kind === "notice" &&
					last.text === error &&
					isRecord(last.detail) &&
					last.detail.source === "compaction"
				)
					return next;
				// 有的路径不发通知、只发结束帧；还会换下一种方法，这次压缩就还没有失败
				return TRYING_NEXT_COMPACTION.test(error)
					? pushNotice(next, "notice", "warning", error, f)
					: pushNotice(next, "compaction", "error", error, f);
			}
			// 没有可压的内容或前提不满足：上下文没变，不说「已压缩」
			return f.skipped === true && !isRecord(f.result)
				? next
				: compactionDone(next, f);
		}
		case "manual_compaction_start":
			return { ...s, compaction: { kind: "manual", mode: str(f.mode) } };
		case "manual_compaction_end": {
			const next = { ...s, compaction: null };
			if (f.skipped === true)
				return pushNotice(
					next,
					"compaction_skipped",
					"info",
					str(f.errorMessage) ?? "",
					f,
				);
			if (f.aborted === true)
				return pushNotice(
					next,
					"compaction",
					"warning",
					str(f.errorMessage) ?? "",
					f,
				);
			if (str(f.errorMessage))
				return pushNotice(
					next,
					"compaction",
					"error",
					str(f.errorMessage) ?? "",
					f,
				);
			return compactionDone(next, f);
		}
		case "auto_retry_start":
			return {
				...s,
				retry: {
					attempt: num(f.attempt) ?? 1,
					maxAttempts: num(f.maxAttempts) ?? 1,
					delayMs: num(f.delayMs) ?? 0,
					errorMessage: str(f.errorMessage) ?? "",
				},
			};
		case "auto_retry_end": {
			const next = { ...s, retry: null };
			return f.success === true
				? next
				: pushNotice(next, "retry_failed", "error", str(f.finalError) ?? "", f);
		}
		case "cache_warming_start":
			return pushNotice(
				s,
				"cache_warming_start",
				"info",
				`${str(f.provider) ?? ""}/${str(f.model) ?? ""}`,
				f,
			);
		case "cache_warming_end":
			return pushNotice(
				s,
				"cache_warming_end",
				f.outcome === "error" ? "warning" : "info",
				str(f.outcome) ?? "",
				f,
			);
		case "retry_fallback_applied":
			return pushNotice(
				s,
				"retry_fallback_applied",
				"warning",
				`${str(f.from) ?? ""} → ${str(f.to) ?? ""}`,
				f,
			);
		case "retry_fallback_succeeded":
			return pushNotice(
				s,
				"retry_fallback_succeeded",
				"info",
				str(f.model) ?? "",
				f,
			);
		case "model_changed":
		case "advisor_cost_changed":
		case "advisor_yielded":
			return s;
		case "config_warnings_changed":
			return pushNotice(s, "config_warnings_changed", "warning", "", f);
		case "ttsr_triggered": {
			const rules = Array.isArray(f.rules) ? f.rules : [];
			const names = rules
				.map((r) => (isRecord(r) ? (str(r.name) ?? "") : ""))
				.filter(Boolean);
			return pushNotice(s, "ttsr_triggered", "info", names.join(", "), f);
		}
		case "todo_reminder":
			return pushNotice(
				s,
				"todo_reminder",
				"info",
				`${num(f.attempt) ?? 0}/${num(f.maxAttempts) ?? 0}`,
				f,
			);
		case "todo_auto_clear":
			return s.state ? { ...s, state: { ...s.state, todoPhases: [] } } : s;
		case "irc_message": {
			const m = isRecord(f.message) ? f.message : {};
			// 与 omp 一致：`display: false` 的记录（父 agent 的 steer，随后以用户消息卡片出现）不画
			if (m.display === false) return s;
			const content = m.content;
			const text =
				typeof content === "string"
					? content
					: Array.isArray(content)
						? content
								.map((b) =>
									isRecord(b) && typeof b.text === "string" ? b.text : "",
								)
								.filter(Boolean)
								.join("\n")
						: "";
			return pushNotice(s, "irc_message", "info", text, f);
		}
		case "oryn_aside": {
			const aside = f.aside as Schemas["ThreadAside"] | undefined;
			if (!aside?.id) return s;
			return {
				...s,
				asides: { ...s.asides, [aside.id]: aside },
				asideRows: s.asides[aside.id]
					? s.asideRows
					: [...s.asideRows, asideRowOf(aside)],
			};
		}
		case "oryn_aside_delta": {
			const aside = s.asides[str(f.id) ?? ""];
			if (!aside) return s;
			const answer = aside.answer + (str(f.delta) ?? "");
			return {
				...s,
				asides: { ...s.asides, [aside.id]: { ...aside, answer } },
			};
		}
		case "notice": {
			// omp 的工具挂载变动提示（旧版 `xdev` / 新版 `toolCommands`）只是罗列工具名，对人没有信息量；
			// 模型照样会随下一条 prompt 得知变动，这里不进转录
			if (f.source === "xdev" || f.source === "toolCommands") return s;
			const level =
				f.level === "warning" || f.level === "error" ? f.level : "info";
			return pushNotice(s, "notice", level, str(f.message) ?? "", f);
		}
		case "thinking_level_changed": {
			if (!s.state) return s;
			const nextEffective =
				(f.resolved as SessionState["thinkingLevel"]) ??
				(f.thinkingLevel as SessionState["thinkingLevel"]) ??
				s.state.thinkingLevel;
			// 上游事件只在配置值与生效值不同（如 auto）时附带 configured；切回具体档位时省略它。
			const nextConfigured =
				(f.configured as SessionState["thinkingConfigured"]) ??
				(f.thinkingLevel as SessionState["thinkingConfigured"]) ??
				s.state.thinkingConfigured;
			return {
				...s,
				state: {
					...s.state,
					thinkingLevel: nextEffective,
					thinkingConfigured: nextConfigured,
					configuredThinkingLevel: nextConfigured,
				},
			};
		}
		case "goal_updated":
			return s.state
				? {
						...s,
						state: {
							...s.state,
							goal: (f.state as SessionState["goal"]) ?? null,
						},
					}
				: s;
		case "queue_update": {
			const queue = queueFrom(f);
			const queueItems = queueItemsFrom(f);
			return {
				...s,
				queue,
				queueItems,
				optimisticQueue: reconcileOptimisticQueue(
					s.optimisticQueue,
					queue,
					queueItems,
				),
			};
		}

		case "queue_removed": {
			const ids = Array.isArray(f.queueIds)
				? f.queueIds.filter((x) => typeof x === "string")
				: [];
			return {
				...s,
				queueRemoved: [...s.queueRemoved, ...ids].slice(-MAX_QUEUE_REMOVED),
			};
		}

		// ---- 非会话帧 ----
		case "prompt_result": {
			const r = f as unknown as RpcPromptResultFrame;
			// 开始之前就被停下的一轮没有 agent_end，也没有 session_settled：靠这里收起「运行中」
			const next = {
				...s,
				lastPromptResult: r,
				running: s.running && !r.sessionSettled,
			};
			if (r.status === "error")
				return pushNotice(
					next,
					"prompt_error",
					"error",
					r.error?.message ?? "",
					r.error,
				);
			return next;
		}
		case "session_settled":
			return {
				...s,
				running: false,
				state: s.state ? { ...s.state, isSettled: true } : s.state,
				optimisticQueue: s.optimisticQueue.filter((o) => !o.settled),
			};
		case "extension_error":
			return pushNotice(
				s,
				"extension_error",
				"error",
				`${str(f.extensionPath) ?? ""}: ${str(f.error) ?? ""}`,
				f,
			);
		case "available_commands_update":
			return {
				...s,
				commands: Array.isArray(f.commands)
					? (f.commands as RpcAvailableSlashCommand[])
					: [],
			};
		case "subagent_lifecycle":
			return upsertSubagent(s, f.payload, "lifecycle");
		case "subagent_progress":
			return upsertSubagent(s, f.payload, "progress");
		case "btw_delta": {
			// 增量属于最新一轮：有追问时是 followUps 末尾，否则是顶层首轮
			const id = str(f.recordId);
			const prev = id ? s.btw[id] : undefined;
			if (!id || !prev) return s;
			const delta = str(f.delta) ?? "";
			const followUps = prev.followUps;
			const last = followUps?.at(-1);
			const next: RpcBtwHistoryRecord =
				followUps && last
					? {
							...prev,
							followUps: [
								...followUps.slice(0, -1),
								{ ...last, answer: `${last.answer}${delta}` },
							],
						}
					: { ...prev, answer: `${prev.answer}${delta}` };
			return { ...s, btw: { ...s.btw, [id]: next } };
		}
		case "btw_record": {
			const rec = isRecord(f.record)
				? (f.record as unknown as RpcBtwHistoryRecord)
				: null;
			if (!rec?.id) return s;
			const btw = { ...s.btw, [rec.id]: rec };
			return { ...s, btw, btwOrder: btwOrderOf(btw) };
		}
		case "command_output":
			return pushNotice(s, "command_output", "info", str(f.text) ?? "", f);
		case "session_info_update":
			return s.thread && str(f.title) && s.thread.titleSource !== "user"
				? {
						...s,
						thread: { ...s.thread, title: str(f.title) ?? s.thread.title },
					}
				: s;
		case "config_update":
			return s.state
				? {
						...s,
						state: {
							...s.state,
							model: (f.model as SessionState["model"]) ?? s.state.model,
							thinkingLevel:
								(f.thinkingLevel as SessionState["thinkingLevel"]) ??
								s.state.thinkingLevel,
						},
					}
				: s;
		case "rpc_frame_error":
			return pushNotice(
				s,
				"rpc_frame_error",
				"warning",
				`${str(f.originalType) ?? ""}: ${str(f.error) ?? ""}`,
				f,
			);
		case "extension_ui_request":
			return handleUiRequest(s, f);
		case "plan_proposal":
			return { ...s, planProposal: f as unknown as RpcPlanProposalFrame };
		case "loop_mode_update":
			return {
				...s,
				loopMode: isRecord(f.state)
					? (f.state as unknown as RpcLoopModeState)
					: null,
			};
		case "oryn_composer_prediction":
			return { ...s, composerPrediction: predictionChoices(f.choices) };
		case "oryn_entry_committed":
			return applyEntryCommitted(s, str(f.messageId), str(f.entryId));
		default:
			if (IGNORED_FRAME_TYPES[frame.type]) return s;
			return pushDebug(s, "frame", frame);
	}
}

/**
 * `live.reset`（agent 断档 / 重启）：服务端已清空在途帧、工作标志、待答 UI、计划提案、子 agent 与展示类 UI
 * （setStatus / setWidget），客户端同步作废这些状态（随后由 `refresh_state` 拉回权威 state；断档后同一进程的
 * 展示类 UI 由服务端重放的帧重建）；叠加层抑制到下一个 message_start。活动快照（get_subagents / get_jobs）该重取；
 * `processEnded` 为真时进程已结束，此前取到的活动快照作废。
 */
export function applyLiveReset(
	s: ThreadViewState,
	processEnded: boolean,
): ThreadViewState {
	return {
		...s,
		activityRev: s.activityRev + 1,
		procEndedAt: processEnded ? Date.now() : s.procEndedAt,
		liveMessage: null,
		landing: [],
		liveTools: {},
		liveToolOrder: [],
		liveSuppressed: true,
		running: false,
		pendingUi: [],
		statuses: {},
		widgets: {},
		planProposal: null,
		subagents: {},
		compaction: null,
		retry: null,
		composerPrediction: [],
	};
}

/**
 * `agent.status`：`exited` / `starting` 表示 Core 进程换代。其队列只在旧进程内存里，随之消失，空闲的新进程也不会再发
 * `queue_update` 纠正（WS1-06）：作废 `queue` / `queueItems` 与已受理（settled）的乐观项；未应答的乐观项由控制面的失败
 * 应答照常消解。同一进程的断档只发 `live.reset`，不经这里，队列保留。
 */
export function applyAgentStatus(
	s: ThreadViewState,
	status: AgentStatus,
): ThreadViewState {
	if (status !== "exited" && status !== "starting")
		return {
			...s,
			agentStatus: status,
			startSlow: false,
			activityRev:
				status === "ready" && s.agentStatus !== "ready"
					? s.activityRev + 1
					: s.activityRev,
		};
	return {
		...s,
		agentStatus: status,
		startSlow:
			s.startSlow ||
			(status === "exited" &&
				s.agentStatus === "starting" &&
				s.waiting.length > 0),
		queue: null,
		queueItems: null,
		optimisticQueue: s.optimisticQueue.filter((o) => !o.settled),
	};
}

/** `ui.resolved`：某个 UI 请求已被任一客户端应答（先到先得），关闭本地对话框。 */
export function applyUiResolved(
	s: ThreadViewState,
	requestId: string,
): ThreadViewState {
	if (!s.pendingUi.some((r) => r.id === requestId)) return s;
	return { ...s, pendingUi: s.pendingUi.filter((r) => r.id !== requestId) };
}

/** 这个 UI 请求是视图的阻塞请求时，对应的 toolCallId（C5：`input` 且 placeholder 带 `oryn-view:` 标记）。 */
export function viewAwaitCallIdOf(req: ExtensionUiRequest): string | null {
	return viewAwaitCallId(
		req.method,
		"placeholder" in req ? req.placeholder : undefined,
	);
}

const dockPendingCache = new WeakMap<
	readonly ExtensionUiRequest[],
	ExtensionUiRequest[]
>();

/**
 * 输入坞要处理的 UI 请求：去掉视图的阻塞请求（它们由转录里对应的视图作答）。没有视图请求时原样返回同一个数组，
 * 有时按 `pendingUi` 的引用缓存——可直接作 store 选择器。
 */
export function dockPendingUi(
	s: Pick<ThreadViewState, "pendingUi">,
): ExtensionUiRequest[] {
	if (!s.pendingUi.some((r) => viewAwaitCallIdOf(r) !== null))
		return s.pendingUi;
	let out = dockPendingCache.get(s.pendingUi);
	if (!out) {
		out = s.pendingUi.filter((r) => viewAwaitCallIdOf(r) === null);
		dockPendingCache.set(s.pendingUi, out);
	}
	return out;
}

/** 这次视图调用挂起等待作答的请求（`await`）；没有时为 undefined。 */
export function viewAwaitOf(
	s: Pick<ThreadViewState, "pendingUi">,
	toolCallId: string,
): ExtensionUiRequest | undefined {
	return s.pendingUi.find((r) => viewAwaitCallIdOf(r) === toolCallId);
}

/**
 * 快照重放的子 agent 帧不是此刻发生的，`upsertSubagent` 记下的重放时刻不可信：状态没变的沿用重放前的时刻，
 * 新出现或状态变了的不记时刻（信息面板改用同 id 的 Core 快照时刻 `lastUpdate`，再没有就按看到的变化计）。
 * 起跑时刻同理：重放帧的 `durationMs` 停在它发出的那一刻，不能从重放时刻倒推；仍是同一次运行（时长没变小）的
 * 沿用重放前的，否则不记，由 `subagentTiming` 按 Core 快照推算。
 */
function replayedSubagents(
	before: Readonly<Record<string, SubagentLive>>,
	after: Readonly<Record<string, SubagentLive>>,
): Record<string, SubagentLive> {
	const out: Record<string, SubagentLive> = {};
	for (const [key, sub] of Object.entries(after)) {
		const prev = before[key];
		const { updatedAt: _replayed, startedAt: _guessed, ...rest } = sub;
		const next: SubagentLive = rest;
		out[key] = next;
		if (prev?.updatedAt !== undefined && prev.status === sub.status)
			next.updatedAt = prev.updatedAt;
		if (
			prev?.startedAt !== undefined &&
			(num(sub.progress?.durationMs) ?? 0) >=
				(num(prev.progress?.durationMs) ?? 0)
		)
			next.startedAt = prev.startedAt;
	}
	return out;
}

function isTextUpdate(frame: unknown, length: number): boolean {
	if (!isRecord(frame) || frame.type !== "message_update") return false;
	const ev = frame.assistantMessageEvent;
	return (
		isRecord(ev) &&
		!("partial" in ev) &&
		typeof ev.contentIndex === "number" &&
		ev.contentIndex >= 0 &&
		// 跳号写入会产生空槽，必须让下一帧像逐帧展开数组那样把它们补成 undefined。
		ev.contentIndex <= length &&
		Number.isInteger(ev.contentIndex) &&
		(ev.type === "text_delta" || ev.type === "thinking_delta")
	);
}

/** 快照只合批连续的文本与思考增量；工具参数仍逐帧解析，后一帧残缺时要保留上一帧的解析结果。 */
function replayLive(s: ThreadViewState, frames: readonly JsonRecord[]) {
	for (let i = 0; i < frames.length; i++) {
		const frame = frames[i];
		if (!isRecord(frame) || typeof frame.type !== "string") continue;
		if (s.liveMessage && !s.liveSuppressed && frame.type === "message_update") {
			const content = s.liveMessage.message.content;
			const length = Array.isArray(content) ? content.length : 0;
			let end = i;
			while (isTextUpdate(frames[end], length)) end++;
			if (end > i + 1) {
				s = {
					...s,
					liveMessage: applyMessageUpdateBatch(s.liveMessage, frames, i, end),
				};
				i = end - 1;
				continue;
			}
		}
		s = applyFrame(s, frame as OmpFrame);
	}
	return s;
}

/**
 * `thread.snapshot`：以服务端缓冲为准重建叠加层与 agent 状态；已有条目保留（随后按 afterSeq 补发）。
 * 要整段换掉转录时，补发的条目到达前暂留旧条目显示（`awaitingReplay`）。
 */
export function applySnapshot(
	s: ThreadViewState,
	snap: WsThreadSnapshot,
): ThreadViewState {
	// fullReplay：服务端改为从头（或尾窗）补发，本地条目作废；暂留的旧条目本就不是续传的基础
	const keepEntries =
		!snap.fullReplay && !s.awaitingReplay && snap.lastSeq >= s.lastSeq;
	let next: ThreadViewState = {
		...initialThreadState(s.threadId),
		entries: keepEntries ? s.entries : [],
		rowKeys: keepEntries ? s.rowKeys : {},
		liveSerial: s.liveSerial,
		activityRev: s.activityRev + 1,
		procEndedAt: s.procEndedAt,
		lastSeq: keepEntries ? s.lastSeq : 0,
		transcriptRev: snap.transcriptRev,
		// 服务端开窗时（只在从 seq 0 补发时）以它为准；续传沿用本地的窗口
		...(snap.windowStart
			? windowFields(snap.windowStart, snap.windowTrail ?? NO_ENTRIES)
			: keepEntries
				? {
						windowStart: s.windowStart,
						windowTrail: s.windowTrail,
						startTrail: s.startTrail,
					}
				: windowFields(0, NO_ENTRIES)),
		notices: s.notices,
		noticeSeq: s.noticeSeq,
		debug: s.debug,
		commands: s.commands,
		btw: s.btw,
		asides: Object.fromEntries((snap.asides ?? []).map((a) => [a.id, a])),
		asideRows: (snap.asides ?? []).map(asideRowOf),
		btwOrder: s.btwOrder,
		loopMode: s.loopMode,
		vibeEnabled: s.vibeEnabled,
		editorText: s.editorText,
		composerPrediction: predictionChoices(snap.agent.composerPrediction),
		thread: snap.thread,
		orb: snap.orb,
		agentStatus: snap.agent.status,
		startSlow:
			s.startSlow &&
			(snap.agent.status === "exited" || snap.agent.status === "starting"),
		turn: trackTurn(s.turn, snap.agent.turn, Date.now(), true),
		leafEntryId: snap.leafEntryId ?? s.leafEntryId,
		state: isRecord(snap.agent.state)
			? (snap.agent.state as unknown as SessionState)
			: s.state,
		snapshotReceived: true,
	};
	next = {
		...next,
		running:
			typeof snap.agent.working === "boolean"
				? snap.agent.working
				: next.state
					? next.state.isStreaming || !next.state.isSettled
					: false,
	};
	if (isRecord(snap.agent.queue)) {
		const queue = queueFrom(snap.agent.queue);
		const queueItems = queueItemsFrom(snap.agent.queue);
		next = {
			...next,
			queue,
			queueItems,
			optimisticQueue: reconcileOptimisticQueue(
				s.optimisticQueue,
				queue,
				queueItems,
			),
		};
	} else if (s.optimisticQueue.length > 0) {
		next = {
			...next,
			optimisticQueue: s.optimisticQueue.filter((o) => !o.settled),
		};
	}
	next = {
		...next,
		answeredUi: snap.agent.answeredUi ?? [],
		waiting: snap.agent.waiting ?? [],
	};
	for (const ui of snap.agent.pendingUi) {
		if (isRecord(ui) && typeof ui.type === "string")
			next = applyFrame(next, ui as OmpFrame);
	}
	// 展示类 UI（setStatus / setWidget）：服务端按 key 保留当前值，重新订阅后据此恢复
	for (const ui of snap.agent.displayUi ?? []) {
		if (isRecord(ui) && typeof ui.type === "string")
			next = applyFrame(next, ui as OmpFrame);
	}
	if (isRecord(snap.agent.planProposal)) {
		next = {
			...next,
			planProposal: snap.agent.planProposal as unknown as RpcPlanProposalFrame,
		};
	}
	for (const sub of snap.agent.subagents) {
		if (isRecord(sub) && typeof sub.type === "string")
			next = applyFrame(next, sub as OmpFrame);
	}
	next = replayLive(next, snap.agent.live);
	next = { ...next, subagents: replayedSubagents(s.subagents, next.subagents) };
	// 没有待交接的消息和工具时不必扫历史。后台工具不一定在 liveToolOrder 中。
	if (
		next.liveMessage?.entryId !== undefined ||
		Object.keys(next.liveTools).length
	) {
		const covered = new Set<string>();
		for (const e of next.entries) {
			const tid = mainToolResultIdOf(e);
			if (tid && next.liveTools[tid]) covered.add(tid);
			if (next.liveMessage && entryCoversMessage(e, next.liveMessage))
				next = { ...next, liveMessage: null };
		}
		next = removeTools(next, covered);
	}
	// 转录被清空（或本就是空的）而服务端要补发 (max(lastSeq, windowStart), snap.lastSeq]：先留着旧条目（叠加层的覆盖判断
	// 已按空转录做完）。区间非空时服务端总以一条 entries 收尾，区间里的条目都已删除时也发一条空的，等待必有终点
	if (
		next.entries.length === 0 &&
		snap.lastSeq > Math.max(next.lastSeq, next.windowStart)
	)
		next = {
			...next,
			awaitingReplay: true,
			entries: s.entries,
			rowKeys: s.rowKeys,
		};
	return next;
}

/** 预测候选：只保留非空字符串（帧与快照共用）。 */
function predictionChoices(v: unknown): string[] {
	return Array.isArray(v)
		? v.filter((c): c is string => typeof c === "string" && c.length > 0)
		: [];
}

/**
 * 收到 `thread.snapshot` 后需要主动拉取的数据：agent 就绪时补 state、命令表，恢复的队列的可编辑条目，
 * 以及快照沿用的本地 btw 里还有未终结的一轮时取权威历史（快照不带 btw，断线期间的终帧会漏收）。
 */
export function snapshotEffects(
	snap: WsThreadSnapshot,
	s: Pick<ThreadViewState, "btw" | "commands">,
): FrameEffect[] {
	if (snap.agent.status !== "ready") return [];
	const effects: FrameEffect[] = [];
	if (s.commands === null) effects.push("refresh_commands");
	if (!snap.agent.state) effects.push("refresh_state");
	// 快照里的 state 是控制面在上次 `agent_end` 缓存的：回合进行中它的上下文用量已过时（会盖掉本地按帧拉到的读数），
	// 下一条助手消息可能要等很久（长时间工具执行、等子 agent），这里立即补拉一次
	else if (snap.agent.working === true) effects.push("refresh_context");
	if (isRecord(snap.agent.queue)) {
		const q = queueFrom(snap.agent.queue);
		if (
			(q.steering.length > 0 || q.followUp.length > 0) &&
			queueItemsFrom(snap.agent.queue) === null
		)
			effects.push("refresh_queue");
	}
	if (hasRunningBtw(s.btw)) effects.push("refresh_btw");
	return effects;
}

/** 有最新一轮（追问末轮或首轮）仍在运行的 btw 记录。 */
export function hasRunningBtw(
	btw: Record<string, RpcBtwHistoryRecord>,
): boolean {
	return Object.values(btw).some(
		(r) => (r.followUps?.at(-1) ?? r).status === "running",
	);
}

/**
 * `get_btw_history` 应答并入为 `btw_record` 帧：只取请求发出后本地没变过的记录（`before` 与 `now` 同一对象），
 * 在途期间已收到更新 `btw_record` / `btw_delta` 的记录保留本地值，不让较早读出的历史回退。
 */
export function btwHistoryFrames(
	before: Record<string, RpcBtwHistoryRecord>,
	now: Record<string, RpcBtwHistoryRecord>,
	records: readonly RpcBtwHistoryRecord[],
): OmpFrame[] {
	return records
		.filter((r) => now[r.id] === before[r.id])
		.map((record) => ({ type: "btw_record", record }));
}

/**
 * 某帧之后需要主动向 agent 拉取的数据（副作用由 store 执行）。`refresh_context`：omp 不推送上下文用量，
 * `get_state` 只在回合结束等时机重取；回合进行中，助手消息落地（新的 provider 锚点，其后才执行工具）与
 * 每轮结束（工具结果已进上下文）时改取轻量的 `get_context_report`，整份报告一并写回，
 * 否则信息面板、输入坞显示的是回合开始时的旧值。
 */
export type FrameEffect =
	| "refresh_state"
	| "refresh_context"
	| "refresh_queue"
	| "refresh_commands"
	| "refresh_btw";

export function effectsOf(frame: OmpFrame): FrameEffect[] {
	switch (frame.type) {
		case "agent_end":
		case "model_changed":
		case "thinking_level_changed":
		case "goal_updated":
		case "config_update":
		case "todo_auto_clear":
		case "session_settled":
			return ["refresh_state"];
		case "turn_end":
		// 压缩改写了历史：不等下一轮，占用马上换成新的
		case "manual_compaction_end":
		case "auto_compaction_end":
			return ["refresh_context"];
		case "message_end":
			return isRecord(frame.message) && frame.message.role === "assistant"
				? ["refresh_context"]
				: [];
		case "tool_execution_end":
			return frame.toolName === "todo" ? ["refresh_state"] : [];
		case "queue_update": {
			const f = frame as JsonRecord;
			const q = queueFrom(f);
			return (q.steering.length > 0 || q.followUp.length > 0) &&
				queueItemsFrom(f) === null
				? ["refresh_queue"]
				: [];
		}
		default:
			return [];
	}
}
