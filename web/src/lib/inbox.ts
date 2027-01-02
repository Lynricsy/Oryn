/**
 * 收件箱（跨线程「需要你」）的分类规则：纯函数，侧栏入口的角标、`/inbox` 页面与测试共用。
 * 只看工作线程：已归档、协调对话（Space 聊天、助手对话）、尚未醒来的「稍后提醒」线程都不进收件箱。
 * 四种状态：you = 等待输入；ready = 空闲且未读（做完了还没看）；stopped = 出错；running = 工作中 / 准备环境中 / 做完了别人还在查。
 * 空闲且已读的线程不列出。fork / 协调者派生的子线程各自按自己的状态分类（不并入父线程）。
 */
import type { Schemas, Thread } from "../api/client";
import type { AppNotification as Notification } from "../state/notifications";
import {
	type AttentionWaiting,
	botCards,
	waitingHref,
	waitingKey,
} from "./attention";
import { assistantThreadPath, deskAskPath } from "./bots";
import { isDesktopAsk } from "./desktop-ask";
import { shownState } from "./review";
import { isCoordinatorThread } from "./thread-kind";

/** 本地作答和服务端确认都会撤掉这条通知的答题入口。 */
export function inputAnswered(n: Notification): boolean {
	return n.resolvedAt !== undefined || n.localAnswerFor !== undefined;
}

/**
 * 线程此刻挂着的选择、批准类请求能不能在对话以外就地答：收件箱、通知按钮用的同一个结论（服务端给不给 `quickAnswer`）。
 * 通知不带请求 id，对不上是哪一个：挂着的每一个都要有通知、每条都给了才算能；通知还没到时算不能。
 */
export function answerableOutside(
	items: readonly Notification[],
	thread: Thread,
	pending: number,
): boolean {
	const open = items.filter((n) => waitsOn(n, thread));
	return (
		open.length >= pending &&
		open.every((n) => n.quickAnswer !== undefined && !unclear(items, n))
	);
}

/**
 * 同一线程里还有一件写得一模一样、又都没显示全（例如改同一个文件的两处）：分不清批的是哪一件，要打开对话处理。
 * 内容全在、只是相同的不算：批哪一件都一样。服务端按同样的规则拒绝作答（`internal/notify` 的 `unclear`）。
 */
export function unclear(
	items: readonly Notification[],
	n: Notification,
): boolean {
	return (
		n.quickAnswer?.partial === true &&
		items.some(
			(o) =>
				o.id !== n.id &&
				o.kind === "input" &&
				o.threadId === n.threadId &&
				!inputAnswered(o) &&
				o.quickAnswer?.question === n.quickAnswer?.question,
		)
	);
}

export type InboxState = "you" | "ready" | "stopped" | "running";

/**
 * 页面上的分节顺序；也是按项目分组时组内的状态次序。按紧急程度：要你作答 → 出错要你介入 → 做完待看 → 运行中只是告知。
 */
export const INBOX_ORDER: readonly InboxState[] = [
	"you",
	"stopped",
	"ready",
	"running",
];

/** 线程的最后活动时刻（显示与 72 小时未活动判断用：最后一条消息，没有则取更新时间）。 */
export function activityOf(t: Thread): number {
	return t.lastMessageAt ?? t.updatedAt;
}

/** 超过这么久没动静就算「未活动」（72 小时）：侧栏收起，项目主页不再把旧错误顶在上面。 */
export const INACTIVE_MS = 72 * 3600_000;

/**
 * 侧栏排序键：最后一次收到提示（用户消息）的时刻，不早于创建时刻。agent 的回复与工具调用只推进
 * `lastMessageAt`，不推进它：线程与项目分组只在新建或收到提示时换位，不会在 agent 干活时反复重排。
 * 取创建时刻作下限：fork 出的线程会把源会话里更早的用户消息当新条目入库，`lastPromptAt` 早于创建时刻，
 * 不设下限的话，刚建的线程在历史入库后会突然下沉。
 */
