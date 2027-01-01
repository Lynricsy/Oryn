import { afterEach, describe, expect, it } from "vitest";
import type { Schemas, Thread } from "../api/client";
import type { AttentionWaiting } from "./attention";
import {
	answerableOutside,
	groupByProject,
	groupByState,
	INBOX_GROUP_KEY,
	inboxItems,
	inboxStateOf,
	loadInboxGroupBy,
	nextWaiting,
	saveInboxGroupBy,
	type WaitingEntry,
	waitingEntryHref,
	waitingInputOf,
	waitingQueue,
} from "./inbox";

const NOW = 1_800_000_000_000;

function th(id: string, p: Partial<Thread> = {}): Thread {
	return {
		id,
		title: id,
		titleSource: "auto",
		state: "idle",
		stateChangedAt: NOW,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: NOW,
		updatedAt: NOW,
		lastMessageAt: NOW,
		...p,
	};
}

/** 只有线程与 Bot 卡的清单 */
function queueOf(
	threads: readonly Thread[],
	waiting: readonly AttentionWaiting[],
	items: Parameters<typeof waitingQueue>[1],
	now: number,
) {
	return waitingQueue(
		{ threads: Object.fromEntries(threads.map((t) => [t.id, t])), waiting },
		items,
		now,
	);
}

afterEach(() => localStorage.clear());

describe("收件箱分类", () => {
	it("做完换人查：查着、退回重改着算运行中，查完才算做完", () => {
		const review = (state: "checking" | "fixing" | "passed" | "accepted") =>
			inboxStateOf(
				th("r", {
					unread: true,
					review: { enabled: true, state, backs: 0, items: 0, changedAt: NOW },
				}),
				NOW,
			);
		expect(review("checking")).toBe("running");
		expect(review("fixing")).toBe("running");
		expect(review("passed")).toBe("ready");
		expect(review("accepted")).toBe("ready");
	});

	it("四种状态；空闲已读不列；准备环境算运行中", () => {
		expect(inboxStateOf(th("a", { state: "awaiting_input" }), NOW)).toBe("you");
		expect(inboxStateOf(th("b", { unread: true }), NOW)).toBe("ready");
		expect(inboxStateOf(th("c", { state: "error" }), NOW)).toBe("stopped");
		expect(inboxStateOf(th("d", { state: "working" }), NOW)).toBe("running");
		expect(inboxStateOf(th("e", { state: "provisioning" }), NOW)).toBe(
			"running",
		);
		expect(inboxStateOf(th("f"), NOW)).toBeNull();
		// 等待输入同时未读：仍是「等你处理」
		expect(
			inboxStateOf(th("g", { state: "awaiting_input", unread: true }), NOW),
		).toBe("you");
	});

	it("已归档、协调对话、未到期的稍后提醒不进；到期后照常分类；子线程各自分类", () => {
		expect(
			inboxStateOf(th("a", { state: "error", archivedAt: NOW }), NOW),
		).toBeNull();
		expect(
			inboxStateOf(th("b", { kind: "assistant", unread: true }), NOW),
		).toBeNull();
		expect(
			inboxStateOf(th("c", { kind: "space", state: "awaiting_input" }), NOW),
		).toBeNull();
		expect(
			inboxStateOf(
				th("d", { state: "awaiting_input", snoozedUntil: NOW + 1 }),
				NOW,
			),
		).toBeNull();
		expect(
			inboxStateOf(
				th("e", { state: "awaiting_input", snoozedUntil: NOW - 1 }),
				NOW,
			),
		).toBe("you");
		expect(
			inboxStateOf(th("f", { parentThreadId: "p", state: "error" }), NOW),
		).toBe("stopped");
	});

	it("按状态分节：固定顺序、空节省略、节内新的在前（无 lastMessageAt 时取 updatedAt）", () => {
		const items = inboxItems(
			[
				th("run", { state: "working" }),
				th("old", { state: "awaiting_input", lastMessageAt: NOW - 10 }),
				th("new", {
					state: "awaiting_input",
					lastMessageAt: undefined,
					updatedAt: NOW + 10,
				}),
				th("err", { state: "error" }),
				th("quiet"),
			],
			NOW,
		);
		expect(
			groupByState(items).map((g) => [
				g.state,
				g.items.map((i) => i.thread.id),
			]),
		).toEqual([
			["you", ["new", "old"]],
			["stopped", ["err"]],
			["running", ["run"]],
		]);
	});

	it("按项目分组：组按最新活动排序，组内先按状态次序；无项目也是一组", () => {
		const items = inboxItems(
			[
				th("a1", { projectId: "a", state: "error", lastMessageAt: NOW - 50 }),
				th("n1", { state: "working", lastMessageAt: NOW - 20 }),
				th("b1", { projectId: "b", unread: true, lastMessageAt: NOW - 10 }),
				th("a2", { projectId: "a", state: "working", lastMessageAt: NOW }),
			],
			NOW,
		);
		expect(
			groupByProject(items).map((g) => [
				g.projectId,
				g.items.map((i) => i.thread.id),
			]),
		).toEqual([
			["a", ["a1", "a2"]],
			["b", ["b1"]],
			[null, ["n1"]],
		]);
	});

	it("分组方式存 localStorage，非法值回落按状态", () => {
		expect(loadInboxGroupBy()).toBe("state");
		saveInboxGroupBy("project");
		expect(loadInboxGroupBy()).toBe("project");
		localStorage.setItem(INBOX_GROUP_KEY, "bogus");
		expect(loadInboxGroupBy()).toBe("state");
	});
});

