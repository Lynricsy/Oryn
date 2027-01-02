/**
 * 客户端 WebSocket（计划 C3）：票据 → `/api/v1/ws?ticket=`；断线指数退避重连（0.5s→15s），
 * 重连后先报 `presence`，再重发 `focus` 与各线程 `sub{afterSeq}` 补拉；`cmd` 以客户端 id 关联 `res`；
 * 收到的线程消息按动画帧批量写入线程 store，避免流式时逐帧重渲染。
 * 终端（M3）：四种 `terminal_*` 帧不进 reducer，直接交给 `terminalHub`；`term.watch` 开关按线程记住，重连后重发；
 * `term.lagged` / `term.resized` 转给 `terminalHub`。
 * focus（M5）：`focus()` 只记「想看的线程」，实际发出的随页面是否在前台变化（`host.isForeground()`：浏览器里 = 标签页可见，
 * 桌面壳里另要求窗口未隐藏 / 最小化，M6）——不在前台时发 `focus null`，否则后台页面会一直占着 focus，通知永远被抑制。
 * `notification` / `notifications.read` 交给通知 store。
 * `schedules.changed` 与每次连接建立都通知 `onSchedulesChanged` 的监听者（定时查询据此失效，断线期间错过的推送靠 open 时对账）。
 * orb 从挂起回到 `ready` 时重取 state 与命令列表：挂起期间的只读查询被控制面以 `agent_unavailable` 拒绝，不会自行重放。
 * 移动壳（M7 计划 4.9）：转入后台 30 秒后挂起连接（关掉 socket、取消重连，状态 `idle`），不让 WebView 在后台保活网络；
 * 回到前台立即重连（退避计数归零），重连后照常按 `afterSeq` 补齐。
 * Artifacts（M14）：`artifacts.changed` 与每次连接建立都通知 `onArtifactsChanged` 的监听者；`artifact.version` /
 * `artifact.activity` / `artifact.canvas` / `artifact.comments` 按 artifact id 分发给 `onArtifact` 的订阅者。`watchArtifact` 按引用计数登记观看，重连后重发 `artifact.watch`。
 * 房间（M46）：`rooms.changed` 交给 `onRoomsChanged`（带 roomId），`room.message` 交给 `onRoomMessage`；每次连接建立以 null 通知
 * `onRoomsChanged`（断线期间错过的行与变更靠全量失效补回）。`watchRoom` 按引用计数登记观看，重连后重发 `room.watch`。
 */

import {
	ApiError,
	api,
	type Schemas,
	unwrap,
	type WsServerMessage,
} from "../api/client";
import { host } from "../lib/host";
import type {
	OmpCommand,
	ResponseData,
	RpcTerminalFrame,
	SessionState,
} from "../omp/types";
import { notificationsStore } from "../state/notifications";
import {
	acceptOrbPush,
	connectionStore,
	getThreadStore,
	indexStore,
	isReconnecting,
	peekThreadStore,
	pinThreadStore,
	type ThreadMessage,
	unpinThreadStore,
} from "../state/stores";
import { terminalHub } from "../state/terminals";
import {
	btwHistoryFrames,
	effectsOf,
	type FrameEffect,
	hasRunningBtw,
	type OmpFrame,
	snapshotEffects,
} from "../state/thread-reducer";
import { uiOpenStore } from "../state/ui-open";

export class OmpCommandError extends Error {
	readonly code: string;
	readonly command: string;
	constructor(command: string, code: string, message: string) {
		super(message || code);
		this.name = "OmpCommandError";
		this.code = code;
		this.command = command;
	}
}

/** 平台计时器句柄（浏览器为 number，Node 类型下为 Timeout）。 */
type Timer = ReturnType<typeof setTimeout>;

/** 只发给观看者的 artifact 消息。 */
export type ArtifactEvent = Extract<
	WsServerMessage,
	{
		type:
			| "artifact.version"
			| "artifact.activity"
			| "artifact.canvas"
			| "artifact.comments";
	}
>;

/** 某个 artifact 的在场信息（观看者、各线程在读 / 改什么）。 */
export type ArtifactActivityEvent = Extract<
	WsServerMessage,
	{ type: "artifact.activity" }
>;

/** 页面能力的同意请求与结果（M14 步骤 7.3）。 */
export type ArtifactConsentEvent = Extract<
	WsServerMessage,
	{ type: "artifact.consent" }
>;

interface KeyedMsg {
	type: "cmd" | "ui.response";
	threadId: string;
	frame: object;
	key: string;
	/** 只核对这个键的结果，不下发 */
	check?: true;
}

/** 服务端落库、可以按键核对结果的命令。 */
const MESSAGE_COMMANDS: ReadonlySet<string> = new Set([
	"prompt",
	"steer",
	"follow_up",
	"abort_and_prompt",
	"steer_subagent",
]);

interface PendingCmd {
	command: string;
	resolve(data: unknown): void;
	reject(err: Error): void;
	/** 没有 = 断线期间停表，连上发出时重新计时（消息与作答） */
	timer: Timer | undefined;
	timeoutMs: number;
	/** 断线时提交、一次都没有写出去的：连上后按先后发出，之前可以撤回 */
	unsent: boolean;
	onHeld?: OnHeld;
	/** 提交的时刻 */
	at: number;
	/** 重连后用同一个幂等键重发（服务端按 key 挂接或重放应答，不会执行两次）。 */
	msg:
		| KeyedMsg
		| { type: "stop.confirm"; threadId: string; turn: string }
		| { type: "waiting.return"; threadId: string; keys: string[] };
	/** 只在当前连接上有效：断线就按失败结束，不补发 */
	once: boolean;
}

/** 能按键核对结果的：消息与作答，重连后用同一个键再发不会执行两次。 */
function checkable({ msg }: PendingCmd): boolean {
	return (
		msg.type === "ui.response" ||
		(msg.type === "cmd" && MESSAGE_COMMANDS.has((msg.frame as OmpCommand).type))
	);
}

const NOT_CONNECTED = "not connected";
/** 写出去过、断线超过这么久才连上的不再自动重发：服务端的去重记录只留 24 小时（`sendKeep`），之后再发可能执行两遍。 */
const RESEND_WITHIN_MS = 12 * 3_600_000;

/**
 * 没有连接时留着这条，连上后自动发出；`cancel` 在写出去之前撤回它（以 `cancelled` 失败）。写出去时再调一次，不带 `cancel`：
 * 之后撤不回来了。
 */
export type OnHeld = (cancel: (() => void) | undefined) => void;

/** 当时没有连接，这一次根本没有写出去；不说明用同一个键的上一次。 */
export function neverSent(e: unknown): boolean {
	return (
		e instanceof OmpCommandError &&
		e.code === "disconnected" &&
		e.message === NOT_CONNECTED
	);
}

/** 幂等键：16 字节随机数的十六进制（不用 crypto.randomUUID：旧 WebView 没有）。 */
export function commandKey(): string {
	const b = crypto.getRandomValues(new Uint8Array(16));
	let s = "";
	for (const x of b) s += x.toString(16).padStart(2, "0");
	return s;
}

const DEFAULT_TIMEOUT_MS = 120_000;
const STOP_CONFIRM_TIMEOUT_MS = 10_000;
/** 作答这么久没有回执就探测连接。 */
const ANSWER_PROBE_MS = 3_000;
/** 作答等这么久还没有回执就向服务端核对，核对同样只等这么久，之后告诉主人无法确认。 */
const ANSWER_TIMEOUT_MS = 20_000;

const TERMINAL_FRAMES: Record<string, true> = {
	terminal_opened: true,
	terminal_output: true,
	terminal_exit: true,
	terminal_closed: true,
};
const PING_INTERVAL_MS = 25_000;
const PRESENCE_INPUTS = ["pointerdown", "keydown", "wheel", "touchstart"];
const PRESENCE_THROTTLE_MS = 15_000;
const PRESENCE_IDLE_MS = 60_000;
/** 心跳间隔的实际墙钟跨度超过此值时判定经历过系统休眠 / 冻结，立即走快速探活而不必再等 25s。 */
const SLEEP_JUMP_MS = PING_INTERVAL_MS + 10_000;
/** 回前台 / 恢复联网时若距上次收到服务端消息超过此值，立即发 ping 并在 `WAKE_PROBE_TIMEOUT_MS` 内验证连接存活。 */
const WAKE_PROBE_IDLE_MS = 15_000;
const WAKE_PROBE_TIMEOUT_MS = 4_000;
/** 取票据（`POST /api/v1/ws-ticket`）与 WebSocket 握手（`CONNECTING`）各自的上限，避免休眠后半开连接永久卡在「正在连接…」。 */
export const TICKET_TIMEOUT_MS = 8_000;
export const CONNECT_TIMEOUT_MS = 8_000;
/** 唤醒 / 重新聚焦时，若单次建连（取票据或握手）已滞留超过此值，直接放弃并立刻重启一轮建连。 */
const WAKE_STALE_OPEN_MS = 2_000;
/** 侧栏 pointerdown 预订阅的最长保留时间（未真正进入线程则自动退订）。 */
const PREFETCH_TTL_MS = 2_000;
/** 移动壳转入后台后多久挂起连接。 */
export const MOBILE_SUSPEND_MS = 30_000;
/**
 * 连接保持这么久才把退避计数归零。服务端在建连后立刻关闭（如 1008 slow consumer）时，
 * 每次 open 都归零会让重连固定在 0.5 秒一轮的死循环里。
 */
export const STABLE_CONNECTION_MS = 10_000;

function backoffMs(attempt: number): number {
	return Math.min(15_000, 500 * 2 ** attempt);
}

