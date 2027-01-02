/**
 * 项目主页（M24）：页头动作（复制 clone 命令、新建线程）、线程的分块与收起、右边小卡的口径与去向、服务卡、
 * 归档项目与不存在的项目。fetch 桩与路由见 projects-test-kit。
 */
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import i18n from "../../i18n";
import { indexStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import {
	CORE,
	kit,
	LEGACY,
	mount,
	ORYN,
	orb,
	resetKit,
	SETUP,
	usageStat,
	where,
} from "./projects-test-kit";

function th(id: string, p: Partial<Thread> = {}): Thread {
	return {
		id,
		title: id,
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 1,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 1,
		updatedAt: 1,
		projectId: ORYN.id,
		...p,
	};
}

const pull = (
	number: number,
	over: Partial<NonNullable<Thread["pulls"]>[number]> = {},
) => ({
	repo: "x/oryn",
	number,
	title: `PR ${number}`,
	state: "open" as const,
	draft: false,
	url: `https://github.com/x/oryn/pull/${number}`,
	listening: true,
	...over,
});

beforeEach(resetKit);

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	indexStore.getState().setAll([], 0);
	uiStore.setState({ homeSeed: null });
	Reflect.deleteProperty(navigator, "clipboard");
});

describe("项目主页：页头与开头", () => {
	it("仓库行与描述；Clone 复制 git clone 命令", async () => {
		const writeText = vi.fn(async () => {});
		Object.defineProperty(navigator, "clipboard", {
			configurable: true,
			value: { writeText },
		});
		kit.projects = [
			{ ...ORYN, description: "一行说明", baseBranch: "main" },
			CORE,
		];
		mount(`/projects/${ORYN.id}`);
		const repo = await screen.findByTestId("project-repo");
		expect(repo).toHaveTextContent("github.com/x/oryn");
		expect(within(repo).getByRole("link", { name: "main" })).toHaveAttribute(
			"href",
			`/projects/${ORYN.id}/files`,
		);
		expect(screen.getByText("一行说明")).toBeInTheDocument();
		fireEvent.click(
			screen.getByRole("button", { name: "复制 git clone 命令" }),
		);
		await waitFor(() =>
			expect(writeText).toHaveBeenCalledWith(
				"git clone https://github.com/x/oryn",
			),
		);
	});

	it("没有仓库：没有 Clone 按钮，仓库行写「无仓库」", async () => {
		mount(`/projects/${CORE.id}`);
		expect(await screen.findByTestId("project-repo")).toHaveTextContent(
			i18n.t("projects.noRepo"),
		);
		expect(screen.queryByTestId("project-code")).toBeNull();
		expect(
			screen.queryByRole("button", { name: "复制 git clone 命令" }),
		).toBeNull();
		expect(
			screen.getByRole("button", { name: "复制项目链接" }),
		).toBeInTheDocument();
	});

	it.each([
		["notes", "oryn clone notes"],
		["my notes", "oryn clone 'my notes'"],
	])(
		"托管项目 %s：仓库行写「Oryn 托管」与基线，Clone 复制 %s",
		async (name, cmd) => {
			const writeText = vi.fn(async () => {});
			Object.defineProperty(navigator, "clipboard", {
				configurable: true,
				value: { writeText },
			});
			kit.projects = [
				{
					...CORE,
					name,
					hosted: true,
					cloneUrl: `https://oryn.test/git/${CORE.id}.git`,
					baseBranch: "main",
				},
			];
			mount(`/projects/${CORE.id}`);
			const repo = await screen.findByTestId("project-repo");
			expect(repo).toHaveTextContent("Oryn 托管");
			expect(repo).toHaveTextContent("main");
			expect(
				screen.queryByRole("button", { name: "复制 git clone 命令" }),
			).toBeNull();
			fireEvent.click(
				screen.getByRole("button", { name: "复制 oryn clone 命令" }),
			);
			await waitFor(() => expect(writeText).toHaveBeenCalledWith(cmd));
		},
	);

	it("「新建线程」把项目交给首屏并跳到 /", async () => {
		mount(`/projects/${ORYN.id}`);
		await screen.findByTestId("project-home");
		// 最近线程卡空着时也有一个「新建线程」，页头的在前
		fireEvent.click(
			screen.getAllByRole("button", { name: "新建线程" })[0] as HTMLElement,
		);
		expect(uiStore.getState().homeSeed).toEqual({
			text: "",
			projectId: ORYN.id,
		});
		expect(where()).toHaveTextContent(/^\/$/);
	});

	it("齿轮进项目设置（宽屏落到概览）", async () => {
		mount(`/projects/${ORYN.id}`);
		await screen.findByTestId("project-home");
		fireEvent.click(screen.getByRole("button", { name: "项目设置" }));
		await waitFor(() =>
			expect(where()).toHaveTextContent(
				`/projects/${ORYN.id}/settings/overview`,
			),
		);
	});

	it("已归档的项目：有归档提示，没有「新建线程」", async () => {
		kit.archived = [LEGACY];
		mount(`/projects/${LEGACY.id}`);
		expect(await screen.findByTestId("project-archived")).toBeInTheDocument();
		expect(screen.getByTestId("project-home")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "新建线程" })).toBeNull();
	});

	it("不存在的 id：提示并给回项目列表的链接", async () => {
		mount("/projects/prj_gone");
		const box = await screen.findByTestId("project-not-found");
		expect(box).toHaveTextContent(i18n.t("projectsPage.notFound"));
		expect(within(box).getByRole("link")).toHaveAttribute("href", "/projects");
	});
});

