/** 收件箱「做完了」：按谁派的分组，前几件写完整，其余缩成一行，要留意的排在最前。 */
import type { Thread } from "../api/client";
import { shownState } from "./review";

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

/**
 * 自己开的在最前，其余按最近做完的先后；组内要留意的在前，其余保持原来的先后（新的在前）。
 * `seen` 是已经排好的块：照它的先后，新来的排在它们前面。标看完一件会让那一块变「旧」，不能因此和别的块换位置。
 */
export function groupDone<T extends Item>(
	items: readonly T[],
	seen: readonly string[] = [],
): DoneGroup<T>[] {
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
	return keepOrder(out, seen, (g) => g.from.kind === "own");
}

/** 见过的块照原来的先后，新来的排在它们前面；`first` 的总在最前。 */
export function keepOrder<G extends { key: string }>(
	groups: readonly G[],
	seen: readonly string[],
	first: (g: G) => boolean = () => false,
): G[] {
	// 没见过的是 -1，在见过的前面
	const place = (g: G) => (first(g) ? -2 : seen.indexOf(g.key));
	return [...groups].sort((a, b) => place(a) - place(b));
}

/**
 * 这份结论是不是这一轮的。对话文件整份重发时，已经显示过的结论会暂时取不到：同一轮的先留着，不让它闪没；
 * 之后又交代过别的、或没写几时做完的（从对话里现取的）就不算了。
 */
export const sameRound = (
	r: { finishedAt?: number },
	t: Pick<Thread, "lastPromptAt">,
): boolean =>
	r.finishedAt !== undefined && r.finishedAt >= (t.lastPromptAt ?? 0);

/** 点开看着的那条为什么不算「做完没看」了。 */
export type HeldWhy = "running" | "waiting" | "error" | "archived" | "seen";

export function heldWhy(t: Thread): HeldWhy {
	if (t.archivedAt) return "archived";
	if (t.state === "error") return "error";
	if (t.state === "awaiting_input") return "waiting";
	return shownState(t.state, t.review) === "idle" ? "seen" : "running";
}

/** 归档不会停下正在跑的活，归了档它还在跑，做完也看不见；在等回答的一样。这两种要归档去对话里。 */
export const canArchive = (held: HeldWhy | undefined): boolean =>
	held !== "running" && held !== "waiting" && held !== "archived";

/**
 * 缩成一行的几件：前几件和要留意的写完整。正在收起的不占名额，后一件随即补上；
 * 它自己保持收起前的样子（`was` 是上一次缩成一行的），不在收起时变高变矮。
 */
export function briefDone(
	items: readonly Item[],
	was: ReadonlySet<string> = new Set(),
): ReadonlySet<string> {
	let left = DONE_FULL;
	const brief = new Set<string>();
	for (const i of items) {
		const id = i.thread.id;
		if (i.leaving) {
			if (was.has(id)) brief.add(id);
		} else if (left-- <= 0 && !needsLook(i.thread)) brief.add(id);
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
