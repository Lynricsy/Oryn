import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { UsageStats } from "../api/stats-queries";
import { statCost, statCount } from "../components/stats/format";
import { statsWindow } from "../components/stats/statsParams";
import {
	MAIN_THREAD,
	makeOrb,
	projects,
	spaces,
	threads,
} from "../mock/fixtures";
import { handleStatsFetch, resetStatsMock } from "../mock/stats";
import {
	type AppNotification,
	notificationsStore,
} from "../state/notifications";
import { toastsStore } from "../state/toasts";
import { StatsPage } from "./StatsPage";

const ORBS = [makeOrb("orb-aaa", [MAIN_THREAD]), makeOrb("orb-bbb", [])];
const deps = {
	threads: () => threads,
	projects: () => projects,
	spaces: () => spaces,
	orbs: () => ORBS,
};

let urls: URL[];
let posts: { path: string; body: unknown }[];
/** 每个测试可以替换某个路径的应答（返回 undefined = 走 mock）。 */
let override: (url: URL) => Response | Promise<Response> | undefined;

beforeEach(() => {
	urls = [];
	posts = [];
	override = () => undefined;
	resetStatsMock();
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			const url = new URL(req.url);
			const p = url.pathname.replace(/^\/api\/v1\//, "");
			if (req.method === "POST") {
				const body = await req.text();
				posts.push({
					path: url.pathname,
					body: body ? JSON.parse(body) : undefined,
				});
				return new Response(null, { status: 204 });
			}
			if (p === "notifications")
				return Response.json({ notifications: [], unread: 0 });
			urls.push(url);
			const o = override(url);
			if (o) return o;
			if (p === "projects") return Response.json({ projects });
			if (p === "antigravity")
				return Response.json({
					enabled: false,
					binary: {},
					account: { state: "signed_out" },
				});
			if (p === "spaces") return Response.json({ spaces });
			if (p === "relay-quotas") return Response.json({ providers: [] });
			if (/^orbs\/[^/]+\/metrics$/.test(p))
				return Response.json({ orbId: "x", step: 15, samples: [] });
			if (/^orbs\/[^/]+\/setup-runs$/.test(p))
				return Response.json({ runs: [] });
			return (
				(await handleStatsFetch(req, p, req.method, url, deps)) ??
				Response.json({ code: "not_found", message: p }, { status: 404 })
			);
		}),
	);
	notificationsStore.setState({ items: [], unread: 0, toasts: [] });
});

afterEach(() => {
	vi.unstubAllGlobals();
});

function Where() {
	const l = useLocation();
	return <span data-testid="where">{`${l.pathname}${l.search}`}</span>;
}

function mount(path: string) {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
		<MemoryRouter initialEntries={[path]}>
			<QueryClientProvider client={client}>
				<Routes>
					<Route
						path="/stats/:tab"
						element={
							<>
								<StatsPage />
								<Where />
							</>
						}
					/>
					<Route path="*" element={<Where />} />
				</Routes>
			</QueryClientProvider>
		</MemoryRouter>,
	);
	return client;
}

/** 某个接口发出的查询参数（去掉了值为空的）。 */
function queries(path: string): Record<string, string>[] {
	return urls
		.filter((u) => u.pathname === `/api/v1/${path}`)
		.map((u) => Object.fromEntries(u.searchParams));
}

const w30 = () => statsWindow({ range: "30d" }, Date.now());