export class RealtimeClient {
	private ws: WebSocket | null = null;
	private closedByUser = false;
	private reconnectTimer: Timer | null = null;
	private pingTimer: ReturnType<typeof setInterval> | undefined;
	/** 连接稳定后把退避计数归零（见 `STABLE_CONNECTION_MS`）。 */
	private stableTimer: Timer | undefined;
	/** 发出 ping 后还没收到任何消息（下一次心跳时仍为真 = 连接已死）。 */
	private awaitingPong = false;
	/** 最近一次建连成功或收到服务端消息的时刻（用于前台唤醒时判断是否需要快速探活）。 */
	private lastActivityAt = 0;
	/** 最近一次心跳周期触发时的墙钟时刻（用于检测未触发 visibilitychange 的 Mac 休眠恢复）。 */
	private lastPingTickAt = 0;
	/** 前台唤醒 / 联网恢复触发的快速 ping 探活超时计时器。 */
	private probeTimer: Timer | undefined;
	/** `new WebSocket(...)` 握手（`CONNECTING`）超时看门狗。 */
	private connectTimer: Timer | undefined;
	/** 在途 `POST /api/v1/ws-ticket` 的取消控制器，断网 / 关闭 / 唤醒重试时立即中止。 */
	private ticketAbort: AbortController | null = null;
	/** 本轮 `open()` 开始的时刻（判断唤醒时取票据 / 握手是否已卡住）。 */
	private openStartedAt = 0;
	/** 当前生命周期内成功建连次数（1 = 冷启动首连，>1 = 断线重连）。 */
	private openCount = 0;
	/** 断线重连成功（`openCount > 1`）时的监听者：供外层恢复休眠期间超时的活跃查询。 */
	private readonly reconnectedListeners = new Set<() => void>();
	/** 是否正处于冷启动首次 `ws.onopen` 的同步对账发射过程中。 */
	private _inInitialOpen = false;
	/** 是否正处于任意一次 `ws.onopen` 的同步对账发射过程中。 */
	private _inReconcile = false;
	/** `prefetchThread` 建立的临时预订阅及其自动释放计时器。 */
	private readonly prefetches = new Map<string, Timer>();
	private intentPrefetch: string | undefined;
	private networkBound = false;
	private readonly subs = new Map<string, number>();
	/** 带 `tail` 订阅的线程 → 窗口条数（M19）。 */
	private readonly tails = new Map<string, number>();
	/**
	 * 补发还没到齐的线程 → 快照的 lastSeq。服务端按 seq 从旧到新分批补发，逐批落地会让页面从旧内容一路刷到最新；
	 * 期间该线程的消息留在 `batch` 里（顺序不变），补到这个 seq 才一次写入 store。退订也不清除：在途的批次要接着攒，
	 * 单独落地会在条目里留下缺口。
	 */
	private readonly replays = new Map<string, number>();
	/** 想看的线程（线程页挂载时设置）；实际发出的见 `effectiveFocus`。 */
	private focused: string | null = null;
	/** 最近一次发出的 focus（`undefined` = 本连接尚未发过）。 */
	private sentFocus: string | null | undefined = undefined;
	/** null 表示窗口失焦或在后台；前台用墙钟截止时间，断线、休眠不会延长在场。 */
	private activeUntil: number | null = null;
	private nextPresenceAt = 0;
	private presenceThrottle: Timer | undefined;
	private presenceIdle: Timer | undefined;
	/** 取消前台变化与系统唤醒监听（连接期间有效）。 */
	private offForeground: (() => void) | null = null;
	private offWake: (() => void) | null = null;
	/** 已开启 `term.watch` 的线程。 */
	private readonly watching = new Set<string>();
	private readonly pending = new Map<string, PendingCmd>();
	private seq = 0;
	private batch = new Map<string, ThreadMessage[]>();
	private flushScheduled = false;
	private flushRaf: number | null = null;
	private flushTimer: ReturnType<typeof setTimeout> | null = null;
	private lastFlushAt = 0;
	private readonly effectTimers = new Map<string, Timer>();
	/**
	 * 订阅临时失败（`sub_failed`）后的重订阅：连续失败次数决定退避，失败后收到新快照、且补发追平它时清零。
	 * 失败前登记的旧订阅可能还在推实时 `entries`（新订阅在快照前失败时服务端保留旧订阅），它们比的是旧快照，
	 * 不能算这次成功（`snapshotSeen`）。计时器只对当前连接有效，重连时全部订阅本就会重发。
	 */
	private readonly subRetries = new Map<
		string,
		{ attempts: number; timer?: Timer; snapshotSeen: boolean }
	>();
	/** open() 正在等待票据 */
	private opening = false;
	/** 每次 close() 递增；open() 在 await 之后据此判断自己是否已被作废 */
	private generation = 0;
	/** 移动壳后台挂起计时器与挂起标记（挂起 ≠ 用户关闭：前台监听仍在，回前台即重连）。 */
	private suspendTimer: Timer | null = null;
	private suspended = false;
	/** 定时变更的监听者（M9 审查 W6）：收到 `schedules.changed` 与每次连接建立时调用。 */
	private readonly scheduleListeners = new Set<() => void>();

	/** 订阅「断线重连恢复」（不含冷启动首次建连）；用于自动重试断网/休眠期间报错的活跃查询。 */
	onReconnected(cb: () => void): () => void {
		this.reconnectedListeners.add(cb);
		return () => {
			this.reconnectedListeners.delete(cb);
		};
	}

	/**
	 * 订阅「定时可能变了」：服务端推送 `schedules.changed`，或连接（重新）建立——断线期间错过的推送无从补发，
	 * 只能整体对账一次。返回取消订阅。
	 */
	onSchedulesChanged(cb: () => void): () => void {
		this.scheduleListeners.add(cb);
		return () => {
			this.scheduleListeners.delete(cb);
		};
	}

	private emitSchedulesChanged() {
		for (const cb of [...this.scheduleListeners]) cb();
	}

	/** GitHub 集成变更的监听者（M14）：收到 `github.changed` 与每次连接建立时调用。 */
	private readonly githubListeners = new Set<() => void>();

	/** 订阅「GitHub 集成状态可能变了」（App、身份、安装、项目绑定、触发规则）；连接（重新）建立时也通知。返回取消订阅。 */
	onGitHubChanged(cb: () => void): () => void {
		this.githubListeners.add(cb);
		return () => {
			this.githubListeners.delete(cb);
		};
	}

	private emitGitHubChanged() {
		for (const cb of [...this.githubListeners]) cb();
	}

	/** SSH 主机与钥匙变更的监听者（M18）：收到 `ssh.changed` 与每次连接建立时调用。 */
	private readonly sshListeners = new Set<() => void>();

	/** 订阅「SSH 主机、钥匙、指纹或测试结果可能变了」；连接（重新）建立时也通知。返回取消订阅。 */
	onSshChanged(cb: () => void): () => void {
		this.sshListeners.add(cb);
		return () => {
			this.sshListeners.delete(cb);
		};
	}

	private emitSshChanged() {
		for (const cb of [...this.sshListeners]) cb();
	}

	/** Boxes 变更的监听者（M23）：收到 `boxes.changed` 与每次连接建立时调用。 */
	private readonly boxesListeners = new Set<() => void>();

	/** 订阅「box、app、部署、活动或用量可能变了」；连接（重新）建立时也通知。返回取消订阅。 */
	onBoxesChanged(cb: () => void): () => void {
		this.boxesListeners.add(cb);
		return () => {
			this.boxesListeners.delete(cb);
		};
	}

	private emitBoxesChanged() {
		for (const cb of [...this.boxesListeners]) cb();
	}

	/**
	 * Bot 身份变更的监听者（M41 / M44）：收到 `assistant.identity.changed` 时带消息里的 `botId`（省略 = 主 Bot，旧服务端），
	 * 每次连接建立时带 null（所有 Bot 都要重拉）。
	 */
	private readonly assistantIdentityListeners = new Set<
		(botId: string | undefined | null) => void
	>();

	/** 订阅「某个 Bot 的身份可能变了」；`null` = 连接（重新）建立，全部重拉。返回取消订阅。 */
	onAssistantIdentityChanged(
		cb: (botId: string | undefined | null) => void,
	): () => void {
		this.assistantIdentityListeners.add(cb);
		return () => {
			this.assistantIdentityListeners.delete(cb);
		};
	}

	private emitAssistantIdentityChanged(botId: string | undefined | null) {
		for (const cb of [...this.assistantIdentityListeners]) cb(botId);
	}

	/** Bot 列表变更的监听者（M44）：收到 `bots.changed` 与每次连接建立时调用。 */
	private readonly botsListeners = new Set<() => void>();

	/** 订阅「Bot 列表或归档状态可能变了」（新建、归档、取消归档）；连接（重新）建立时也通知。返回取消订阅。 */
	onBotsChanged(cb: () => void): () => void {
		this.botsListeners.add(cb);
		return () => {
			this.botsListeners.delete(cb);
		};
	}

	/** 角色库与制作进度的监听者：收到 `characters.changed` 与每次连接建立时调用。 */
	private readonly charactersListeners = new Set<(jobId?: string) => void>();

	/** 订阅「某次制作有进展」（带 `jobId`）或「角色库、全部进度可能变了」（不带）；连接（重新）建立时也通知。返回取消订阅。 */
	onCharactersChanged(cb: (jobId?: string) => void): () => void {
		this.charactersListeners.add(cb);
		return () => {
			this.charactersListeners.delete(cb);
		};
	}

	private emitCharactersChanged(jobId?: string) {
		for (const cb of [...this.charactersListeners]) cb(jobId);
	}

	private emitBotsChanged() {
		for (const cb of [...this.botsListeners]) cb();
	}

	/** 输入框常用语与习惯的监听者（M47）：收到 `composer.changed` 与每次连接建立时调用。 */
	private readonly composerListeners = new Set<() => void>();

	/** 订阅「常用语、输入设置可能变了或习惯被清空」；连接（重新）建立时也通知。返回取消订阅。 */
	onComposerChanged(cb: () => void): () => void {
		this.composerListeners.add(cb);
		return () => {
			this.composerListeners.delete(cb);
		};
	}

	private emitComposerChanged() {
		for (const cb of [...this.composerListeners]) cb();
	}

	/** 输入框草稿同步的监听者：收到 `composer.draft` 时带上消息，每次连接建立时以 null 调用（重取全部在同步的线程）。 */
	private readonly composerDraftListeners = new Set<
		(msg: Extract<WsServerMessage, { type: "composer.draft" }> | null) => void
	>();

	/** 订阅「某线程的输入框草稿或冲突副本变了」；连接（重新）建立时以 null 通知。返回取消订阅。 */
	onComposerDraft(
		cb: (
			msg: Extract<WsServerMessage, { type: "composer.draft" }> | null,
		) => void,
	): () => void {
		this.composerDraftListeners.add(cb);
		return () => {
			this.composerDraftListeners.delete(cb);
		};
	}

	private emitComposerDraft(
		msg: Extract<WsServerMessage, { type: "composer.draft" }> | null,
	) {
		for (const cb of [...this.composerDraftListeners]) cb(msg);
	}

	/** 跨 Bot「等你的」的监听者（M48）：收到 `attention.changed`（服务端节流 1 秒）与每次连接建立时调用。 */
	private readonly attentionListeners = new Set<() => void>();

	/** 订阅「Bot 等你的可能变了」（卡片挂出 / 解决、派出的线程进出等你 / 在跑）；连接（重新）建立时也通知。返回取消订阅。 */
	onAttentionChanged(cb: () => void): () => void {
		this.attentionListeners.add(cb);
		return () => {
			this.attentionListeners.delete(cb);
		};
	}

	private emitAttentionChanged() {
		for (const cb of [...this.attentionListeners]) cb();
	}

	/** 事项变更的监听者（M49）：收到 `work_items.changed` 时带消息里的 `botId`，每次连接建立时带 null（全部失效）。 */
	private readonly workItemsListeners = new Set<
		(botId: string | null) => void
	>();

	/** 订阅「某个 Bot 的事项变了」（新建、改字段或状态、评论、链接）；连接（重新）建立时以 null 通知。返回取消订阅。 */
	onWorkItemsChanged(cb: (botId: string | null) => void): () => void {
		this.workItemsListeners.add(cb);
		return () => {
			this.workItemsListeners.delete(cb);
		};
	}

	private emitWorkItemsChanged(botId: string | null) {
		for (const cb of [...this.workItemsListeners]) cb(botId);
	}

	/** 主线回合标题的监听者：收到 `main.turn_title` 时带主线 id 与那一条，每次连接建立时带 null（全部失效）。 */
	private readonly turnTitleListeners = new Set<
		(threadId: string | null, title: Schemas["MainTurnTitle"] | null) => void
	>();

	/** 订阅「主线一个回合的标题刚生成」；连接（重新）建立时以 null 通知。返回取消订阅。 */
	onMainTurnTitle(
		cb: (
			threadId: string | null,
			title: Schemas["MainTurnTitle"] | null,
		) => void,
	): () => void {
		this.turnTitleListeners.add(cb);
		return () => {
			this.turnTitleListeners.delete(cb);
		};
	}

	private emitMainTurnTitle(
		threadId: string | null,
		title: Schemas["MainTurnTitle"] | null,
	) {
		for (const cb of [...this.turnTitleListeners]) cb(threadId, title);
	}

