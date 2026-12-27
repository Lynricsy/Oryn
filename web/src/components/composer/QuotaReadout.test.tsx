import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { MockServer } from "../../mock/server";
import type { SessionState } from "../../omp/types";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { clip, QuotaReadout } from "./QuotaReadout";

const TID = "T-quota-test";
const HOUR = 3_600_000;
let server: MockServer;
let client: QueryClient;

beforeEach(() => {
	server = new MockServer();
	client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	vi.stubGlobal(
		"fetch",
		async (req: Request) =>
			(await server.handleFetch(req)) ?? new Response(null, { status: 404 }),
	);
	model("anthropic", "claude-sonnet-5");
});

afterEach(() => {
	client.clear();
	resetThreadStores();
	vi.unstubAllGlobals();
});

function model(provider: string, id: string) {
	getThreadStore(TID)
		.getState()
		.patchLocal({
			state: { model: { provider, id, name: id } } as unknown as SessionState,
		});
}

/** anthropic 反代现在读到的账号：每个一个 5 小时窗口 */
function accounts(...used: number[]) {
	const q = server.relayQuotas.providers.find(
		(p) => p.provider === "anthropic",
	);
	if (!q) throw new Error("mock 里没有 anthropic");
	q.reading.accounts = used.map((usedFraction, i) => ({
		key: `claude:${i}`,
		name: `${i}@example.com`,
		vendor: "claude",
		seenAt: Date.now(),
		windows: [
			{ windowMs: 5 * HOUR, usedFraction, resetsAt: Date.now() + HOUR },
		],
	}));
}

function mount(onOpen?: () => void) {
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<QuotaReadout threadId={TID} onOpen={onOpen} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

it("平时、快用完、用完都是名字、横条、百分比；状态另有字给读屏", async () => {
	for (const [used, text, said] of [
		[0.42, "5小时42%", /已用 42%/],
		[0.88, "5小时88%", /已用 88%，快用完/],
		[1, "5小时100%", /已用 100%，用完了/],
	] as const) {
		accounts(used);
		mount();
		const el = await screen.findByTestId("quota-readout");
		expect(el).toHaveTextContent(text);
		expect(screen.getByTestId("quota-bar")).toBeInTheDocument();
		expect(el).toHaveAccessibleName(said);
		document.body.innerHTML = "";
		client.clear();
	}
});

it("几个账号不知道在用哪个：不给百分比，点开看各自用了多少", async () => {
	accounts(0.4, 0.6);
	mount();
	const el = await screen.findByTestId("quota-readout");
	expect(el).toHaveTextContent("额度 2 个账号");
	expect(el).not.toHaveTextContent("%");
	expect(screen.queryByTestId("quota-bar")).toBeNull();
	fireEvent.click(el);
	expect(await screen.findByText("已用 40%")).toBeVisible();
	expect(screen.getByText("已用 60%")).toBeVisible();
	expect(screen.getByText("1@example.com")).toBeVisible();
});

it("换了模型跟着换；没有额度可对的模型不显示", async () => {
	accounts(0.4);
	mount();
	await screen.findByText("40%");
	model("codex-pool", "gpt-6.3-astra");
	await screen.findByText("53%");
	model("openrouter", "gpt-6.3-astra");
	await waitFor(() => expect(screen.queryByTestId("quota-readout")).toBeNull());
});

it("自动对不上的额度不显示，主人选过才显示", async () => {
	model("relay", "deepseek-flash");
	mount();
	await waitFor(() =>
		expect(client.getQueryData(["relay-quotas"])).toBeDefined(),
	);
	expect(screen.queryByTestId("quota-readout")).toBeNull();
	const relay = server.relayQuotas.providers.find(
		(p) => p.provider === "relay",
	);
	if (relay) relay.bindings = { ":Budget": ["brand:deepseek"] };
	await client.invalidateQueries({ queryKey: ["relay-quotas"] });
	expect(await screen.findByTestId("quota-readout")).toHaveTextContent(
		"30天20%",
	);
});

it("输入框收成一行：平时不出现，快用完才出现，点它展开", async () => {
	accounts(0.4);
	const open = vi.fn();
	mount(open);
	await waitFor(() =>
		expect(client.getQueryData(["relay-quotas"])).toBeDefined(),
	);
	expect(screen.queryByTestId("quota-line")).toBeNull();
	accounts(0.88);
	await client.invalidateQueries({ queryKey: ["relay-quotas"] });
	fireEvent.click(await screen.findByTestId("quota-line"));
	expect(open).toHaveBeenCalledOnce();
});

it("长名字按宽度截短，省略号紧跟着字", () => {
	expect(clip("5小时", 7)).toBe("5小时");
	expect(clip("Shared monthly budget", 7)).toBe("Shared mont…");
	expect(clip("每月共享额度总量", 4)).toBe("每月共…");
});

it("直接登录和反代是同一个账号：额度页只列一份，底部照写反代的", async () => {
	accounts(0.4);
	const real = globalThis.fetch;
	vi.stubGlobal("fetch", async (req: Request) => {
		if (new URL(req.url).pathname !== "/api/v1/provider-logins")
			return real(req);
		const list = await ((await real(req)) as Response).json();
		for (const p of list.providers)
			if (p.provider === "anthropic")
				p.accounts = [{ id: 1, type: "oauth", email: "0@example.com" }];
		return Response.json(list);
	});
	mount();
	expect(await screen.findByTestId("quota-readout")).toHaveTextContent(
		"5小时40%",
	);
});

it("直接登录读不到时，反代的额度照常显示", async () => {
	const real = globalThis.fetch;
	vi.stubGlobal("fetch", async (req: Request) =>
		new URL(req.url).pathname === "/api/v1/provider-logins"
			? Response.json({ code: "internal", message: "x" }, { status: 501 })
			: real(req),
	);
	accounts(0.4);
	mount();
	expect(await screen.findByTestId("quota-readout")).toHaveTextContent(
		"5小时40%",
	);
});