describe("StatsPage 读取失败", () => {
	const fail = () =>
		Response.json({ code: "internal", message: "x" }, { status: 500 });

	it("用量没读到：只报一条，不说「没有用量」；重试把每一块都读回来", async () => {
		override = (url) =>
			url.pathname.startsWith("/api/v1/stats/usage") ? fail() : undefined;
		mount("/stats/usage");
		await waitFor(() => {
			expect(screen.getAllByRole("alert")).toHaveLength(1);
			expect(screen.queryByTestId("stats-changes")).toBeNull();
		});
		expect(screen.queryByText("这段时间没有用量")).toBeNull();
		expect(screen.queryByTestId("kpi-cost")).toBeNull();
		override = () => undefined;
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		expect(await screen.findByTestId("kpi-cost")).toBeInTheDocument();
		expect(await screen.findByTestId("table-thread")).toBeInTheDocument();
		expect(await screen.findByTestId("stats-chart")).toBeInTheDocument();
		expect(screen.queryByRole("alert")).toBeNull();
	});

	it("只有一块没读到：别的照常，那一块自己说", async () => {
		override = (url) =>
			url.searchParams.get("groupBy") === "thread" ? fail() : undefined;
		mount("/stats/usage");
		expect(await screen.findByRole("alert")).toBeInTheDocument();
		expect(await screen.findByTestId("stats-chart")).toBeInTheDocument();
		expect(screen.getByTestId("kpi-cost")).toBeInTheDocument();
		expect(screen.queryByTestId("table-thread")).toBeNull();
	});

	it("「全部」范围的起点没读到：不拿 30 天的数当全部", async () => {
		override = (url) =>
			url.pathname === "/api/v1/stats/meta" ? fail() : undefined;
		mount("/stats/output?range=all");
		expect(await screen.findByRole("alert")).toBeInTheDocument();
		// 顶上的入口卡自己总是取近 30 天；正文的分组一个都不能取
		expect(
			queries("stats/output").filter((q) => q.groupBy === "project"),
		).toHaveLength(0);
		expect(screen.queryByTestId("kpi-shipped")).toBeNull();
		override = () => undefined;
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		expect(await screen.findByTestId("kpi-shipped")).toBeInTheDocument();
	});
});

