/**
 * 设置 → MCP 服务器：全局 mcp.json 的服务器行（Bots 侧总开关、不可用原因、授权状态）、研究可用工具（列出勾选、
 * 列不出时手动输入）、使用范围（摘要、对话框的 PUT 体、托管锁定、总开关关着时 Bot 部分禁用）。走 mock 后端。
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
import McpServersSettings from "./McpServersSettings";

let server: MockServer;
let puts: unknown[];
let researchPuts: unknown[];
let accessPuts: unknown[];

beforeEach(() => {
	server = new MockServer();
	puts = [];
	researchPuts = [];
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
			<MemoryRouter initialEntries={["/settings/mcp"]}>
				<McpServersSettings />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** MCP 服务器所在的行（定位钩子挂在行标题上）。 */
const row = (name: string) =>
	document
		.querySelector(`[data-mcp-server="${name}"]`)
		?.closest("li") as HTMLElement;

describe("设置 → MCP 服务器", () => {
	it("页内先是全局 mcp.json 的服务器，再是 OAuth 服务器", async () => {
		mount();
		await screen.findByRole("switch", { name: "Bots 与后台研究使用 github" });
		const titles = screen
			.getAllByRole("heading", { level: 3 })
			.map((h) => h.textContent);
		expect(titles).toEqual(["全局 mcp.json", "OAuth 服务器"]);
	});

	it("Bots 侧总开关逐个关闭与重新打开：整份助手设置 PUT，其余字段不变；关着的行摘要写 Bots 已关、不给研究可用工具", async () => {
		mount();
		const github = await screen.findByRole("switch", {
			name: "Bots 与后台研究使用 github",
		});
		const linear = screen.getByRole("switch", {
			name: "Bots 与后台研究使用 linear",
		});
		expect(github).toBeChecked();
		expect(linear).toBeChecked();
		expect(row("github")).toHaveTextContent("api.githubcopilot.com");
		expect(row("linear")).toHaveTextContent("SSE");

		fireEvent.click(github);
		await waitFor(() =>
			expect(server.assistant.settings.disabledMcpServers).toEqual(["github"]),
		);
		expect(puts[0]).toEqual({
			webAccess: true,
			disabledMcpServers: ["github"],
			computer: {},
			turnTitles: true,
		});
		await waitFor(() => expect(github).not.toBeChecked());
		expect(linear).toBeChecked();
		await waitFor(() => expect(github).toBeEnabled());
		await waitFor(() => expect(row("github")).toHaveTextContent("Bots 已关"));
		expect(row("github")).not.toHaveTextContent("所有 Bot");
		expect(
			within(row("github")).queryByRole("button", { name: /^研究可用工具/ }),
		).toBeNull();

		fireEvent.click(github);
		await waitFor(() =>
			expect(server.assistant.settings.disabledMcpServers).toEqual([]),
		);
		await waitFor(() => expect(github).toBeChecked());
		expect(puts).toHaveLength(2);
	});

	it("不可用的服务器显示原因、没有开关", async () => {
		mount();
		await screen.findByRole("switch", { name: "Bots 与后台研究使用 github" });
		expect(row("filesystem")).toHaveTextContent(
			"本地进程型服务器，助手的沙箱里无法运行",
		);
		expect(row("filesystem")).toHaveTextContent("不可用");
		expect(
			screen.queryByRole("switch", { name: "Bots 与后台研究使用 filesystem" }),
		).toBeNull();
	});

	it("OAuth 服务器（M43）可用，行里显示授权状态", async () => {
		mount();
		await screen.findByRole("switch", { name: "Bots 与后台研究使用 notion" });
		expect(row("notion")).not.toHaveTextContent("不可用");
		expect(row("notion")).toHaveTextContent("未授权");
		expect(
			row("notion").querySelector("[data-mcp-auth-status]"),
		).toHaveAttribute("data-mcp-auth-status", "unauthorized");
		expect(row("github").querySelector("[data-mcp-auth-status]")).toBeNull();
	});

	it("使用范围：总开关关着时 Bot 名单与按工具细分禁用并说明；只改普通线程时 PUT 不动 Bot 规则；普通线程也关时提示谁都用不到", async () => {
		server.assistant.settings.disabledMcpServers = ["github"];
		server.assistant.mcpAccess.github = {
			workers: true,
			bots: [M44_IDS.researcher],
			tools: [],
		};
		mount();
		await waitFor(() => expect(row("github")).toHaveTextContent("Bots 已关"));
		fireEvent.click(
			within(row("github")).getByRole("button", { name: "使用范围" }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: "github 的使用范围",
		});
		const workers = await within(dialog).findByRole("switch", {
			name: "普通线程",
		});
		expect(workers).toBeEnabled();
		expect(screen.getByTestId("mcp-access-bots-off")).toHaveTextContent(
			"所有 Bot 和后台研究都用不到它",
		);
		expect(
			within(dialog).getByRole("radio", { name: "指定 Bot" }),
		).toBeDisabled();
		expect(
			await within(dialog).findByRole("checkbox", { name: "研究员" }),
		).toBeDisabled();
		expect(
			within(dialog).getByRole("button", { name: /按工具细分/ }),
		).toBeDisabled();
		expect(dialog).not.toHaveTextContent("这个服务器现在谁都用不到");
		fireEvent.click(workers);
		expect(dialog).toHaveTextContent("这个服务器现在谁都用不到。");
		fireEvent.click(within(dialog).getByRole("button", { name: "保存" }));
		await waitFor(() => expect(accessPuts).toHaveLength(1));
		expect(accessPuts[0]).toEqual({
			workers: false,
			bots: [M44_IDS.researcher],
			tools: [],
		});
	});

	it("研究可用工具（M26）：列出工具、不预先勾选，勾一个保存后 PUT 只带它", async () => {
		mount();
		await screen.findByRole("switch", { name: "Bots 与后台研究使用 github" });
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
		await screen.findByRole("switch", { name: "Bots 与后台研究使用 linear" });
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
		await screen.findByRole("switch", { name: "Bots 与后台研究使用 github" });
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
		await screen.findByRole("switch", { name: "Bots 与后台研究使用 github" });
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
		await screen.findByRole("switch", { name: "Bots 与后台研究使用 github" });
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
		await screen.findByRole("switch", { name: "Bots 与后台研究使用 github" });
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
});