	/** 守门人设置变更的监听者（M42）：收到 `assistant.gate.changed` 与每次连接建立时调用。 */
	private readonly assistantGateListeners = new Set<() => void>();

	/** 订阅「守门人设置可能变了」（另一端改了设置、批准并记住追加了允许说明）；连接（重新）建立时也通知。返回取消订阅。 */
	onAssistantGateChanged(cb: () => void): () => void {
		this.assistantGateListeners.add(cb);
		return () => {
			this.assistantGateListeners.delete(cb);
		};
	}

	private emitAssistantGateChanged() {
		for (const cb of [...this.assistantGateListeners]) cb();
	}

	/** 沙箱变更的监听者（M30）：收到 `sandboxes.changed` 时带线程 id，每次连接建立时带 null（全部重拉）。 */
	private readonly sandboxesListeners = new Set<
		(threadId: string | null) => void
	>();

	/** 订阅「某线程名下的沙箱可能变了」；`null` = 连接（重新）建立，所有线程都要重拉。返回取消订阅。 */
	onSandboxesChanged(cb: (threadId: string | null) => void): () => void {
		this.sandboxesListeners.add(cb);
		return () => {
			this.sandboxesListeners.delete(cb);
		};
	}

	private emitSandboxesChanged(threadId: string | null) {
		for (const cb of [...this.sandboxesListeners]) cb(threadId);
	}

	/** 本机浏览器中继状态变更监听者（M27）：收到 `browser_relay.state` 时携带最新状态，`null` 表示重连后需重拉。 */
	private readonly browserRelayStateListeners = new Set<
		(state: Schemas["ThreadBrowserRelay"] | null) => void
	>();

	/** 订阅线程本机浏览器绑定/审批状态变化；连接重建时以 null 通知刷新。返回取消订阅。 */
	onBrowserRelayState(
		cb: (state: Schemas["ThreadBrowserRelay"] | null) => void,
	): () => void {
		this.browserRelayStateListeners.add(cb);
		return () => {
			this.browserRelayStateListeners.delete(cb);
		};
	}

	private emitBrowserRelayState(state: Schemas["ThreadBrowserRelay"] | null) {
		for (const cb of [...this.browserRelayStateListeners]) cb(state);
	}

	/** 在线本机浏览器扩展客户端列表变更监听者（M27）。 */
	private readonly browserRelayClientsListeners = new Set<
		(clients: Schemas["BrowserRelayClient"][] | null) => void
	>();

	/** 订阅在线浏览器扩展列表变化；连接重建时以 null 通知刷新。返回取消订阅。 */
	onBrowserRelayClients(
		cb: (clients: Schemas["BrowserRelayClient"][] | null) => void,
	): () => void {
		this.browserRelayClientsListeners.add(cb);
		return () => {
			this.browserRelayClientsListeners.delete(cb);
		};
	}

	private emitBrowserRelayClients(
		clients: Schemas["BrowserRelayClient"][] | null,
	) {
		for (const cb of [...this.browserRelayClientsListeners]) cb(clients);
	}

	/** 项目仓库镜像变更的监听者（M24）：收到 `project_repo.changed`（带项目 id）与每次连接建立时（null = 全部项目）调用。 */
	private readonly projectRepoListeners = new Set<
		(projectId: string | null) => void
	>();

	/** 订阅「某个项目的仓库镜像状态可能变了」；连接（重新）建立时以 null 通知（全部项目）。返回取消订阅。 */
	onProjectRepoChanged(cb: (projectId: string | null) => void): () => void {
		this.projectRepoListeners.add(cb);
		return () => {
			this.projectRepoListeners.delete(cb);
		};
	}

	private emitProjectRepoChanged(projectId: string | null) {
		for (const cb of [...this.projectRepoListeners]) cb(projectId);
	}

	/** 提问卡变更的监听者：收到 `owner_questions.changed` 与每次连接建立时调用。 */
	private readonly ownerQuestionsListeners = new Set<() => void>();

	/** 订阅「待答的提问卡可能变了」。返回取消订阅。 */
	onOwnerQuestionsChanged(cb: () => void): () => void {
		this.ownerQuestionsListeners.add(cb);
		return () => {
			this.ownerQuestionsListeners.delete(cb);
		};
	}

	private emitOwnerQuestionsChanged() {
		for (const cb of [...this.ownerQuestionsListeners]) cb();
	}

	/** 「做完的」记录变更的监听者：收到 `thread_result.changed`（带线程 id）与每次连接建立时（null）调用。 */
	private readonly threadResultListeners = new Set<
		(threadId: string | null) => void
	>();

	/** 订阅「某条线程最近一次做完的记录变了」；连接（重新）建立时以 null 通知（可能漏了）。返回取消订阅。 */
	onThreadResultChanged(cb: (threadId: string | null) => void): () => void {
		this.threadResultListeners.add(cb);
		return () => {
			this.threadResultListeners.delete(cb);
		};
	}

	private emitThreadResultChanged(threadId: string | null) {
		for (const cb of [...this.threadResultListeners]) cb(threadId);
	}

	/** 暂存的回答变了一条的监听者：收到 `held_answer.changed` 时调用。 */
	private readonly heldAnswerListeners = new Set<
		(a: Schemas["HeldAnswer"]) => void
	>();
	/** 断线期间可能漏了暂存回答的变化的监听者：每次连接建立时调用。 */
	private readonly heldAnswersStaleListeners = new Set<() => void>();

	/** 订阅「某条暂存的回答变了」。返回取消订阅。 */
	onHeldAnswer(cb: (a: Schemas["HeldAnswer"]) => void): () => void {
		this.heldAnswerListeners.add(cb);
		return () => {
			this.heldAnswerListeners.delete(cb);
		};
	}

	/** 订阅「要重新对一次暂存的回答」。返回取消订阅。 */
	onHeldAnswersStale(cb: () => void): () => void {
		this.heldAnswersStaleListeners.add(cb);
		return () => {
			this.heldAnswersStaleListeners.delete(cb);
		};
	}

	/** 项目待办变更的监听者：收到 `project_todos.changed`（带项目 id）与每次连接建立时（null = 全部项目）调用。 */
	private readonly projectTodosListeners = new Set<
		(projectId: string | null) => void
	>();

	/** 订阅「某个项目的待办变了」；连接（重新）建立时以 null 通知（全部项目）。返回取消订阅。 */
	onProjectTodosChanged(cb: (projectId: string | null) => void): () => void {
		this.projectTodosListeners.add(cb);
		return () => {
			this.projectTodosListeners.delete(cb);
		};
	}

	private emitProjectTodosChanged(projectId: string | null) {
		for (const cb of [...this.projectTodosListeners]) cb(projectId);
	}

	/** Space 笔记变更的监听者：收到 `space_notes.changed`（带 Space id）与每次连接建立时（null = 全部 Space）调用。 */
	private readonly spaceNotesListeners = new Set<
		(spaceId: string | null) => void
	>();

	/** 订阅「某个 Space 的笔记变了」；连接（重新）建立时以 null 通知（全部 Space）。返回取消订阅。 */
	onSpaceNotesChanged(cb: (spaceId: string | null) => void): () => void {
		this.spaceNotesListeners.add(cb);
		return () => {
			this.spaceNotesListeners.delete(cb);
		};
	}

	private emitSpaceNotesChanged(spaceId: string | null) {
		for (const cb of [...this.spaceNotesListeners]) cb(spaceId);
	}

	/** 项目关联变更的监听者（M53）：收到 `project_links.changed`（带项目 id）与每次连接建立时（null = 全部项目）调用。 */
	private readonly projectLinksListeners = new Set<
		(projectId: string | null) => void
	>();

	/** 订阅「某个项目的关联变了」；连接（重新）建立时以 null 通知（全部项目）。返回取消订阅。 */
	onProjectLinksChanged(cb: (projectId: string | null) => void): () => void {
		this.projectLinksListeners.add(cb);
		return () => {
			this.projectLinksListeners.delete(cb);
		};
	}

	private emitProjectLinksChanged(projectId: string | null) {
		for (const cb of [...this.projectLinksListeners]) cb(projectId);
	}

	/** 房间变更的监听者（M46）：收到 `rooms.changed` 时带消息里的 `roomId`（省略 = 全部），每次连接建立时带 null。 */
	private readonly roomsListeners = new Set<
		(roomId: string | undefined | null) => void
	>();
	/** 房间新行的监听者（M46）：`room.message {roomId, seq}`；连接（重新）建立时由 `onRoomsChanged(null)` 全量失效兜底。 */
	private readonly roomMessageListeners = new Set<
		(roomId: string, seq: number) => void
	>();
	/** 正在观看的房间（引用计数）；重连后重发 `room.watch`。 */
	private readonly roomWatches = new Map<string, number>();

	/** 订阅「房间（成员、归档、名字、未读、在忙）可能变了」；`undefined` / `null` = 全部房间。返回取消订阅。 */
	onRoomsChanged(cb: (roomId: string | undefined | null) => void): () => void {
		this.roomsListeners.add(cb);
		return () => {
			this.roomsListeners.delete(cb);
		};
	}

	private emitRoomsChanged(roomId: string | undefined | null) {
		for (const cb of [...this.roomsListeners]) cb(roomId);
	}

	/** 订阅「房间写入了第 seq 行」。返回取消订阅。 */
	onRoomMessage(cb: (roomId: string, seq: number) => void): () => void {
		this.roomMessageListeners.add(cb);
		return () => {
			this.roomMessageListeners.delete(cb);
		};
	}

	/**
	 * 观看一个房间（引用计数）：第一个观看者发 `room.watch`，最后一个取消时发 `room.unwatch`；重连后重发。
	 * 观看期间服务端不为该房间的新帖推送通知。返回取消函数。
	 */
	watchRoom(roomId: string): () => void {
		const n = this.roomWatches.get(roomId) ?? 0;
		this.roomWatches.set(roomId, n + 1);
		if (n === 0) this.send({ type: "room.watch", roomId });
		let done = false;
		return () => {
			if (done) return;
			done = true;
			const cur = this.roomWatches.get(roomId) ?? 0;
			if (cur > 1) this.roomWatches.set(roomId, cur - 1);
			else {
				this.roomWatches.delete(roomId);
				this.send({ type: "room.unwatch", roomId });
			}
		};
	}

	/** artifact 列表变更的监听者（M14）：收到 `artifacts.changed` 与每次连接建立时调用。 */
	private readonly artifactsListeners = new Set<() => void>();
	/** 连接（重新）建立、artifact 观看已重发之后调用：断线期间错过的实时状态（画布等）靠它补回。 */
	private readonly watchesResumedListeners = new Set<() => void>();
	/** 按 artifact id 分发 `artifact.version` / `artifact.activity` / `artifact.canvas`。 */
	private readonly artifactListeners = new Map<
		string,
		Set<(msg: ArtifactEvent) => void>
	>();
	/** 正在观看的 artifact：引用计数与最近一次的画布页；重连后重发 `artifact.watch`。 */
	private readonly artifactWatches = new Map<
		string,
		{ count: number; page?: string }
	>();
	/** `artifact.consent` 的监听者（不按 artifact 分发：同意对话框挂在外壳上）。 */
	private readonly consentListeners = new Set<
		(msg: ArtifactConsentEvent) => void
	>();
	/** 观看集合变化（开始或停止观看某个 artifact）的监听者。 */
	private readonly watchListeners = new Set<() => void>();
	/** 每个正在观看的 artifact 最近一条 `artifact.activity`；停止观看时清掉。 */
	private readonly artifactActivity = new Map<string, ArtifactActivityEvent>();