describe("StatsPage 用量", () => {
	/** 直接问 mock 要一份，拿来和页面上的数对 */
	const ask = async (q: Record<string, string | number>) => {
		const w = w30();
		const url = new URL("http://x/api/v1/stats/usage");
		for (const [k, v] of Object.entries({
			from: w.from,
			to: w.to,
			tz: w.tz,
			...q,
		}))
			url.searchParams.set(k, String(v));
		const res = await handleStatsFetch(
			new Request("http://x"),
			"stats/usage",
			"GET",
			url,
			deps,
		);
		return (await res?.json()) as UsageStats;
	};

	it("四个数、主图、明细、线程说的是同一笔账", async () => {
		mount("/stats/usage");
		const cost = await screen.findByTestId("kpi-cost");
		const { total } = await ask({ groupBy: "total" });
		const sum = statCost(total.costUsd);
		expect(cost).toHaveTextContent(sum);
		expect(screen.getByTestId("kpi-requests")).toHaveTextContent(
			statCount(total.requests),
		);
		const chart = await screen.findByTestId("stats-chart");
		expect(chart).toHaveAccessibleName(new RegExp(`合计 \\${sum}`));
		expect(chart.querySelectorAll("g[data-bucket]")).toHaveLength(30);
		expect(screen.getByTestId("stats-breakdown")).toHaveTextContent(sum);
		// 展开后各行相加等于合计
		fireEvent.click(
			within(screen.getByTestId("stats-breakdown")).getByRole("button", {
				name: /^展开全部/,
			}),
		);
		const { groups } = await ask({ groupBy: "model" });
		expect(document.querySelectorAll("[data-group]")).toHaveLength(
			groups.length,
		);
		// 「为什么变多」从前一段走到同一个合计
		const steps = await waitFor(() => {
			const li = within(screen.getByTestId("stats-changes")).getAllByRole(
				"listitem",
			);
			expect(li.length).toBeGreaterThan(2);
			return li;
		});
		expect(steps.at(-1)).toHaveTextContent(sum);
	});

	it("同一份数据只取一次：最早的记录时刻回来前不先发一轮", async () => {
		mount("/stats/usage");
		await screen.findByTestId("table-thread");
		await screen.findByTestId("stats-changes");
		const sent = urls
			.filter((u) => u.pathname.startsWith("/api/v1/stats/usage"))
			.map((u) => u.search);
		expect(new Set(sent).size).toBe(sent.length);
		expect(
			queries("stats/usage").filter((q) => q.groupBy === "thread"),
		).toHaveLength(1);
	});

	/** 合计写死成这两个花费：前后两段都有 token，刚过零点跑也有得比 */
	const totals =
		(cost: number, before: number) =>
		(url: URL): Response | undefined => {
			if (
				!url.pathname.endsWith("/stats/usage") ||
				url.searchParams.get("groupBy") !== "total"
			)
				return undefined;
			const stat = (costUsd: number) => ({
				key: "total",
				requests: 3,
				requestErrors: 0,
				inputTokens: 900,
				outputTokens: 100,
				cacheReadTokens: 0,
				cacheWriteTokens: 0,
				costUsd,
				unpricedTokens: 1000,
				toolCalls: 0,
				toolErrors: 0,
				turns: 1,
			});
			const n = (k: string) => Number(url.searchParams.get(k));
			return Response.json({
				groupBy: "total",
				from: n("from"),
				to: n("to"),
				tz: "UTC",
				total: stat(cost),
				groups: [stat(cost)],
				series: [],
				previous: {
					from: n("compareFrom"),
					to: n("compareTo"),
					total: stat(before),
					groups: [stat(before)],
				},
			});
		};

	it("今天只和昨天同一时刻比", async () => {
		override = totals(1, 2);
		mount("/stats/usage?range=today");
		await screen.findByTestId("kpi-cost");
		const q = queries("stats/usage").find(
			(x) => x.groupBy === "total" && x.compareTo,
		) as Record<string, string>;
		const w = statsWindow({ range: "today" }, Date.now());
		expect(Number(q.compareFrom)).toBe(w.from - 86_400_000);
		expect(Number(q.compareTo)).toBeLessThanOrEqual(Date.now() - 86_400_000);
		expect(Number(q.compareTo)).toBeGreaterThan(Date.now() - 86_520_000);
		expect(screen.getByTestId("kpi-tokens")).toHaveTextContent(
			"比昨天同一时刻",
		);
	});

	it("更早的记录不全时不比：不给百分比，也没有「为什么变多」", async () => {
		mount("/stats/usage?range=90d");
		const cost = await screen.findByTestId("kpi-cost");
		expect(cost).toHaveTextContent("更早的记录不全");
		await screen.findByTestId("table-thread");
		expect(screen.queryByTestId("stats-changes")).toBeNull();
		expect(queries("stats/usage/changes")).toHaveLength(0);
		expect(queries("stats/usage").some((q) => q.compareFrom)).toBe(false);
	});

	it("没有标价的模型写明，不写成 $0；同名的模型写明是哪家", async () => {
		mount("/stats/usage");
		const cost = await screen.findByTestId("kpi-cost");
		await waitFor(() => expect(cost).toHaveTextContent(/token 没有标价/));
		const box = await screen.findByTestId("stats-breakdown");
		fireEvent.click(within(box).getByRole("button", { name: /^展开全部/ }));
		const row = (key: string) =>
			box.querySelector(`[data-group="${key}"]`) as HTMLElement;
		expect(row("local/gpt-oss-120b")).toHaveTextContent("没有标价");
		// 算不出花费的行占比写「–」，不写 0%
		expect(row("xai/grok-imagine-image")).toHaveTextContent(/花费未知.*–$/);
		expect(row("local/gpt-oss-120b")).not.toHaveTextContent("%");
		expect(row("openrouter/anthropic/claude-opus-5")).toHaveTextContent(
			"claude-opus-5OpenRouter",
		);
		expect(
			row("anthropic/claude-opus-5").querySelector("[data-brand=anthropic]"),
		).not.toBeNull();
	});

	it("出图都失败但可能收费：花费写未知，保留失败次数", async () => {
		const model = "openai/gpt-image-1";
		mount(`/stats/usage?model=${encodeURIComponent(model)}`);
		const cost = await screen.findByTestId("kpi-cost");
		expect(cost).toHaveTextContent("未知");
		expect(cost).not.toHaveTextContent("$");
		const stats = await ask({ groupBy: "model", model });
		expect(stats.total.requestErrors).toBe(2);
		expect(stats.unpricedRequests).toBe(1);
	});

	it("只用了没有标价的模型：花费写「没有标价」，整页改按 token 看", async () => {
		mount("/stats/usage?model=local%2Fgpt-oss-120b");
		const cost = await screen.findByTestId("kpi-cost");
		expect(cost).toHaveTextContent("没有标价");
		expect(cost).not.toHaveTextContent("$");
		const { total } = await ask({
			groupBy: "total",
			model: "local/gpt-oss-120b",
		});
		const sum = statCount(
			total.inputTokens +
				total.outputTokens +
				total.cacheReadTokens +
				total.cacheWriteTokens,
		);
		expect(await screen.findByTestId("stats-chart")).toHaveAccessibleName(
			new RegExp(`合计 ${sum}`),
		);
	});

	it("线程先列 6 条，展开后全列；点一条就只看它，合计与列表里的一致，后续请求都带它", async () => {
		mount("/stats/usage");
		const table = await screen.findByTestId("table-thread");
		const rows = () => table.querySelectorAll("[data-thread]");
		expect(rows()).toHaveLength(6);
		const first = rows()[0] as HTMLElement;
		const id = first.dataset.thread as string;
		const { total } = await ask({ groupBy: "total", thread: id });
		expect(first).toHaveTextContent(statCost(total.costUsd));
		fireEvent.click(
			within(table).getByRole("button", { name: /^展开全部 \d+ 个$/ }),
		);
		expect(rows().length).toBeGreaterThan(6);
		fireEvent.click(first);
		expect(screen.getByTestId("where")).toHaveTextContent(`thread=${id}`);
		await waitFor(() =>
			expect(screen.getByTestId("kpi-cost")).toHaveTextContent(
				statCost(total.costUsd),
			),
		);
		expect(screen.queryByTestId("table-thread")).toBeNull();
		expect(screen.getByRole("link", { name: "打开线程" })).toHaveAttribute(
			"href",
			`/t/${id}`,
		);
	});

	it("换分组、新数据还没到时：旧数据仍按原来的分组称呼，不拿模型冒充项目", async () => {
		mount("/stats/usage?by=provider");
		const box = await screen.findByTestId("stats-breakdown");
		await within(box).findByText("Anthropic");
		override = (url) =>
			url.searchParams.get("groupBy") === "project"
				? new Promise<Response>(() => {})
				: undefined;
		fireEvent.click(within(box).getByRole("button", { name: "项目" }));
		const now = await screen.findByTestId("stats-breakdown");
		expect(within(now).getByText("Anthropic")).toBeInTheDocument();
		expect(within(now).queryByText("anthropic")).toBeNull();
		expect(now.className).toContain("opacity-60");
	});

	it("「为什么变多」换分组、新数据还没到时：旧的几条不能点，免得拿线程当模型去筛", async () => {
		mount("/stats/usage");
		const box = await screen.findByTestId("stats-changes");
		await waitFor(() =>
			expect(box.querySelector("[data-change]")).not.toBeNull(),
		);
		override = (url) =>
			url.pathname.endsWith("/usage/changes")
				? new Promise<Response>(() => {})
				: undefined;
		fireEvent.click(within(box).getByRole("button", { name: "模型" }));
		const row = box.querySelector("[data-change]");
		expect(row).toBeDisabled();
	});

	it("今天只用没有标价的模型、昨天花过钱：不写成花费降了 100%", async () => {
		override = totals(0, 50);
		mount("/stats/usage?range=today");
		const kpi = await screen.findByTestId("kpi-cost");
		expect(kpi).toHaveTextContent("没有标价");
		expect(kpi).not.toHaveTextContent("%");
	});

	it("点明细里的一个项目：只看它并换成按模型分；胶囊能清掉", async () => {
		mount("/stats/usage?by=project");
		const box = await screen.findByTestId("stats-breakdown");
		const pid = projects[0]?.id as string;
		fireEvent.click(box.querySelector(`[data-group="${pid}"]`) as HTMLElement);
		expect(screen.getByTestId("where")).toHaveTextContent(
			`/stats/usage?project=${pid}`,
		);
		await waitFor(() =>
			expect(
				queries("stats/usage").some(
					(q) => q.project === pid && q.groupBy === "model",
				),
			).toBe(true),
		);
		fireEvent.click(
			screen.getByRole("button", { name: `清除筛选「${projects[0]?.name}」` }),
		);
		expect(screen.getByTestId("where")).toHaveTextContent(/^\/stats\/usage$/);
	});

	it("导出菜单：当前视图 CSV / JSON 与用量明细 CSV 都是带 download 的同源链接", async () => {
		mount("/stats/usage?range=7d&by=project");
		fireEvent.click(await screen.findByTestId("stats-export"));
		const w = statsWindow({ range: "7d" }, Date.now());
		const href = (k: string) =>
			new URL(
				document.querySelector(`[data-export=${k}]`)?.getAttribute("href") ??
					"",
				"http://x",
			);
		for (const k of ["view-csv", "view-json", "records-csv"])
			expect(document.querySelector(`[data-export=${k}]`)).toHaveAttribute(
				"download",
			);
		const csv = href("view-csv");
		expect(csv.pathname).toBe("/api/v1/stats/usage");
		expect(Object.fromEntries(csv.searchParams)).toEqual({
			from: String(w.from),
			to: String(w.to),
			tz: w.tz,
			groupBy: "project",
			series: "day",
			format: "csv",
		});
		expect(href("view-json").searchParams.get("download")).toBe("true");
		expect(href("view-json").searchParams.get("format")).toBeNull();
		const rec = href("records-csv");
		expect(rec.pathname).toBe("/api/v1/stats/usage/records");
		expect(Object.fromEntries(rec.searchParams)).toEqual({
			from: String(w.from),
			to: String(w.to),
		});
	});

	it("回填未完成时页头下方提示 n / m", async () => {
		override = (u) =>
			u.pathname === "/api/v1/stats/meta"
				? Response.json({
						now: Date.now(),
						factsVersion: 1,
						backfill: { done: 3, total: 10 },
						retention: { samplesMs: 0, eventsMs: 0, usageMs: 0 },
					})
				: undefined;
		mount("/stats/usage");
		expect(
			await screen.findByText(/历史数据回填中 3 \/ 10/),
		).toBeInTheDocument();
	});

	it("没有用量：数字写 0，只说一句，不摆空图", async () => {
		override = (u) => {
			if (u.pathname !== "/api/v1/stats/usage") return undefined;
			const zero = {
				key: "total",
				requests: 0,
				requestErrors: 0,
				inputTokens: 0,
				outputTokens: 0,
				cacheReadTokens: 0,
				cacheWriteTokens: 0,
				costUsd: 0,
				toolCalls: 0,
				toolErrors: 0,
				turns: 0,
			};
			return Response.json({
				groupBy: u.searchParams.get("groupBy"),
				from: 0,
				to: 1,
				tz: "UTC",
				total: zero,
				groups: [],
				series: [],
			});
		};
		mount("/stats/usage");
		expect(await screen.findByTestId("kpi-cost")).toHaveTextContent("$0");
		expect(await screen.findByTestId("stats-empty")).toHaveTextContent(
			"这段时间没有用量",
		);
		expect(screen.queryByTestId("stats-chart")).toBeNull();
	});

	it("进入额度标签：store 里每条未读预算通知各按 id 标一次已读（已读的与线程通知不动）", async () => {
		const n = (p: Partial<AppNotification>): AppNotification => ({
			id: "x",
			kind: "budget",
			title: "Daily budget warning",
			body: "",
			url: "/stats/quota",
			createdAt: 1,
			deliveries: [],
			...p,
		});
		notificationsStore.setState({
			items: [
				n({ id: "ntf_b1" }),
				n({ id: "ntf_b2", title: "Monthly budget exceeded" }),
				n({ id: "ntf_b0", readAt: 5 }),
				n({
					id: "ntf_t",
					kind: "done",
					threadId: MAIN_THREAD,
					url: `/t/${MAIN_THREAD}`,
				}),
			],
			unread: 3,
		});
		mount("/stats/quota");
		await waitFor(() =>
			expect(posts.map((p) => p.body)).toEqual([
				{ id: "ntf_b1" },
				{ id: "ntf_b2" },
			]),
		);
		expect(posts.every((p) => p.path === "/api/v1/notifications/read")).toBe(
			true,
		);
	});
});

