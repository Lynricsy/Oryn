/**
 * 自动化页：卡片的分组、状态与动作，`?schedule=` / `?project=` / `?view=` 直达，系统后台作业（M55）与操作记录，
 * 以及项目设置里展开的「定时任务」的增删与启停。
 * 走 mock 后端（夹具同截图）。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, type NavigateFunction, useNavigate } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
	threads as fixtureThreads,
	M9_IDS,
	projects,
	systemJobs,
} from "../mock/fixtures";
import { MockServer } from "../mock/server";
import { indexStore } from "../state/stores";
import { toastsStore } from "../state/toasts";
import { answerConfirm } from "../test/confirm";
import { AutomationsPage } from "./AutomationsPage";
import { ProjectSchedules } from "./settings/ProjectSchedules";

let server: MockServer;
let requests: string[];

beforeEach(() => {
	server = new MockServer();
	requests = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const u = new URL(req.url);
			requests.push(`${req.method} ${u.pathname}${u.search}`);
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
	vi.restoreAllMocks();
	indexStore.getState().setAll([], 0);
});

let go: NavigateFunction;
function Nav() {
	go = useNavigate();
	return null;
}

function mount(node: React.ReactNode, path = "/automations") {
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>{node}</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 定时行与操作记录行的标识在标题上（`GroupRow` 不带属性），取整行 li。 */
const rowNames = (section: HTMLElement) =>
	Array.from(section.querySelectorAll("[data-schedule]")).map(
		(el) => el.getAttribute("data-schedule") as string,
	);

const rowOf = (section: HTMLElement, selector: string) =>
	section.querySelector(selector)?.closest("li") as HTMLElement;

const card = (id: string) =>
	document.querySelector(`article[data-schedule="${id}"]`) as HTMLElement;

