/**
 * 设置 → Bot → 某个 Bot：「模型」。数据走 mock 后端。没选过时跟随通用设置；选过后可回到跟随；
 * 选的模型用不了时说明已改用通用设置。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { M44_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { BotModelCard } from "./BotModelCard";

let server: MockServer;
const BOT = M44_IDS.researcher;

const put = (body: unknown) =>
	server.handleFetch(
		new Request(`http://x/api/v1/bots/${BOT}/model`, {
			method: "PUT",
			body: JSON.stringify(body),
		}),
	);

beforeEach(() => {
	server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) =>
			(await server.handleFetch(
				input instanceof Request ? input : new Request(input, init),
			)) ?? new Response(null, { status: 404 }),
	);
});
afterEach(() => {
	vi.unstubAllGlobals();
});

function mount() {
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter>
				<BotModelCard botId={BOT} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	return screen.findByTestId("bot-model-meta");
}

it("缺省跟随通用设置；选了模型后写全名，可以回到跟随", async () => {
	const meta = await mount();
	expect(meta).toHaveTextContent(i18n.t("botModel.following"));
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t("botModel.change") }),
	);
	fireEvent.click(await screen.findByText("Claude Opus 5.5"));
	await waitFor(() =>
		expect(meta).toHaveTextContent("anthropic/claude-opus-5-5"),
	);
	expect(screen.queryByText(i18n.t("botModel.unavailable"))).toBeNull();
	fireEvent.click(
		await screen.findByRole("button", { name: i18n.t("botModel.follow") }),
	);
	await waitFor(() =>
		expect(meta).toHaveTextContent(i18n.t("botModel.following")),
	);
});

it("选的模型用不了：保留选择，说明已改用通用设置", async () => {
	await put({ model: { provider: "gone", id: "old" } });
	expect(await mount()).toHaveTextContent("gone/old");
	expect(screen.getByText(i18n.t("botModel.unavailable"))).toBeVisible();
});