describe("StatsPage 额度", () => {
	const DAY = 86_400_000;
	const logins = (accounts: unknown[]) => (url: URL) =>
		url.pathname === "/api/v1/provider-logins"
			? Response.json({
					providers: [
						{ provider: "anthropic", shadowed: false, models: [], accounts },
					],
				})
			: undefined;

	it("撑不到重置的写什么时候用完，撑得到的写什么时候重置；切到剩余时数字反过来", async () => {
		const now = Date.now();
		const limit = (label: string, usedFraction: number) => ({
			label,
			window: "7d",
			windowMs: 7 * DAY,
			usedFraction,
			resetsAt: now + 4 * DAY,
		});
		override = logins([
			{
				id: 1,
				type: "oauth",
				quota: {
					plan: "Max",
					fetchedAt: now,
					limits: [
						limit("Claude 7 Day", 0.3),
						limit("Claude 7 Day (Opus)", 0.9),
					],
				},
			},
		]);
		mount("/stats/quota");
		const card = await screen.findByTestId("quota-account");
		const row = (kind: string) =>
			card.querySelector(`[data-outlook="${kind}"]`) as HTMLElement;
		await waitFor(() => expect(row("early")).not.toBeNull());
		expect(row("early")).toHaveTextContent(/90%.*后用完/);
		expect(row("ok")).toHaveTextContent(/30%.*后重置/);
		fireEvent.click(screen.getByRole("button", { name: "剩余" }));
		expect(row("early")).toHaveTextContent("10%");
		expect(row("ok")).toHaveTextContent("70%");
	});

	it("Antigravity 登录了但还没读数：列出来并去读一次，不说没有账号", async () => {
		override = (url) =>
			logins([])(url) ??
			(url.pathname === "/api/v1/antigravity"
				? Response.json({
						enabled: true,
						binary: {},
						account: { state: "ok", email: "a@example.com" },
					})
				: undefined);
		mount("/stats/quota");
		const card = await screen.findByTestId("quota-account");
		expect(card).toHaveTextContent("Antigravity");
		await waitFor(() =>
			expect(posts.map((p) => p.path)).toContain(
				"/api/v1/antigravity/quota/refresh",
			),
		);
	});

	/** 一个反代；`lost` 是密钥变成了全权，控制面只留下名字 */
	const relay = (lost: boolean) => (url: URL) =>
		logins([])(url) ??
		(url.pathname === "/api/v1/relay-quotas"
			? Response.json({
					providers: [
						{
							provider: "relay",
							host: "relay.example.com",
							origin: "https://relay.example.com",
							mode: "sub2api",
							url: "https://relay.example.com",
							hasToken: !lost,
							checking: false,
							bindings: {},
							reading: {
								source: "sub2api",
								issues: [],
								...(lost && { error: { code: "full_access" } }),
								accounts: [
									{
										key: "claude:max-main",
										name: "max-main",
										vendor: "claude",
										...(lost && { noReading: true }),
										windows: lost
											? []
											: [
													{
														windowMs: 7 * DAY,
														usedFraction: 0.97,
														resetsAt: Date.now() + DAY,
													},
												],
									},
								],
							},
						},
					],
				})
			: undefined);

	it("反代的密钥不能用了：留一张写原因的卡；入口卡不把它算成一个还有余量的账号", async () => {
		override = relay(true);
		mount("/stats/quota");
		const card = await screen.findByTestId("quota-account");
		expect(card).toHaveTextContent("Claude Code");
		expect(card).toHaveTextContent("读不到");
		expect(card).toHaveTextContent("密钥权限太大");
		expect(card.textContent).not.toMatch(/\d%|没读到额度/);
		expect(within(card).getByRole("link", { name: "看设置" })).toHaveAttribute(
			"href",
			"/settings/provider-logins?provider=custom&quota=relay",
		);
		const tile = document.querySelector('a[href^="/stats/quota"]');
		expect(tile).toHaveTextContent("额度–读不到");
	});

	it("反代的密钥从能用变成不能用：只换成原因，不多出通知、未读和提示", async () => {
		const ask: AppNotification = {
			id: "ntf_ask",
			kind: "input",
			title: "等你回答",
			body: "",
			url: "/t/T-1",
			createdAt: 1,
			deliveries: [],
		};
		notificationsStore.setState({ items: [ask], unread: 1, toasts: [ask] });
		const said = () => {
			const { items, unread, toasts } = notificationsStore.getState();
			return { items, unread, toasts, tips: toastsStore.getState().toasts };
		};
		override = relay(false);
		const client = mount("/stats/quota");
		expect(await screen.findByTestId("quota-account")).toHaveTextContent("97%");
		const before = said();
		posts = [];
		override = relay(true);
		await client.refetchQueries({ queryKey: ["relay-quotas"] });
		await waitFor(() =>
			expect(screen.getByTestId("quota-account")).toHaveTextContent(
				"密钥权限太大",
			),
		);
		expect(said()).toEqual(before);
		expect(posts).toEqual([]);
	});

	it("登录失效的写明要重新登录，给出入口", async () => {
		override = logins([
			{
				id: 1,
				type: "oauth",
				disabled: true,
			},
		]);
		mount("/stats/quota");
		const card = await screen.findByTestId("quota-account");
		expect(within(card).getByRole("link")).toHaveAttribute(
			"href",
			"/settings/provider-logins",
		);
	});

	it("接口读不到：报错可重试，不当成没有登录", async () => {
		override = (url) =>
			url.pathname === "/api/v1/provider-logins"
				? Response.json({ code: "internal", message: "x" }, { status: 500 })
				: undefined;
		mount("/stats/quota");
		await screen.findByRole("alert");
		expect(screen.queryByTestId("quota-empty")).toBeNull();
	});
});

