/**
 * 项目主页的线程怎么排（纯函数）。
 * - 上面：等主人回答的（等得最久的在前，多旧都在）、出错的、在跑的；
 * - 「最近」：其余的，按最后活动新的在前。超过 72 小时没动静的错误也归这里；
 * - 定时建出的线程在「最近」里只留最新一次。较早的几次只有在等、在跑、出错没看过才照样列出，
 *   没列的次数写在这个定时排在最前的那一行上。
 */
import type { Thread } from "../../../api/client";
import {
	activityOf,
	INACTIVE_MS,
	promptedAt,
	type WaitingEntry,
} from "../../../lib/inbox";
import { shownState } from "../../../lib/review";

export type HomeKind = "wait" | "err" | "run" | "rest";

export interface HomeThread {
	thread: Thread;
	kind: HomeKind;
	/** 在等什么；换人查等主人定的没有 */
	entry?: WaitingEntry;
	/** 同一个定时还有几次没列出来 */
	unlisted?: number;
}

function kindOf(t: Thread, waiting: boolean, now: number): HomeKind {
	// 推迟的先不打扰
	if (t.snoozedUntil && t.snoozedUntil > now) return "rest";
	switch (shownState(t.state, t.review)) {
		case "awaiting_input":
			// 已经在别处答了、状态还没跟上的不算在等
			return waiting || t.state !== "awaiting_input" ? "wait" : "run";
		case "error":
			return now - activityOf(t) > INACTIVE_MS ? "rest" : "err";
		case "working":
		case "provisioning":
			return "run";
		default:
			return "rest";
	}
}

const ORDER: Record<Exclude<HomeKind, "rest">, number> = {
	wait: 0,
	err: 1,
	run: 2,
};

/** `live` 是没归档的线程，`queue` 是 `waitingQueue` 的结果。 */
export function homeThreads(
	live: readonly Thread[],
	queue: readonly WaitingEntry[],
	now: number,
): { focus: HomeThread[]; recent: HomeThread[] } {
	const entries = new Map(queue.map((e) => [e.threadId, e]));
	const latest = new Map<string, number>();
	for (const { scheduleRun: r } of live)
		if (r)
			latest.set(r.scheduleId, Math.max(latest.get(r.scheduleId) ?? 0, r.run));
	const unlisted = new Map<string, number>();
	const focus: HomeThread[] = [];
	const recent: HomeThread[] = [];
	for (const thread of live) {
		const entry = entries.get(thread.id);
		const kind = kindOf(thread, entry !== undefined, now);
		const run = thread.scheduleRun;
		if (run && run.run < (latest.get(run.scheduleId) ?? 0)) {
			const unseenError = thread.state === "error" && thread.unread;
			if (kind !== "wait" && kind !== "run" && !unseenError) {
				unlisted.set(run.scheduleId, (unlisted.get(run.scheduleId) ?? 0) + 1);
				continue;
			}
		}
		(kind === "rest" ? recent : focus).push({
			thread,
			kind,
			...(entry ? { entry } : {}),
		});
	}
	const since = (h: HomeThread) => h.entry?.since ?? h.thread.stateChangedAt;
	focus.sort((a, b) => {
		if (a.kind !== b.kind)
			return (
				ORDER[a.kind as keyof typeof ORDER] -
				ORDER[b.kind as keyof typeof ORDER]
			);
		if (a.kind === "wait") return since(a) - since(b);
		// 在跑的按最后一次提示排，agent 干活时不换位
		const key = a.kind === "run" ? promptedAt : activityOf;
		return key(b.thread) - key(a.thread);
	});
	recent.sort((a, b) => activityOf(b.thread) - activityOf(a.thread));
	for (const h of [...focus, ...recent]) {
		const id = h.thread.scheduleRun?.scheduleId;
		const n = id && unlisted.get(id);
		if (!id || !n) continue;
		h.unlisted = n;
		unlisted.delete(id);
	}
	return { focus, recent };
}
