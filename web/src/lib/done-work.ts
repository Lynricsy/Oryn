/** 收件箱「做完了」：按谁派的分组，多的时候每组先露几件，要留意的排在前面。 */
import type { Thread } from "../api/client";

/** 每组先露几件。 */
export const DONE_PEEK = 3;
/** 总共不超过这么多件时全部列出。 */
export const DONE_ALL = 8;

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

/** 要主人留意：排在最前，多的时候也不收起来。 */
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

/** 先露出来的几件；正在收起的不占名额，要留意的和点开的那条总在。 */
export function peekDone<T extends Item>(
	items: readonly T[],
	open: string | null,
): T[] {
	let left = DONE_PEEK;
	return items.filter((i) => {
		if (i.leaving) return left > 0;
		if (left > 0) {
			left--;
			return true;
		}
		return i.thread.id === open || needsLook(i.thread);
	});
}