export function promptedAt(t: Thread): number {
	return Math.max(t.createdAt, t.lastPromptAt ?? 0);
}

/** 线程在收件箱里的状态；不进收件箱时为 null。`now` 用来判断稍后提醒是否已到期。 */
export function inboxStateOf(t: Thread, now: number): InboxState | null {
	if (t.archivedAt || isCoordinatorThread(t)) return null;
	if (t.snoozedUntil && t.snoozedUntil > now) return null;
	switch (t.state) {
		case "awaiting_input":
			return "you";
		case "error":
			return "stopped";
		case "working":
		case "provisioning":
			return "running";
		case "idle":
			// 做的那边停了、还在查或等着退回重改：这件事没完，不算做完
			if (shownState(t.state, t.review) === "working") return "running";
			return t.unread ? "ready" : null;
	}
}

export interface InboxItem {
	thread: Thread;
	state: InboxState;
}

/** 收件箱条目：按最后活动新的在前。 */
export function inboxItems(
	threads: readonly Thread[],
	now: number,
): InboxItem[] {
	const out: InboxItem[] = [];
	for (const thread of threads) {
		const state = inboxStateOf(thread, now);
		if (state) out.push({ thread, state });
	}
	return out.sort((a, b) => activityOf(b.thread) - activityOf(a.thread));
}

/** 按状态分节：顺序固定为 INBOX_ORDER，空节省略；节内新的在前。条目可带额外字段（页面的离场标记），原样保留。 */
export function groupByState<T extends InboxItem>(
	items: readonly T[],
): { state: InboxState; items: T[] }[] {
	return INBOX_ORDER.map((state) => ({
		state,
		items: items.filter((i) => i.state === state),
	})).filter((g) => g.items.length > 0);
}

/**
 * 按项目分组：组按其中最新的活动排序（无项目与普通项目一样参与排序）；组内先按 INBOX_ORDER 的状态次序，
 * 同一状态新的在前。`items` 须已按活动排好（`inboxItems` 的输出），排序是稳定的。
 */
export function groupByProject<T extends InboxItem>(
	items: readonly T[],
): { projectId: string | null; items: T[] }[] {
	const groups = new Map<string | null, T[]>();
	for (const item of items) {
		const key = item.thread.projectId ?? null;
		const list = groups.get(key) ?? [];
		list.push(item);
		groups.set(key, list);
	}
	return [...groups.entries()].map(([projectId, list]) => ({
		projectId,
		items: list.sort(
			(a, b) => INBOX_ORDER.indexOf(a.state) - INBOX_ORDER.indexOf(b.state),
		),
	}));
}

/**
 * 在等你的一件事：等待输入的工作线程、Bot 卡（不含 worker，worker 本身就是这里列到的工作线程）、协调者或 Bot 的提问、
 * 换配置申请。`thread` / `card` / `question` / `resize` 恰好有一个。
 */
export interface WaitingEntry {
	/** 跨刷新不变的键：`thread:<id>`、`question:<id>`、`resize:<id>`，Bot 卡同 `waitingKey` */
	key: string;
	threadId: string;
	/**
	 * 等待起点，取服务端时间：工作线程取 `Thread.stateChangedAt`（进入 awaiting_input 的时刻），其余取挂出的时刻。
	 */
	since: number;
	/** 工作线程 */
	thread?: Thread;
	/** Bot 卡 */
	card?: AttentionWaiting;
	/** 协调者或 Bot 用 `ask_owner` 提的问题 */
	question?: Schemas["OwnerQuestion"];
	/** agent 申请换 orb 配置 */
	resize?: Schemas["OrbResize"];
	/**
	 * 工作线程这次等待的未解决 input 通知中最新的一条（一触作答与「在等什么」的来源）。同一线程可有几个待答请求并存，
	 * 答掉一个后这里换成下一个；通知 store 只有最近 50 条，取不到（或新一轮的通知还没建出）时省略。
	 */
	input?: Notification;
}

