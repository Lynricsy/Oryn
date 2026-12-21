/**
 * 设置 → 全局助手（M19 步骤 1.6，M26 步骤 1.6 / 4.2）：联网开关保存、MCP 逐个关闭、不可用原因显示；
 * 后台研究卡片的总开关、今天已花、每日上限与研究偏好整体 PUT；MCP 服务器的研究可用工具（列出勾选、列不出时手动输入）；
 * 主动消息卡片（M55）的三个每日上限、用量、主动偏好与历史版本恢复；MCP 服务器的使用范围（摘要、对话框的 PUT 体、托管锁定）。
 * 走 mock 后端。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { M44_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import AssistantSettings from "./AssistantSettings";

let server: MockServer;
let puts: unknown[];
let researchPuts: unknown[];
let proactivePuts: unknown[];
let accessPuts: unknown[];

beforeEach(() => {
	server = new MockServer();
	puts = [];
	researchPuts = [];
	proactivePuts = [];
	accessPuts = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const u = new URL(req.url);
			if (req.method === "PUT" && u.pathname === "/api/v1/settings/assistant")
				puts.push(await req.clone().json());
			if (
				req.method === "PUT" &&
				u.pathname === "/api/v1/assistant/research/settings"
			)
				researchPuts.push(await req.clone().json());
			if (req.method === "PUT" && u.pathname === "/api/v1/assistant/proactive")
				proactivePuts.push(await req.clone().json());
			if (
				req.method === "PUT" &&
				/^\/api\/v1\/assistant\/mcp-servers\/[^/]+\/access$/.test(u.pathname)
			)
				accessPuts.push(await req.clone().json());
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

function mount() {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/settings/assistant"]}>
				<AssistantSettings />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** MCP 服务器所在的行（定位钩子挂在行标题上）。 */
const row = (name: string) =>
	document
		.querySelector(`[data-mcp-server="${name}"]`)
		?.closest("li") as HTMLElement;

/** 自绘下拉：点开后点选项。 */
async function choose(combo: HTMLElement, option: string | RegExp) {
	fireEvent.click(combo);
	fireEvent.click(await screen.findByRole("option", { name: option }));
}