describe("项目主页：项目待办", () => {
	const todo = (id: string, text: string) => ({
		id,
		text,
		origin: "owner" as const,
		revision: 0,
		createdAt: 1,
		updatedAt: 1,
	});

	it("卡片列出未完成的待办，标题行显示未完成数", async () => {
		kit.todos[ORYN.id] = [
			todo("ptd_1", "补测试"),
			todo("ptd_2", "写发布说明"),
			{ ...todo("ptd_3", "已做完"), doneAt: 2 },
		];
		mount(`/projects/${ORYN.id}`);
		const card = await screen.findByTestId("project-todos");
		await waitFor(() =>
			expect(within(card).getAllByTestId("project-todo-row")).toHaveLength(2),
		);
		expect(card).toHaveTextContent("补测试");
		expect(card).toHaveTextContent("写发布说明");
		expect(card.querySelector("header")).toHaveTextContent("项目待办2");
		expect(
			within(card).getByRole("button", { name: "添加待办…" }),
		).toBeInTheDocument();
	});

	it("已归档项目的卡片没有添加行", async () => {
		kit.archived = [LEGACY];
		kit.todos[LEGACY.id] = [todo("ptd_1", "旧事")];
		mount(`/projects/${LEGACY.id}`);
		const card = await screen.findByTestId("project-todos");
		await waitFor(() => expect(card).toHaveTextContent("旧事"));
		expect(
			within(card).queryByRole("button", { name: "添加待办…" }),
		).toBeNull();
	});
});

const focusRows = () =>
	screen
		.queryAllByTestId("project-focus-row")
		.map((r) => [r.dataset.thread, r.dataset.kind]);

