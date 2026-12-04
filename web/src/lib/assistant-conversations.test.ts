import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import type { Thread } from "../api/client";
import { threads as fixtureThreads } from "../mock/fixtures";
import { indexStore } from "../state/stores";
import {
	useAssistantConversations,
	useAssistantMain,
} from "./assistant-conversations";
import { PRIMARY_BOT_ID } from "./bots";

const base = fixtureThreads[0] as Thread;

function thread(
	id: string,
	kind: Thread["kind"],
	at: number,
	extra: Partial<Thread> = {},
): Thread {
	return {
		...base,
		id,
		kind,
		updatedAt: at,
		lastMessageAt: at,
		archivedAt: undefined,
		...extra,
	};
}

afterEach(() => {
	indexStore.getState().setAll([], 0);
});

describe("useAssistantConversations", () => {
	it("只留未归档的助手对话，最近活动在前（没有 lastMessageAt 时按 updatedAt）", () => {
		indexStore.getState().setAll(
			[
				thread("T-a1", "assistant", 10),
				thread("T-a2", "assistant", 30),
				thread("T-a3", "assistant", 0, {
					lastMessageAt: undefined,
					updatedAt: 20,
				}),
				thread("T-old", "assistant", 99, { archivedAt: 50 }),
				thread("T-work", "work", 100),
				thread("T-chat", "space", 100),
			],
			1,
		);
		const { result } = renderHook(() =>
			useAssistantConversations(PRIMARY_BOT_ID),
		);
		expect(result.current.map((t) => t.id)).toEqual(["T-a2", "T-a3", "T-a1"]);
	});

	it("索引变化后重新计算；索引没变时返回同一个数组", () => {
		indexStore.getState().setAll([thread("T-a1", "assistant", 10)], 1);
		const { result, rerender } = renderHook(() =>
			useAssistantConversations(PRIMARY_BOT_ID),
		);
		const first = result.current;
		rerender();
		expect(result.current).toBe(first);
		act(() => {
			indexStore.getState().upsertThread(thread("T-a2", "assistant", 20));
		});
		expect(result.current.map((t) => t.id)).toEqual(["T-a2", "T-a1"]);
	});

	it("按 Bot 过滤（M44）：没有 botId 的旧对话归主 Bot，专职 Bot 只列自己的", () => {
		indexStore
			.getState()
			.setAll(
				[
					thread("T-old", "assistant", 10),
					thread("T-p", "assistant", 20, { botId: PRIMARY_BOT_ID }),
					thread("T-s", "assistant", 30, { botId: "bot_s" }),
				],
				1,
			);
		const primary = renderHook(() => useAssistantConversations(PRIMARY_BOT_ID));
		expect(primary.result.current.map((t) => t.id)).toEqual(["T-p", "T-old"]);
		const other = renderHook(() => useAssistantConversations("bot_s"));
		expect(other.result.current.map((t) => t.id)).toEqual(["T-s"]);
	});
});

describe("主线对话（M19）", () => {
	it("不进对话列表：即使它最近活动，列表第一项（`/assistant` 落点）也不是主线", () => {
		indexStore
			.getState()
			.setAll(
				[
					thread("T-a1", "assistant", 10),
					thread("T-main", "assistant", 99, { main: true }),
				],
				1,
			);
		const { result } = renderHook(() =>
			useAssistantConversations(PRIMARY_BOT_ID),
		);
		expect(result.current.map((t) => t.id)).toEqual(["T-a1"]);
	});

	it("useAssistantMain 从索引取主线；没有时为 undefined", () => {
		indexStore.getState().setAll([thread("T-a1", "assistant", 10)], 1);
		const { result } = renderHook(() => useAssistantMain(PRIMARY_BOT_ID));
		expect(result.current).toBeUndefined();
		act(() => {
			indexStore
				.getState()
				.upsertThread(thread("T-main", "assistant", 20, { main: true }));
		});
		expect(result.current?.id).toBe("T-main");
	});

	it("每个 Bot 一条主线：按 Bot 取各自的（M44）", () => {
		indexStore
			.getState()
			.setAll(
				[
					thread("T-main", "assistant", 20, { main: true }),
					thread("T-smain", "assistant", 30, { main: true, botId: "bot_s" }),
				],
				1,
			);
		expect(
			renderHook(() => useAssistantMain(PRIMARY_BOT_ID)).result.current?.id,
		).toBe("T-main");
		expect(renderHook(() => useAssistantMain("bot_s")).result.current?.id).toBe(
			"T-smain",
		);
		expect(
			renderHook(() => useAssistantMain("bot_none")).result.current,
		).toBeUndefined();
	});
});