	/** 正在观看的 artifact 最近一条在场信息；还没收到或没在观看时为 `undefined`。 */
	lastArtifactActivity(id: string): ArtifactActivityEvent | undefined {
		return this.artifactActivity.get(id);
	}

	/** 订阅 `artifact.consent`。返回取消订阅。 */
	onArtifactConsent(cb: (msg: ArtifactConsentEvent) => void): () => void {
		this.consentListeners.add(cb);
		return () => {
			this.consentListeners.delete(cb);
		};
	}

	/** 本客户端是否正在观看 artifact id。 */
	isWatchingArtifact(id: string): boolean {
		return this.artifactWatches.has(id);
	}

	/** 订阅观看集合的变化（开始或停止观看某个 artifact）。返回取消订阅。 */
	onArtifactWatchesChanged(cb: () => void): () => void {
		this.watchListeners.add(cb);
		return () => {
			this.watchListeners.delete(cb);
		};
	}

	private emitWatchesChanged() {
		for (const cb of [...this.watchListeners]) cb();
	}

	/** 订阅「artifact 列表可能变了」；连接（重新）建立时也通知。返回取消订阅。 */
	onArtifactsChanged(cb: () => void): () => void {
		this.artifactsListeners.add(cb);
		return () => {
			this.artifactsListeners.delete(cb);
		};
	}

	private emitArtifactsChanged() {
		for (const cb of [...this.artifactsListeners]) cb();
	}

	/**
	 * 订阅「连接（重新）建立、artifact 观看已重发」：服务端重新登记观看时不回放实时状态（如画布），断线期间
	 * 别处的改动要由订阅者自己重新取。返回取消订阅。
	 */
	onArtifactWatchesResumed(cb: () => void): () => void {
		this.watchesResumedListeners.add(cb);
		return () => {
			this.watchesResumedListeners.delete(cb);
		};
	}

	/** 订阅某个 artifact 的观看者消息（需另外 `watchArtifact` 才会收到）。返回取消订阅。 */
	onArtifact(id: string, cb: (msg: ArtifactEvent) => void): () => void {
		let set = this.artifactListeners.get(id);
		if (!set) {
			set = new Set();
			this.artifactListeners.set(id, set);
		}
		set.add(cb);
		return () => {
			const cur = this.artifactListeners.get(id);
			cur?.delete(cb);
			if (cur?.size === 0) this.artifactListeners.delete(id);
		};
	}

	private sendArtifactWatch(id: string, page?: string) {
		this.send(
			page === undefined
				? { type: "artifact.watch", id }
				: { type: "artifact.watch", id, page },
		);
	}

	/**
	 * 观看一个 artifact（引用计数）；`page` 是画布 artifact 当前所在的画布页（重复调用用来更新）。
	 * 返回取消函数：最后一个观看者取消时发 `artifact.unwatch`。
	 */
	watchArtifact(id: string, page?: string): () => void {
		const cur = this.artifactWatches.get(id);
		const next = { count: (cur?.count ?? 0) + 1, page: page ?? cur?.page };
		this.artifactWatches.set(id, next);
		if (!cur || next.page !== cur.page) this.sendArtifactWatch(id, next.page);
		if (!cur) this.emitWatchesChanged();
		return () => {
			const w = this.artifactWatches.get(id);
			if (!w) return;
			if (w.count > 1)
				this.artifactWatches.set(id, { ...w, count: w.count - 1 });
			else {
				this.artifactWatches.delete(id);
				this.artifactActivity.delete(id);
				this.send({ type: "artifact.unwatch", id });
				this.emitWatchesChanged();
			}
		};
	}

	/** 当前是否正处于冷启动首次 `ws.onopen` 的同步对账发射期内。 */
	get isInitialOpen(): boolean {
		return this._inInitialOpen;
	}

	/** 当前是否正处于 `ws.onopen` 批量对账发射期内（供跨多事件聚合的监听者合并同批失效）。 */
	get isReconciling(): boolean {
		return this._inReconcile;
	}

	connect() {
		this.closedByUser = false;
		this.suspended = false;
		this.bindVisibility(true);
		this.bindNetwork(true);
		if (this.ws || this.reconnectTimer || this.opening) return;
		void this.open();
	}

	private readonly onVisibility = () => {
		if (this.closedByUser) return;
		this.updatePresence();
		this.sendFocus(false);
		if (!host.isForeground()) {
			// 标签切到后台时把挂起的 rAF 写入切到 250ms 后台计时器，避免消息在队列里滞留到回前台（WS1-07）
			this.rescheduleFlushForHidden();
			if (!host.mobile) return;
			if (this.suspendTimer || this.suspended) return;
			this.suspendTimer = setTimeout(() => {
				this.suspendTimer = null;
				this.suspend();
			}, MOBILE_SUSPEND_MS);
			return;
		}
		// 回到前台：立即落地后台积压的帧，避免再等下一拍计时器
		if (this.batch.size > 0) this.flush();
		clearTimeout(this.suspendTimer ?? undefined);
		this.suspendTimer = null;
		if (this.suspended) {
			this.suspended = false;
			connectionStore.setState({ attempts: 0 });
			if (!this.ws && !this.opening) void this.open();
			return;
		}
		this.onWake(false);
	};

	private readonly onSystemWake = () => {
		this.onWake(true);
	};

	private readonly onWindowFocus = (event: Event) => {
		// pageshow 也会触发探活，但不能因此把空闲窗口算作有人在看。
		if (event.type === "focus") this.updatePresence(true);
		this.onWake(false);
	};

	private readonly onWindowBlur = () => {
		this.updatePresence(false);
	};

	/** 前台变化由 host 汇总标签页和壳的可见性；移动壳回前台时 WebView 不一定获得键盘焦点。 */
	private updatePresence(focused = !!host.mobile || document.hasFocus()) {
		this.activeUntil =
			focused && host.isForeground() ? Date.now() + PRESENCE_IDLE_MS : null;
		this.sendPresence();
	}

	/** 只记输入时刻。节流窗口内合并到末尾补报，避免服务端比最后一次输入提前判定空闲。 */
	private readonly onPresenceInput = () => {
		if (this.activeUntil === null) return;
		const now = Date.now();
		this.activeUntil = now + PRESENCE_IDLE_MS;
		if (this.presenceThrottle !== undefined || !this.ws) return;
		const delay = this.nextPresenceAt - now;
		if (delay <= 0) {
			this.sendPresence();
			return;
		}
		clearTimeout(this.presenceIdle);
		this.presenceThrottle = setTimeout(this.sendPresence, delay);
	};

	private clearPresenceTimers() {
		clearTimeout(this.presenceIdle);
		clearTimeout(this.presenceThrottle);
		this.presenceIdle = undefined;
		this.presenceThrottle = undefined;
	}

	private readonly sendPresence = () => {
		this.clearPresenceTimers();
		if (this.ws?.readyState !== WebSocket.OPEN) return;
		const now = Date.now();
		const remaining = (this.activeUntil ?? 0) - now;
		const active = remaining > 0 && host.isForeground();
		const surface = host.mobile ? "mobile" : host.desktop ? "desktop" : "web";
		this.send({ type: "presence", active, surface });
		this.nextPresenceAt = active ? now + PRESENCE_THROTTLE_MS : 0;
		if (active) this.presenceIdle = setTimeout(this.sendPresence, remaining);
	};

	/**
	 * 系统休眠唤醒 / 窗口聚焦 / 恢复联网 / 切回前台时的统一恢复入口：
	 * - 正处退避等待：立即重连；
	 * - 取票据或 WS 握手卡住：放弃卡死的尝试并重启一轮；
	 * - 连接表面仍 OPEN 但已静默较久（或明确收到系统唤醒/联网恢复）：立即 4s 快速 ping 探活。
	 */
	private onWake(forceProbe: boolean) {
		if (this.closedByUser || this.suspended) return;
		if (this.reconnectTimer && !this.ws && !this.opening) {
			this.retryNow();
			return;
		}
		if (
			this.opening &&
			(forceProbe || Date.now() - this.openStartedAt >= WAKE_STALE_OPEN_MS)
		) {
			this.retryNow();
			return;
		}
		if (
			this.ws?.readyState === WebSocket.CONNECTING &&
			(forceProbe || Date.now() - this.openStartedAt >= WAKE_STALE_OPEN_MS)
		) {
			this.retryNow();
			return;
		}
		if (
			this.ws?.readyState === WebSocket.OPEN &&
			(forceProbe ||
				(this.lastActivityAt > 0 &&
					Date.now() - this.lastActivityAt >= WAKE_PROBE_IDLE_MS))
		) {
			this.probeNow();
		}
	}

	/** 立即发一次 ping，若 `WAKE_PROBE_TIMEOUT_MS` 内无任何服务端消息则判定半开死连接并重连。 */
	private probeNow() {
		if (this.probeTimer !== undefined) return;
		if (this.ws?.readyState !== WebSocket.OPEN) return;
		if (!this.send({ type: "ping" })) return;
		this.awaitingPong = true;
		const target = this.ws;
		this.probeTimer = setTimeout(() => {
			this.probeTimer = undefined;
			if (this.ws === target && this.awaitingPong) {
				this.abandon("heartbeat timeout");
			}
		}, WAKE_PROBE_TIMEOUT_MS);
	}

	/** 摘掉并关闭 socket、作废在等票据的 open、取消重连；不解绑前台监听、不算用户关闭。 */
	private suspend() {
		if (this.closedByUser) return;
		this.suspended = true;
		this.dropConnection();
	}

	/** 同步断开当前连接（close 与后台挂起共用）。 */
	private dropConnection() {
		// 作废仍在等票据的 open()，避免 close→connect 快速交替时建出两条连接
		this.generation++;
		this.opening = false;
		this.ticketAbort?.abort();
		this.ticketAbort = null;
		clearTimeout(this.reconnectTimer ?? undefined);
		this.reconnectTimer = null;
		const ws = this.ws;
		if (ws) {
			// 原生 close 事件是异步的：先同步清理，再关闭；旧 socket 的回调全部摘掉
			this.teardown(ws, "connection closed");
			ws.onopen = null;
			ws.onmessage = null;
			ws.onclose = null;
			ws.close();
		}
		// 没有 socket（在等票据、已挂起）时 teardown 不会跑，这里同样要清
		this.resetEffects();
		connectionStore.setState({ status: "idle", heardAt: undefined });
	}

	private bindVisibility(on: boolean) {
		if (on) {
			this.offForeground ??= host.onForegroundChange(this.onVisibility);
			this.offWake ??= host.onWake?.(this.onSystemWake) ?? null;
		} else {
			this.offForeground?.();
			this.offForeground = null;
			this.offWake?.();
			this.offWake = null;
		}
	}

	/** 页面不在前台时不 focus 任何线程。 */
	private effectiveFocus(): string | null {
		return host.isForeground() ? this.focused : null;
	}

	/** 发出当前应有的 focus；`force` = 不管与上次是否相同（新连接）。 */
	private sendFocus(force: boolean) {
		const threadId = this.effectiveFocus();
		if (!force && threadId === this.sentFocus) return;
		// 移动壳：主人在前台看着这条线程（打开线程、回到前台、重连）就清掉它在通知中心里已投递的通知。
		// 不能只靠 notifications.read：别处已读过的线程再打开时服务端不会再广播已读
		if (threadId) host.mobile?.clearNotifications(threadId);
		if (this.send({ type: "focus", threadId })) this.sentFocus = threadId;
	}

