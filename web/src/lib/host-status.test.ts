/** 托盘状态：归档不计、待处理不重复计入未读、排序与 5 条上限、空标题。 */
import { describe, expect, it } from "vitest";
import type { Thread } from "../api/client";
import { computeHostStatus } from "./host-status";

let n = 0;
function thread(p: Partial<Thread>): Thread {
	n++;
	return {
		id: `T-${n}`,
		title: `线程 ${n}`,
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 1,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 1,
		updatedAt: n,
		...p,
	};
}

describe("computeHostStatus", () => {
	it("归档的不计；待处理同时未读只计入待处理", () => {
		const s = computeHostStatus(
			[
				thread({ id: "A", state: "awaiting_input", unread: true }),
				thread({ id: "B", unread: true }),
				thread({ id: "C", unread: true, archivedAt: 5 }),
				thread({ id: "D", state: "awaiting_input", archivedAt: 5 }),
				thread({ id: "E" }),
			],
			"未命名",
		);
		expect(s.awaiting).toBe(1);
		expect(s.unread).toBe(1);
		expect(s.items.map((i) => [i.threadId, i.kind])).toEqual([
			["A", "awaiting"],
			["B", "unread"],
		]);
	});

	it("先待处理后未读，各按 updatedAt 降序，共至多 5 条；计数不受上限影响", () => {
		const s = computeHostStatus(
			[
				thread({ id: "u1", unread: true, updatedAt: 10 }),
				thread({ id: "u2", unread: true, updatedAt: 30 }),
				thread({ id: "a1", state: "awaiting_input", updatedAt: 5 }),
				thread({ id: "a2", state: "awaiting_input", updatedAt: 50 }),
				thread({ id: "u3", unread: true, updatedAt: 20 }),
				thread({ id: "u4", unread: true, updatedAt: 40 }),
			],
			"未命名",
		);
		expect(s.awaiting).toBe(2);
		expect(s.unread).toBe(4);
		expect(s.items.map((i) => i.threadId)).toEqual([
			"a2",
			"a1",
			"u4",
			"u2",
			"u3",
		]);
	});

	it("不传 panel 时没有 panel 字段（旧壳收到的形状不变）", () => {
		const s = computeHostStatus(
			[thread({ id: "w", state: "working" })],
			"未命名",
		);
		expect(s).toEqual({ awaiting: 0, unread: 0, items: [] });
	});

	describe("托盘面板分组", () => {
		const opts = {
			projects: new Map([["P-1", "Oryn"]]),
			theme: "dark" as const,
			accent: "violet",
		};

		it("provisioning 算进行中；同时未读的待处理只进待处理；未读的进行中只进未读；带项目名与动态", () => {
			const p = computeHostStatus(
				[
					thread({ id: "a", state: "awaiting_input", unread: true }),
					thread({ id: "u", state: "working", unread: true }),
					thread({
						id: "w",
						state: "provisioning",
						projectId: "P-1",
						activity: " 跑测试 ",
					}),
				],
				"未命名",
				opts,
			).panel;
			expect(p?.awaiting.map((t) => t.threadId)).toEqual(["a"]);
			expect(p?.unread.map((t) => t.threadId)).toEqual(["u"]);
			expect(p?.working).toEqual([
				{
					threadId: "w",
					title: expect.any(String),
					updatedAt: expect.any(Number),
					project: "Oryn",
					activity: "跑测试",
				},
			]);
			expect(p?.recent).toEqual([]);
			expect(p?.theme).toBe("dark");
			expect(p?.accent).toBe("violet");
		});

		it("前三组都空时给最近 3 条（归档的不算）", () => {
			const p = computeHostStatus(
				[
					thread({ id: "r1", updatedAt: 10 }),
					thread({ id: "r2", updatedAt: 40 }),
					thread({ id: "r3", updatedAt: 30 }),
					thread({ id: "r4", updatedAt: 20 }),
					thread({ id: "gone", updatedAt: 99, archivedAt: 5 }),
				],
				"未命名",
				opts,
			).panel;
			expect(p?.recent.map((t) => t.threadId)).toEqual(["r2", "r3", "r4"]);
		});

		it("每组至多 6 条，workingCount 是真实数量", () => {
			const working = Array.from({ length: 9 }, (_, i) =>
				thread({ id: `w${i}`, state: "working", updatedAt: i }),
			);
			const p = computeHostStatus(working, "未命名", opts).panel;
			expect(p?.working).toHaveLength(6);
			expect(p?.working[0]?.threadId).toBe("w8");
			expect(p?.workingCount).toBe(9);
		});
	});

	it("空标题用给定的占位", () => {
		const s = computeHostStatus(
			[thread({ id: "x", title: "  ", unread: true })],
			"未命名线程",
		);
		expect(s.items).toEqual([
			{ threadId: "x", title: "未命名线程", kind: "unread" },
		]);
	});
});
