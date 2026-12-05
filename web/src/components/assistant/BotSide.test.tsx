/**
 * Bot 主线右栏（M48 S5）：摘要「N 件等你 · N 个在跑」（在跑点开侧栏的「它派出的」）、等你的 Bot 卡与派出线程那一行、
 * 与聊天并排时主线自己输入坞里的卡不重复成卡、电脑一行（只读、不唤醒、链到电脑页）、空态。数据走 mock 后端。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { botCards } from "../../lib/attention";
import type * as botWorkers from "../../lib/bot-workers";
import { revealBotWorkers } from "../../lib/bot-workers";
import {
	threads as fixtureThreads,
	M9_IDS,
	M46_IDS,
} from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { indexStore } from "../../state/stores";
import { BotSide } from "./BotSide";

vi.mock("../../lib/bot-workers", async (orig) => ({
	...(await orig<typeof botWorkers>()),
	revealBotWorkers: vi.fn(),
}));

let server: MockServer;
let requests: string[] = [];

beforeEach(() => {
	server = new MockServer();
	requests = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			requests.push(`${req.method} ${new URL(req.url, "http://x").pathname}`);
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
	indexStore.getState().setAll(
		fixtureThreads.filter((t) => !t.archivedAt),
		1,
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.mocked(revealBotWorkers).mockClear();
	indexStore.getState().setAll([], 0);
});

function mount(botId: string, threadId: string, column = true) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<BotSide botId={botId} threadId={threadId} column={column} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

describe("BotSide", () => {
	it("摘要与等你的：等你数含派出的线程，卡片只列 Bot 卡；派出的线程与「在跑」都点开侧栏", async () => {
		const snap = server.attention.snapshot("bot_primary");
		const cards = botCards(snap.waiting);
		const workers = snap.waiting.length - cards.length;
		const running = snap.running.bot_primary ?? 0;
		// 夹具：主 Bot 有卡、有等你的 worker、有在跑的 worker
		expect(cards.length).toBeGreaterThan(0);
		expect(workers).toBeGreaterThan(0);
		expect(running).toBeGreaterThan(0);
		mount("bot_primary", M9_IDS.main);
		const summary = await screen.findByTestId("bot-side-summary");
		await waitFor(() =>
			expect(summary).toHaveTextContent(
				`${snap.waiting.length} 件等你·${running} 个在跑`,
			),
		);
		// 并排：主线自己挂在输入坞里的卡不重复成卡，只给一行数量
		const docked = cards.filter(
			(w) =>
				w.threadId === M9_IDS.main &&
				(w.kind === "confirm" || w.kind === "gate" || w.kind === "ask"),
		);
		expect(docked.length).toBeGreaterThan(0);
		const list = document.querySelector("[data-attention-list]");
		expect(list?.querySelectorAll(":scope > li")).toHaveLength(
			cards.length - docked.length,
		);
		expect(screen.getByTestId("bot-side-in-dock")).toHaveTextContent(
			`另有 ${docked.length} 件在左边主线的输入框里`,
		);
		// 右栏不写 Bot 名（都是这个 Bot 的）
		expect(within(list as HTMLElement).queryByText(/由 .* 派出/)).toBeNull();
		fireEvent.click(screen.getByTestId("bot-side-running"));
		expect(revealBotWorkers).toHaveBeenCalledWith("bot_primary");
		fireEvent.click(screen.getByTestId("bot-side-workers-waiting"));
		expect(revealBotWorkers).toHaveBeenCalledTimes(2);
		expect(screen.getByTestId("bot-side-workers-waiting")).toHaveTextContent(
			`另有 ${workers} 个派出的线程在等你`,
		);
	});

	it("窄屏「现场」标签（不与聊天并排）：主线自己的卡也列出", async () => {
		const cards = botCards(server.attention.snapshot("bot_primary").waiting);
		mount("bot_primary", M9_IDS.main, false);
		await waitFor(() =>
			expect(
				document.querySelectorAll("[data-attention-list] > li"),
			).toHaveLength(cards.length),
		);
		expect(screen.queryByTestId("bot-side-in-dock")).toBeNull();
	});

	it("电脑一行：只读状态（不唤醒），链到这个 Bot 的电脑页；不用电脑的 Bot 写明", async () => {
		mount(M46_IDS.writer, M9_IDS.main);
		const row = await screen.findByTestId("bot-side-computer");
		await waitFor(() => expect(row).toHaveAttribute("data-line", "unused"));
		expect(row).toHaveTextContent("不用电脑");
		expect(row).toHaveAttribute(
			"href",
			`/assistant/b/${encodeURIComponent(M46_IDS.writer)}/computer`,
		);
		expect(requests.some((r) => r.startsWith("POST"))).toBe(false);
		// 没有等你的、没有在跑的：空态，「在跑」不是按钮
		expect(await screen.findByTestId("bot-side-waiting-empty")).toBeVisible();
		expect(screen.getByTestId("bot-side-summary")).toHaveTextContent(
			"0 件等你·0 个在跑",
		);
		expect(screen.queryByTestId("bot-side-running")).toBeNull();
	});

	it("共享电脑的一行写明「共享」", async () => {
		const res = await server.handleFetch(
			new Request("http://x/api/v1/bots/bot_primary/computer"),
		);
		expect((await res?.json())?.shared).toBe(true);
		mount("bot_primary", M9_IDS.main);
		const row = await screen.findByTestId("bot-side-computer");
		await waitFor(() => expect(row).toHaveAttribute("data-line"));
		expect(row).toHaveTextContent("共享");
		expect(row).toHaveAttribute("href", "/assistant/computer");
		expect(requests.some((r) => r.startsWith("POST"))).toBe(false);
	});
});
