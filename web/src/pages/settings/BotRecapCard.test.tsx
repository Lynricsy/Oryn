/**
 * 设置 → Bots → 某个 Bot：「每日回顾」（M54）。数据走 mock 后端。
 * 开关与下次到点、逐天切换（至少留一天）、现在回顾一次没有活动时直说没调模型、最近运行里送达的写导语并能回主线、
 * 自动暂停写明原因。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { M44_IDS, M54_RECAP } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import BotsSettings from "./BotsSettings";

let server: MockServer;
let puts: unknown[] = [];

beforeEach(() => {
	server = new MockServer();
	puts = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			if (req.method === "PUT" && req.url.endsWith("/recap"))
				puts.push(await req.clone().json());
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

function mount(botId: string) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[`/settings/bots/${botId}`]}>
				<Routes>
					<Route path="/settings/bots/:botId" element={<BotsSettings />} />
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

describe("BotRecapCard", () => {
	it("主 Bot：开着、写下次到点；最近运行里送达的写导语并能回主线，没写的写明看过素材", async () => {
		mount("bot_primary");
		const card = await screen.findByTestId("bot-recap");
		await within(card).findByTestId("bot-recap-next");
		expect(within(card).getByRole("switch")).toBeChecked();
		expect(within(card).getByTestId("bot-recap-next")).toHaveTextContent(
			/^下次 /,
		);
		const runs = within(card).getByTestId("bot-recap-runs");
		expect(
			within(runs).getByText(M54_RECAP.content.headline),
		).toBeInTheDocument();
		expect(within(runs).getAllByText("在主线里看")).toHaveLength(2);
		expect(within(runs).getByText("看过素材，没写回顾")).toBeInTheDocument();
	});

	it("逐天切换：去掉周五后保存的是 15；只剩一天时那一天不能再关", async () => {
		mount("bot_primary");
		const card = await screen.findByTestId("bot-recap");
		await within(card).findByTestId("bot-recap-next");
		const friday = card.querySelector<HTMLButtonElement>(
			'[data-recap-day="4"]',
		);
		if (!friday) throw new Error("没有周五");
		expect(friday).toHaveAttribute("aria-pressed", "true");
		fireEvent.click(friday);
		await waitFor(() =>
			expect(puts.at(-1)).toMatchObject({ enabled: true, days: 15 }),
		);
		await waitFor(() =>
			expect(friday).toHaveAttribute("aria-pressed", "false"),
		);
		// 只留周一
		for (const i of [1, 2, 3]) {
			fireEvent.click(
				card.querySelector(`[data-recap-day="${i}"]`) as HTMLButtonElement,
			);
			await waitFor(() =>
				expect(card.querySelector(`[data-recap-day="${i}"]`)).toHaveAttribute(
					"aria-pressed",
					"false",
				),
			);
		}
		expect(card.querySelector('[data-recap-day="0"]')).toBeDisabled();
	});

	it("现在回顾一次：没有新动静时直说没有调用模型，运行记录随之多一条", async () => {
		mount("bot_primary");
		const card = await screen.findByTestId("bot-recap");
		await within(card).findByTestId("bot-recap-next");
		fireEvent.click(within(card).getByTestId("bot-recap-run"));
		expect(await within(card).findByTestId("bot-recap-ran")).toHaveTextContent(
			"没有新动静，没有调用模型",
		);
		await waitFor(() =>
			expect(within(card).getAllByText(/手动/).length).toBeGreaterThan(0),
		);
	});

	it("连续没看自动暂停的 Bot：关着，写明是自动暂停的", async () => {
		mount(M44_IDS.researcher);
		const card = await screen.findByTestId("bot-recap");
		await within(card).findByTestId("bot-recap-next");
		expect(within(card).getByRole("switch")).not.toBeChecked();
		expect(within(card).getByTestId("bot-recap-next")).toHaveTextContent(
			"连续 5 次没看，已自动暂停",
		);
	});
});