	close() {
		this.closedByUser = true;
		this.openCount = 0;
		this.clearPrefetches();
		this.bindVisibility(false);
		this.bindNetwork(false);
		clearTimeout(this.suspendTimer ?? undefined);
		this.suspendTimer = null;
		this.suspended = false;
		this.dropConnection();
		uiOpenStore.getState().reset();
	}

	/** 连接作废时的统一清理：停 ping、放开连接引用、丢掉待执行的副作用。在途命令留到重连后用同一个幂等键重发
	 * （消息与作答停表，结果由重连后的那次给出；其余命令的计时照走）；只有用户主动关闭时立即拒绝。 */
	private teardown(ws: WebSocket, reason: string) {
		if (this.ws === ws) {
			this.ws = null;
			this.sentFocus = undefined;
		}
		// 没到齐的补发先并入已到的几批：重连后从这里续传，不必整窗重来
		if (this.replays.size > 0) {
			this.replays.clear();
			this.flush();
		}
		this.clearPresenceTimers();
		clearInterval(this.pingTimer);
		this.pingTimer = undefined;
		clearTimeout(this.stableTimer);
		this.stableTimer = undefined;
		clearTimeout(this.probeTimer);
		this.probeTimer = undefined;
		clearTimeout(this.connectTimer);
		this.connectTimer = undefined;
		this.awaitingPong = false;
		for (const [id, p] of this.pending) {
			if (!this.closedByUser && !p.once) {
				if (!checkable(p)) continue;
				clearTimeout(p.timer);
				p.timer = undefined;
				continue;
			}
			clearTimeout(p.timer);
			this.pending.delete(id);
			p.reject(new OmpCommandError(p.command, "disconnected", reason));
		}
		this.resetEffects();
	}

	/** 去抖中的副作用与重订阅只对当前连接有效：重连后重新订阅，快照会重新判定要拉什么。 */
	private resetEffects() {
		for (const timer of this.effectTimers.values()) clearTimeout(timer);
		this.effectTimers.clear();
		for (const r of this.subRetries.values()) clearTimeout(r.timer);
		this.subRetries.clear();
	}

	/** `sub_failed`：服务端没有登记（或在补发途中撤销了）这次订阅，按退避重新 sub。 */
	private retrySub(threadId: string) {
		if (!this.subs.has(threadId)) return;
		let r = this.subRetries.get(threadId);
		if (!r) {
			r = { attempts: 0, snapshotSeen: false };
			this.subRetries.set(threadId, r);
		}
		r.snapshotSeen = false;
		if (r.timer !== undefined) return;
		const retry = r;
		retry.timer = setTimeout(
			() => {
				retry.timer = undefined;
				this.resync(threadId);
			},
			backoffMs(retry.attempts++),
		);
	}

	/** 失败后的新订阅已补发追平它的快照：这次订阅成功，清掉连续失败计数。 */
	private subSettled(threadId: string, lastSeq: number) {
		const r = this.subRetries.get(threadId);
		if (!r?.snapshotSeen) return;
		const target = peekThreadStore(threadId)?.getState().snapshotLastSeq;
		if (target === undefined || lastSeq < target) return;
		clearTimeout(r.timer);
		this.subRetries.delete(threadId);
	}

	/** 没连着时页面停在哪一刻：按最后收到消息算，休眠后才发现断了的也不按发现的时刻。 */
	private heard(): { heardAt?: number } {
		return this.lastActivityAt > 0 ? { heardAt: this.lastActivityAt } : {};
	}

	private async open() {
		const generation = this.generation;
		this.opening = true;
		this.openStartedAt = Date.now();
		const attempts = connectionStore.getState().attempts;
		connectionStore.setState({
			status: attempts > 0 ? "reconnecting" : "connecting",
			...this.heard(),
		});
		let ticket: string;
		const ac = new AbortController();
		this.ticketAbort = ac;
		const ticketTimer = setTimeout(() => {
			ac.abort(new DOMException("Ticket timed out", "TimeoutError"));
		}, TICKET_TIMEOUT_MS);
		try {
			const res = await unwrap(
				api.POST("/api/v1/ws-ticket", { signal: ac.signal }),
			);
			ticket = res.ticket;
		} catch (err) {
			if (generation !== this.generation) return;
			this.opening = false;
			if (err instanceof ApiError && err.status === 401) {
				connectionStore.setState({
					status: "unauthorized",
					heardAt: undefined,
				});
				return;
			}
			this.scheduleReconnect(String(err));
			return;
		} finally {
			clearTimeout(ticketTimer);
			if (this.ticketAbort === ac) this.ticketAbort = null;
		}
		if (this.closedByUser || generation !== this.generation) return;
		this.opening = false;
		const proto = location.protocol === "https:" ? "wss:" : "ws:";
		const ws = new WebSocket(
			`${proto}//${location.host}/api/v1/ws?ticket=${encodeURIComponent(ticket)}`,
		);
		this.ws = ws;
		this.connectTimer = setTimeout(() => {
			this.connectTimer = undefined;
			if (this.ws === ws && ws.readyState === WebSocket.CONNECTING) {
				this.abandon("connect timeout");
			}
		}, CONNECT_TIMEOUT_MS);
		ws.onopen = () => {
			if (this.ws !== ws) return;
			clearTimeout(this.connectTimer);
			this.connectTimer = undefined;
			this.openCount++;
			this.lastActivityAt = Date.now();
			this.lastPingTickAt = this.lastActivityAt;
			// 对外发布 open 之前先报在场，避免同步监听者发出的 focus 被按旧客户端处理。
			this.sendPresence();
			connectionStore.setState({
				status: "open",
				lastError: undefined,
				heardAt: undefined,
			});
			this.stableTimer = setTimeout(() => {
				this.stableTimer = undefined;
				connectionStore.setState({ attempts: 0 });
			}, STABLE_CONNECTION_MS);
			this.sendFocus(true);
			for (const [threadId] of this.subs) this.sendSub(threadId);
			// 断线前没等到应答的命令：用同一个 id 与幂等键重发，服务端挂接在途的或重放已结束的应答
			for (const [id, p] of this.pending) {
				if (this.openCount === 1 && !p.unsent) continue;
				if (checkable(p) && !p.unsent && Date.now() - p.at > RESEND_WITHIN_MS) {
					this.pending.delete(id);
					p.reject(
						new OmpCommandError(p.command, "send_unconfirmed", "offline"),
					);
					continue;
				}
				this.send({ ...p.msg, id });
				if (p.unsent) p.onHeld?.(undefined);
				p.unsent = false;
				p.timer ??= this.expire(id, p);
			}
			for (const threadId of this.watching)
				if (this.subs.has(threadId))
					this.send({ type: "term.watch", threadId, on: true });
			// 心跳：上一次 ping 到下一次之间一条消息都没收到 = 连接已死（半开），放弃并重连；
			// 若两拍之间墙钟跳变超过 SLEEP_JUMP_MS，说明刚经历系统休眠（且可能未触发 visibilitychange），立刻 4s 探活。
			this.awaitingPong = false;
			this.pingTimer = setInterval(() => {
				const now = Date.now();
				const jumped =
					this.lastPingTickAt > 0 && now - this.lastPingTickAt > SLEEP_JUMP_MS;
				this.lastPingTickAt = now;
				if (this.awaitingPong) {
					this.abandon("heartbeat timeout");
					return;
				}
				if (jumped) {
					this.probeNow();
					return;
				}
				if (this.send({ type: "ping" })) this.awaitingPong = true;
			}, PING_INTERVAL_MS);
			this._inInitialOpen = this.openCount === 1;
			this._inReconcile = true;
			try {
				this.emitSchedulesChanged();
				this.emitGitHubChanged();
				this.emitSshChanged();
				this.emitProjectRepoChanged(null);
				this.emitProjectTodosChanged(null);
				this.emitSpaceNotesChanged(null);
				this.emitOwnerQuestionsChanged();
				this.emitThreadResultChanged(null);
				for (const cb of [...this.heldAnswersStaleListeners]) cb();
				this.emitProjectLinksChanged(null);
				this.emitBoxesChanged();
				this.emitAssistantIdentityChanged(null);
				this.emitBotsChanged();
				this.emitCharactersChanged();
				for (const roomId of this.roomWatches.keys())
					this.send({ type: "room.watch", roomId });
				this.emitRoomsChanged(null);
				this.emitAssistantGateChanged();
				this.emitComposerChanged();
				this.emitComposerDraft(null);
				this.emitAttentionChanged();
				this.emitWorkItemsChanged(null);
				this.emitMainTurnTitle(null, null);
				this.emitSandboxesChanged(null);
				this.emitBrowserRelayState(null);
				this.emitBrowserRelayClients(null);
				for (const [id, w] of this.artifactWatches)
					this.sendArtifactWatch(id, w.page);
				this.emitArtifactsChanged();
				for (const cb of [...this.watchesResumedListeners]) cb();
				if (this.openCount > 1) {
					for (const cb of [...this.reconnectedListeners]) cb();
				}
			} finally {
				this._inInitialOpen = false;
				this._inReconcile = false;
			}
		};
		ws.onmessage = (ev) => {
			if (this.ws !== ws || typeof ev.data !== "string") return;
			// 任何消息都说明连接活着（不只 pong）
			this.awaitingPong = false;
			this.lastActivityAt = Date.now();
			if (this.probeTimer !== undefined) {
				clearTimeout(this.probeTimer);
				this.probeTimer = undefined;
			}
			let msg: WsServerMessage;
			try {
				msg = JSON.parse(ev.data) as WsServerMessage;
			} catch {
				return;
			}
			this.handle(msg);
		};
		ws.onclose = (ev?: CloseEvent) => {
			if (this.ws !== ws) return;
			// 带上关闭码与原因，便于从连接状态看出是服务端主动断开（如 1008 slow consumer）
			const reason = ev?.code
				? `closed ${ev.code}${ev.reason ? ` ${ev.reason}` : ""}`
				: "closed";
			this.teardown(ws, "connection closed");
			if (!this.closedByUser) this.scheduleReconnect(reason);
		};
	}

	/**
	 * 放弃一条已死的连接（心跳无回音、浏览器报断网）：同步清理、摘掉旧回调再关闭，然后按退避重连。
	 * 半开的 TCP（断网、休眠唤醒、换网络）不会触发 close 事件，只靠 onclose 会一直显示「已连接」。
	 */
	private abandon(reason: string) {
		const ws = this.ws;
		if (!ws) return;
		this.teardown(ws, reason);
		ws.onopen = null;
		ws.onmessage = null;
		ws.onclose = null;
		ws.close();
		if (!this.closedByUser) this.scheduleReconnect(reason);
	}

	private readonly onOffline = () => {
		if (this.closedByUser || this.suspended) return;
		// 还在等票据的 open 立即中止并作废（断网时它只会挂死）；已有连接直接放弃
		if (this.opening) {
			this.generation++;
			this.opening = false;
			this.ticketAbort?.abort();
			this.ticketAbort = null;
			this.scheduleReconnect("offline");
		}
		this.abandon("offline");
	};

	private readonly onOnline = () => {
		this.onWake(true);
	};

