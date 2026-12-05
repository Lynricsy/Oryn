/**
 * 设置 → Bots → 某个 Bot：「能碰到什么」卡（M48，`BotReachCard`）。电脑卡之后出现；凭据写「能调用、拿不到值」，
 * env 模式另列；全局项标「所有 Bot 共用」并链到设置页；放宽项用警示色；两栏说明；工具组清单可折叠；不用电脑时
 * 没有 computer 组、SSH 写「连不上」。走 mock 后端（`MockBots`）。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { M44_IDS, M46_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import BotsSettings from "./BotsSettings";

let server: MockServer;

beforeEach(() => {
	server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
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

async function card(): Promise<HTMLElement> {
	return screen.findByTestId("bot-reach");
}

describe("BotReachCard", () => {
	it("专职 Bot：电脑卡之后；凭据、全局项、放宽项与两栏说明", async () => {
		mount(M44_IDS.researcher);
		const c = await card();
		// 电脑卡之后
		const computer = await screen.findByTestId("bot-computer");
		expect(
			computer.compareDocumentPosition(c) & Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();

		expect(c).toHaveTextContent("共享电脑");
		expect(c).toHaveTextContent(
			"只装载 Oryn 内置技能与它自己的技能，别的 Bot 的不装载 · 现有 1 个",
		);
		expect(c).not.toHaveTextContent(`b${M44_IDS.researcherShort}-*`);
		expect(c).toHaveTextContent("能调用、拿不到值：");
		expect(c).toHaveTextContent("git/github.com/token");
		expect(within(c).getByTestId("reach-env-secrets")).toHaveTextContent(
			"以环境变量下发到电脑，电脑上读得到值： NPM_TOKEN",
		);
		// 全局项：标「所有 Bot 共用」，链到各自的设置页
		expect(within(c).getAllByText("所有 Bot 共用")).toHaveLength(6);
		const hrefs = within(c)
			.getAllByRole("link")
			.map((a) => a.getAttribute("href"));
		expect(hrefs).toEqual(
			expect.arrayContaining([
				"/settings/secrets",
				"/settings/git",
				"/settings/ssh",
				"/settings/assistant",
				"/settings/mcp",
				"/settings/assistant-gate",
			]),
		);
		// 放宽项：联网开着、工具级 allow、允许全自动的 SSH 主机
		const warns = [...c.querySelectorAll("[data-reach-warn]")].map(
			(e) => e.textContent,
		);
		expect(warns).toEqual(
			expect.arrayContaining([
				expect.stringContaining("联网开着"),
				expect.stringContaining("直接放行"),
				expect.stringContaining("bastion"),
			]),
		);
		// 两栏
		const enforced = within(c).getByTestId("reach-enforced");
		expect(enforced).toHaveTextContent("凭据由出站代理注入");
		expect(
			enforced.querySelector('[data-rule="private_memory"]'),
		).not.toBeNull();
		const advisory = within(c).getByTestId("reach-advisory");
		expect(
			advisory.querySelector('[data-rule="computer_actions"]'),
		).not.toBeNull();
		expect(advisory).toHaveTextContent("persona 只决定语气");
		// 工具组可折叠，默认收起
		const tools = within(c).getByTestId("reach-tools");
		expect(tools).not.toHaveAttribute("open");
		expect(
			tools.querySelector('[data-tool-group="computer"]'),
		).toHaveTextContent("首次启动后出现");
	});

	it("不用电脑：没有 computer 组，强制项写明没有电脑工具，SSH 连不上", async () => {
		mount(M46_IDS.writer);
		const c = await card();
		expect(c).toHaveTextContent("不用电脑");
		await waitFor(() =>
			expect(
				within(c)
					.getByTestId("reach-tools")
					.querySelector('[data-tool-group="computer"]'),
			).toBeNull(),
		);
		expect(
			within(c)
				.getByTestId("reach-enforced")
				.querySelector('[data-rule="no_computer"]'),
		).not.toBeNull();
		expect(c).toHaveTextContent("它不用电脑，连不上：");
		expect(
			within(c)
				.getByTestId("reach-advisory")
				.querySelector('[data-rule="computer_actions"]'),
		).toBeNull();
	});
});