describe("等你作答的队列", () => {
	type Note = Parameters<typeof waitingQueue>[1][number];
	const input = (
		id: string,
		threadId: string,
		p: Partial<Note> = {},
	): Note => ({
		id,
		kind: "input",
		threadId,
		title: threadId,
		body: `问 ${threadId}`,
		url: `/t/${threadId}`,
		createdAt: NOW - 60_000,
		deliveries: [],
		...p,
	});
	const card = (
		threadId: string,
		createdAt: number,
		p: Partial<AttentionWaiting> = {},
	): AttentionWaiting => ({
		kind: "ask",
		botId: "bot_primary",
		threadId,
		requestId: `req-${threadId}`,
		title: threadId,
		summary: "",
		createdAt,
		...p,
	});

	it("等得最久的在前：线程按进入等待的时刻、Bot 卡按挂出时刻混排；worker 卡、稍后提醒、协调对话不列", () => {
		const q = queueOf(
			[
				th("new", { state: "awaiting_input", stateChangedAt: NOW - 60_000 }),
				th("old", {
					state: "awaiting_input",
					stateChangedAt: NOW - 30 * 60_000,
				}),
				th("snoozed", {
					state: "awaiting_input",
					stateChangedAt: NOW - 90 * 60_000,
					snoozedUntil: NOW + 60_000,
				}),
				th("space", {
					kind: "space",
					state: "awaiting_input",
					stateChangedAt: NOW - 90 * 60_000,
				}),
				th("busy", { state: "working", stateChangedAt: NOW - 90 * 60_000 }),
			],
			[
				card("A-1", NOW - 10 * 60_000),
				card("old", NOW - 99 * 60_000, { kind: "worker" }),
			],
			[],
			NOW,
		);
		expect(q.map((e) => [e.key, e.since])).toEqual([
			["thread:old", NOW - 30 * 60_000],
			["ask:req-A-1", NOW - 10 * 60_000],
			["thread:new", NOW - 60_000],
		]);
	});

	it("协调者的提问与没批的换配置申请各算一件，和线程一起按等得最久排；批过的、归档线程的不算", () => {
		const resize = (
			id: string,
			threadId: string,
			p: Partial<Schemas["OrbResize"]> = {},
		): Schemas["OrbResize"] => ({
			id,
			orbId: `orb-${id}`,
			threadId,
			fromType: "medium",
			toType: "large",
			reason: "",
			state: "pending",
			mode: "swap",
			createdAt: NOW - 20_000,
			...p,
		});
		const threads = {
			a: th("a", { state: "awaiting_input", stateChangedAt: NOW - 10_000 }),
			gone: th("gone", { archivedAt: NOW }),
		};
		const q = waitingQueue(
			{
				threads,
				questions: [
					{
						id: "asq_1",
						threadId: "chat",
						spaceId: "spc_1",
						question: "先做哪个？",
						options: [],
						multi: false,
						createdAt: NOW - 30_000,
						expiresAt: NOW + 1,
					},
				],
				resizes: [
					resize("r1", "a"),
					resize("r2", "a", { state: "applied" }),
					resize("r3", "gone"),
				],
			},
			[],
			NOW,
		);
		expect(q.map((e) => e.key)).toEqual([
			"question:asq_1",
			"resize:r1",
			"thread:a",
		]);
		const href = (e: WaitingEntry) => waitingEntryHref(e, threads);
		expect(q.map(href)).toEqual([
			"/space/spc_1?question=asq_1",
			"/t/a",
			"/t/a",
		]);
		// 已经在提问的那个对话里：下一个不是它自己
		expect(nextWaiting(q, "/space/spc_1", href)?.threadId).toBe("a");
	});

	it("这次等待的问题已在别处作答就出列（不等线程状态推送）；上一轮已解决的通知不影响新一轮等待", () => {
		const threads = [
			th("a", { state: "awaiting_input", stateChangedAt: NOW - 120_000 }),
			th("b", { state: "awaiting_input", stateChangedAt: NOW - 60_000 }),
		];
		const q = queueOf(
			threads,
			[card("A-1", NOW - 5_000, { notificationId: "n-card" })],
			[
				input("n-a", "a", { createdAt: NOW - 120_000, resolvedAt: NOW }),
				// b 的已解决通知早于这次等待：属于上一轮
				input("n-b-old", "b", {
					createdAt: NOW - 3_600_000,
					resolvedAt: NOW - 3_000_000,
				}),
				input("n-card", "A-1", { resolvedAt: NOW }),
			],
			NOW,
		);
		expect(q.map((e) => e.key)).toEqual(["thread:b"]);
		expect(q[0]?.input).toBeUndefined();
	});

	it("同一线程两个待答请求并存，另一端答掉新的那个：线程仍在队列里，带旧的那个请求", () => {
		const t = th("a", {
			state: "awaiting_input",
			stateChangedAt: NOW - 120_000,
		});
		// 第二个请求到来时线程状态不变，stateChangedAt 仍是第一个的
		const items = [
			input("n-a2", "a", { createdAt: NOW - 30_000, resolvedAt: NOW }),
			input("n-a1", "a", { createdAt: NOW - 120_000 }),
		];
		const q = queueOf([t], [], items, NOW);
		expect(q.map((e) => [e.key, e.input?.id])).toEqual([["thread:a", "n-a1"]]);
		expect(waitingInputOf(items, t)?.id).toBe("n-a1");
		// 两个都答掉才出列
		const all = [items[0] as Note, { ...(items[1] as Note), resolvedAt: NOW }];
		expect(queueOf([t], [], all, NOW)).toEqual([]);
	});

	it("上一问题刚解决、几秒内进入新一轮等待而新通知还没建出：不被上一条已解决的通知压掉；新通知到了就带上它", () => {
		const t = th("a", {
			state: "awaiting_input",
			stateChangedAt: NOW - 2_000,
		});
		const old = input("n-old", "a", {
			createdAt: NOW - 8_000,
			resolvedAt: NOW - 5_000,
		});
		const q = queueOf([t], [], [old], NOW);
		expect(q.map((e) => e.key)).toEqual(["thread:a"]);
		expect(q[0]?.input).toBeUndefined();
		const fresh = input("n-new", "a", { createdAt: NOW - 1_000 });
		expect(queueOf([t], [], [fresh, old], NOW)[0]?.input?.id).toBe("n-new");
	});

	it("线程带这次等待的未解决 input 通知（最新一条）", () => {
		const t = th("a", {
			state: "awaiting_input",
			stateChangedAt: NOW - 60_000,
		});
		const items = [
			input("n2", "a"),
			input("n1", "a", { createdAt: NOW - 50_000 }),
		];
		expect(queueOf([t], [], items, NOW)[0]?.input?.id).toBe("n2");
		expect(waitingInputOf(items, t)?.id).toBe("n2");
		expect(
			waitingInputOf([input("n3", "a", { resolvedAt: NOW })], t),
		).toBeUndefined();
	});

	it("下一个：当前落点之后循环，同一落点的其余项跳过；不在任何一项上时取等得最久的", () => {
		const q = queueOf(
			[
				th("a", { state: "awaiting_input", stateChangedAt: NOW - 3_000 }),
				th("b", { state: "awaiting_input", stateChangedAt: NOW - 2_000 }),
				th("c", { state: "awaiting_input", stateChangedAt: NOW - 1_000 }),
			],
			[],
			[],
			NOW,
		);
		const href = (e: WaitingEntry) => `/t/${e.threadId}`;
		expect(nextWaiting(q, "/inbox", href)?.threadId).toBe("a");
		expect(nextWaiting(q, "/t/a", href)?.threadId).toBe("b");
		expect(nextWaiting(q, "/t/c", href)?.threadId).toBe("a");
		expect(nextWaiting(q.slice(0, 1), "/t/a", href)).toBeNull();
		expect(nextWaiting([], "/t/a", href)).toBeNull();
	});

	it("下一个：同一落点的几项与别的项交错（A、B、A、C）时，连续跳转仍走遍每个落点", () => {
		const q = ["a", "b", "a", "c"].map((threadId, i) => ({
			key: `k${i}`,
			threadId,
			since: NOW - (4 - i) * 1_000,
		}));
		const href = (e: WaitingEntry) => `/t/${e.threadId}`;
		const visited: string[] = [];
		let at = "/inbox";
		for (let i = 0; i < 4; i++) {
			const n = nextWaiting(q, at, href);
			if (!n) break;
			at = href(n);
			visited.push(n.threadId);
		}
		expect(visited).toEqual(["a", "b", "c", "a"]);
	});
});