	private bindNetwork(on: boolean) {
		if (typeof window === "undefined") return;
		if (on && !this.networkBound) {
			window.addEventListener("offline", this.onOffline);
			window.addEventListener("online", this.onOnline);
			window.addEventListener("focus", this.onWindowFocus);
			window.addEventListener("pageshow", this.onWindowFocus);
			window.addEventListener("blur", this.onWindowBlur);
			for (const input of PRESENCE_INPUTS)
				window.addEventListener(input, this.onPresenceInput, {
					capture: true,
					passive: true,
				});
			this.updatePresence();
			this.networkBound = true;
		} else if (!on && this.networkBound) {
			window.removeEventListener("offline", this.onOffline);
			window.removeEventListener("online", this.onOnline);
			window.removeEventListener("focus", this.onWindowFocus);
			window.removeEventListener("pageshow", this.onWindowFocus);
			window.removeEventListener("blur", this.onWindowBlur);
			for (const input of PRESENCE_INPUTS)
				window.removeEventListener(input, this.onPresenceInput, true);
			this.activeUntil = null;
			this.networkBound = false;
		}
	}

	private scheduleReconnect(reason: string) {
		const attempts = connectionStore.getState().attempts;
		connectionStore.setState({
			status: "reconnecting",
			attempts: attempts + 1,
			lastError: reason,
			...this.heard(),
		});
		this.reconnectTimer = setTimeout(() => {
			this.reconnectTimer = null;
			void this.open();
		}, backoffMs(attempts));
	}

	/** 立即重连（用户点「重试」或唤醒解除卡死的取票据 / 握手状态）。 */
	retryNow() {
		clearTimeout(this.reconnectTimer ?? undefined);
		this.reconnectTimer = null;
		if (this.opening) {
			this.generation++;
			this.opening = false;
			this.ticketAbort?.abort();
			this.ticketAbort = null;
		}
		if (this.ws && this.ws.readyState !== WebSocket.OPEN) {
			const ws = this.ws;
			this.teardown(ws, "retry");
			ws.onopen = null;
			ws.onmessage = null;
			ws.onclose = null;
			ws.close();
		}
		connectionStore.setState({ attempts: 0 });
		if (!this.ws) void this.open();
	}

	private send(msg: object): boolean {
		if (this.ws?.readyState !== WebSocket.OPEN) return false;
		this.ws.send(JSON.stringify(msg));
		return true;
	}

	private sendSub(threadId: string) {
		const st = peekThreadStore(threadId)?.getState();
		const afterSeq = st?.lastSeq ?? 0;
		const transcriptRev = st?.transcriptRev;
		const tail = this.tails.get(threadId);
		// tail 只在服务端实际从 seq 0 补发（本地没有条目或需要全量重放）时生效，续传时它被忽略
		this.send({
			type: "sub",
			threadId,
			afterSeq,
			...(transcriptRev != null ? { transcriptRev } : {}),
			...(tail != null ? { tail } : {}),
		});
	}

	/** 补发不会再到齐（服务端撤销、转录重置）：已到的几批立即并入 store，从那里续传。 */
	private endReplay(threadId: string) {
		if (this.replays.delete(threadId)) this.flush();
	}

	/** 重新订阅一个线程（拿权威快照恢复待答 UI 等状态）；未订阅则无操作。 */
	resync(threadId: string) {
		if (!this.subs.has(threadId)) return;
		this.flush();
		this.sendSub(threadId);
	}

	/** 显式导航：打断退避但不打断正常取票。仅预订阅，不冒充已在前台看到目标。 */
	prepareIntent(threadId?: string, opts?: { tail?: number }) {
		if (this.closedByUser) return;
		if (this.suspended && host.isForeground()) this.onVisibility();
		else this.onWake(false);
		if (this.intentPrefetch && this.intentPrefetch !== threadId)
			this.releasePrefetch(this.intentPrefetch);
		if (!threadId) return;
		if (this.subs.has(threadId)) {
			if (!this.prefetches.has(threadId)) this.resync(threadId);
			return;
		}
		this.intentPrefetch = threadId;
		this.startPrefetch(threadId, opts);
	}

	/**
	 * 侧栏点击前（pointerdown）预订阅线程，提前 60–150ms 发出 `sub` 并预热快照与补发；
	 * 若用户在 `PREFETCH_TTL_MS` 内真正进入线程，`subscribe()` 直接接管该订阅而不重复发 `sub`；
	 * 否则到期自动退订释放。
	 */
	prefetchThread(threadId: string, opts?: { tail?: number }) {
		if (this.ws?.readyState !== WebSocket.OPEN) return;
		this.startPrefetch(threadId, opts);
	}

	private startPrefetch(threadId: string, opts?: { tail?: number }) {
		const existing = this.prefetches.get(threadId);
		if (existing !== undefined) {
			clearTimeout(existing);
			this.prefetches.set(
				threadId,
				setTimeout(() => this.releasePrefetch(threadId), PREFETCH_TTL_MS),
			);
			return;
		}
		if (this.subs.has(threadId)) return;
		this.subs.set(threadId, 1);
		if (opts?.tail != null && !this.tails.has(threadId))
			this.tails.set(threadId, opts.tail);
		pinThreadStore(threadId);
		this.sendSub(threadId);
		this.prefetches.set(
			threadId,
			setTimeout(() => this.releasePrefetch(threadId), PREFETCH_TTL_MS),
		);
	}

	private releasePrefetch(threadId: string) {
		const timer = this.prefetches.get(threadId);
		if (timer === undefined) return;
		clearTimeout(timer);
		this.prefetches.delete(threadId);
		if (this.intentPrefetch === threadId) this.intentPrefetch = undefined;
		this.decrementSub(threadId);
	}

	private clearPrefetches() {
		for (const id of [...this.prefetches.keys()]) this.releasePrefetch(id);
	}

	private decrementSub(threadId: string) {
		const left = (this.subs.get(threadId) ?? 1) - 1;
		if (left > 0) this.subs.set(threadId, left);
		else {
			this.subs.delete(threadId);
			this.tails.delete(threadId);
			clearTimeout(this.subRetries.get(threadId)?.timer);
			this.subRetries.delete(threadId);
			this.send({ type: "unsub", threadId });
			unpinThreadStore(threadId);
		}
	}

	/**
	 * 订阅线程（引用计数）；连接恢复后自动以 afterSeq 补拉。
	 * `tail`（M19）：从头补发时只补最近 tail 条，更早的经 `loadEarlierEntries` 翻页；以首个带它的订阅为准。
	 */
	subscribe(threadId: string, opts?: { tail?: number }): () => void {
		const prefetchTimer = this.prefetches.get(threadId);
		if (prefetchTimer !== undefined) {
			// 接管预订阅：直接复用已发出的 `sub` 与钉住的 store，不重复发包；若快照在预取期已到达则补通知终端中心
			clearTimeout(prefetchTimer);
			this.prefetches.delete(threadId);
			if (this.intentPrefetch === threadId) this.intentPrefetch = undefined;
			if (opts?.tail != null && !this.tails.has(threadId))
				this.tails.set(threadId, opts.tail);
			if (peekThreadStore(threadId)?.getState().snapshotReceived)
				terminalHub.onSnapshot(threadId);
			return () => this.decrementSub(threadId);
		}
		const n = this.subs.get(threadId) ?? 0;
		this.subs.set(threadId, n + 1);
		if (opts?.tail != null && !this.tails.has(threadId))
			this.tails.set(threadId, opts.tail);
		if (n === 0) {
			pinThreadStore(threadId);
			this.sendSub(threadId);
		}
		return () => this.decrementSub(threadId);
	}

	/** 开关某线程的实时终端输出（服务端要求已订阅该线程；未订阅时只记下）。 */
	termWatch(threadId: string, on: boolean) {
		if (on) this.watching.add(threadId);
		else this.watching.delete(threadId);
		if (this.subs.has(threadId))
			this.send({ type: "term.watch", threadId, on });
	}

	/** 记下正在看的线程（`null` = 不在任何线程页）；标签页可见时才真正 focus。 */
	focus(threadId: string | null) {
		this.focused = threadId;
		this.sendFocus(false);
	}

	/**
	 * 发送 omp 命令；成功返回应答 `data`，失败抛 OmpCommandError。断线后没等到应答的命令在重连后补发；`once` 的不补发，
	 * 断线即失败。消息等应答超时后先核对：受理了就算成功，核对不出结果的抛 `send_unconfirmed`。
	 * `onHeld`：没有连接时不失败，留到连上再发（只对消息有效）。
	 */
	cmd<T extends OmpCommand>(
		threadId: string,
		frame: T,
		timeoutMs = DEFAULT_TIMEOUT_MS,
		once = false,
		onHeld?: OnHeld,
	): Promise<ResponseData<T["type"]>> {
		const msg = { type: "cmd", threadId, key: commandKey(), frame } as const;
		// 应答 data 的形状由 omp 的命令表决定，按命令类型信任之
		if (MESSAGE_COMMANDS.has(frame.type) && !once)
			return this.requestChecked(frame.type, msg, timeoutMs, onHeld).catch(
				(e) => {
					throw e instanceof OmpCommandError && e.code === "timeout"
						? new OmpCommandError(frame.type, "send_unconfirmed", e.message)
						: e;
				},
			) as Promise<ResponseData<T["type"]>>;
		return this.request(frame.type, msg, timeoutMs, once) as Promise<
			ResponseData<T["type"]>
		>;
	}

	/** 用户当场确认停止一个 agent 不能核对的回合：换一张只在这条连接上有效、只能用一次的票。 */
	confirmStop(threadId: string, turn: string): Promise<string> {
		return this.request(
			"abort",
			{ type: "stop.confirm", threadId, turn },
			STOP_CONFIRM_TIMEOUT_MS,
			true,
		) as Promise<string>;
	}

	/**
	 * 别处（iOS 分享扩展）用 `key` 发往线程的消息，服务端收到过没有；只核对、不下发，回答没收到过的，迟到的原件也不再受理。
	 * 核对不出结果（没有连接、超时、键已过期）时抛错。
	 */
	async wasReceived(
		threadId: string,
		key: string,
		sentAt: number,
	): Promise<boolean> {
		// 断线期间请求停表、等连上再问；调用方等着出界面，另设总时限
		let timer: Timer | undefined;
		const limit = new Promise<never>((_, reject) => {
			timer = setTimeout(
				() => reject(new OmpCommandError("prompt", "timeout", "")),
				ANSWER_TIMEOUT_MS,
			);
		});
		const msg: KeyedMsg = {
			type: "cmd",
			threadId,
			key,
			frame: { type: "prompt", message: "" },
			check: true,
		};
		try {
			await Promise.race([
				this.request("prompt", msg, ANSWER_TIMEOUT_MS, false, () => {}),
				limit,
			]);
			return true;
		} catch (e) {
			// 同一个键再核对一次时，「没收到过」是重放的应答，写在 error 里而没有 code
			const code =
				e instanceof OmpCommandError
					? e.code === "command_failed"
						? e.message
						: e.code
					: "";
			// 没送达、已还给主人的，正文在输入框上方
			if (code === "send_returned") return true;
			// 服务端的键只留 24 小时，隔太久的「没收到过」不能当真
			if (
				code === "send_not_received" &&
				Date.now() - sentAt < RESEND_WITHIN_MS
			)
				return false;
			throw e;
		} finally {
			clearTimeout(timer);
		}
	}

