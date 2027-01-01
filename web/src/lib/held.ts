/**
 * 暂存的回答（`docs/protocol.md`「暂存的回答」）：答完 3 秒内能撤回，到点由服务端送出。这里只有判断，没有请求；
 * 提交、撤回与对账见 `state/held-answers.ts`。
 */
import type { Schemas } from "../api/client";
import type { AskBody, Reply } from "./ask-view";
import { cardId, requestOf, type WaitingEntry } from "./inbox";

export type HeldAnswer = Schemas["HeldAnswer"];
/** 一次作答的内容：答的是哪个提问、答了什么 */
export type HoldBody = Omit<Schemas["HoldAnswerRequest"], "key">;

/** 从服务端存好起能撤回多久 */
export const UNDO_MS = 3000;
/** 过了能撤回的时候，多久还没送到才说「正在送」 */
export const SLOW_MS = 1500;

/** 一条暂存的回答，连同这台设备记着的。 */
export interface Held {
	answer: HeldAnswer;
	/** 到这一刻（本机时钟）就不再给撤回 */
	until: number;
	/** 在这台设备上答的。刷新后、别的设备答的没有 */
	mine?: HeldMine;
}

export interface HeldMine {
	entry: WaitingEntry;
	/** 「你选了：不算」 */
	said: string;
	reply: Reply;
}

const RANK: Record<HeldAnswer["state"], number> = {
	held: 0,
	sending: 1,
	sent: 2,
	undone: 2,
	failed: 2,
};

/** 还没有结局：提问对 agent 仍是没答，但主人已经答了，不算「等你」。 */
export const isActive = (a: HeldAnswer): boolean => RANK[a.state] < 2;

/** 推送、提交的应答、清单到达的先后不定：状态只往前走，有了结局就不再变。 */
export function outdated(next: HeldAnswer, prev: HeldAnswer): boolean {
	return RANK[prev.state] === 2 || RANK[next.state] < RANK[prev.state];
}

/**
 * 撤回给到什么时候。应答在路上要花时间，照 `remainingMs` 倒数会比服务端晚到头，所以自己提交的那台从发出请求起算，
 * 取更早的；已经定下的只会提前，不会因为又收到一份应答而延后。
 */
export function undoUntil(
	a: HeldAnswer,
	received: number,
	started?: number,
	before = Number.POSITIVE_INFINITY,
): number {
	const left = a.state === "held" ? a.remainingMs : 0;
	return Math.min(
		received + left,
		started === undefined ? before : started + UNDO_MS,
		before,
	);
}

/** `undoable` 能撤回；`closing` 撤不回了，多半马上送到，先不说；`sending` 还在送 */
export type HeldPhase = "undoable" | "closing" | "sending";

export function phaseOf(h: Held, now: number): HeldPhase {
	if (h.answer.state === "held" && now < h.until) return "undoable";
	return now < h.until + SLOW_MS ? "closing" : "sending";
}

/** 多少毫秒之后 `phaseOf` 会变；不会再变时没有。 */
export function nextPhaseIn(h: Held, now: number): number | undefined {
	const phase = phaseOf(h, now);
	if (phase === "sending") return undefined;
	return (phase === "undoable" ? h.until : h.until + SLOW_MS) - now;
}

/**
 * 这次作答能不能先存着。审批、确认、要密码的、「不用答了」当场送，没有撤回；别的拒绝理由（自带密钥引用等）由服务端说。
 */
export function holdBodyOf(
	entry: WaitingEntry,
	ask: AskBody,
	reply: Reply,
): HoldBody | null {
	const answers =
		ask.is === "questions" ||
		ask.is === "form" ||
		(ask.is === "text" &&
			!(ask.req.method === "input" && ask.req.secret === true));
	if (!answers) return null;
	switch (reply.via) {
		case "option":
			return { notification: { id: reply.id, option: reply.option } };
		case "written":
			return { notification: { id: reply.id, text: reply.text } };
		case "ui":
			return "cancelled" in reply.response
				? null
				: {
						ui: { threadId: entry.threadId, response: { ...reply.response } },
					};
		case "question":
			return reply.reply === "dismiss" || !entry.question
				? null
				: {
						question: {
							id: entry.question.id,
							threadId: entry.threadId,
							...reply.reply,
						},
					};
		case "resize":
			return null;
	}
}

const frameId = (frame: unknown): string | undefined =>
	typeof frame === "object" &&
	frame !== null &&
	"id" in frame &&
	typeof frame.id === "string"
		? frame.id
		: undefined;

/** 这条回答答的是不是 `e`。 */
export function answers(a: HeldAnswer, e: WaitingEntry): boolean {
	if (a.threadId !== e.threadId) return false;
	if (e.question) return a.requestId === e.question.id;
	const note = requestOf(e);
	return (
		(note !== undefined && a.notificationId === note) ||
		frameId(e.input?.request ?? e.card?.request) === a.requestId
	);
}

/** 同一个提问答过几次（撤回后再答、没送成再答）时，只有最近一次算数。 */
export function latest(all: Iterable<Held>): Held[] {
	const by = new Map<string, Held>();
	for (const h of all) {
		const key = `${h.answer.threadId}\n${h.answer.requestId}`;
		const other = by.get(key);
		if (!other || other.answer.heldAt <= h.answer.heldAt) by.set(key, h);
	}
	return [...by.values()];
}

/** 这张卡最近一次的回答，没答过时没有。 */
export function heldOf(
	records: Iterable<Held>,
	e: WaitingEntry,
): Held | undefined {
	const id = cardId(e);
	return latest(records).find(
		(h) =>
			(h.mine !== undefined && cardId(h.mine.entry) === id) ||
			answers(h.answer, e),
	);
}

/**
 * 没送出去、提问也已经不在等的那些，要告诉主人一声，新的在前。提问还在等的写在它自己的卡上；撤回的、
 * 在别处答过的不用说。
 */
export function leftovers(
	all: Iterable<Held>,
	queue: readonly WaitingEntry[],
	dismissed: ReadonlySet<string>,
): Held[] {
	return latest(all)
		.filter(
			({ answer: a }) =>
				a.state === "failed" &&
				a.reason !== "answered" &&
				!dismissed.has(a.id) &&
				!queue.some((e) => answers(a, e)),
		)
		.sort((x, y) => y.answer.heldAt - x.answer.heldAt);
}

/** 这件事已经答了、正等着送。线程的通知被 `withoutHeld` 拿掉之后没有别的请求，就是它。 */
export function heldEntry(
	active: readonly HeldAnswer[],
	e: WaitingEntry,
): boolean {
	return active.some(
		(a) =>
			answers(a, e) ||
			(e.thread !== undefined &&
				!e.input &&
				a.threadId === e.threadId &&
				// 送到之后它又问了新的，不是这一件
				e.since <= (a.settledAt ?? Number.POSITIVE_INFINITY)),
	);
}

/** 清单里拿掉已经答了、正等着送的：同一条线程还有别的请求在等时，那一件仍要列。 */
export function withoutHeld<N extends { id: string; request?: unknown }>(
	active: readonly HeldAnswer[],
	notifications: readonly N[],
): readonly N[] {
	if (active.length === 0) return notifications;
	const notes = new Set(active.map((a) => a.notificationId));
	const requests = new Set(active.map((a) => a.requestId));
	return notifications.filter(
		(n) => !notes.has(n.id) && !requests.has(frameId(n.request) ?? ""),
	);
}
