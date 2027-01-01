/** 收件箱「做完了」：按谁派的分组，前几件写完整，其余缩成一行，要留意的排在最前。 */
import type { Thread } from "../api/client";

/** 每块前几件完整写三行，其余缩成一行。 */
export const DONE_FULL = 3;
/** 一块超过这么多件时，缩成一行的按天隔开，能一次看完一天的。 */
export const DONE_LONG = 30;

/** 谁派的：主人自己开的，某个 Space，或某个 Bot。 */
export type DoneFrom =
	| { kind: "own" }
	| { kind: "space"; id: string }
	| { kind: "bot"; id: string };

export function doneFrom(t: Pick<Thread, "spaceId" | "originBotId">): DoneFrom {
	if (t.spaceId) return { kind: "space", id: t.spaceId };
	if (t.originBotId) return { kind: "bot", id: t.originBotId };
	return { kind: "own" };
}

/** 检查的人提的还有没改的，主人收下了。 */
export const leftOpen = (t: Pick<Thread, "review">): number =>
	t.review?.state === "accepted" ? t.review.items : 0;

/** 还开着的 PR 检查没过。 */
export const pullFailing = (t: Pick<Thread, "pulls">): boolean =>
	(t.pulls ?? []).some((p) => p.state === "open" && p.checks === "failure");

/** 要主人留意：排在最前，总是写完整。 */
export const needsLook = (t: Pick<Thread, "review" | "pulls">): boolean =>
	leftOpen(t) > 0 || pullFailing(t);

interface Item {
	thread: Thread;
	leaving?: boolean;
}

export interface DoneGroup<T extends Item> {
	key: string;
	from: DoneFrom;
	items: T[];
}

/** 自己开的在最前，其余按最近做完的先后；组内要留意的在前，其余保持原来的先后（新的在前）。 */
export function groupDone<T extends Item>(items: readonly T[]): DoneGroup<T>[] {
	const groups = new Map<string, DoneGroup<T>>();
	for (const item of items) {
		const from = doneFrom(item.thread);
		const key = from.kind === "own" ? "own" : `${from.kind}:${from.id}`;
		const g = groups.get(key);
		if (g) g.items.push(item);
		else groups.set(key, { key, from, items: [item] });
	}
	const out = [...groups.values()];
	for (const g of out)
		g.items.sort(
			(a, b) => Number(needsLook(b.thread)) - Number(needsLook(a.thread)),
		);
	return out.sort(
		(a, b) => Number(b.from.kind === "own") - Number(a.from.kind === "own"),
	);
}

/** 缩成一行的几件：前几件和要留意的写完整。正在收起的不占名额，后一件随即补上。 */
export function briefDone(items: readonly Item[]): ReadonlySet<string> {
	let left = DONE_FULL;
	const brief = new Set<string>();
	for (const i of items) {
		const full = left > 0 || needsLook(i.thread);
		if (!i.leaving) left--;
		if (!full) brief.add(i.thread.id);
	}
	return brief;
}

export type DoneDay = "today" | "yesterday" | "earlier";

/** 按本地日历算是哪天做完的。 */
export function doneDay(at: number, now: number): DoneDay {
	const midnight = new Date(now);
	midnight.setHours(0, 0, 0, 0);
	if (at >= midnight.getTime()) return "today";
	midnight.setDate(midnight.getDate() - 1);
	return at >= midnight.getTime() ? "yesterday" : "earlier";
}