	/**
	 * 同 `request`，但超时不等于没送达：再用同一个键核对第一次的结果（不会下发），这时正好断线就等连上再问。
	 * 仍是 `timeout` 就是核对不出结果。
	 */
	private async requestChecked(
		command: string,
		msg: KeyedMsg,
		timeoutMs: number,
		onHeld?: OnHeld,
		once = false,
	): Promise<unknown> {
		try {
			return await this.request(command, msg, timeoutMs, once, onHeld);
		} catch (e) {
			if (!(e instanceof OmpCommandError && e.code === "timeout")) throw e;
			return this.request(
				command,
				{ ...msg, check: true },
				ANSWER_TIMEOUT_MS,
				false,
				() => {},
			).catch((checked) => {
				throw neverSent(checked) ? e : checked;
			});
		}
	}

	private expire(id: string, p: PendingCmd): Timer {
		return setTimeout(() => {
			this.pending.delete(id);
			p.reject(new OmpCommandError(p.command, "timeout", "command timed out"));
		}, p.timeoutMs);
	}

	/** 发出并等回执；断线后留到重连再发（见 `onopen`），`once` 的断线即失败；超时或主动关闭也算失败。 */
	private request(
		command: string,
		msg: PendingCmd["msg"],
		timeoutMs: number,
		once = false,
		onHeld?: OnHeld,
	): Promise<unknown> {
		const id = `c${++this.seq}`;
		// 不用 Promise.withResolvers：macOS 13 / 旧 iPadOS 的 WebView 不支持
		return new Promise((resolve, reject) => {
			const sent = this.send({ ...msg, id });
			if (!sent && !(onHeld && isReconnecting())) {
				reject(new OmpCommandError(command, "disconnected", NOT_CONNECTED));
				return;
			}
			const p: PendingCmd = {
				command,
				resolve,
				reject,
				timer: undefined,
				timeoutMs,
				unsent: !sent,
				onHeld,
				at: Date.now(),
				msg,
				once,
			};
			if (sent) p.timer = this.expire(id, p);
			this.pending.set(id, p);
			if (sent) return;
			onHeld?.(() => {
				if (!p.unsent || !this.pending.delete(id)) return;
				reject(new OmpCommandError(command, "cancelled", "cancelled"));
			});
		});
	}

	/** `extension_ui_response` 等侧通道应答（先到先得）。 */
	uiResponse(threadId: string, frame: object): boolean {
		return this.send({ type: "ui.response", threadId, frame });
	}

	/**
	 * 作答并等服务端收下。迟迟没有回执时探测连接：已断而没发现的会重连，并用同一个 `key` 重发，不会重复提交。
	 * 失败抛 OmpCommandError：请求已被别的作答答掉为 `ui_resolved`；`timeout` 是核对不出结果。
	 */
	async answerUi(
		threadId: string,
		frame: object,
		key: string,
		onHeld?: OnHeld,
	): Promise<void> {
		const probe = setTimeout(() => this.probeNow(), ANSWER_PROBE_MS);
		try {
			await this.requestChecked(
				"extension_ui_response",
				{ type: "ui.response", threadId, frame, key },
				ANSWER_TIMEOUT_MS,
				onHeld,
			);
		} finally {
			clearTimeout(probe);
		}
	}

	/**
	 * 把回答作为主人的一条消息发出（带密钥引用时，见 `lib/ask-secret.ts`）。消息不认提问编号，断线期间提问可能已经结束，
	 * 所以断线即失败、不自动补发，由主人看着卡片用同一个 `key` 重试。
	 * `denies`：这是拒绝那条审批时附的说明，审批已在别处处理时服务端不发，回 `ui_resolved`。
	 */
	async answerByMessage(
		threadId: string,
		message: string,
		key: string,
		denies?: string,
	): Promise<void> {
		await this.requestChecked(
			"steer",
			{
				type: "cmd",
				threadId,
				frame: {
					type: "steer",
					message,
					...(denies && { orynDenies: denies }),
				},
				key,
			},
			DEFAULT_TIMEOUT_MS,
			undefined,
			true,
		);
	}

	/** 取回 `keys` 里还没送出的消息；控制面按键处理，断线重连后补发结果相同。 */
	async returnWaiting(
		threadId: string,
		keys: string[],
	): Promise<{ results: Schemas["WaitingResult"][] }> {
		const probe = setTimeout(() => this.probeNow(), ANSWER_PROBE_MS);
		try {
			return (await this.request(
				"waiting.return",
				{ type: "waiting.return", threadId, keys },
				DEFAULT_TIMEOUT_MS,
			)) as { results: Schemas["WaitingResult"][] };
		} finally {
			clearTimeout(probe);
		}
	}

	/** 会话结束：作废还没等到回执的作答与还没发出的消息，重新连上后不再补发。 */
	cancelUnsettled(): void {
		for (const [id, p] of this.pending) {
			if (p.msg.type !== "ui.response" && !p.unsent) continue;
			clearTimeout(p.timer);
			this.pending.delete(id);
			p.reject(new OmpCommandError(p.command, "cancelled", "session ended"));
		}
	}

	private handle(msg: WsServerMessage) {
		switch (msg.type) {
			case "index":
				indexStore.getState().setAll(msg.threads, msg.rev);
				return;
			case "index.patch":
				indexStore.getState().patch(msg.upsert, msg.remove, msg.rev);
				for (const t of msg.upsert) {
					if (peekThreadStore(t.id))
						this.enqueue(t.id, { type: "thread", thread: t });
				}
				return;
			case "thread.snapshot":
				indexStore.getState().upsertThread(msg.thread);
				if (msg.orb) acceptOrbPush(msg.orb);
				for (const o of msg.keptOrbs ?? []) acceptOrbPush(o);
				// 上一次补发没到齐就重新订阅了：攒着的几批作废。攒批期间 store 的游标没动过，新的补发从同一处（或更早）补起
				if (this.replays.delete(msg.threadId)) {
					const held = this.batch.get(msg.threadId);
					if (held)
						this.batch.set(
							msg.threadId,
							held.filter((m) => m.type !== "entries"),
						);
				}
				this.enqueue(msg.threadId, { type: "thread.snapshot", snapshot: msg });
				// 终端同步读 store 里的就绪前提：先落地快照
				this.flush();
				// 落后于快照：服务端随后补发，总以一条 lastSeq 到快照 lastSeq 的 entries 收尾
				if (this.subs.has(msg.threadId)) {
					const s = peekThreadStore(msg.threadId)?.getState();
					if (s && s.lastSeq < msg.lastSeq)
						this.replays.set(msg.threadId, msg.lastSeq);
				}
				// 副作用按落地后的 store 判断（快照沿用本地 btw，是否有未终结的一轮要看它）
				{
					const s = peekThreadStore(msg.threadId)?.getState();
					if (s)
						for (const eff of snapshotEffects(msg, s))
							this.scheduleEffect(msg.threadId, eff);
				}
				terminalHub.onSnapshot(msg.threadId);
				// 失败之后的快照只可能来自新发出的 sub；无需补发（本地已追平快照）时订阅即已成功
				{
					const r = this.subRetries.get(msg.threadId);
					if (r) r.snapshotSeen = true;
					const s = peekThreadStore(msg.threadId)?.getState();
					if (s) this.subSettled(msg.threadId, s.lastSeq);
				}
				return;
			case "entries": {
				const target = this.replays.get(msg.threadId);
				if (target !== undefined && msg.lastSeq >= target)
					this.replays.delete(msg.threadId);
				// 首次打开线程或 fullReplay 补发时跳过 14ms 流式节流，尽快上屏
				const st = peekThreadStore(msg.threadId)?.getState();
				const urgent = !st || st.entries.length === 0 || st.awaitingReplay;
				this.enqueue(msg.threadId, { type: "entries", msg }, urgent);
				this.subSettled(msg.threadId, msg.lastSeq);
				return;
			}
			case "transcript.reset":
				// 先同步落地（清空条目、记下新 rev），再以 afterSeq=0 重新订阅
				this.enqueue(msg.threadId, {
					type: "transcript.reset",
					transcriptRev: msg.transcriptRev,
				});
				this.endReplay(msg.threadId);
				this.resync(msg.threadId);
				return;
			case "agent.waiting":
				this.enqueue(msg.threadId, {
					type: "agent.waiting",
					waiting: msg.waiting,
				});
				return;
			case "plan.resolved":
				this.enqueue(msg.threadId, { type: "plan.resolved" });
				return;
			case "agent.status":
				this.enqueue(msg.threadId, {
					type: "agent.status",
					status: msg.status,
				});
				// 订阅时 agent 还没就绪（新线程、orb 冻结或控制面重启后唤醒）的快照不带 state 与命令表：就绪时补拉，
				// 否则输入坞一直显示「模型未知」、头像行写模型 id，要等下一个回合结束
				if (msg.status === "ready") {
					this.scheduleEffect(msg.threadId, "refresh_state");
					this.scheduleEffect(msg.threadId, "refresh_commands");
					// agent 换代：上一代在答的 btw 的终帧可能没发出，向新一代取权威历史
					this.scheduleBtwRefresh(msg.threadId);
				}
				return;
			case "agent.turn":
				this.enqueue(msg.threadId, { type: "agent.turn", turn: msg.turn });
				return;
			case "stop.ticket": {
				const p = this.take(msg.id);
				p?.resolve(msg.ticket);
				return;
			}
			case "frame": {
				if (TERMINAL_FRAMES[String(msg.frame.type)]) {
					terminalHub.onFrame(
						msg.threadId,
						msg.frame as unknown as RpcTerminalFrame,
					);
					return;
				}
				const frame = msg.frame as OmpFrame;
				// 实时帧在补发结束之后才放出：收到它就不再等
				this.replays.delete(msg.threadId);
				this.enqueue(msg.threadId, { type: "frame", frame });
				for (const eff of effectsOf(frame))
					this.scheduleEffect(msg.threadId, eff);
				return;
			}
			case "res": {
				const p = this.take(msg.id);
				if (!p) return;
				const r = msg.response;
				if (r.success === false) {
					const code = typeof r.code === "string" ? r.code : "command_failed";
					p.reject(
						new OmpCommandError(
							p.command,
							code,
							typeof r.error === "string" ? r.error : "",
						),
					);
				} else p.resolve(r.data);
				return;
			}
			case "ui.resolved":
				this.enqueue(msg.threadId, {
					type: "ui.resolved",
					requestId: msg.requestId,
				});
				return;
			case "live.reset":
				this.enqueue(msg.threadId, {
					type: "live.reset",
					processEnded: msg.processEnded,
				});
				// 工作标志与待答状态已作废，拉回权威 state
				this.scheduleEffect(msg.threadId, "refresh_state");
				this.flush();
				terminalHub.onLiveReset(msg.threadId);
				return;
			case "term.lagged":
				terminalHub.onLagged(msg.threadId);
				return;
			case "term.resized":
				terminalHub.onResized(msg.threadId, msg.terminalId, msg.cols, msg.rows);
				return;
			case "orb": {
				const prev = indexStore.getState().orbs[msg.orb.id]?.state;
				acceptOrbPush(msg.orb);
				for (const tid of msg.orb.threadIds) {
					const store = peekThreadStore(tid);
					if (!store) continue;
					// 线程 store 按帧批量落地，可能还没写入上一条 orb 消息：以同步更新的索引为准
					const before = prev ?? store.getState().orb?.state;
					this.enqueue(tid, { type: "orb", orb: msg.orb });
					// 挂起 → 就绪：挂起期间被拒的只读查询不会重放，主动重取（组件里的查询随 orb 状态自行重发）
					if (
						msg.orb.state === "ready" &&
						before !== undefined &&
						before !== "ready" &&
						store.getState().agentStatus === "ready"
					) {
						this.scheduleEffect(tid, "refresh_state");
						this.scheduleEffect(tid, "refresh_commands");
						this.scheduleBtwRefresh(tid);
					}
				}
				return;
			}
			case "notification":
				notificationsStore.getState().onNotification(msg.notification);
				return;
			case "ui_open":
				uiOpenStore.getState().onUiOpen(msg);
				return;
			case "schedules.changed":
				this.emitSchedulesChanged();
				return;
			case "github.changed":
				this.emitGitHubChanged();
				return;
			case "ssh.changed":
				this.emitSshChanged();
				return;
			case "boxes.changed":
				this.emitBoxesChanged();
				return;
			case "assistant.identity.changed":
				this.emitAssistantIdentityChanged(msg.botId);
				return;
			case "bots.changed":
				this.emitBotsChanged();
				return;
			case "characters.changed":
				this.emitCharactersChanged(msg.jobId);
				return;
			case "assistant.gate.changed":
				this.emitAssistantGateChanged();
				return;
			case "composer.changed":
				this.emitComposerChanged();
				return;
			case "composer.draft":
				this.emitComposerDraft(msg);
				return;
			case "attention.changed":
				this.emitAttentionChanged();
				return;
			case "work_items.changed":
				this.emitWorkItemsChanged(msg.botId);
				return;
			case "main.turn_title":
				this.emitMainTurnTitle(msg.threadId, msg.title);
				return;
			case "sandboxes.changed":
				this.emitSandboxesChanged(msg.threadId);
				return;
			case "browser_relay.state":
				this.emitBrowserRelayState(msg.state);
				return;
			case "browser_relay.clients":
				this.emitBrowserRelayClients(msg.clients);
				return;
			case "project_repo.changed":
				this.emitProjectRepoChanged(msg.projectId);
				return;
			case "owner_questions.changed":
				this.emitOwnerQuestionsChanged();
				return;
			case "held_answer.changed":
				for (const cb of [...this.heldAnswerListeners]) cb(msg.answer);
				return;
			case "thread_result.changed":
				this.emitThreadResultChanged(msg.threadId);
				return;
			case "project_todos.changed":
				this.emitProjectTodosChanged(msg.projectId);
				return;
			case "space_notes.changed":
				this.emitSpaceNotesChanged(msg.spaceId);
				return;
			case "project_links.changed":
				this.emitProjectLinksChanged(msg.projectId);
				return;
			case "artifacts.changed":
				this.emitArtifactsChanged();
				return;
			case "artifact.version":
			case "artifact.activity":
			case "artifact.canvas":
			case "artifact.comments":
				if (msg.type === "artifact.activity")
					this.artifactActivity.set(msg.id, msg);
				for (const cb of [...(this.artifactListeners.get(msg.id) ?? [])])
					cb(msg);
				return;
			case "rooms.changed":
				this.emitRoomsChanged(msg.roomId);
				return;
			case "room.message":
				for (const cb of [...this.roomMessageListeners])
					cb(msg.roomId, msg.seq);
				return;
			case "artifact.consent":
				for (const cb of [...this.consentListeners]) cb(msg);
				return;
			case "notifications.read":
				notificationsStore
					.getState()
					.onRead(
						msg.id
							? { id: msg.id }
							: msg.threadId
								? { threadId: msg.threadId }
								: undefined,
					);
				return;
			case "notifications.resolved":
				notificationsStore.getState().onResolved(msg.ids, msg.at, msg.reason);
				return;
			case "error": {
				if (msg.id) {
					const p = this.take(msg.id);
					if (p) {
						p.reject(new OmpCommandError(p.command, msg.code, msg.message));
						return;
					}
				}
				// 订阅临时失败：自动重订阅，不弹错误
				if (msg.code === "sub_failed" && msg.threadId) {
					this.endReplay(msg.threadId);
					this.retrySub(msg.threadId);
					return;
				}
				// 打开了不存在的线程：页面自己说明，不另弹错误
				if (
					msg.code === "not_found" &&
					msg.threadId &&
					!indexStore.getState().threads[msg.threadId]
				) {
					indexStore.getState().markGone(msg.threadId);
					return;
				}
				this.pushError(msg.code, msg.message, msg.threadId);
				// ui.response 被拒（对话框已被乐观关闭）：重订阅取回权威的待答请求
				if (msg.code === "invalid_frame" && msg.threadId)
					this.resync(msg.threadId);
				return;
			}
			case "pong":
				return;
		}
	}