/** 这件事等的请求：工作线程为最新的未解决通知，Bot 卡为它的通知；通知还没到或已滚出列表时没有。 */
export function requestOf(e: WaitingEntry): string | undefined {
	return e.input?.id ?? e.card?.notificationId;
}

/**
 * 一张卡的身份：同一线程换了一个待答请求（通知 id 变了：几个请求并存时答掉一个、新一轮的提问）算新卡；没有请求 id 时
 * 按等待起点，再次进入等待算新卡。
 */
export function cardId(e: WaitingEntry): string {
	const req = requestOf(e);
	return req ? `${e.key}#${req}` : `${e.key}@${e.since}`;
}

/** 清单的几个来源。 */
export interface WaitingSources {
	threads: Readonly<Record<string, Thread>>;
	waiting?: readonly AttentionWaiting[];
	questions?: readonly Schemas["OwnerQuestion"][];
	resizes?: readonly Schemas["OrbResize"][];
}

/**
 * 通知与线程状态之间允许的先后差：input 通知与线程进入 awaiting_input 由服务端在同一时刻前后产生，
 * 未解决的通知建得早于这个差的算上一轮遗留的。
 */
const INPUT_SLACK_MS = 10_000;

/**
 * 线程这次等待的未解决 input 通知（最新一条；侧栏线程行「在等你回答什么」与等待队列共用）。不看已解决的：同一线程的
 * 几个待答请求并存时，答掉最新的一个不代表整个线程不等了。`items` 新的在前（通知 store 的顺序）。
 */
export function waitingInputOf(
	items: readonly Notification[],
	thread: Thread,
): Notification | undefined {
	return items.find((n) => waitsOn(n, thread));
}

/** 这条是不是线程这次等待里还没答的 input 通知。 */
function waitsOn(n: Notification, thread: Thread): boolean {
	return (
		n.kind === "input" &&
		n.threadId === thread.id &&
		!inputAnswered(n) &&
		n.createdAt + INPUT_SLACK_MS >= thread.stateChangedAt
	);
}

/**
 * 已无未决通知时，服务端解决时间须不早于本轮等待；本地回执则只认提交时的那一轮。
 */
function answeredElsewhere(
	items: readonly Notification[],
	thread: Thread,
): boolean {
	return items.some(
		(n) =>
			n.kind === "input" &&
			n.threadId === thread.id &&
			(n.resolvedAt !== undefined
				? n.resolvedAt >= thread.stateChangedAt
				: n.localAnswerFor === thread.stateChangedAt),
	);
}

/**
 * 在等你的清单：等得最久的在前（`since` 升序，同时刻按键）。每个工作线程一项（带这次等待最新的未解决请求），几题连着问也只算一件。
 * 另一端已经作答时（WS `notifications.resolved` 可能早于线程状态的 index.patch 到达）立即出列：工作线程这次等待的请求都已
 * 解决（见 `answeredElsewhere`）、Bot 卡的通知已解决，都不再列。换配置申请挂在 orb 上，不改线程状态，所以单独成一件。
 */