describe("StatsPage Orb 与产出", () => {
	it("Orb 标签：按粒度 / 类型 / 单台三次请求；不标预算通知；点一行打开抽屉，Esc 关闭", async () => {
		notificationsStore.setState({
			items: [
				{
					id: "ntf_b1",
					kind: "budget",
					title: "Daily budget warning",
					body: "",
					url: "/stats/quota",
					createdAt: 1,
					deliveries: [],
				},
			],
			unread: 1,
		});
		mount("/stats/orbs");
		const w = w30();
		const row = await screen.findByRole("button", {
			name: new RegExp(threads.find((t) => t.id === MAIN_THREAD)?.title ?? ""),
		});
		const got = queries("stats/orbs");
		const base = { from: String(w.from), to: String(w.to), tz: w.tz };
		for (const g of ["day", "type", "orb"])
			expect(got).toContainEqual({ ...base, groupBy: g });
		expect(row).toHaveAttribute("data-orb-row", "orb-aaa");
		expect(screen.getByTestId("kpi-running")).toBeInTheDocument();
		fireEvent.click(row);
		const drawer = await screen.findByTestId("orb-drawer");
		expect(
			await within(drawer).findByTestId("timeline-strip"),
		).toBeInTheDocument();
		expect(within(drawer).getAllByTestId("line-chart")).toHaveLength(2);
		expect(queries("orbs/orb-aaa/timeline")).toHaveLength(1);
		fireEvent.keyDown(window, { key: "Escape" });
		expect(screen.queryByTestId("orb-drawer")).toBeNull();
		expect(posts).toEqual([]);
	});

	it("Orb 列表：预热池 orb 带「预热」徽标（池状态取自 GET orbs）", async () => {
		override = (url) =>
			url.pathname === "/api/v1/orbs"
				? Response.json({
						orbs: [ORBS[0], { ...ORBS[1], pool: "idle" }],
					})
				: undefined;
		mount("/stats/orbs");
		await screen.findByRole("button", {
			name: new RegExp(threads.find((t) => t.id === MAIN_THREAD)?.title ?? ""),
		});
		const pooled = document.querySelector('[data-orb-row="orb-bbb"]');
		const plain = document.querySelector('[data-orb-row="orb-aaa"]');
		expect(pooled).not.toBeNull();
		await waitFor(() => expect(pooled).toHaveTextContent("预热"));
		expect(plain).not.toHaveTextContent("预热");
	});

	it("产出：数字、明细、图例是同一笔账；点一个项目只看它，明细换成按空间；最近交付通到线程", async () => {
		mount("/stats/output");
		const box = await screen.findByTestId("output-breakdown");
		const legend = await screen.findByTestId("stats-legend");
		const shipped = /已交付.*?(\d+)/.exec(legend.textContent ?? "")?.[1];
		expect(Number(shipped)).toBeGreaterThan(0);
		expect(screen.getByTestId("kpi-shipped")).toHaveTextContent(
			new RegExp(`已交付.*${shipped}`),
		);
		const recent = await screen.findByTestId("output-recent");
		expect(within(recent).getAllByRole("link")[0]).toHaveAttribute(
			"href",
			expect.stringMatching(/^\/t\/T-/),
		);
		const project = projects[0];
		const row = box.querySelector(`[data-group="${project?.id}"]`);
		fireEvent.click(row as HTMLElement);
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent(
				`project=${project?.id}`,
			),
		);
		await waitFor(() =>
			expect(
				queries("stats/output").some(
					(q) => q.groupBy === "space" && q.project === project?.id,
				),
			).toBe(true),
		);
	});

	it("产出：比的前一段同样长，今天只比到同一时刻", async ({
		onTestFinished,
	}) => {
		// 避开零点的空窗口；对照日必须有交付，否则页面不会显示变化率。
		const today = new Date(Date.now());
		const now = vi
			.spyOn(Date, "now")
			.mockReturnValue(today.setHours(14, 37, 0, 0));
		onTestFinished(() => now.mockRestore());
		const yesterday = new Date(today);
		yesterday.setDate(today.getDate() - 1);
		const from = new Date(yesterday).setHours(0, 0, 0, 0);
		override = (url) => {
			if (
				!url.pathname.endsWith("/stats/output") ||
				Number(url.searchParams.get("from")) !== from
			)
				return undefined;
			return Response.json({
				groupBy: "day",
				from,
				to: Number(url.searchParams.get("to")),
				tz: url.searchParams.get("tz"),
				total: {
					key: "total",
					threadsCreated: 3,
					threadsShipped: 2,
					threadsArchived: 0,
					shippedCostUsd: 1,
					commits: 2,
					turns: 4,
				},
				groups: [],
				recent: [],
			});
		};
		mount("/stats/output?range=today");
		await waitFor(() =>
			expect(screen.getByTestId("kpi-shipped")).toHaveTextContent(
				"比昨天同一时刻",
			),
		);
		expect(queries("stats/output")).toContainEqual(
			expect.objectContaining({
				groupBy: "day",
				from: String(from),
				to: String(yesterday.getTime()),
			}),
		);
	});

	it("产出：什么都没有时只说一句，不摆空图", async () => {
		override = (url) => {
			if (!url.pathname.endsWith("/stats/output")) return undefined;
			const zero = {
				key: "total",
				threadsCreated: 0,
				threadsShipped: 0,
				threadsArchived: 0,
				shippedCostUsd: 0,
				commits: 0,
				turns: 0,
			};
			return Response.json({
				groupBy: url.searchParams.get("groupBy"),
				from: 0,
				to: 1,
				tz: "UTC",
				total: zero,
				groups: [],
				recent: [],
			});
		};
		mount("/stats/output");
		expect(await screen.findByTestId("stats-empty")).toHaveTextContent(
			"这段时间没有交付或归档",
		);
		expect(screen.queryByTestId("output-breakdown")).toBeNull();
		expect(screen.getByTestId("kpi-costPerShipped")).toHaveTextContent("–");
	});

	it("未知标签回到用量", async () => {
		mount("/stats/bogus");
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent("/stats/usage"),
		);
	});
});