	/** 取下一条在途命令；先把已收到的线程消息落地，应答的处理方看到的是最新状态。 */
	private take(id: string): PendingCmd | undefined {
		const p = this.pending.get(id);
		if (!p) return undefined;
		this.pending.delete(id);
		clearTimeout(p.timer);
		this.flush();
		return p;
	}

	private pushError(code: string, message: string, threadId?: string) {
		const errors = connectionStore.getState().errors;
		connectionStore.setState({
			errors: [
				...errors.slice(-9),
				{ key: Date.now() + Math.random(), code, message, threadId },
			],
		});
	}

	/** 关闭一条全局错误提示。 */
	dismissError(key: number) {
		connectionStore.setState({
			errors: connectionStore.getState().errors.filter((e) => e.key !== key),
		});
	}

	private enqueue(threadId: string, m: ThreadMessage, urgent = false) {
		let list = this.batch.get(threadId);
		if (!list) {
			list = [];
			this.batch.set(threadId, list);
		}
		list.push(m);
		if (this.replays.has(threadId)) return;
		if (this.flushScheduled) {
			// 若紧急补发到达时正被 14ms 节流计时器拦住，立即改挂下一帧
			if (
				urgent &&
				this.flushTimer !== null &&
				!(typeof document !== "undefined" && document.hidden === true) &&
				typeof requestAnimationFrame === "function"
			) {
				clearTimeout(this.flushTimer);
				this.flushTimer = null;
				this.flushRaf = requestAnimationFrame(() => {
					this.flushRaf = null;
					this.flush();
				});
			}
			return;
		}
		this.flushScheduled = true;
		const run = () => {
			this.flushRaf = null;
			this.flushTimer = null;
			this.flush();
		};
		const hidden = typeof document !== "undefined" && document.hidden === true;
		if (hidden) {
			this.flushTimer = setTimeout(run, 250);
			return;
		}
		if (typeof requestAnimationFrame === "function") {
			// 首次补发（urgent）跳过 60Hz 流式节流，直接走下一帧；高频流式增量保持 ~60Hz 合批
			const since = performance.now() - this.lastFlushAt;
			if (!urgent && since < 14) {
				this.flushTimer = setTimeout(
					() => {
						this.flushTimer = null;
						if (!this.flushScheduled) return;
						this.flushRaf = requestAnimationFrame(run);
					},
					Math.max(1, Math.ceil(15 - since)),
				);
			} else {
				this.flushRaf = requestAnimationFrame(run);
			}
		} else {
			this.flushTimer = setTimeout(run, urgent ? 0 : 16);
		}
	}

	/** 页面切到后台时，把已排队的 rAF 写入改为 250ms 后台计时器，避免浏览器暂停 rAF 导致积压（WS1-07）。 */
	private rescheduleFlushForHidden() {
		if (!this.flushScheduled) return;
		if (this.flushRaf !== null && typeof cancelAnimationFrame === "function") {
			cancelAnimationFrame(this.flushRaf);
			this.flushRaf = null;
		} else if (this.flushTimer !== null) {
			clearTimeout(this.flushTimer);
			this.flushTimer = null;
		} else {
			return;
		}
		this.flushTimer = setTimeout(() => {
			this.flushTimer = null;
			this.flush();
		}, 250);
	}

	/** 立即把排队的消息写入 store（测试与可见性切换时使用）。 */
	flush() {
		this.flushScheduled = false;
		if (this.flushRaf !== null && typeof cancelAnimationFrame === "function") {
			cancelAnimationFrame(this.flushRaf);
			this.flushRaf = null;
		}
		if (this.flushTimer !== null) {
			clearTimeout(this.flushTimer);
			this.flushTimer = null;
		}
		this.lastFlushAt =
			typeof performance !== "undefined" ? performance.now() : Date.now();
		const batch = this.batch;
		this.batch = new Map();
		for (const [threadId, messages] of batch) {
			if (this.replays.has(threadId)) {
				this.batch.set(threadId, messages);
				continue;
			}
			// 未订阅且 store 已淘汰 / 删除：退订前在途的消息无人消费，丢弃，免得用残缺补发重建 store（重进时从头补发）
			const store = this.subs.has(threadId)
				? getThreadStore(threadId)
				: peekThreadStore(threadId);
			store?.getState().apply(messages);
		}
	}

	/** 本地有未终结的 btw 时排一次历史对账。 */
	private scheduleBtwRefresh(threadId: string) {
		const s = peekThreadStore(threadId)?.getState();
		if (s && hasRunningBtw(s.btw)) this.scheduleEffect(threadId, "refresh_btw");
	}

	private scheduleEffect(threadId: string, effect: FrameEffect) {
		const key = `${threadId}:${effect}`;
		if (this.effectTimers.has(key)) return;
		// 初次补拉（命令表 / 状态 / 队列 / btw）用较短去抖尽快就绪，流式期间上下文刷新保持 250ms 合并
		const delayMs = effect === "refresh_context" ? 250 : 50;
		this.effectTimers.set(
			key,
			setTimeout(() => {
				this.effectTimers.delete(key);
				void this.runEffect(threadId, effect);
			}, delayMs),
		);
	}

	private async runEffect(threadId: string, effect: FrameEffect) {
		try {
			if (effect === "refresh_state") {
				const state = (await this.cmd(threadId, {
					type: "get_state",
				})) as SessionState;
				this.enqueue(threadId, { type: "state", state });
			} else if (effect === "refresh_context") {
				const { breakdown } = await this.cmd(threadId, {
					type: "get_context_report",
				});
				if (breakdown) this.enqueue(threadId, { type: "context", breakdown });
			} else if (effect === "refresh_commands") {
				const data = await this.cmd(threadId, {
					type: "get_available_commands",
				});
				this.enqueue(threadId, {
					type: "frame",
					frame: { type: "available_commands_update", commands: data.commands },
				});
			} else if (effect === "refresh_queue") {
				const data = await this.cmd(threadId, { type: "get_queue" });
				getThreadStore(threadId).getState().patchLocal({ queueItems: data });
			} else if (effect === "refresh_btw") {
				// 先落地在途的帧，记下请求发出时的记录；应答回来后只并入期间没变过的
				this.flush();
				const before = peekThreadStore(threadId)?.getState().btw;
				if (!before) return;
				const data = await this.cmd(threadId, { type: "get_btw_history" });
				this.flush();
				const store = peekThreadStore(threadId);
				if (!store) return;
				const frames = btwHistoryFrames(
					before,
					store.getState().btw,
					data.records,
				);
				store
					.getState()
					.apply(frames.map((frame) => ({ type: "frame" as const, frame })));
			}
		} catch {
			// agent 不可用时忽略；下次事件会再触发
		}
	}
}

export const realtime = new RealtimeClient();

/** 观看一个 artifact（见 `RealtimeClient.watchArtifact`）。 */
export function watchArtifact(id: string, page?: string): () => void {
	return realtime.watchArtifact(id, page);
}
