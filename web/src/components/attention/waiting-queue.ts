/**
 * 「等你的」只有这一份清单：收件箱、手机首页、快速作答列的是它，侧栏、标签页标题与角标写的是它的件数。
 * 出错、做完没看的各数各的，不进来；服务器磁盘快满没有谁在等，也不算。规则见 `lib/inbox.ts` 的 `waitingQueue`。
 * 在这几处答掉的先行出列（`markAnswered`），几处的数一起减，不等服务端推回来；存着、还能撤回的也不算，撤回了再回来。
 */
import { useEffect, useMemo, useState } from "react";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { useAttention } from "../../api/attention-queries";
import type { Schemas } from "../../api/client";
import { useOwnerQuestions } from "../../api/owner-question-queries";
import { useSharedClock } from "../../lib/clock";
import { heldEntry, withoutHeld } from "../../lib/held";
import { cardId, type WaitingEntry, waitingQueue } from "../../lib/inbox";
import { settling, useHeldAnswers } from "../../state/held-answers";
import { useNotifications } from "../../state/notifications";
import { useIndex } from "../../state/stores";

const NONE: readonly Schemas["AttentionWaiting"][] = [];

/** 答掉的卡多久以后服务端仍列着，就当没生效、重新列出来。 */
export const ANSWERED_HIDE_MS = 10_000;

export const answeredStore = createStore<ReadonlySet<string>>(() => new Set());

export function markAnswered(e: WaitingEntry): void {
	const id = cardId(e);
	answeredStore.setState((s) => new Set(s).add(id), true);
	setTimeout(() => {
		answeredStore.setState((s) => {
			const next = new Set(s);
			next.delete(id);
			return next;
		}, true);
	}, ANSWERED_HIDE_MS);
}

/** 线程停下来问，提问的内容要过两秒才随通知到（服务端去抖）。 */
const SOON_MS = 3500;
/** 线程的这次等待第一次见到是什么时候；几处共用，才会一起列出来 */
const firstSeen = new Map<string, { since: number; at: number }>();

/** 内容多半马上就到：先不列，免得闪一张「打开对话」再变成有选项的。过了还没到就照样列。返回还要等多久。 */
function soon(e: WaitingEntry, now: number): number {
	if (!e.thread || e.input) return 0;
	let seen = firstSeen.get(e.threadId);
	if (seen?.since !== e.since) {
		// 刷新页面时早就在等的，不用再等
		const at = now - e.since > SOON_MS ? Number.NEGATIVE_INFINITY : now;
		seen = { since: e.since, at };
		firstSeen.set(e.threadId, seen);
	}
	return Math.max(0, seen.at + SOON_MS - now);
}

function useSettled(queue: readonly WaitingEntry[]): readonly WaitingEntry[] {
	const [tick, setTick] = useState(0);
	// biome-ignore lint/correctness/useExhaustiveDependencies: tick 是到点重算
	const settled = useMemo(() => {
		const now = Date.now();
		let left = 0;
		const shown = queue.filter((e) => {
			const ms = soon(e, now);
			if (ms > 0) left = left === 0 ? ms : Math.min(left, ms);
			return ms === 0;
		});
		return { shown: shown.length === queue.length ? queue : shown, left };
	}, [queue, tick]);
	useEffect(() => {
		if (settled.left === 0) return;
		const timer = setTimeout(() => setTick((n) => n + 1), settled.left);
		return () => clearTimeout(timer);
	}, [settled]);
	return settled.shown;
}

export function useWaitingQueue(): readonly WaitingEntry[] {
	const threads = useIndex((s) => s.threads);
	const orbs = useIndex((s) => s.orbs);
	const notifications = useNotifications((s) => s.items);
	const waiting = useAttention().data?.waiting ?? NONE;
	const questions = useOwnerQuestions();
	const now = useSharedClock(60_000);
	const gone = useStore(answeredStore);
	const records = useHeldAnswers();
	const held = useMemo(() => settling(records), [records]);
	const all = useMemo(
		() =>
			waitingQueue(
				{
					threads,
					waiting,
					questions,
					resizes: Object.values(orbs).flatMap((o) => o.resize ?? []),
				},
				withoutHeld(held, notifications),
				now,
			),
		[threads, orbs, waiting, questions, notifications, now, held],
	);
	const rest = useMemo(
		() =>
			gone.size > 0 || held.length > 0
				? all.filter((e) => !gone.has(cardId(e)) && !heldEntry(held, e))
				: all,
		[all, gone, held],
	);
	return useSettled(rest);
}
