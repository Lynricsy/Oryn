/** 没送出去、只剩记录的：别的设备上答的，不知道问的什么，只写哪段对话。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, renderHook, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import type { Schemas, Thread } from "../../api/client";
import { clearHeldAnswers, syncHeldAnswers } from "../../state/held-answers";
import { indexStore } from "../../state/stores";
import { useAskItems } from "./AskList";
import { HeldElsewhere } from "./Held";

afterEach(() => {
	cleanup();
	clearHeldAnswers();
	vi.unstubAllGlobals();
	indexStore.getState().setAll([], 0);
});

const held = (reason: Schemas["HeldAnswer"]["reason"]) => ({
	answer: {
		id: "h1",
		key: "k",
		threadId: "a",
		requestId: "r1",
		state: "failed",
		reason,
		heldAt: 1,
		sendAt: 1,
		remainingMs: 0,
	} satisfies Schemas["HeldAnswer"],
	until: 0,
});

function show(reason: Schemas["HeldAnswer"]["reason"]) {
	indexStore
		.getState()
		.setAll([{ id: "a", title: "首页加载太慢", state: "idle" } as Thread], 1);
	render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter>
				<HeldElsewhere held={held(reason)} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

it("对方停下：写哪段对话、没有送出，不编内容，也没有「再答一次」", () => {
	show("stopped");
	expect(screen.getByRole("article")).toHaveTextContent(
		/^首页加载太慢停下了，没有送出$/,
	);
	expect(screen.queryByRole("button", { name: "再答一次" })).toBeNull();
});

it("不确定：只能去对话里看", () => {
	show("unconfirmed");
	expect(screen.getByRole("article")).toHaveTextContent("不确定送到没有");
	expect(screen.getByRole("link", { name: "打开对话" })).toHaveAttribute(
		"href",
		"/t/a",
	);
	expect(screen.queryByRole("button", { name: "再答一次" })).toBeNull();
});

it("线程归档以后，没送出去的不再提", async () => {
	const at = (archivedAt?: number) =>
		indexStore
			.getState()
			.setAll([{ id: "a", state: "idle", archivedAt } as Thread], 1);
	vi.stubGlobal("fetch", async () =>
		Response.json({ answers: [held("stopped").answer] }),
	);
	await syncHeldAnswers();
	const ids = () => {
		const { result, unmount } = renderHook(() => useAskItems([]));
		const out = result.current.unsent.map((h) => h.answer.id);
		unmount();
		return out;
	};
	at();
	expect(ids()).toEqual(["h1"]);
	at(5);
	expect(ids()).toEqual([]);
});