describe("自动化：定时", () => {
	it("失败的单列在前，其余先是正在跑的，再按下次时间", async () => {
		mount(<AutomationsPage />);
		const urgent = await screen.findByTestId("automation-urgent");
		expect(new Set(rowNames(urgent))).toEqual(
			new Set([M9_IDS.failingSchedule, M9_IDS.webhookSchedule]),
		);
		expect(rowNames(screen.getByTestId("automation-fine"))).toEqual([
			M9_IDS.projectSchedule,
			M9_IDS.mainReminder,
			M9_IDS.threadSchedule,
			M9_IDS.spaceSchedule,
		]);
		expect(card(M9_IDS.projectSchedule)).toHaveTextContent("运行中 3 分");
		// 没名字的线程内定时用线程标题
		expect(card(M9_IDS.threadSchedule)).toHaveTextContent(
			"每天早上同步上游并跑测试",
		);
		expect(card(M9_IDS.threadSchedule)).toHaveTextContent("上次成功，6 分");
		expect(card(M9_IDS.mainReminder)).toHaveTextContent("还没跑过");
	});

	it("来源各写各的：项目、Space、Bot", async () => {
		mount(<AutomationsPage />);
		await screen.findByTestId("automation-fine");
		const from = (id: string) =>
			within(card(id)).getByTestId("schedule-source");
		await waitFor(() =>
			expect(from(M9_IDS.projectSchedule)).toHaveTextContent(
				projects[0]?.name as string,
			),
		);
		await waitFor(() =>
			expect(from(M9_IDS.spaceSchedule)).toHaveTextContent("发布 M9"),
		);
		// 主线上的提醒属于那个 Bot，不写主线对话的标题
		await waitFor(() =>
			expect(from(M9_IDS.mainReminder)).toHaveTextContent("全局助手"),
		);
	});

	it("连续失败被停掉的写明已停、开关关着；原因是一句人话，原文收在提示里", async () => {
		mount(<AutomationsPage />);
		await screen.findByTestId("automation-urgent");
		const stopped = card(M9_IDS.failingSchedule);
		expect(stopped).toHaveTextContent("失败 3 次，已停");
		expect(within(stopped).getByRole("switch")).not.toBeChecked();
		expect(stopped).toHaveTextContent("create thread");
		const hook = card(M9_IDS.webhookSchedule);
		expect(hook).toHaveTextContent("连续失败 2 次");
		expect(hook).toHaveTextContent("GitHub Agent 账号没连上");
		expect(hook).not.toHaveTextContent("github_agent_required");
	});

	it("「再跑一次」立即触发；「记录」打开它的对话框，不触发", async () => {
		mount(<AutomationsPage />);
		await screen.findByTestId("automation-urgent");
		const run = `POST /api/v1/schedules/${M9_IDS.failingSchedule}/run`;
		const stopped = () => within(card(M9_IDS.failingSchedule));
		fireEvent.click(stopped().getByRole("button", { name: "记录" }));
		const dialog = await screen.findByRole("dialog", { name: "编辑定时" });
		expect(await within(dialog).findByTestId("schedule-runs")).toBeVisible();
		expect(requests).not.toContain(run);
		fireEvent.click(within(dialog).getByRole("button", { name: "取消" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		fireEvent.click(stopped().getByRole("button", { name: "再跑一次" }));
		await waitFor(() => expect(requests).toContain(run));
		// Webhook 那次不能原样重来，按钮不叫「再跑一次」
		const hook = within(card(M9_IDS.webhookSchedule));
		expect(hook.queryByRole("button", { name: "再跑一次" })).toBeNull();
		expect(hook.getByRole("button", { name: "立即运行" })).toBeVisible();
	});

	it("在等回答的那次被后一次「跳过」盖住：仍列在「需要你」，能打开那条线程", async () => {
		const s = server.automation.schedules.find(
			(x) => x.id === M9_IDS.spaceSchedule,
		);
		const runs = server.automation.runs.get(M9_IDS.spaceSchedule);
		const [first] = runs ?? [];
		if (!s || !runs || !first) throw new Error("夹具缺 Space 定时的记录");
		first.status = "needs_input";
		const skipped = {
			...first,
			id: `${first.id}S`,
			status: "skipped" as const,
			error: "overlap",
			threadId: undefined,
			startedAt: first.startedAt + 1000,
		};
		runs.unshift(skipped);
		s.lastRun = skipped;
		s.openRuns = 1;
		mount(<AutomationsPage />);
		await waitFor(() =>
			expect(rowNames(screen.getByTestId("automation-urgent"))).toContain(s.id),
		);
		await waitFor(() => expect(card(s.id)).toHaveTextContent("等你处理"));
		expect(
			within(card(s.id)).getByRole("button", { name: "打开线程" }),
		).toBeVisible();
	});

	it("取回的 24 条全是「跳过」、翻不到没结束的那次：仍列在「需要你」，能打开线程", async () => {
		const s = server.automation.schedules.find(
			(x) => x.id === M9_IDS.threadSchedule,
		);
		const runs = server.automation.runs.get(M9_IDS.threadSchedule);
		const [first] = runs ?? [];
		if (!s || !runs || !first) throw new Error("夹具缺线程内定时的记录");
		first.status = "needs_input";
		for (let i = 1; i <= 24; i++)
			runs.unshift({
				...first,
				id: `${first.id}S${i}`,
				status: "skipped",
				error: "overlap",
				threadId: undefined,
				startedAt: first.startedAt + i * 60_000,
			});
		s.lastRun = runs[0];
		s.openRuns = 1;
		mount(<AutomationsPage />);
		await waitFor(() =>
			expect(rowNames(screen.getByTestId("automation-urgent"))).toContain(s.id),
		);
		await waitFor(() =>
			expect(card(s.id).querySelectorAll("[data-status=skipped]")).toHaveLength(
				24,
			),
		);
		expect(card(s.id)).toHaveTextContent("没跑完");
		expect(card(s.id)).not.toHaveTextContent("已跳过");
		expect(
			within(card(s.id)).getByRole("button", { name: "打开线程" }),
		).toBeVisible();
	});

	it("启停失败时弹出原因，开关还在原位", async () => {
		const handle = server.handleFetch.bind(server);
		vi.spyOn(server, "handleFetch").mockImplementation(async (req) =>
			req.url.endsWith("/pause")
				? Response.json(
						{ error: { code: "unavailable", message: "boom" } },
						{ status: 503 },
					)
				: handle(req),
		);
		mount(<AutomationsPage />);
		await screen.findByTestId("automation-fine");
		const toggle = () =>
			within(card(M9_IDS.projectSchedule)).getByRole("switch");
		fireEvent.click(toggle());
		await waitFor(() =>
			expect(toastsStore.getState().toasts.at(-1)).toMatchObject({
				tone: "err",
			}),
		);
		expect(toggle()).toBeChecked();
	});

	it("谁建的、助手自行设定（M55）写在菜单里，不占卡片", async () => {
		const own = server.automation.schedules.find(
			(s) => s.id === M9_IDS.mainReminder,
		);
		if (!own) throw new Error("夹具缺主线提醒");
		own.selfInitiated = true;
		mount(<AutomationsPage />);
		await screen.findByTestId("automation-fine");
		const openMenu = (id: string) =>
			fireEvent.click(
				within(card(id)).getByRole("button", { name: /的操作$/ }),
			);
		expect(card(M9_IDS.mainReminder)).not.toHaveTextContent("助手自行设定");
		openMenu(M9_IDS.mainReminder);
		expect(
			await screen.findByRole("menuitem", { name: "助手自行设定" }),
		).toBeDisabled();
		openMenu(M9_IDS.mainReminder);
		openMenu(M9_IDS.spaceSchedule);
		expect(
			await screen.findByRole("menuitem", { name: "由 agent 创建" }),
		).toBeDisabled();
	});

	it("一条都没有时给「新建」", async () => {
		server.automation.schedules.length = 0;
		mount(<AutomationsPage />);
		expect(await screen.findByText("还没有定时")).toBeVisible();
		expect(screen.queryByTestId("automation-next")).toBeNull();
		fireEvent.click(
			screen.getAllByRole("button", { name: "新建" }).at(-1) as HTMLElement,
		);
		expect(
			await screen.findByRole("dialog", { name: /新建定时/ }),
		).toBeVisible();
	});

	it("?schedule=<id> 直接打开该定时的对话框", async () => {
		mount(
			<AutomationsPage />,
			`/automations?schedule=${M9_IDS.projectSchedule}`,
		);
		const dialog = await screen.findByRole("dialog", { name: "编辑定时" });
		await waitFor(() =>
			expect(within(dialog).getByDisplayValue("nightly")).toBeVisible(),
		);
	});

	it("直达链接换成另一个定时：表单换成它自己的内容，保存不带上一个的改动", async () => {
		const puts: { path: string; body: unknown }[] = [];
		const handle = server.handleFetch.bind(server);
		vi.spyOn(server, "handleFetch").mockImplementation(async (req) => {
			if (req.method === "PUT")
				puts.push({
					path: new URL(req.url).pathname,
					body: await req.clone().json(),
				});
			return handle(req);
		});
		const at = (id: string) => `/automations?schedule=${id}`;
		mount(
			<>
				<Nav />
				<AutomationsPage />
			</>,
			at(M9_IDS.failingSchedule),
		);
		const nameField = async () => {
			const dialog = await screen.findByRole("dialog", { name: "编辑定时" });
			return Array.from(dialog.querySelectorAll("label"))
				.find((l) => l.firstElementChild?.textContent === "名称")
				?.querySelector("input") as HTMLInputElement;
		};
		const nameOf = (id: string) =>
			server.automation.schedules.find((s) => s.id === id)?.name;
		// 先看过一次，后面换过去时定义已在缓存里，不经过加载占位
		expect((await nameField()).value).toBe(nameOf(M9_IDS.failingSchedule));
		act(() => void go(at(M9_IDS.projectSchedule)));
		await waitFor(async () =>
			expect((await nameField()).value).toBe(nameOf(M9_IDS.projectSchedule)),
		);
		fireEvent.change(await nameField(), { target: { value: "只改原来那个" } });
		act(() => void go(at(M9_IDS.failingSchedule)));
		await waitFor(async () =>
			expect((await nameField()).value).toBe(nameOf(M9_IDS.failingSchedule)),
		);
		fireEvent.click(screen.getByRole("button", { name: "保存" }));
		await waitFor(() =>
			expect(puts).toMatchObject([
				{
					path: `/api/v1/schedules/${M9_IDS.failingSchedule}`,
					body: { name: nameOf(M9_IDS.failingSchedule) },
				},
			]),
		);
	});

	it("?project=<id> 只看该项目每次新建线程的定时，能一键看回全部", async () => {
		const core = projects[1];
		mount(<AutomationsPage />, `/automations?project=${core?.id}`);
		await screen.findByTestId("automation-urgent");
		expect(new Set(rowNames(document.body))).toEqual(
			new Set([M9_IDS.failingSchedule, M9_IDS.webhookSchedule]),
		);
		expect(await screen.findByText(`只看「${core?.name}」`)).toBeVisible();
		fireEvent.click(screen.getByRole("button", { name: "看全部项目" }));
		await waitFor(() => expect(rowNames(document.body)).toHaveLength(6));
	});

	it("多到要找时才有搜索，按名字、项目、提示词找", async () => {
		const base = server.automation.schedules.find(
			(s) => s.id === M9_IDS.projectSchedule,
		);
		if (!base) throw new Error("夹具缺项目定时");
		const { unmount } = mount(<AutomationsPage />);
		await screen.findByTestId("automation-fine");
		expect(screen.queryByRole("searchbox")).toBeNull();
		unmount();
		for (let i = 0; i < 4; i++)
			server.automation.schedules.push({
				...base,
				id: `sch_01JD0000000000000000000M0${i}`,
				name: `备份 ${i}`,
				prompt: i === 2 ? "把快照拷到 nas" : "备份",
			});
		mount(<AutomationsPage />);
		const box = await screen.findByRole("searchbox");
		fireEvent.change(box, { target: { value: "nas" } });
		expect(rowNames(document.body)).toEqual(["sch_01JD0000000000000000000M02"]);
		fireEvent.change(box, { target: { value: "没有这个" } });
		expect(screen.getByText("没找到「没有这个」")).toBeVisible();
	});
});

describe("自动化：操作记录", () => {
	it("每行 = 时间、发起方、动作、目标线程；自动回合带「自动」，失败写人话", async () => {
		// 服务端的索引含已归档线程
		indexStore.getState().setAll(fixtureThreads, 1);
		mount(<AutomationsPage />, "/automations?view=system");
		const list = screen.getByTestId("automation-actions");
		await waitFor(() =>
			expect(list.querySelectorAll("[data-action]")).toHaveLength(5),
		);
		const row = (id: string) => rowOf(list, `[data-action="${id}"]`);
		const auto = row("cac_01JD0000000000000000CAC004");
		expect(auto).toHaveTextContent("归档线程");
		expect(auto).toHaveTextContent("自动");
		expect(within(auto).getByRole("link", { name: /助手/ })).toHaveAttribute(
			"href",
			`/assistant/${M9_IDS.assistant}`,
		);
		const failed = row("cac_01JD0000000000000000CAC003");
		expect(failed).toHaveTextContent("没有权限");
		expect(failed).not.toHaveTextContent("forbidden");
		expect(auto).toHaveTextContent("nightly");
		expect(auto).toHaveTextContent("已交付");
		expect(list).toHaveTextContent("每日巡检 · 工作日 9:00");
		expect(list).not.toHaveTextContent("new_thread");
		expect(auto).not.toHaveTextContent("T-0193a1b2");
		expect(failed).not.toHaveTextContent("自动");
		const space = row("cac_01JD0000000000000000CAC001");
		await waitFor(() =>
			expect(
				within(space).getByRole("link", { name: "空间「发布 M9」" }),
			).toHaveAttribute("href", `/space/${M9_IDS.space}`),
		);
		expect(
			within(space).getByRole("link", { name: "侧栏按定时折叠运行线程" }),
		).toHaveAttribute("href", `/t/${M9_IDS.spaceNeedsYou}`);
		// 不满一页时没有「加载更多」
		expect(screen.queryByRole("button", { name: "加载更多" })).toBeNull();
	});

	it("固定格式的摘要换成人话，线程已不在时不给链接", async () => {
		const base = server.automation.actions[0];
		if (!base) throw new Error("夹具缺操作记录");
		// [动作, 服务端写的摘要, 标题, 说明]；格式见 internal/coord/tools.go 的 scheduleSummary 与 toolArchiveThread
		const cases = [
			["archive_thread", "outcome: archived", "归档线程", null],
			[
				"set_schedule",
				"pause · 巡检 · cron 0 9 * * 1-5 · thread",
				"暂停定时",
				"巡检 · 工作日 9:00",
			],
			[
				"set_schedule",
				"resume · 巡检 · cron 0 9 * * 1-5 · thread",
				"恢复定时",
				"巡检 · 工作日 9:00",
			],
			["set_schedule", "pause", "暂停定时", null],
			[
				"set_schedule",
				"untitled · every 6h0m0s · thread",
				"设置定时",
				"每 6 小时",
			],
			[
				"set_schedule",
				"催一下 · once 2026-12-28T12:00:00Z · thread",
				"设置定时",
				/^催一下 · .*12月28日.* 运行一次$/,
			],
			[
				"set_schedule",
				"分诊 · manual  · new_thread",
				"设置定时",
				"分诊 · 手动 / Webhook 触发",
			],
			[
				"delete_schedule",
				"delete · a · b · every 1h0m0s · thread",
				"删除定时",
				"a · b · 每 1 小时",
			],
			["delete_schedule", "delete", "删除定时", null],
			[
				"send_message",
				"delete · a · every 1h0m0s · thread",
				"发送消息",
				"delete · a · every 1h0m0s · thread",
			],
		] as const;
		server.automation.actions.splice(
			0,
			Number.POSITIVE_INFINITY,
			...cases.map(([action, summary], i) => ({
				...base,
				id: `cac_case${i}`,
				action,
				summary,
				targetThreadId: "T-gone",
			})),
		);
		mount(<AutomationsPage />, "/automations?view=system");
		const list = screen.getByTestId("automation-actions");
		await waitFor(() =>
			expect(list.querySelectorAll("[data-action]")).toHaveLength(cases.length),
		);
		cases.forEach(([, , label, want], i) => {
			const row = rowOf(list, `[data-action="cac_case${i}"]`);
			const text = row.querySelector("p")?.textContent ?? null;
			if (want instanceof RegExp) expect(text).toMatch(want);
			else expect(text).toBe(want);
			expect(within(row).getByText(label, { exact: true })).toBeVisible();
			expect(within(row).getByText("线程已不在")).toHaveAttribute(
				"title",
				"T-gone",
			);
			expect(row).not.toHaveTextContent("T-gone");
			expect(
				within(row).queryByRole("link", { name: "线程已不在" }),
			).toBeNull();
		});
	});

	it("「加载更多」每次再取 50 条", async () => {
		const base = server.automation.actions[0];
		if (!base) throw new Error("夹具缺操作记录");
		for (let i = 0; i < 60; i++)
			server.automation.actions.push({
				...base,
				id: `cac_01JD00000000000000MORE${String(i).padStart(2, "0")}`,
			});
		mount(<AutomationsPage />, "/automations?view=system");
		const more = await screen.findByRole("button", { name: "加载更多" });
		expect(
			screen
				.getByTestId("automation-actions")
				.querySelectorAll("[data-action]"),
		).toHaveLength(50);
		fireEvent.click(more);
		await waitFor(() =>
			expect(
				screen
					.getByTestId("automation-actions")
					.querySelectorAll("[data-action]"),
			).toHaveLength(65),
		);
		expect(requests).toContain("GET /api/v1/automation/actions?limit=100");
		expect(screen.queryByRole("button", { name: "加载更多" })).toBeNull();
	});

	it("「加载更多」封顶在接口上限 200 条：不发 limit>200，到 200 条后不再显示按钮", async () => {
		const base = server.automation.actions[0];
		if (!base) throw new Error("夹具缺操作记录");
		for (let i = 0; i < 250; i++)
			server.automation.actions.push({
				...base,
				id: `cac_01JD0000000000000MORE${String(i).padStart(3, "0")}`,
			});
		mount(<AutomationsPage />, "/automations?view=system");
		const log = screen.getByTestId("automation-actions");
		for (const n of [50, 100, 150]) {
			await waitFor(() =>
				expect(log.querySelectorAll("[data-action]")).toHaveLength(n),
			);
			const more = await screen.findByRole("button", { name: "加载更多" });
			await waitFor(() => expect(more).toBeEnabled());
			fireEvent.click(more);
		}
		await waitFor(() =>
			expect(log.querySelectorAll("[data-action]")).toHaveLength(200),
		);
		// 服务端（ListAutomationActions）对 limit>200 回 400；到上限后不再给翻页入口
		expect(screen.queryByRole("button", { name: "加载更多" })).toBeNull();
		const limits = requests
			.filter((r) => r.startsWith("GET /api/v1/automation/actions?"))
			.map((r) =>
				Number(new URL(r.slice(4), "http://x").searchParams.get("limit")),
			);
		expect(Math.max(...limits)).toBe(200);
	});
});

describe("自动化：系统后台作业（M55）", () => {
	it("每种作业一行：没启用的给「去启用」，失败显示状态与原因，巡视链到所属 Bot，研究链到主 Bot 的后台研究", async () => {
		mount(<AutomationsPage />, "/automations?view=system");
		const sec = screen.getByTestId("automation-jobs");
		await waitFor(() =>
			expect(sec.querySelectorAll("[data-job]")).toHaveLength(
				systemJobs.length,
			),
		);
		expect(requests).toContain("GET /api/v1/automation/jobs");
		const row = (id: string) => rowOf(sec, `[data-job="${id}"]`);

		const failed = row("research.mcp");
		expect(failed).toHaveTextContent("邮件日程检查与对话跟进");
		expect(failed).toHaveTextContent("失败");
		expect(failed.querySelector("[data-job-status]")).toHaveAttribute(
			"title",
			"gmail: 401 unauthorized",
		);
		expect(failed).not.toHaveTextContent("去启用");

		const off = row("research.mine");
		expect(within(off).getByRole("link", { name: "去启用" })).toHaveAttribute(
			"href",
			"/settings/bots/bot_primary#research",
		);
		expect(off).toHaveTextContent("还没跑过");

		// 间隔与定时行同一套短语（不是 2h 0m 这样的时长写法），整一天写「每天」
		expect(row("research.internal")).toHaveTextContent("每 2 小时");
		expect(row("memory.retain")).toHaveTextContent("每 5 分钟");
		expect(row("memory.curate")).toHaveTextContent("每天");

		const patrol = systemJobs.find((j) => j.kind === "patrol");
		if (!patrol) throw new Error("夹具缺巡视");
		// 接口不给巡视的结果：不能写成「正常」
		expect(within(row(patrol.id)).getByTestId("run-tag")).toHaveTextContent(
			"跑过了",
		);
		const patrolLink = within(row(patrol.id)).getByRole("link", {
			name: "巡视",
		});
		expect(patrolLink.getAttribute("href")).toMatch(/^\/settings\/bots\//);
		expect(
			within(row("research.web")).getByRole("link", { name: "公网话题跟进" }),
		).toHaveAttribute("href", "/settings/bots/bot_primary#research");
	});
});

describe("自动化：读取失败", () => {
	it("三项读取都回 503：不显示「还没有」，给重试；服务器恢复后点重试显示内容", async () => {
		const failing = [
			"/api/v1/schedules",
			"/api/v1/automation/jobs",
			"/api/v1/automation/actions",
		];
		let down = true;
		const handle = server.handleFetch.bind(server);
		vi.spyOn(server, "handleFetch").mockImplementation(async (req) =>
			down && failing.includes(new URL(req.url).pathname)
				? Response.json(
						{ error: { code: "unavailable", message: "boom" } },
						{ status: 503 },
					)
				: handle(req),
		);
		const retry = async (box: HTMLElement, row: string) => {
			fireEvent.click(within(box).getByRole("button", { name: "重试" }));
			await waitFor(() =>
				expect(box.querySelectorAll(row).length).toBeGreaterThan(0),
			);
			expect(within(box).queryByRole("button", { name: "重试" })).toBeNull();
		};
		mount(<AutomationsPage />);
		const page = screen.getByTestId("automations-scroll");
		await within(page).findByRole("button", { name: "重试" });
		expect(screen.queryByText(/还没有/)).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: /^系统/ }));
		const sections = [
			["automation-jobs", "[data-job]"],
			["automation-actions", "[data-action]"],
		] as const;
		for (const [id] of sections)
			await within(screen.getByTestId(id)).findByRole("button", {
				name: "重试",
			});
		expect(screen.queryByText(/还没有/)).toBeNull();

		down = false;
		for (const [id, row] of sections) await retry(screen.getByTestId(id), row);
		fireEvent.click(screen.getByRole("button", { name: /^全部/ }));
		await waitFor(() =>
			expect(
				rowNames(page).length > 0 ||
					within(page).queryByRole("button", { name: "重试" }),
			).toBeTruthy(),
		);
		if (rowNames(page).length === 0) await retry(page, "[data-schedule]");
	});
});

describe("项目设置里的定时任务", () => {
	const oryn = projects[0];

	it("列出该项目的「每次新建线程」定时；启停走 pause / resume", async () => {
		if (!oryn) throw new Error("夹具缺项目");
		mount(<ProjectSchedules project={oryn} />);
		const box = screen.getByTestId(`project-schedules-${oryn.id}`);
		await waitFor(() =>
			expect(rowNames(box)).toEqual([
				M9_IDS.projectSchedule,
				M9_IDS.spaceSchedule,
			]),
		);
		const nightly = rowOf(box, `[data-schedule="${M9_IDS.projectSchedule}"]`);
		expect(nightly).toHaveTextContent("每 6 小时");
		fireEvent.click(within(nightly).getByRole("switch"));
		await waitFor(() =>
			expect(within(nightly).getByRole("switch")).not.toBeChecked(),
		);
		expect(requests).toContain(
			`POST /api/v1/schedules/${M9_IDS.projectSchedule}/pause`,
		);
	});

	it("新建（项目锁定为本项目）后出现在列表里；删除后消失", async () => {
		if (!oryn) throw new Error("夹具缺项目");
		mount(<ProjectSchedules project={oryn} />);
		const box = screen.getByTestId(`project-schedules-${oryn.id}`);
		await waitFor(() => expect(rowNames(box)).toHaveLength(2));
		fireEvent.click(within(box).getByRole("button", { name: "新建定时任务" }));
		const dialog = await screen.findByRole("dialog", { name: "新建定时任务" });
		// 项目锁定为本项目：下拉禁用并显示该项目
		const projectSelect = within(dialog).getByRole("combobox", {
			name: /项目/,
		});
		expect(projectSelect).toBeDisabled();
		await waitFor(() => expect(projectSelect).toHaveTextContent(oryn.name));
		const control = (label: string) =>
			Array.from(dialog.querySelectorAll("label"))
				.find((l) => l.firstElementChild?.textContent === label)
				?.querySelector("input,textarea") as HTMLElement;
		fireEvent.change(control("名称"), { target: { value: "lint" } });
		fireEvent.change(control("提示词"), { target: { value: "跑 lint" } });
		fireEvent.click(within(dialog).getByRole("button", { name: "保存" }));
		await waitFor(() => expect(rowNames(box)).toHaveLength(3));
		const created = server.automation.schedules.find((s) => s.name === "lint");
		expect(created).toMatchObject({ mode: "new_thread", projectId: oryn.id });

		const row = rowOf(box, `[data-schedule="${created?.id}"]`);
		fireEvent.click(
			within(row).getByRole("button", { name: "「lint」的操作" }),
		);
		fireEvent.click(await screen.findByRole("menuitem", { name: "删除" }));
		expect((await answerConfirm(true)).title).toBe("删除定时「lint」？");
		await waitFor(() => expect(rowNames(box)).toHaveLength(2));
	});
});
