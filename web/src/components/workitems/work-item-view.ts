/**
 * 事项的显示规则（M49，纯函数）：右栏分组与排序、状态点的色调、行内的链接摘要、「N 天没动静」。
 * - 分组：在做的（working + waiting）/ 计划的（planned）/ 已关闭的（done + canceled）。在做的组里「在等你」的在前，
 *   其余按最近活动从新到旧；计划的按最近活动；已关闭的按关闭时间从新到旧。
 * - 链接摘要只写读得出来的事：在跑 / 出错的线程数（在等你的线程由行尾的「在等你」表达，不重复）、每个 PR 一段
 *   （CI 失败 / 在跑 / 通过、草稿、已合并、已关闭；缓存里没有的写「未读取」，不当成没有 PR）。最多列 2 个 PR，其余「+N」。
 * - 没动静：未关闭、最近活动超过 {@link STALE_DAYS} 天。
 */
import type {
	WorkItem,
	WorkItemLinkView,
	WorkItemStatus,
} from "../../api/workitem-queries";
import type { TileTone } from "../assistant/side-parts";
import type { Tone } from "../ui/data";
import type { IconName } from "../ui/icons";

/** 超过这么多天没有活动算「没动静」（同巡视的口径）。 */
export const STALE_DAYS = 3;

const DAY_MS = 86_400_000;

/** 状态点的色调：在做是绿，等待是黄（在等别的事），完成是绿，计划与取消是中性。 */
export const STATUS_TONE: Record<WorkItemStatus, Tone> = {
	planned: "neutral",
	working: "ok",
	waiting: "warn",
	done: "ok",
	canceled: "neutral",
};

/**
 * 事项的状态图标（右栏行首图标块、引用 chip 共用）：在等你 → 手（强调色）；完成 / 取消 / 计划各一种；
 * 出错 → 警示；没动静 → 倒计时钟；在等别的 → 沙漏；在做 → 播放。
 */
export function itemStatusTile(
	item: WorkItem,
	parts: readonly LinkSummaryPart[],
	stale: number,
): { icon: IconName; tone: TileTone } {
	if (item.needsYou) return { icon: "hand", tone: "accent" };
	switch (item.status) {
		case "done":
			return { icon: "checkCircle", tone: "faint" };
		case "canceled":
			return { icon: "minusCircle", tone: "faint" };
		case "planned":
			return { icon: "circleDashed", tone: "neutral" };
	}
	if (
		parts.some(
			(p) =>
				p.kind === "threadsFailed" ||
				(p.kind === "pr" && p.state === "ciFailed"),
		)
	)
		return { icon: "alert", tone: "err" };
	if (stale > 0) return { icon: "clockCountdown", tone: "warn" };
	return item.status === "waiting"
		? { icon: "hourglass", tone: "neutral" }
		: { icon: "playCircle", tone: "neutral" };
}

/** 右栏的三组。 */
export interface WorkItemGroups {
	active: WorkItem[];
	planned: WorkItem[];
	closed: WorkItem[];
}

export function groupWorkItems(
	open: readonly WorkItem[],
	closed: readonly WorkItem[],
): WorkItemGroups {
	const recent = (a: WorkItem, b: WorkItem) =>
		b.lastActivityAt - a.lastActivityAt || b.number - a.number;
	return {
		active: open
			.filter((it) => it.status === "working" || it.status === "waiting")
			.sort((a, b) => Number(b.needsYou) - Number(a.needsYou) || recent(a, b)),
		planned: open.filter((it) => it.status === "planned").sort(recent),
		closed: [...closed].sort(
			(a, b) =>
				(b.closedAt ?? b.updatedAt) - (a.closedAt ?? a.updatedAt) ||
				b.number - a.number,
		),
	};
}

/** 未关闭的事项没动静的天数；不算没动静（已关闭或不到 {@link STALE_DAYS} 天）时为 0。 */
export function staleDays(item: WorkItem, now: number): number {
	if (item.status === "done" || item.status === "canceled") return 0;
	const days = Math.floor((now - item.lastActivityAt) / DAY_MS);
	return days >= STALE_DAYS ? days : 0;
}

/** PR 链接 `owner/repo#n` 的编号；写法不对时为 null。 */
export function prNumber(ref: string): number | null {
	const m = /#(\d+)$/.exec(ref);
	return m ? Number(m[1]) : null;
}

/** PR 在摘要里的说法。 */
export type PrSummary =
	| "ciFailed"
	| "ciRunning"
	| "ciPassed"
	| "open"
	| "draft"
	| "merged"
	| "closed"
	| "unread";

export function prSummary(l: WorkItemLinkView): PrSummary {
	if (l.state === "open" || l.state === "draft") {
		if (l.checks === "failure") return "ciFailed";
		if (l.state === "draft") return "draft";
		if (l.checks === "pending") return "ciRunning";
		if (l.checks === "success") return "ciPassed";
		return "open";
	}
	if (l.state === "merged" || l.state === "closed") return l.state;
	return "unread";
}

/** 链接摘要的一段。 */
export type LinkSummaryPart =
	| { kind: "threadsRunning"; count: number }
	| { kind: "threadsFailed"; count: number }
	| { kind: "pr"; ref: string; number: number | null; state: PrSummary }
	| { kind: "morePrs"; count: number };

/** 最多列出的 PR 数。 */
const MAX_PRS = 2;

export function linkSummary(item: WorkItem): LinkSummaryPart[] {
	const out: LinkSummaryPart[] = [];
	let running = 0;
	let failed = 0;
	const prs = new Map<string, WorkItemLinkView>();
	for (const l of item.links) {
		if (l.kind === "thread") {
			if (l.state === "working") running++;
			else if (l.state === "failed") failed++;
		} else if (l.kind === "pr" && !prs.has(l.ref)) prs.set(l.ref, l);
	}
	if (running > 0) out.push({ kind: "threadsRunning", count: running });
	if (failed > 0) out.push({ kind: "threadsFailed", count: failed });
	const list = [...prs.values()];
	for (const l of list.slice(0, MAX_PRS))
		out.push({
			kind: "pr",
			ref: l.ref,
			number: prNumber(l.ref),
			state: prSummary(l),
		});
	if (list.length > MAX_PRS)
		out.push({ kind: "morePrs", count: list.length - MAX_PRS });
	return out;
}
