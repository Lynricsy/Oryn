import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { MockServer } from "../../mock/server";
import type { SessionState } from "../../omp/types";
import {
	getThreadStore,
	resetThreadStores,
	type ThreadMessage,
} from "../../state/stores";
import { clip } from "../stats/quota/ReadoutFace";
import { QuotaReadout } from "./QuotaReadout";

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

function model(provider: string, id: string, thread = TID) {
	getThreadStore(thread)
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

/** 令牌或密钥不能用了：控制面只留下名字 */
function lose(
	code: "unauthorized" | "full_access" | "missing_permission",
	source: "contract" | "sub2api" = "sub2api",
) {
	const q = server.relayQuotas.providers.find(
		(p) => p.provider === "anthropic",
	);
	if (!q) throw new Error("mock 里没有 anthropic");
	q.reading = {
		source,
		issues: [],
		error: { code },
		accounts: [
			{
				key: "claude:0",
				name: "0@example.com",
				vendor: "claude",
				noReading: true,
				windows: [],
			},
		],
	};
}

let seq = 0;
/** 来了一条新回复；`credentialId` 是它用的登录账号 */
function reply(provider: string, credentialId?: number, thread = TID) {
	const entryId = `e${++seq}`;
	const message = {
		role: "assistant",
		content: [{ type: "text", text: "好" }],
		provider,
		credentialId,
	};
	act(() =>
		getThreadStore(thread)
			.getState()
			.apply([
				{
					type: "entries",
					msg: {
						entries: [
							{
								seq,
								file: "s.jsonl",
								entryId,
								type: "message",
								payload: { message },
							},
						],
						leafEntryId: entryId,
					},
				} as unknown as ThreadMessage,
			]),
	);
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

it("点开后快用完的账号在前；只看管得到当前模型的额度；读不到的按上次的数，没有数的失效账号在最后", async () => {
	accounts(0.1, 0.3, 0.2, 0, 0.5);
	const list = server.relayQuotas.providers.find(
		(p) => p.provider === "anthropic",
	)?.reading.accounts;
	const [opus, , soon, dead, old] = list ?? [];
	if (!opus || !soon || !dead || !old) throw new Error("少了账号");
	// 用 Sonnet 时，Opus 用完不算急
	opus.windows.push({ windowMs: 168 * HOUR, usedFraction: 1, model: "Opus" });
	// 只用了 35%，但一小时就用掉这么多：撑不到重置
	soon.windows = [
		{
			windowMs: 5 * HOUR,
			usedFraction: 0.35,
			resetsAt: Date.now() + 4 * HOUR,
		},
	];
	dead.windows = [];
	dead.error = "login_expired";
	old.error = "unavailable";
	mount();
	fireEvent.click(await screen.findByTestId("quota-readout"));
	await screen.findByText("2@example.com");
	expect(
		screen.getAllByText(/^\d@example\.com$/).map((e) => e.textContent?.[0]),
	).toEqual(["2", "4", "1", "0", "3"]);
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

it("直接登录两个账号：换号后写新用的那个，回复没带编号就只写个数；两条对话各看各的", async () => {
	const other = "T-quota-other";
	const codex = server.providerLogins.providers.find(
		(p) => p.provider === "openai-codex",
	);
	const login = (id: number, usedFraction: number) => ({
		id,
		type: "oauth" as const,
		email: `${id}@example.com`,
		quota: {
			fetchedAt: Date.now(),
			limits: [
				{
					label: "5 hours",
					windowMs: 5 * HOUR,
					usedFraction,
					resetsAt: Date.now() + HOUR,
				},
			],
		},
	});
	codex?.accounts.push(login(1, 0.6), login(2, 0.4));
	for (const id of [TID, other]) model("openai-codex", "gpt-6.3-astra", id);
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<div data-testid="one">
					<QuotaReadout threadId={TID} />
				</div>
				<div data-testid="two">
					<QuotaReadout threadId={other} />
				</div>
			</MemoryRouter>
		</QueryClientProvider>,
	);
	const says = async (one: string, two: string) => {
		await waitFor(() => {
			expect(screen.getByTestId("one")).toHaveTextContent(one);
			expect(screen.getByTestId("two")).toHaveTextContent(two);
		});
	};
	const many = "额度 2 个账号";
	await says(many, many);
	reply("openai-codex", 1);
	await says("5小时60%", many);

	// 1 号用完：下一条会换，不能再写它
	codex?.accounts.splice(0, 1, login(1, 1));
	await act(() => client.invalidateQueries());
	await says(many, many);
	// 网关换到 2 号
	reply("openai-codex", 2);
	await says("5小时40%", many);
	// 别的对话的回复不影响这一条
	reply("openai-codex", 1, other);
	await says("5小时40%", many);
	reply("openai-codex");
	await says(many, many);
	reply("openai-codex", 2, other);
	await says(many, "5小时40%");
	// 知道在用 2 号：它排第一，用完的 1 号在后
	fireEvent.click(
		within(screen.getByTestId("two")).getByTestId("quota-readout"),
	);
	expect(
		(await screen.findAllByText(/^\d@example\.com$/)).map(
			(e) => e.textContent?.[0],
		),
	).toEqual(["2", "1"]);
});

it("额度写在模型的回复里：来了新回复马上跟着变，不等下一次轮询", async () => {
	accounts(0.4);
	const q = server.relayQuotas.providers.find(
		(p) => p.provider === "anthropic",
	);
	if (q) q.reading.source = "headers";
	mount();
	await screen.findByText("40%");
	accounts(0.9);
	reply("anthropic");
	await screen.findByText("90%");
});

it("读不到新数时写明并给出上次的数；登录失效时给重新登录", async () => {
	const claude = server.providerLogins.providers.find(
		(p) => p.provider === "anthropic",
	);
	server.relayQuotas.providers.splice(0, 1);
	const now = Date.now();
	const account = {
		id: 1,
		type: "oauth",
		quota: {
			fetchedAt: now - 3 * HOUR,
			stale: true,
			limits: [
				{
					label: "Claude 5 Hour",
					windowMs: 5 * HOUR,
					usedFraction: 0.4,
					resetsAt: now + HOUR,
				},
			],
		},
	};
	if (claude) Object.assign(claude, { shadowed: false, accounts: [account] });
	mount();
	const el = await screen.findByTestId("quota-readout");
	expect(el).toHaveTextContent("额度 读不到");
	expect(el).toHaveAccessibleName(/3\s*小时前/);
	fireEvent.click(el);
	expect(await screen.findByText("已用 40%")).toBeVisible();

	claude?.accounts.splice(0, 1, { id: 1, type: "oauth", disabled: true });
	await act(() => client.invalidateQueries());
	await waitFor(() => expect(el).toHaveTextContent("额度 登录失效"));
	expect(screen.getByRole("link", { name: "重新登录" })).toHaveAttribute(
		"href",
		"/settings/provider-logins",
	);
});

it("以前读到过、现在密钥不能用了：写「读不到」，点开写原因和「看设置」，没有任何数字", async () => {
	for (const [code, source, why] of [
		["unauthorized", "contract", "令牌不对"],
		["unauthorized", "sub2api", "密钥不对"],
		["full_access", "sub2api", "密钥权限太大"],
		["missing_permission", "sub2api", "权限不够"],
	] as const) {
		lose(code, source);
		mount();
		const el = await screen.findByTestId("quota-readout");
		expect(el).toHaveTextContent("额度 读不到");
		expect(el).toHaveAccessibleName(`读不到额度，${why}，看全部`);
		expect(screen.queryByTestId("quota-bar")).toBeNull();
		fireEvent.click(el);
		const reason = await screen.findByText(why);
		const card = reason.closest("section") as HTMLElement;
		expect(card).toHaveTextContent("Claude Code");
		expect(card.textContent).not.toMatch(/\d+%|–|没用|重置/);
		expect(screen.getByRole("link", { name: "看设置" })).toHaveAttribute(
			"href",
			"/settings/provider-logins?provider=custom&quota=anthropic",
		);
		cleanup();
		client.clear();
	}
});

it("密钥不能用时：管不到当前模型的、收成一行的、从来没读到过的都不出现", async () => {
	lose("unauthorized");
	model("anthropic", "gpt-6.3-astra");
	mount();
	await waitFor(() =>
		expect(client.getQueryData(["relay-quotas"])).toBeDefined(),
	);
	expect(screen.queryByTestId("quota-readout")).toBeNull();
	cleanup();
	model("anthropic", "claude-sonnet-5");
	mount(() => undefined);
	expect(screen.queryByTestId("quota-line")).toBeNull();
	cleanup();
	mount();
	await screen.findByTestId("quota-readout");
	accounts();
	await client.invalidateQueries({ queryKey: ["relay-quotas"] });
	await waitFor(() => expect(screen.queryByTestId("quota-readout")).toBeNull());
});