export function waitingQueue(
	{ threads, waiting = [], questions = [], resizes = [] }: WaitingSources,
	notifications: readonly Notification[],
	now: number,
): WaitingEntry[] {
	const inputs = new Map<string, Notification[]>();
	for (const n of notifications) {
		if (n.kind !== "input" || !n.threadId) continue;
		const list = inputs.get(n.threadId);
		if (list) list.push(n);
		else inputs.set(n.threadId, [n]);
	}
	const out: WaitingEntry[] = [];
	for (const thread of Object.values(threads)) {
		if (inboxStateOf(thread, now) !== "you") continue;
		const mine = inputs.get(thread.id) ?? [];
		// agent 断线重连后重放同一请求：线程的等待重新计时，通知按请求去重、时间不变。配不上这次等待时取最近一条没答的
		//（请求一结束服务端就把它记为已解决，真过期了作答会被拒）
		const current =
			waitingInputOf(mine, thread) ?? mine.find((n) => !inputAnswered(n));
		if (!current && answeredElsewhere(mine, thread)) continue;
		out.push({
			key: `thread:${thread.id}`,
			threadId: thread.id,
			since: thread.stateChangedAt,
			thread,
			input:
				current && unclear(mine, current)
					? { ...current, quickAnswer: undefined }
					: current,
		});
	}
	const resolved = new Set(
		notifications.filter(inputAnswered).map((n) => n.id),
	);
	for (const card of botCards(waiting)) {
		if (card.notificationId && resolved.has(card.notificationId)) continue;
		out.push({
			key: waitingKey(card),
			threadId: card.threadId,
			since: card.createdAt,
			card,
		});
	}
	for (const question of questions)
		out.push({
			key: `question:${question.id}`,
			threadId: question.threadId,
			since: question.createdAt,
			question,
		});
	for (const resize of resizes) {
		const thread = threads[resize.threadId];
		if (resize.state === "pending" && thread && !thread.archivedAt)
			out.push({
				key: `resize:${resize.id}`,
				threadId: resize.threadId,
				since: resize.createdAt,
				resize,
			});
	}
	return out.sort((a, b) => a.since - b.since || a.key.localeCompare(b.key));
}

/** 一项的落点：提问卡停在它那一张，Bot 卡同卡片的「去处理」，其余到线程页。 */
export function waitingEntryHref(
	e: WaitingEntry,
	threads: Readonly<Record<string, Thread>>,
): string {
	const thread = threads[e.threadId];
	if (e.question) {
		const path = e.question.spaceId
			? `/space/${e.question.spaceId}`
			: thread
				? assistantThreadPath(thread)
				: `/assistant/${encodeURIComponent(e.threadId)}`;
		return `${path}?question=${e.question.id}`;
	}
	return e.card ? waitingHref(e.card, thread) : `/t/${e.threadId}`;
}

/** 卡上的主按钮去哪：等在桌面上的直接到桌面，其余同 {@link waitingEntryHref}。 */
export function waitingActHref(
	e: WaitingEntry,
	threads: Readonly<Record<string, Thread>>,
): string {
	return !e.card && isDesktopAsk(e.input)
		? deskAskPath(e.threadId, threads[e.threadId])
		: waitingEntryHref(e, threads);
}

/**
 * 「下一个等我的线程」的目标：按落点去重（同一落点只留等得最久的那项，即首次出现的位置）后，取当前落点的下一个，循环；
 * 不在任何一项的落点上时取等得最久的一项。只剩当前落点时为 null。
 * 必须先去重：同一对话的几张卡与别的项交错时（A、B、A、C），按最后一次出现的位置找下一个会在 A、C 之间来回，永远到不了 B。
 */
export function nextWaiting(
	queue: readonly WaitingEntry[],
	current: string,
	hrefOf: (e: WaitingEntry) => string,
): WaitingEntry | null {
	const places = new Map<string, WaitingEntry>();
	for (const e of queue) {
		// 提问卡的地址带着是哪一张，落点仍是那个对话
		const [place = ""] = hrefOf(e).split("?");
		if (!places.has(place)) places.set(place, e);
	}
	const hrefs = [...places.keys()];
	const at = hrefs.indexOf(current);
	const next = hrefs[(at + 1) % hrefs.length];
	return next === undefined || next === current
		? null
		: (places.get(next) ?? null);
}

export type InboxGroupBy = "state" | "project";

/** localStorage 键：收件箱的分组方式（`state` | `project`）。 */
export const INBOX_GROUP_KEY = "oryn.inbox.groupBy";

export function loadInboxGroupBy(): InboxGroupBy {
	try {
		return globalThis.localStorage?.getItem(INBOX_GROUP_KEY) === "project"
			? "project"
			: "state";
	} catch {
		return "state";
	}
}

export function saveInboxGroupBy(v: InboxGroupBy): void {
	try {
		globalThis.localStorage?.setItem(INBOX_GROUP_KEY, v);
	} catch {
		// 隐私模式下 localStorage 不可用：只在本次会话生效
	}
}
