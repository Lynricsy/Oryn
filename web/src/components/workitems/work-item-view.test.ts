/**
 * 事项的显示规则（M49）：分组与排序、没动静的天数、链接摘要（在跑 / 出错的线程、PR 的说法、未读取、最多 2 个 PR）。
 */
import { describe, expect, it } from "vitest";
import type { WorkItem, WorkItemLinkView } from "../../api/workitem-queries";
import {
	groupWorkItems,
	linkSummary,
	prSummary,
	STALE_DAYS,
	staleDays,
} from "./work-item-view";

const DAY = 86_400_000;
const NOW = 1_800_000_000_000;

function item(n: number, over: Partial<WorkItem> = {}): WorkItem {
	return {
		id: `wit_${n}`,
		number: n,
		botId: "bot_primary",
		title: `item `,
		icon: "",
		description: "",
		doneMeans: "",
		status: "working",
		version: 1,
		lastEventId: 1,
		othersLastEventId: 1,
		createdBy: "bot",
		createdAt: NOW - DAY,
		updatedAt: NOW - DAY,
		lastActivityAt: NOW - n * 1000,
		links: [],
		openWork: [],
		needsYou: false,
		waitingOn: [],
		...over,
	};
}

const pr = (
	ref: string,
	over: Partial<WorkItemLinkView>,
): WorkItemLinkView => ({
	kind: "pr",
	ref,
	addedEvent: 1,
	state: "open",
	...over,
});

describe("groupWorkItems", () => {
	it("在做的 = working + waiting，在等你的在前、其余按最近活动；计划的单独一组；已关闭的按关闭时间", () => {
		const g = groupWorkItems(
			[
				item(1),
				item(2, { status: "waiting" }),
				item(3, { needsYou: true, lastActivityAt: NOW - 9 * DAY }),
				item(4, { status: "planned" }),
			],
			[
				item(5, { status: "done", closedAt: NOW - 2 * DAY }),
				item(6, { status: "canceled", closedAt: NOW - DAY }),
			],
		);
		expect(g.active.map((it) => it.number)).toEqual([3, 1, 2]);
		expect(g.planned.map((it) => it.number)).toEqual([4]);
		expect(g.closed.map((it) => it.number)).toEqual([6, 5]);
	});
});

describe("staleDays", () => {
	it(`未关闭且超过 ${STALE_DAYS} 天没活动才算；已关闭的不算`, () => {
		expect(staleDays(item(1, { lastActivityAt: NOW - 2 * DAY }), NOW)).toBe(0);
		expect(staleDays(item(1, { lastActivityAt: NOW - 4 * DAY - 5 }), NOW)).toBe(
			4,
		);
		expect(
			staleDays(
				item(1, { status: "done", lastActivityAt: NOW - 9 * DAY }),
				NOW,
			),
		).toBe(0);
	});
});

describe("linkSummary", () => {
	it("在跑与出错的线程计数（在等你的线程不算），PR 按状态写，缓存里没有的是未读取，最多 2 个 PR", () => {
		const t = (ref: string, state: WorkItemLinkView["state"]) =>
			({ kind: "thread", ref, addedEvent: 1, state }) as WorkItemLinkView;
		const parts = linkSummary(
			item(1, {
				links: [
					t("T-a", "working"),
					t("T-b", "working"),
					t("T-c", "needs_you"),
					t("T-d", "failed"),
					pr("o/r#41", { checks: "failure" }),
					pr("o/r#41", { checks: "failure", derived: true }),
					pr("o/r#42", { state: "unread" }),
					pr("o/r#43", { state: "merged" }),
				],
			}),
		);
		expect(parts).toEqual([
			{ kind: "threadsRunning", count: 2 },
			{ kind: "threadsFailed", count: 1 },
			{ kind: "pr", ref: "o/r#41", number: 41, state: "ciFailed" },
			{ kind: "pr", ref: "o/r#42", number: 42, state: "unread" },
			{ kind: "morePrs", count: 1 },
		]);
	});

	it("PR 的说法：草稿、CI 在跑 / 通过、没有检查、已合并 / 关闭", () => {
		expect(prSummary(pr("a#1", { state: "draft" }))).toBe("draft");
		expect(prSummary(pr("a#1", { state: "draft", checks: "failure" }))).toBe(
			"ciFailed",
		);
		expect(prSummary(pr("a#1", { checks: "pending" }))).toBe("ciRunning");
		expect(prSummary(pr("a#1", { checks: "success" }))).toBe("ciPassed");
		expect(prSummary(pr("a#1", {}))).toBe("open");
		expect(prSummary(pr("a#1", { state: "closed" }))).toBe("closed");
		expect(prSummary(pr("a#1", { state: "unread" }))).toBe("unread");
	});
});