describe("设置 → 全局助手", () => {
	it("联网开关保存整份设置", async () => {
		mount();
		const web = await screen.findByRole("switch", { name: "允许助手联网" });
		expect(web).toBeChecked();
		fireEvent.click(web);
		await waitFor(() =>
			expect(server.assistant.settings.webAccess).toBe(false),
		);
		expect(puts).toEqual([
			{
				webAccess: false,
				disabledMcpServers: [],
				computer: {},
				turnTitles: true,
			},
		]);
		await waitFor(() => expect(web).not.toBeChecked());
		expect(web).toBeEnabled();
	});

	it("可用的服务器逐个关闭与重新打开", async () => {
		mount();
		const github = await screen.findByRole("switch", {
			name: "助手使用 github",
		});
		const linear = screen.getByRole("switch", { name: "助手使用 linear" });
		expect(github).toBeChecked();
		expect(linear).toBeChecked();
		expect(row("github")).toHaveTextContent("api.githubcopilot.com");
		expect(row("linear")).toHaveTextContent("SSE");

		fireEvent.click(github);
		await waitFor(() =>
			expect(server.assistant.settings.disabledMcpServers).toEqual(["github"]),
		);
		await waitFor(() => expect(github).not.toBeChecked());
		expect(linear).toBeChecked();
		await waitFor(() => expect(github).toBeEnabled());

		fireEvent.click(github);
		await waitFor(() =>
			expect(server.assistant.settings.disabledMcpServers).toEqual([]),
		);
		await waitFor(() => expect(github).toBeChecked());
		expect(puts).toHaveLength(2);
	});

	it("不可用的服务器显示原因、没有开关", async () => {
		mount();
		await screen.findByRole("switch", { name: "助手使用 github" });
		expect(row("filesystem")).toHaveTextContent(
			"本地进程型服务器，助手的沙箱里无法运行",
		);
		expect(row("filesystem")).toHaveTextContent("不可用");
		expect(
			screen.queryByRole("switch", { name: "助手使用 filesystem" }),
		).toBeNull();
	});

	it("OAuth 服务器（M43）可用，显示授权状态并链到「设置 → MCP 授权」", async () => {
		mount();
		await screen.findByRole("switch", { name: "助手使用 notion" });
		expect(row("notion")).not.toHaveTextContent("不可用");
		const link = within(row("notion")).getByRole("link", { name: "未授权" });
		expect(link).toHaveAttribute("href", "/settings/mcp");
		expect(link).toHaveAttribute("data-mcp-auth-status", "unauthorized");
		expect(within(row("github")).queryByRole("link")).toBeNull();
	});

	it("助手的电脑：provider 与类型进设置，换 provider 时类型回到默认", async () => {
		mount();
		const group = await screen.findByRole("region", { name: "助手的电脑" });
		const providerSel = within(group).getByRole("combobox", {
			name: "Provider",
		});
		await waitFor(() => expect(providerSel).toBeEnabled());
		await choose(providerSel, "local");
		await waitFor(() =>
			expect(server.assistant.settings.computer).toEqual({ provider: "local" }),
		);
		const typeSel = within(group).getByRole("combobox", { name: "类型" });
		await waitFor(() => expect(typeSel).toBeEnabled());
		await choose(typeSel, /^large/);
		await waitFor(() =>
			expect(server.assistant.settings.computer).toEqual({
				provider: "local",
				orbType: "large",
			}),
		);
		await waitFor(() => expect(providerSel).toBeEnabled());
		await choose(providerSel, "默认");
		await waitFor(() => expect(server.assistant.settings.computer).toEqual({}));
	});

	it("回合标题开关：缺省开，关掉保存整份设置", async () => {
		mount();
		const sw = await screen.findByRole("switch", { name: "回合标题" });
		await waitFor(() => expect(sw).toBeChecked());
		fireEvent.click(sw);
		await waitFor(() =>
			expect(server.assistant.settings.turnTitles).toBe(false),
		);
		await waitFor(() => expect(sw).not.toBeChecked());
	});

	it("页内按顺序是指向 Bots 的入口、模型、提示词、主线时间线、联网与 MCP、后台研究、助手的电脑、助手记忆", async () => {
		mount();
		await screen.findByRole("switch", { name: "允许助手联网" });
		const titles = screen
			.getAllByRole("heading", { level: 3 })
			.map((h) => h.textContent);
		expect(titles.slice(0, 7)).toEqual([
			"身份、技能与备忘",
			"模型与思考档位",
			"自定义提示词",
			"主线时间线",
			"联网与 MCP",
			"后台研究",
			"助手的电脑",
		]);
		expect(
			await screen.findByTestId("owner-memory-section"),
		).toBeInTheDocument();
	});

	it("主动消息（M55）：页面上默认不显示，从后台研究的「⋯」菜单打开；默认上限与用量；改上限整体 PUT，越界不发；偏好保存后可从历史恢复上一版", async () => {
		mount();
		await screen.findByRole("switch", { name: "允许助手联网" });
		expect(screen.queryByTestId("proactive-card")).toBeNull();
		fireEvent.click(
			await screen.findByRole("button", { name: "后台研究的更多操作" }),
		);
		fireEvent.click(await screen.findByRole("menuitem", { name: "主动消息…" }));
		const card = await screen.findByTestId("proactive-card");
		const normal = within(card).getByRole("spinbutton", {
			name: "普通推送上限",
		});
		const urgent = within(card).getByRole("spinbutton", {
			name: "紧急推送上限",
		});
		const followup = within(card).getByRole("spinbutton", {
			name: "对话跟进上限",
		});
		expect(normal).toHaveValue(4);
		expect(urgent).toHaveValue(3);
		expect(followup).toHaveValue(1);
		expect(
			within(card).getByRole("meter", { name: "过去 24 小时已用 1 / 4" }),
		).toHaveAttribute("aria-valuenow", "1");
		expect(card).toHaveTextContent("0 = 关闭，需要开启后台研究");

		// − 立即整体 PUT，直接输入则在失焦时保存
		fireEvent.click(
			within(card).getByRole("button", { name: "普通推送上限减一" }),
		);
		await waitFor(() => expect(server.assistant.proactive.normalDaily).toBe(3));
		fireEvent.change(normal, { target: { value: "2" } });
		fireEvent.blur(normal);
		await waitFor(() => expect(server.assistant.proactive.normalDaily).toBe(2));
		expect(proactivePuts).toEqual([
			{ normalDaily: 3, urgentDaily: 3, followupDaily: 1, preferences: "" },
			{ normalDaily: 2, urgentDaily: 3, followupDaily: 1, preferences: "" },
		]);

		await waitFor(() => expect(urgent).toBeEnabled());
		fireEvent.change(urgent, { target: { value: "51" } });
		expect(within(card).getByRole("alert")).toHaveTextContent(
			"请输入 0 到 50 之间的整数",
		);
		fireEvent.blur(urgent);
		expect(proactivePuts).toHaveLength(2);
		fireEvent.change(urgent, { target: { value: "3" } });
		fireEvent.blur(urgent);

		// 还没有旧版：历史里只有说明，没有「恢复这一版」
		fireEvent.click(screen.getByTestId("proactive-history"));
		const empty = await screen.findByTestId("proactive-history-dialog");
		await within(empty).findByText(/还没有旧版/);
		expect(screen.queryByRole("button", { name: "恢复这一版" })).toBeNull();
		fireEvent.click(
			within(empty.closest('[role="dialog"]') as HTMLElement).getAllByRole(
				"button",
				{ name: "关闭" },
			)[0] as HTMLElement,
		);
		await waitFor(() =>
			expect(screen.queryByTestId("proactive-history-dialog")).toBeNull(),
		);

		const prefs = within(card).getByRole("textbox", { name: /^主动偏好/ });
		const save = within(card).getByRole("button", { name: "保存" });
		// 偏好的说明整段显示，并作为输入框的描述读出
		expect(prefs).toHaveAccessibleDescription(/想在没问的时候听到什么/);
		fireEvent.change(prefs, { target: { value: "只提和发布有关的事" } });
		expect(screen.getByTestId("proactive-preferences-count")).toHaveTextContent(
			"9 / 1500",
		);
		await waitFor(() => expect(save).toBeEnabled());
		fireEvent.click(save);
		await waitFor(() =>
			expect(server.assistant.proactive.preferences).toBe("只提和发布有关的事"),
		);
		expect(proactivePuts.at(-1)).toEqual({
			normalDaily: 2,
			urgentDaily: 3,
			followupDaily: 1,
			preferences: "只提和发布有关的事",
		});

		fireEvent.change(prefs, { target: { value: "什么都别提" } });
		await waitFor(() => expect(save).toBeEnabled());
		fireEvent.click(save);
		await waitFor(() =>
			expect(server.assistant.proactive.preferences).toBe("什么都别提"),
		);

		fireEvent.click(screen.getByTestId("proactive-history"));
		const dialog = await screen.findByTestId("proactive-history-dialog");
		expect(
			await within(dialog).findByTestId("proactive-history-text"),
		).toHaveTextContent("只提和发布有关的事");
		expect(dialog).toHaveTextContent("被你改写");
		fireEvent.click(screen.getByRole("button", { name: "恢复这一版" }));
		await waitFor(() =>
			expect(server.assistant.proactive.preferences).toBe("只提和发布有关的事"),
		);
		expect(proactivePuts.at(-1)).toMatchObject({
			preferences: "只提和发布有关的事",
		});
		await waitFor(() =>
			expect(screen.queryByTestId("proactive-history-dialog")).toBeNull(),
		);
		expect(prefs).toHaveValue("只提和发布有关的事");
	});

	it("后台研究（M26）：总开关整体 PUT，带今天已花；上限与偏好各自保存", async () => {
		mount();
		const master = await screen.findByRole("switch", {
			name: "开启后台研究",
		});
		expect(master).not.toBeChecked();
		expect(screen.getByTestId("research-spent")).toHaveTextContent(
			"今天已花 $0.42，上限 $20.00",
		);
		fireEvent.click(master);
		await waitFor(() => expect(server.assistant.research.enabled).toBe(true));
		expect(researchPuts).toEqual([
			{
				enabled: true,
				web: true,
				mine: true,
				internal: true,
				mcp: false,
				dailyUsd: 20,
				preferences: "",
				mcpTools: {},
			},
		]);
		await waitFor(() => expect(master).toBeChecked());
		const cap = screen.getByRole("spinbutton", {
			name: /^每日花费上限（美元）/,
		});
		await waitFor(() => expect(cap).toBeEnabled());
		fireEvent.change(cap, { target: { value: "0.01" } });
		expect(screen.getByRole("alert")).toHaveTextContent(
			"请输入 0.1 到 1000 之间的数",
		);
		fireEvent.blur(cap);
		expect(researchPuts).toHaveLength(1);
		fireEvent.change(cap, { target: { value: "5" } });
		fireEvent.blur(cap);
		await waitFor(() => expect(server.assistant.research.dailyUsd).toBe(5));
		const prefs = screen.getByRole("textbox", { name: /^研究偏好/ });
		await waitFor(() => expect(prefs).toBeEnabled());
		fireEvent.change(prefs, { target: { value: "只看一手来源" } });
		expect(screen.getByTestId("research-preferences-count")).toHaveTextContent(
			"6 / 1500",
		);
		const savePrefs = screen.getByRole("button", { name: "保存偏好" });
		await waitFor(() => expect(savePrefs).toBeEnabled());
		fireEvent.click(savePrefs);
		await waitFor(() =>
			expect(server.assistant.research.preferences).toBe("只看一手来源"),
		);
		expect(server.assistant.research).toMatchObject({
			enabled: true,
			dailyUsd: 5,
		});
	});

	it("后台研究：在模型选择器里选思考级别，连同模型保存；改已选中模型的级别就地保存；恢复默认一起清掉", async () => {
		mount();
		const change = await screen.findByRole("button", { name: "更换" });
		await waitFor(() => expect(change).toBeEnabled());
		fireEvent.click(change);
		const sonnet = await waitFor(() => {
			const el = document.querySelector<HTMLElement>(
				'[data-model-picker] button[data-model="anthropic/claude-sonnet-5"]',
			);
			if (!el) throw new Error("no sonnet row");
			return el;
		});
		fireEvent.mouseMove(sonnet);
		const levels = await screen.findByRole("radiogroup", { name: "思考级别" });
		fireEvent.click(within(levels).getByRole("radio", { name: /^高/ }));
		await waitFor(() =>
			expect(server.assistant.research).toMatchObject({
				model: { provider: "anthropic", id: "claude-sonnet-5" },
				thinkingLevel: "high",
			}),
		);
		await waitFor(() =>
			expect(screen.getByTestId("research-model")).toHaveTextContent(
				"anthropic/claude-sonnet-5:high",
			),
		);

		// 已选中模型：就地改级别
		fireEvent.click(screen.getByRole("button", { name: "更换" }));
		const current = await screen.findByRole("radiogroup", { name: "思考级别" });
		expect(
			within(current).getByRole("radio", { checked: true }),
		).toHaveTextContent("高");
		fireEvent.click(within(current).getByRole("radio", { name: /^低/ }));
		await waitFor(() =>
			expect(server.assistant.research.thinkingLevel).toBe("low"),
		);
		expect(server.assistant.research.model).toEqual({
			provider: "anthropic",
			id: "claude-sonnet-5",
		});

		fireEvent.click(screen.getByRole("button", { name: "恢复为与助手相同" }));
		await waitFor(() =>
			expect(server.assistant.research.model).toBeUndefined(),
		);
		expect(server.assistant.research.thinkingLevel).toBeUndefined();
	});

	it("研究可用工具（M26）：列出工具、不预先勾选，勾一个保存后 PUT 只带它", async () => {
		mount();
		await screen.findByRole("switch", { name: "助手使用 github" });
		const open = within(row("github")).getByRole("button", {
			name: "研究可用工具（0）",
		});
		fireEvent.click(open);
		const dialog = await screen.findByRole("dialog", {
			name: "研究可用工具 · github",
		});
		expect(dialog).toHaveTextContent(
			"只勾选不会对外发送数据、不会改动任何东西的读取工具。「自报只读」是服务器自己的说法，不是保证。",
		);
		const boxes = await within(dialog).findAllByRole("checkbox");
		expect(boxes).toHaveLength(3);
		for (const b of boxes) expect(b).not.toBeChecked();
		const tool = (name: string) =>
			dialog.querySelector(`[data-mcp-tool="${name}"]`) as HTMLElement;
		expect(tool("list_issues")).toHaveTextContent("自报只读");
		expect(tool("create_issue")).not.toHaveTextContent("自报只读");
		expect(tool("search_code")).not.toHaveTextContent("自报只读");

		fireEvent.click(within(tool("list_issues")).getByRole("checkbox"));
		fireEvent.click(within(dialog).getByRole("button", { name: "保存" }));
		await waitFor(() =>
			expect(server.assistant.research.mcpTools).toEqual({
				github: ["list_issues"],
			}),
		);
		expect(researchPuts).toEqual([
			expect.objectContaining({ mcpTools: { github: ["list_issues"] } }),
		]);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		await waitFor(() =>
			expect(
				within(row("github")).getByRole("button", {
					name: "研究可用工具（1）",
				}),
			).toBeInTheDocument(),
		);
	});

	it("研究可用工具（M26）：列不出工具（SSE）时改为手动输入", async () => {
		mount();
		await screen.findByRole("switch", { name: "助手使用 linear" });
		fireEvent.click(
			within(row("linear")).getByRole("button", { name: /^研究可用工具/ }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: "研究可用工具 · linear",
		});
		const input = await within(dialog).findByRole("textbox", {
			name: "工具名（每行一个）",
		});
		expect(dialog).toHaveTextContent("这是 SSE 服务器");
		expect(within(dialog).queryByRole("checkbox")).toBeNull();
		fireEvent.change(input, {
			target: { value: " list_issues \n\nget_issue\nlist_issues" },
		});
		fireEvent.click(within(dialog).getByRole("button", { name: "保存" }));
		await waitFor(() =>
			expect(server.assistant.research.mcpTools).toEqual({
				linear: ["list_issues", "get_issue"],
			}),
		);
	});

	it("使用范围摘要：普通线程、Bot 名单（所有 / 没有 / 指定）、单独设定的工具数；Bots 用不了的服务器只写普通线程", async () => {
		server.assistant.mcpAccess = {
			filesystem: { workers: false, bots: null, tools: [] },
			github: { workers: true, bots: null, tools: [] },
			linear: { workers: false, bots: [], tools: [] },
			notion: {
				workers: true,
				bots: [M44_IDS.primary, M44_IDS.researcher],
				tools: [
					{ tool: "list_issues", bots: [] },
					{ tool: "create_issue", bots: [M44_IDS.researcher] },
				],
			},
		};
		mount();
		await screen.findByRole("switch", { name: "助手使用 github" });
		expect(row("github")).toHaveTextContent("普通线程 ✓");
		expect(row("github")).toHaveTextContent("所有 Bot");
		expect(row("github")).not.toHaveTextContent("单独设定");
		expect(row("linear")).toHaveTextContent("普通线程 ✗");
		expect(row("linear")).toHaveTextContent("没有 Bot");
		expect(row("notion")).toHaveTextContent("普通线程 ✓");
		await waitFor(() =>
			expect(row("notion")).toHaveTextContent("仅 全局助手，研究员"),
		);
		expect(row("notion")).toHaveTextContent("2 个工具单独设定");
		expect(row("filesystem")).toHaveTextContent("普通线程 ✗");
		expect(row("filesystem")).not.toHaveTextContent("所有 Bot");
		// Bots 用不了的服务器也能打开使用范围
		expect(
			within(row("filesystem")).getByRole("button", { name: "使用范围" }),
		).toBeInTheDocument();
	});

	it("使用范围：指定一个 Bot、关掉普通线程，PUT 带 workers 与名单；摘要随之更新", async () => {
		mount();
		await screen.findByRole("switch", { name: "助手使用 github" });
		fireEvent.click(
			within(row("github")).getByRole("button", { name: "使用范围" }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: "github 的使用范围",
		});
		const workers = await within(dialog).findByRole("switch", {
			name: "普通线程",
		});
		expect(workers).toBeChecked();
		expect(workers).toBeEnabled();
		fireEvent.click(within(dialog).getByRole("radio", { name: "指定 Bot" }));
		fireEvent.click(
			await within(dialog).findByRole("checkbox", { name: "研究员" }),
		);
		// 已归档的 Bot 不列
		expect(within(dialog).queryByRole("checkbox", { name: "运维" })).toBeNull();
		fireEvent.click(workers);
		fireEvent.click(within(dialog).getByRole("button", { name: "保存" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(accessPuts).toEqual([
			{ workers: false, bots: [M44_IDS.researcher], tools: [] },
		]);
		await waitFor(() => expect(row("github")).toHaveTextContent("仅 研究员"));
		expect(row("github")).toHaveTextContent("普通线程 ✗");
	});

	it("使用范围：不动普通线程时 PUT 不带 workers；按工具细分指定 Bot；已保存但没列出的工具规则可删除", async () => {
		server.assistant.mcpAccess.github = {
			workers: true,
			bots: [M44_IDS.researcher],
			tools: [{ tool: "old_tool", bots: [] }],
		};
		mount();
		await screen.findByRole("switch", { name: "助手使用 github" });
		fireEvent.click(
			within(row("github")).getByRole("button", { name: "使用范围" }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: "github 的使用范围",
		});
		fireEvent.click(
			await within(dialog).findByRole("radio", { name: "所有 Bot" }),
		);
		fireEvent.click(within(dialog).getByRole("button", { name: /按工具细分/ }));
		const tool = async (name: string) => {
			await waitFor(() =>
				expect(
					dialog.querySelector(`[data-mcp-tool="${name}"]`),
				).not.toBeNull(),
			);
			return dialog.querySelector(`[data-mcp-tool="${name}"]`) as HTMLElement;
		};
		const issues = await tool("list_issues");
		fireEvent.click(within(issues).getByRole("radio", { name: "指定 Bot" }));
		fireEvent.click(within(issues).getByRole("checkbox", { name: "研究员" }));
		const old = await tool("old_tool");
		expect(old).toHaveTextContent("服务器这次没列出这个工具");
		fireEvent.click(
			within(old).getByRole("button", { name: "删除 old_tool 的规则" }),
		);
		expect(dialog.querySelector('[data-mcp-tool="old_tool"]')).toBeNull();
		fireEvent.click(within(dialog).getByRole("button", { name: "保存" }));
		await waitFor(() => expect(accessPuts).toHaveLength(1));
		expect(accessPuts[0]).toEqual({
			bots: null,
			tools: [{ tool: "list_issues", bots: [M44_IDS.researcher] }],
		});
		expect(accessPuts[0]).not.toHaveProperty("workers");
	});

	it("使用范围：托管的服务器普通线程开关禁用；Bots 用不了且普通线程关着时提示谁都用不到", async () => {
		server.assistant.mcpAccess.github = {
			workers: false,
			workersLocked: true,
			bots: null,
			tools: [],
		};
		server.assistant.mcpAccess.filesystem = {
			workers: false,
			bots: null,
			tools: [],
		};
		mount();
		await screen.findByRole("switch", { name: "助手使用 github" });
		fireEvent.click(
			within(row("github")).getByRole("button", { name: "使用范围" }),
		);
		let dialog = await screen.findByRole("dialog", {
			name: "github 的使用范围",
		});
		const workers = await within(dialog).findByRole("switch", {
			name: "普通线程",
		});
		expect(workers).toBeDisabled();
		expect(dialog).toHaveTextContent("由 Oryn 托管，固定只给 Bots。");
		expect(dialog).not.toHaveTextContent("这个服务器现在谁都用不到");
		fireEvent.click(within(dialog).getByRole("button", { name: "取消" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

		fireEvent.click(
			within(row("filesystem")).getByRole("button", { name: "使用范围" }),
		);
		dialog = await screen.findByRole("dialog", {
			name: "filesystem 的使用范围",
		});
		await within(dialog).findByRole("switch", { name: "普通线程" });
		expect(dialog).toHaveTextContent("这个服务器现在谁都用不到。");
		expect(
			within(dialog).queryByRole("radio", { name: "所有 Bot" }),
		).toBeNull();
	});

	it("模型与思考档位：默认跟随系统默认，支持选择、修改并恢复默认", async () => {
		mount();
		const card = await screen.findByTestId("assistant-model-card");
		expect(
			within(card).getByTestId("assistant-model-default"),
		).toHaveTextContent("跟随默认");
		expect(within(card).getByTestId("assistant-thinking")).toHaveTextContent(
			"跟随默认",
		);

		// 选择模型（自由输入）
		fireEvent.click(within(card).getByRole("button", { name: "更改" }));
		const input = await screen.findByRole("textbox", {
			name: "搜索或输入 provider/模型 id",
		});
		fireEvent.change(input, {
			target: { value: "anthropic/claude-opus-4-6" },
		});
		fireEvent.click(
			// 高亮行带 ⌘/Ctrl+数字键帽，无障碍名以「使用 …」开头
			screen.getByRole("button", { name: /^使用 anthropic\/claude-opus-4-6/ }),
		);
		await waitFor(() =>
			expect(within(card).getByTestId("assistant-model")).toHaveTextContent(
				"anthropic/claude-opus-4-6",
			),
		);
		expect(server.assistant.settings.model).toEqual({
			provider: "anthropic",
			id: "claude-opus-4-6",
		});

		// 选择思考档位
		fireEvent.click(within(card).getByTestId("assistant-thinking"));
		fireEvent.click(await screen.findByRole("menuitemradio", { name: "高" }));
		await waitFor(() =>
			expect(within(card).getByTestId("assistant-thinking")).toHaveTextContent(
				"高",
			),
		);
		expect(server.assistant.settings.thinkingLevel).toBe("high");
		expect(puts.at(-1)).toEqual(
			expect.objectContaining({
				model: { provider: "anthropic", id: "claude-opus-4-6" },
				thinkingLevel: "high",
			}),
		);

		// 分别恢复默认
		const resets = within(card).getAllByRole("button", { name: "恢复默认" });
		expect(resets).toHaveLength(2);
		const [resetModel] = resets;
		if (resetModel) fireEvent.click(resetModel);
		await waitFor(() =>
			expect(server.assistant.settings.model).toBeUndefined(),
		);
		fireEvent.click(within(card).getByRole("button", { name: "恢复默认" }));
		await waitFor(() =>
			expect(server.assistant.settings.thinkingLevel).toBeUndefined(),
		);
		expect(within(card).getByTestId("assistant-thinking")).toHaveTextContent(
			"跟随默认",
		);
	});

	it("自定义提示词：编辑保存、超长校验与清空", async () => {
		mount();
		const card = await screen.findByTestId("assistant-prompt-card");
		const textarea = within(card).getByRole("textbox", {
			name: "自定义提示词",
		});
		const saveBtn = within(card).getByRole("button", { name: "保存" });
		expect(saveBtn).toBeDisabled();
		expect(within(card).queryByRole("button", { name: "清空" })).toBeNull();

		// 超长拦截
		fireEvent.change(textarea, { target: { value: "字".repeat(8001) } });
		expect(saveBtn).toBeDisabled();
		expect(within(card).getByRole("alert")).toHaveTextContent("8000");

		// 正常输入并保存
		fireEvent.change(textarea, {
			target: { value: "  始终用简体中文回答，先给结论。  " },
		});
		expect(saveBtn).toBeEnabled();
		fireEvent.click(saveBtn);
		await waitFor(() =>
			expect(server.assistant.settings.systemPrompt).toBe(
				"始终用简体中文回答，先给结论。",
			),
		);
		expect(puts.at(-1)).toEqual(
			expect.objectContaining({
				systemPrompt: "始终用简体中文回答，先给结论。",
			}),
		);
		await waitFor(() => expect(saveBtn).toBeDisabled());

		// 一键清空
		const clearBtn = within(card).getByRole("button", { name: "清空" });
		fireEvent.click(clearBtn);
		await waitFor(() =>
			expect(server.assistant.settings.systemPrompt).toBeUndefined(),
		);
		expect(textarea).toHaveValue("");
	});
});