describe("项目主页：右边的小卡", () => {
	it("开着的 PR：同一个只算一次，没过 CI 的在前；别的项目、归档的不算", async () => {
		indexStore.getState().setAll(
			[
				th("P", { pulls: [pull(7, { checks: "success" })], lastPromptAt: 5 }),
				th("Q", {
					pulls: [
						pull(7, { checks: "success" }),
						pull(8, { state: "merged" }),
						pull(9, { checks: "failure" }),
					],
					lastPromptAt: 9,
				}),
				th("X", { archivedAt: 3, pulls: [pull(10)] }),
				th("O", { projectId: CORE.id, pulls: [pull(11)] }),
			],
			1,
		);
		mount(`/projects/${ORYN.id}`);
		const card = await screen.findByTestId("project-pulls");
		expect(card.querySelector("h3")).toHaveTextContent("2 个 PR 开着");
		const rows = within(card).getAllByRole("link");
		expect(rows.map((r) => r.textContent)).toEqual([
			"PR 9oryn #9CI 失败",
			"PR 7oryn #7CI 通过",
		]);
		for (const r of rows) expect(r).toHaveAttribute("href", "/t/Q");
	});

	it("近 7 天用量：成本与回合，链到按项目筛选的统计页", async () => {
		kit.usage = {
			...kit.usage,
			groupBy: "day",
			total: { ...usageStat("total", 12), costUsd: 1.5 },
		};
		mount(`/projects/${ORYN.id}`);
		const card = await screen.findByTestId("project-spend");
		expect(card).toHaveTextContent("近 7 天12 个回合$1.50");
		expect(card).toHaveAttribute(
			"href",
			`/stats/usage?range=7d&project=${ORYN.id}`,
		);
		const req = kit.reads.find((r) => r.startsWith("/api/v1/stats/usage"));
		expect(req).toContain("groupBy=day");
		expect(req).toContain(`project=${ORYN.id}`);
	});

	it("没花过钱：花费卡照样在，右栏不会先占位又撤掉", async () => {
		kit.usage = { ...kit.usage, groupBy: "day", total: usageStat("total", 0) };
		mount(`/projects/${ORYN.id}`);
		await screen.findByTestId("project-home");
		const side = document.querySelector(".ph-side") as HTMLElement;
		expect(side.childElementCount).toBe(1);
		expect(await screen.findByTestId("project-spend")).toHaveTextContent(
			"0 个回合",
		);
		expect(side.childElementCount).toBe(1);
	});

	it("最近一次环境配置失败：排在线程前面，链到所在线程", async () => {
		kit.orbs = [
			orb({
				id: "orb-1",
				threadIds: ["T-7"],
				lastSetup: { ...SETUP, ok: false },
			}),
		];
		mount(`/projects/${ORYN.id}`);
		const alert = await screen.findByTestId("project-setup-failed");
		expect(alert).toHaveTextContent("上次环境配置失败");
		expect(alert).toHaveAttribute("href", "/t/T-7");
		// 手机上按文档顺序排：在线程卡前面
		expect(
			alert.compareDocumentPosition(screen.getByTestId("project-recent")) &
				Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
	});
});

describe("项目主页：线程与服务", () => {
	it("等你、出错、在跑在上面并数清几个；别的项目、归档与协调线程不算", async () => {
		const now = Date.now();
		indexStore.getState().setAll(
			[
				th("A", { state: "awaiting_input", stateChangedAt: now }),
				th("E", {
					state: "error",
					lastMessageAt: now,
					error: { kind: "agent_failed", reason: "磁盘满了" },
				}),
				th("W", { state: "working", activity: "读 main.go" }),
				th("P", { state: "provisioning" }),
				th("X", { state: "awaiting_input", archivedAt: 3 }),
				th("S", { state: "working", kind: "space" }),
				th("O", { state: "awaiting_input", projectId: CORE.id }),
			],
			1,
		);
		mount(`/projects/${ORYN.id}`);
		const card = await screen.findByTestId("project-recent");
		expect(card.querySelector("h3")).toHaveTextContent(
			"1 个等你，1 个出错，2 个在跑",
		);
		expect(focusRows().slice(0, 2)).toEqual([
			["A", "wait"],
			["E", "err"],
		]);
		const [a, e] = screen.getAllByTestId("project-focus-row");
		expect(a).toHaveTextContent("等你");
		expect(e).toHaveTextContent("磁盘满了");
		expect(e).toHaveTextContent("出错");
		expect(card).toHaveTextContent("读 main.go");
	});

	it("「最近」按最后活动新的在前，不放归档的，最多 8 行；「全部」去线程子页", async () => {
		indexStore.getState().setAll(
			Array.from({ length: 9 }, (_, i) =>
				// 提示的先后与活动的先后相反：排的是活动
				th(`L${i}`, { lastMessageAt: 100 + i, lastPromptAt: 50 - i }),
			),
			1,
		);
		kit.threads = [th("Z", { archivedAt: 50, lastMessageAt: 900 })];
		mount(`/projects/${ORYN.id}`);
		const card = await screen.findByTestId("project-recent");
		await waitFor(() =>
			expect(
				within(card)
					.getAllByTestId("project-thread-row")
					.map((r) => r.dataset.thread),
			).toEqual(["L8", "L7", "L6", "L5", "L4", "L3", "L2", "L1"]),
		);
		expect(within(card).getByRole("link", { name: "全部" })).toHaveAttribute(
			"href",
			`/projects/${ORYN.id}/threads`,
		);
	});

	it("在跑的太多先收起，点一下在原处全列出来；等你的一件不收", async () => {
		const now = Date.now();
		indexStore
			.getState()
			.setAll(
				[
					...Array.from({ length: 9 }, (_, i) =>
						th(`A${i}`, { state: "awaiting_input", stateChangedAt: now - i }),
					),
					...Array.from({ length: 10 }, (_, i) =>
						th(`W${i}`, { state: "working" }),
					),
				],
				1,
			);
		mount(`/projects/${ORYN.id}`);
		const more = await screen.findByRole("button", { name: "还有 6 个在跑" });
		expect(focusRows().filter(([, k]) => k === "wait")).toHaveLength(9);
		fireEvent.click(more);
		expect(focusRows()).toHaveLength(19);
		expect(screen.queryByRole("button", { name: /还有/ })).toBeNull();
	});

	it("只剩归档的线程：不说「还没有线程」", async () => {
		indexStore.getState().setAll([], 1);
		kit.threads = [th("Z", { archivedAt: 50 })];
		mount(`/projects/${ORYN.id}`);
		const card = await screen.findByTestId("project-recent");
		await waitFor(() => expect(card).toHaveTextContent("线程都归档了"));
		expect(card).not.toHaveTextContent(i18n.t("projectHome.noThreads"));
	});

	it("没有线程：说明与新建线程；没有服务时没有服务卡", async () => {
		mount(`/projects/${ORYN.id}`);
		const card = await screen.findByTestId("project-recent");
		await waitFor(() =>
			expect(card).toHaveTextContent(i18n.t("projectHome.noThreads")),
		);
		expect(
			within(card).getByRole("button", { name: "新建线程" }),
		).toBeInTheDocument();
		expect(screen.queryByTestId("project-services")).toBeNull();
	});

	it("服务一行带状态与所属线程；别的项目的 orb 不算", async () => {
		indexStore
			.getState()
			.setAll([th("T-2", { title: "跑通 demo", kind: "work" })], 1);
		kit.orbs = [
			orb({
				id: "orb-1",
				threadIds: ["T-1", "T-2"],
				services: [
					{
						name: "demo",
						source: "dynamic",
						command: "python3 -m http.server",
						status: "running",
						restarts: 0,
						links: [],
						threadId: "T-2",
					},
				],
			}),
			orb({
				id: "orb-x",
				projectId: CORE.id,
				threadIds: ["T-x"],
				services: [
					{
						name: "other",
						source: "file",
						command: "x",
						status: "failed",
						restarts: 0,
						links: [],
					},
				],
			}),
		];
		mount(`/projects/${ORYN.id}`);
		const rows = await screen.findAllByTestId("project-service");
		expect(rows).toHaveLength(1);
		expect(rows[0]).toHaveTextContent("demo");
		expect(rows[0]).toHaveTextContent("运行中");
		expect(within(rows[0] as HTMLElement).getByRole("link")).toHaveAttribute(
			"title",
			"跑通 demo",
		);
		expect(within(rows[0] as HTMLElement).getByRole("link")).toHaveAttribute(
			"href",
			"/t/T-2",
		);
		// 只读：没有启停按钮
		expect(within(rows[0] as HTMLElement).queryByRole("button")).toBeNull();
	});
});
