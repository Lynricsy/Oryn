/** 「它派出的」（M48 S4）：按 `originBotId` 选 worker、活的在前按状态排、其余按最近活动；显示与收起；「展开并滚入视野」入口。 */
import { renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import type { Thread } from "../api/client";
import { uiStore } from "../state/ui";
import {
	isLiveWorker,
	revealBotWorkers,
	selectBotWorkers,
	settleBotWorkersReveal,
	splitBotWorkers,
	useBotWorkersReveal,
	WORKER_REST_SHOWN,
} from "./bot-workers";

function th(id: string, p: Partial<Thread> = {}): Thread {
	return {
		id,
		title: id,
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 1,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 1,
		updatedAt: 1,
		kind: "work",
		originBotId: "bot_a",
		...p,
	};
}

const index = (list: Thread[]) =>
	Object.fromEntries(list.map((t) => [t.id, t]));

afterEach(() => {
	window.innerWidth = 1024;
	uiStore.setState({ sidebarOpen: false, sidebarCollapsed: false });
	const pending = renderHook(() => useBotWorkersReveal()).result.current;
	if (pending) settleBotWorkersReveal(pending.seq);
});

describe("selectBotWorkers", () => {
	it("只选该 Bot 派出的未归档工作线程；没有来源、别的 Bot、已归档、协调对话都不算", () => {
		const got = selectBotWorkers(
			index([
				th("mine"),
				th("other", { originBotId: "bot_b" }),
				th("none", { originBotId: undefined }),
				th("archived", { archivedAt: 5 }),
				th("chat", { kind: "assistant" }),
				th("space", { kind: "space" }),
			]),
			"bot_a",
		);
		expect(got.map((t) => t.id)).toEqual(["mine"]);
	});

	it("活的在前：等待输入 > 出错 > 工作中 > 准备中，同状态按最后一次收到提示；其余按最近活动", () => {
		const got = selectBotWorkers(
			index([
				th("idle-old", { lastMessageAt: 10 }),
				th("working-a", {
					state: "working",
					lastPromptAt: 5,
					lastMessageAt: 99,
				}),
				th("idle-new", { lastMessageAt: 50, updatedAt: 50 }),
				th("prov", { state: "provisioning" }),
				th("working-b", {
					state: "working",
					lastPromptAt: 20,
					lastMessageAt: 21,
				}),
				th("err", { state: "error" }),
				th("ask", { state: "awaiting_input" }),
			]),
			"bot_a",
		);
		expect(got.map((t) => t.id)).toEqual([
			"ask",
			"err",
			"working-b",
			"working-a",
			"prov",
			"idle-new",
			"idle-old",
		]);
		expect(got.filter(isLiveWorker).map((t) => t.id)).toEqual([
			"ask",
			"err",
			"working-b",
			"working-a",
			"prov",
		]);
	});
});

describe("splitBotWorkers", () => {
	const sorted = selectBotWorkers(
		index([
			th("w", { state: "working" }),
			...[1, 2, 3, 4, 5].map((n) => th(`i${n}`, { lastMessageAt: 10 - n })),
		]),
		"bot_a",
	);

	it(`活的全显示，其余最多 ${WORKER_REST_SHOWN} 条；展开后全显示`, () => {
		const folded = splitBotWorkers(sorted, false);
		expect(folded.shown.map((t) => t.id)).toEqual(["w", "i1", "i2", "i3"]);
		expect(folded.hidden).toBe(2);
		const all = splitBotWorkers(sorted, true);
		expect(all.shown).toHaveLength(6);
		expect(all.hidden).toBe(0);
	});

	it("其余不超过上限时不收起", () => {
		const few = splitBotWorkers(sorted.slice(0, 3), false);
		expect(few.shown).toHaveLength(3);
		expect(few.hidden).toBe(0);
	});
});

describe("revealBotWorkers", () => {
	it("compact：打开下沉侧栏并记下请求；每次请求序号不同；只清掉对得上的那一次", () => {
		window.innerWidth = 390;
		const { result, rerender } = renderHook(() => useBotWorkersReveal());
		revealBotWorkers("bot_a");
		rerender();
		expect(uiStore.getState().sidebarOpen).toBe(true);
		const first = result.current;
		expect(first?.botId).toBe("bot_a");
		revealBotWorkers("bot_a");
		rerender();
		const second = result.current;
		expect(second?.seq).not.toBe(first?.seq);
		settleBotWorkersReveal(first?.seq ?? 0);
		rerender();
		expect(result.current).toEqual(second);
		settleBotWorkersReveal(second?.seq ?? 0);
		rerender();
		expect(result.current).toBeNull();
	});

	it("expanded：侧栏收起时取消收起，不动抽屉开关", () => {
		uiStore.setState({ sidebarCollapsed: true });
		revealBotWorkers("bot_a");
		expect(uiStore.getState().sidebarCollapsed).toBe(false);
		expect(uiStore.getState().sidebarOpen).toBe(false);
	});
});