describe("同一线程同时等着几件审批", () => {
	const ask = (
		id: string,
		question: string,
		partial?: true,
	): Schemas["Notification"] => ({
		id,
		kind: "input",
		threadId: "t1",
		title: "",
		body: "",
		url: "/t/t1",
		createdAt: NOW,
		deliveries: [],
		quickAnswer: { question, partial, options: [{ i: 0, label: "Approve" }] },
	});
	const thread = th("t1", { state: "awaiting_input", stateChangedAt: NOW });
	const edit = "Allow tool: edit\nFile: a.ts";

	it("写得一样又都没显示全：分不清是哪一件，不在对话以外列按钮", () => {
		const two = [ask("n2", edit, true), ask("n1", edit, true)];
		expect(answerableOutside(two, thread, 2)).toBe(false);
		expect(
			queueOf([thread], [], two, NOW)[0]?.input?.quickAnswer,
		).toBeUndefined();
	});

	it("看得出是哪一件，或内容全在、批哪件都一样：照常能批", () => {
		const other = [ask("n2", edit, true), ask("n1", `${edit}x`, true)];
		const same = "Allow tool: bash\nCommand: ls";
		expect(answerableOutside(other, thread, 2)).toBe(true);
		expect(
			answerableOutside([ask("n2", same), ask("n1", same)], thread, 2),
		).toBe(true);
	});

	it("其中一件已经处理：剩下的照常能批", () => {
		const done = { ...ask("n1", edit, true), resolvedAt: NOW };
		expect(answerableOutside([ask("n2", edit, true), done], thread, 1)).toBe(
			true,
		);
	});
});
