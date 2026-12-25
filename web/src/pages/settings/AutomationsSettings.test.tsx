/**
 * 设置 → 自动化（M9）的两张卡片与 `?schedule=` / `?project=` 直达，系统后台作业组（M55），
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
} from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { indexStore } from "../../state/stores";
import { answerConfirm } from "../../test/confirm";
import AutomationsSettings from "./AutomationsSettings";
import { ProjectSchedules } from "./ProjectSchedules";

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

function mount(node: React.ReactNode, path = "/settings/automations") {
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

describe("设置 → 自动化：定时任务", () => {
	it("分「项目定时」「线程内定时」两段；agent 建的带徽标，线程内定时用线程标题", async () => {
		mount(<AutomationsSettings />);
		const projectSec = screen.getByTestId("automation-project-schedules");
		await waitFor(() =>
			expect(rowNames(projectSec)).toEqual([
				M9_IDS.projectSchedule,
				M9_IDS.spaceSchedule,
				M9_IDS.failingSchedule,
				M9_IDS.webhookSchedule,
			]),
		);
		const threadSec = screen.getByTestId("automation-thread-schedules");
		// 主线上的提醒（M19）同样是线程内定时
		expect(rowNames(threadSec)).toEqual([
			M9_IDS.threadSchedule,
			M9_IDS.mainReminder,
		]);
		expect(threadSec).toHaveTextContent("每天早上同步上游并跑测试");
		const patrol = rowOf(
			projectSec,
			`[data-schedule="${M9_IDS.spaceSchedule}"]`,
		);
		expect(patrol).toHaveTextContent("由 agent 创建");
		expect(patrol).toHaveTextContent("工作日 9:00");
		const failing = rowOf(
			projectSec,
			`[data-schedule="${M9_IDS.failingSchedule}"]`,
		);
		expect(failing).toHaveTextContent("失败");
		expect(within(failing).getByRole("switch")).not.toBeChecked();
	});

	it("助手自行设定的提醒（M55）只在操作菜单里说明，行上不加徽标", async () => {
		const own = server.automation.schedules.find(
			(s) => s.id === M9_IDS.mainReminder,
		);
		if (!own) throw new Error("夹具缺主线提醒");
		own.selfInitiated = true;
		mount(<AutomationsSettings />);
		const threadSec = await screen.findByTestId("automation-thread-schedules");
		const row = await waitFor(() =>
			rowOf(threadSec, `[data-schedule="${M9_IDS.mainReminder}"]`),
		);
		expect(row).not.toHaveTextContent("助手自行设定");
		fireEvent.click(
			within(row).getAllByRole("button", { name: /的操作$/ })[0] as HTMLElement,
		);
		expect(
			await screen.findByRole("menuitem", { name: "助手自行设定" }),
		).toBeDisabled();
	});

	it("?schedule=<id> 直接打开该定时的对话框", async () => {
		mount(
			<AutomationsSettings />,
			`/settings/automations?schedule=${M9_IDS.projectSchedule}`,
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
		const at = (id: string) => `/settings/automations?schedule=${id}`;
		mount(
			<>
				<Nav />
				<AutomationsSettings />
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

	it("?project=<id> 只列该项目的项目定时，不显示线程内定时", async () => {
		const core = projects[1];
		mount(<AutomationsSettings />, `/settings/automations?project=${core?.id}`);
		const projectSec = screen.getByTestId("automation-project-schedules");
		await waitFor(() =>
			expect(rowNames(projectSec)).toEqual([
				M9_IDS.failingSchedule,
				M9_IDS.webhookSchedule,
			]),
		);
		// M31：只由手动或 Webhook 触发的定时不显示「已暂停」，带 Webhook 标记
		const triage = rowOf(
			projectSec,
			`[data-schedule="${M9_IDS.webhookSchedule}"]`,
		);
		expect(triage).toHaveTextContent("手动 / Webhook 触发");
		expect(
			within(triage).getByTestId("schedule-webhook-summary"),
		).toHaveTextContent("Webhook");
		expect(triage).not.toHaveTextContent("已暂停");
		expect(screen.queryByTestId("automation-thread-schedules")).toBeNull();
		expect(await screen.findByText(`只看项目「${core?.name}」`)).toBeVisible();
	});
});

describe("设置 → 自动化：操作记录", () => {
	it("每行 = 时间、发起方、动作、目标线程；自动回合带「自动」，失败带错误码", async () => {
		mount(<AutomationsSettings />);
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
		expect(failed).toHaveTextContent("forbidden");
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

	it("「加载更多」每次再取 50 条", async () => {
		const base = server.automation.actions[0];
		if (!base) throw new Error("夹具缺操作记录");
		for (let i = 0; i < 60; i++)
			server.automation.actions.push({
				...base,
				id: `cac_01JD00000000000000MORE${String(i).padStart(2, "0")}`,
			});
		mount(<AutomationsSettings />);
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
		mount(<AutomationsSettings />);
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

describe("设置 → 自动化：系统后台作业（M55）", () => {
	it("每种作业一行：未启用带徽标，失败显示状态与原因，巡视链到所属 Bot，研究链到主 Bot 的后台研究", async () => {
		mount(<AutomationsSettings />);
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
		expect(failed).not.toHaveTextContent("未启用");

		const off = row("research.mine");
		expect(off).toHaveTextContent("未启用");
		expect(off).toHaveTextContent("从未运行");

		// 间隔与定时行同一套短语（不是 2h 0m 这样的时长写法），整一天写「每天」
		expect(row("research.internal")).toHaveTextContent("每 2 小时");
		expect(row("memory.retain")).toHaveTextContent("每 5 分钟");
		expect(row("memory.curate")).toHaveTextContent("每天");

		const patrol = systemJobs.find((j) => j.kind === "patrol");
		if (!patrol) throw new Error("夹具缺巡视");
		const patrolLink = within(row(patrol.id)).getByRole("link", {
			name: "巡视",
		});
		expect(patrolLink.getAttribute("href")).toMatch(/^\/settings\/bots\//);
		expect(
			within(row("research.web")).getByRole("link", { name: "公网话题跟进" }),
		).toHaveAttribute("href", "/settings/bots/bot_primary#research");
	});
});

describe("设置 → 自动化：读取失败", () => {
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
		mount(<AutomationsSettings />);
		const sections = [
			["automation-project-schedules", "[data-schedule]"],
			["automation-jobs", "[data-job]"],
			["automation-actions", "[data-action]"],
		] as const;
		for (const [id] of sections)
			expect(
				await within(screen.getByTestId(id)).findByRole("button", {
					name: "重试",
				}),
			).toBeVisible();
		expect(screen.queryByText(/还没有/)).toBeNull();
		// 线程内定时来自同一次读取，没读到就不出现
		expect(screen.queryByTestId("automation-thread-schedules")).toBeNull();

		down = false;
		for (const [id, row] of sections) {
			const section = screen.getByTestId(id);
			fireEvent.click(within(section).getByRole("button", { name: "重试" }));
			await waitFor(() =>
				expect(section.querySelectorAll(row).length).toBeGreaterThan(0),
			);
			expect(
				within(section).queryByRole("button", { name: "重试" }),
			).toBeNull();
		}
		expect(screen.getByTestId("automation-thread-schedules")).toBeVisible();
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
