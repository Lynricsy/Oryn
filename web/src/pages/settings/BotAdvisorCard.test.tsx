/**
 * 设置 → Bots → 某个 Bot：「顾问」。数据走 mock 后端（全局 config.yml 没开顾问、没指定顾问模型）。
 * 没设过时跟随全局并写明；打开后写「你改过」并给「跟随全局」，点了回到全局的关。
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
import { M44_IDS } from "../../mock/fixtures";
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
			if (req.method === "PUT" && req.url.endsWith("/advisor"))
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

describe("BotAdvisorCard", () => {
	it("跟随全局的关；打开后可回到跟随全局", async () => {
		mount(M44_IDS.researcher);
		const meta = await screen.findByTestId("bot-advisor-meta");
		expect(meta.textContent).toContain("全局：关");
		expect(meta.textContent).not.toContain("你改过");
		expect(meta.textContent).toContain("未指定模型，Core 会尝试自动选择");

		const toggle = screen.getByRole("switch", { name: "让顾问旁听" });
		expect(toggle.getAttribute("aria-checked")).toBe("false");
		fireEvent.click(toggle);
		await waitFor(() => expect(meta.textContent).toContain("你改过"));
		expect(toggle.getAttribute("aria-checked")).toBe("true");

		const row = meta.closest("li");
		if (!row) throw new Error("no row");
		fireEvent.click(within(row).getByRole("button", { name: "跟随全局" }));
		await waitFor(() => expect(meta.textContent).not.toContain("你改过"));
		expect(toggle.getAttribute("aria-checked")).toBe("false");
		expect(puts).toEqual([{ on: true }, { on: null }]);
	});
});
