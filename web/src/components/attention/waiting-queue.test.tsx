/** 答完、等着送的不算「等你」；撤回、没送成时回来。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import type { HeldAnswer } from "../../lib/held";
import {
	clearHeldAnswers,
	useRealtimeHeldAnswersSync,
} from "../../state/held-answers";
import { notificationsStore } from "../../state/notifications";
import { indexStore } from "../../state/stores";
import { useWaitingQueue } from "./waiting-queue";

const NOW = Date.now();
let push: (p: Partial<HeldAnswer>) => void;
const client = {
	onHeldAnswer: (cb: (a: HeldAnswer) => void) => {
		push = (p) =>
			act(() =>
				cb({
					id: "hla_1",
					key: "k",
					threadId: "T-1",
					requestId: "r1",
					state: "held",
					heldAt: NOW,
					sendAt: NOW + 3000,
					remainingMs: 3000,
					...p,
				}),
			);
		return () => {};
	},
	onHeldAnswersStale: () => () => {},
};

const input = (id: string, request: string) => ({
	id,
	kind: "input",
	threadId: "T-1",
	title: "",
	body: "",
	createdAt: NOW,
	request: { id: request },
});

beforeEach(() => {
	vi.stubGlobal("fetch", async (req: Request) =>
		Response.json(
			req.url.includes("held-answers")
				? { answers: [] }
				: { waiting: [], running: {}, upcoming: [], questions: [] },
		),
	);
	indexStore.getState().setAll(
		[
			{
				id: "T-1",
				title: "T",
				titleSource: "auto",
				state: "awaiting_input",
				stateChangedAt: NOW,
				pinned: false,
				labels: [],
				unread: false,
				createdAt: NOW,
				updatedAt: NOW,
				lastMessageAt: NOW,
			} as Thread,
		],
		1,
	);
});
afterEach(() => {
	cleanup();
	clearHeldAnswers();
	indexStore.getState().setAll([], 0);
	notificationsStore.setState({ items: [] });
	vi.unstubAllGlobals();
});

async function queue(items: object[]) {
	notificationsStore.setState({ items: items as never });
	const qc = new QueryClient();
	const view = renderHook(
		() => {
			useRealtimeHeldAnswersSync(client);
			return useWaitingQueue().map((e) => e.input?.id);
		},
		{
			wrapper: ({ children }: { children: ReactNode }) => (
				<QueryClientProvider client={qc}>{children}</QueryClientProvider>
			),
		},
	);
	await act(async () => {});
	return () => view.result.current;
}

it("答完就减一件；撤回了回来", async () => {
	const now = await queue([input("n1", "r1")]);
	expect(now()).toEqual(["n1"]);
	push({});
	expect(now()).toEqual([]);
	push({ state: "undone", remainingMs: 0 });
	expect(now()).toEqual(["n1"]);
});

it("没送成、提问还在：回来；换了一次再答又减掉", async () => {
	const now = await queue([input("n1", "r1")]);
	push({});
	push({ state: "sending", remainingMs: 0 });
	expect(now()).toEqual([]);
	push({ state: "failed", reason: "undelivered", remainingMs: 0 });
	expect(now()).toEqual(["n1"]);
	push({ id: "hla_2", key: "k2", heldAt: NOW + 9000 });
	expect(now()).toEqual([]);
});

it("同一条线程还有别的请求在等：换成那一件，不跟着消失", async () => {
	const now = await queue([input("n1", "r1"), input("n2", "r2")]);
	expect(now()).toEqual(["n1"]);
	push({});
	expect(now()).toEqual(["n2"]);
});

it("刚停下来问：内容没到先不列，到了当场列；一直没到，过几秒也列", async () => {
	vi.useFakeTimers({ now: NOW + 1_000 });
	try {
		const wait = (since: number) =>
			indexStore.setState((s) => ({
				threads: {
					...s.threads,
					"T-1": { ...s.threads["T-1"], stateChangedAt: since } as Thread,
				},
			}));
		wait(NOW + 1_000);
		const now = await queue([]);
		expect(now()).toEqual([]);
		act(() => vi.advanceTimersByTime(2_000));
		expect(now()).toEqual([]);
		act(() =>
			notificationsStore.setState({
				items: [{ ...input("n1", "r1"), createdAt: NOW + 3_000 }] as never,
			}),
		);
		expect(now()).toEqual(["n1"]);
		act(() => {
			notificationsStore.setState({ items: [] });
			wait(NOW + 3_000);
		});
		expect(now()).toEqual([]);
		act(() => vi.advanceTimersByTime(4_000));
		expect(now()).toEqual([undefined]);
	} finally {
		vi.useRealTimers();
	}
});

it("刷新页面时早就在等、又没有内容的：当场列", async () => {
	indexStore.setState((s) => ({
		threads: {
			"T-1": { ...s.threads["T-1"], stateChangedAt: NOW - 60_000 } as Thread,
		},
	}));
	expect((await queue([]))()).toEqual([undefined]);
});
