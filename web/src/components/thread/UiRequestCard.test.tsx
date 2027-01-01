import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { formatDateTime, formatShortDateTime } from "../../lib/format";
import type { ExtensionUiRequest } from "../../omp/types";
import { sendAskAnswer } from "../../state/ask-send";
import {
	getThreadStore,
	indexStore,
	resetThreadStores,
} from "../../state/stores";
import { uiStore } from "../../state/ui";
import { OutsideContext } from "./ApprovalFooter";
import { UiRequestCard } from "./UiRequestCard";

const quick = vi.hoisted(() => ({ host: null as object | null }));
vi.mock("../../lib/quick-host", () => ({
	get quickHost() {
		return quick.host;
	},
}));
vi.mock("../../state/ask-send", async (importOriginal) => ({
	...(await importOriginal<Record<string, unknown>>()),
	sendAskAnswer: vi.fn(),
}));

const RULE = [
	"---",
	"name: no-npm",
	'description: "Use bun"',
	'condition: "\\\\bnpm install\\\\b"',
	'scope: "text"',
	"---",
	"",
	"Use `bun install`.",
].join("\n");

function Where() {
	const { pathname, search } = useLocation();
	return <output>{pathname + search}</output>;
}

function card(req: ExtensionUiRequest) {
	return render(
		<MemoryRouter>
			<QueryClientProvider client={new QueryClient()}>
				<UiRequestCard threadId="T-ui" req={req} queued={0} />
			</QueryClientProvider>
		</MemoryRouter>,
	);
}

describe("UiRequestCard", () => {
	it("/omfg confirm：message 尾部的规则拆出来用规则卡，前半句照常", () => {
		const { container } = card({
			type: "extension_ui_request",
			id: "c1",
			method: "confirm",
			title: "Validation",
			message: `Couldn't confirm this rule matches the conversation. Save anyway?\n\n${RULE}`,
		});
		const rule = container.querySelector("[data-rule-card]");
		expect(rule?.querySelector("h4")).toHaveTextContent("no-npm");
		expect(
			rule?.querySelector('[data-field="condition"] code')?.textContent,
		).toBe("\\bnpm install\\b");
		const p = container.querySelector("p.whitespace-pre-wrap");
		expect(p?.textContent).toBe(
			"Couldn't confirm this rule matches the conversation. Save anyway?",
		);
		// confirm 里没有校验状态
		expect(rule?.querySelector("[data-validation]")).toBeNull();
	});

	describe.each<{ name: string; req: ExtensionUiRequest }>([
		{
			name: "input",
			req: {
				type: "extension_ui_request",
				id: "f1",
				method: "input",
				title: "标题",
			},
		},
		{
			name: "editor",
			req: {
				type: "extension_ui_request",
				id: "f2",
				method: "editor",
				title: "说明",
			},
		},
	])("$name 提问卡出现时的焦点", ({ req }) => {
		it.each(["textarea", "div", "iframe"])(
			"主人正在别处（%s）输入：不抢焦点",
			(tag) => {
				const el = document.createElement(tag);
				if (tag === "div") {
					el.setAttribute("contenteditable", "true");
					el.tabIndex = 0;
				}
				document.body.append(el);
				onTestFinished(() => el.remove());
				el.focus();
				card(req);
				expect(el).toHaveFocus();
			},
		);

		it("没有在输入：聚焦作答框", () => {
			card(req);
			expect(screen.getByRole("textbox")).toHaveFocus();
		});

		it("上一张卡的作答框随作答换下：接着聚焦下一张", () => {
			const view = render(
				<UiRequestCard key="a" threadId="T-ui" req={req} queued={1} />,
			);
			const first = screen.getByRole("textbox");
			expect(first).toHaveFocus();
			view.rerender(
				<UiRequestCard
					key="b"
					threadId="T-ui"
					req={{ ...req, id: "next" }}
					queued={0}
				/>,
			);
			expect(first).not.toBeInTheDocument();
			expect(screen.getByRole("textbox")).toHaveFocus();
		});
	});

	it("普通 confirm 原样", () => {
		const { container } = card({
			type: "extension_ui_request",
			id: "c2",
			method: "confirm",
			title: "Overwrite TTSR rule?",
			message: "a.md already exists. Overwrite it?",
		});
		expect(container.querySelector("[data-rule-card]")).toBeNull();
		expect(
			screen.getByText("a.md already exists. Overwrite it?"),
		).toBeVisible();
	});
});

describe("UiRequestCard：/omfg 保存位置的中文映射（M12.2）", () => {
	const save = (options: string[], title = "Save TTSR rule where?") =>
		card({
			type: "extension_ui_request",
			id: "o1",
			method: "select",
			title,
			options,
		});

	it("新 Core 的三项显示中文，标题也映射；点选回传 Core 原文", () => {
		vi.mocked(sendAskAnswer).mockClear();
		const { container } = save([
			"This project (Oryn project config)",
			"Global — all projects (Oryn central config)",
			"Amend with feedback…",
		]);
		expect(container.querySelector("h3")?.textContent).toBe(
			"把这条规则保存到哪里？",
		);
		expect(
			[...container.querySelectorAll("button > div:first-child")].map(
				(el) => el.textContent,
			),
		).toEqual([
			"本项目（Oryn 项目配置）",
			"全局（Oryn 中央配置）",
			"修改反馈…",
		]);
		fireEvent.click(screen.getByText("全局（Oryn 中央配置）"));
		expect(sendAskAnswer).toHaveBeenCalledWith("T-ui", {
			type: "extension_ui_response",
			id: "o1",
			value: "Global — all projects (Oryn central config)",
		});
	});

	it("旧 Core / runner 的上游原文同样映射，回传原文", () => {
		vi.mocked(sendAskAnswer).mockClear();
		save([
			"This project (.omp/rules)",
			"Global — all projects (~/.omp/agent/rules)",
			"Amend with feedback…",
		]);
		fireEvent.click(screen.getByText("本项目（仓库 .omp/rules）"));
		expect(sendAskAnswer).toHaveBeenCalledWith("T-ui", {
			type: "extension_ui_response",
			id: "o1",
			value: "This project (.omp/rules)",
		});
		expect(screen.getByText("全局（~/.omp/agent/rules）")).toBeVisible();
	});

	it("不在表里的选项原样；别的对话框里同样的文案不映射", () => {
		const first = save([
			"This project (Oryn project config)",
			"Somewhere else",
		]);
		expect(screen.getByText("Somewhere else")).toBeVisible();
		first.unmount();
		const { container } = save(
			["Amend with feedback…", "Skip"],
			"Pick an action",
		);
		expect(container.querySelector("h3")?.textContent).toBe("Pick an action");
		expect(container).toHaveTextContent("Amend with feedback…");
		expect(container).not.toHaveTextContent("修改反馈…");
	});
});

describe("UiRequestCard：desktop_ask_user", () => {
	it.each([
		{
			name: "旁边打开的线程：到它自己那页的桌面",
			outside: "/t/T-ui",
			thread: { kind: "thread" },
			want: "/t/T-ui?desktop=1",
		},
		{
			name: "Bot 的对话：到它的电脑",
			outside: null,
			thread: { kind: "assistant", botId: "bot_r" },
			want: "/assistant/b/bot_r?computer=1&ask=1",
		},
		{
			name: "快速提问小窗里没有右侧栏：交给主窗口打开",
			outside: null,
			thread: { kind: "thread" },
			host: {},
			want: "/t/T-ui?desktop=1",
		},
	])("「打开桌面」$name", ({ outside, thread, host, want }) => {
		const before = indexStore.getState().threads;
		quick.host = host ?? null;
		onTestFinished(() => {
			indexStore.setState({ threads: before });
			quick.host = null;
		});
		indexStore.setState({
			threads: { "T-ui": { id: "T-ui", ...thread } as never },
		});
		render(
			<MemoryRouter>
				<QueryClientProvider client={new QueryClient()}>
					<OutsideContext value={outside}>
						<UiRequestCard
							threadId="T-ui"
							req={{
								type: "extension_ui_request",
								id: "d2",
								method: "select",
								title: "需要你操作桌面（登录）：登录 GitHub",
								options: ["完成", "跳过"],
							}}
							queued={0}
						/>
					</OutsideContext>
				</QueryClientProvider>
				<Where />
			</MemoryRouter>,
		);
		fireEvent.click(screen.getByRole("button", { name: "打开桌面" }));
		expect(screen.getByRole("status")).toHaveTextContent(want);
	});
	it("按约定的标题画成桌面卡片：事项进标题、原因进正文，作答回传原文选项；「打开桌面」切到 Desktop 面板", () => {
		vi.mocked(sendAskAnswer).mockClear();
		const { container } = card({
			type: "extension_ui_request",
			id: "d1",
			method: "select",
			title: "需要你操作桌面（输入验证码）：输入短信验证码",
			options: ["完成", "跳过"],
		});
		expect(container.querySelector("h3")?.textContent).toBe(
			"需要你在桌面上输入验证码",
		);
		expect(screen.getByTestId("desktop-ask-card")).toHaveTextContent(
			"输入短信验证码",
		);
		fireEvent.click(screen.getByRole("button", { name: "打开桌面" }));
		expect(uiStore.getState()).toMatchObject({
			panelTab: "desktop",
			panelOpen: true,
		});
		fireEvent.click(screen.getByRole("button", { name: "跳过" }));
		expect(sendAskAnswer).toHaveBeenCalledWith("T-ui", {
			type: "extension_ui_response",
			id: "d1",
			value: "跳过",
		});
	});

	it("选项不符约定时仍是普通 select", () => {
		card({
			type: "extension_ui_request",
			id: "d2",
			method: "select",
			title: "需要你操作桌面：确认",
			options: ["完成", "跳过", "取消"],
		});
		expect(screen.queryByTestId("desktop-ask-card")).toBeNull();
	});
});

describe("UiRequestCard：助手的确认卡（M19）", () => {
	const base = {
		type: "extension_ui_request",
		method: "confirm",
		title: 'Delete schedule "Daily report" (sch_1)?',
		message: "The schedule will be deleted.",
	} as const;

	it("带 oryn.action 时标题用语言包文案，作答照常回传", () => {
		const req = {
			...base,
			id: "cfm_1",
			oryn: { action: "delete_schedule", targetLabel: "Daily report" },
		};
		const { container } = card(req);
		expect(container.querySelector("h3")?.textContent).toBe(
			"删除定时「Daily report」？",
		);
		vi.spyOn(performance, "now").mockReturnValue(1e9);
		fireEvent.click(screen.getByRole("button", { name: "是" }));
		vi.restoreAllMocks();
		expect(sendAskAnswer).toHaveBeenCalledWith("T-ui", {
			type: "extension_ui_response",
			id: "cfm_1",
			confirmed: true,
		});
	});

	it.each([
		["参数被截断", { kind: "write_skill", params: "x", paramsTruncated: true }],
		[
			"改动太大只有字节数",
			{ kind: "config_put", diff: { path: "config.yml", omitted: true } },
		],
	])("%s：对话里只能拒绝；对话以外照样能批，写明内容不完整", (_, c) => {
		const req = {
			...base,
			id: "cfm_cut",
			oryn: { action: "write_skill", card: c },
		};
		const { unmount } = card(req);
		expect(screen.getByText("内容不完整，只能拒绝。")).toBeVisible();
		expect(screen.getByRole("button", { name: "拒绝" })).toBeVisible();
		expect(screen.queryByRole("button", { name: /允许|修改/ })).toBeNull();
		unmount();
		render(
			<QueryClientProvider client={new QueryClient()}>
				<OutsideContext value="/t/T-ui">
					<UiRequestCard threadId="T-ui" req={req} queued={0} />
				</OutsideContext>
			</QueryClientProvider>,
		);
		expect(screen.getByText("内容不完整。")).toBeVisible();
		// 对话里也没有全文，不引主人过去看
		expect(screen.queryByRole("link", { name: "打开对话看全文" })).toBeNull();
		expect(screen.getByRole("button", { name: "拒绝" })).toBeVisible();
		vi.spyOn(performance, "now").mockReturnValue(1e9);
		fireEvent.click(screen.getByRole("button", { name: /允许|修改/ }));
		vi.restoreAllMocks();
		expect(sendAskAnswer).toHaveBeenCalledWith("T-ui", {
			type: "extension_ui_response",
			id: "cfm_cut",
			confirmed: true,
		});
	});

	it("没有对应文案的动作回落到帧的 title", () => {
		const req = {
			...base,
			id: "cfm_2",
			oryn: { action: "launch_rocket", targetLabel: "x" },
		};
		const { container } = card(req);
		expect(container.querySelector("h3")?.textContent).toBe(base.title);
	});

	it("标题里没有对象名、说明只是复述标题时不再写一遍", () => {
		const req = {
			...base,
			id: "cfm_same",
			oryn: {
				action: "update_profile",
				targetLabel: "研究员",
				card: {
					kind: "update_profile",
					object: "研究员",
					facts: [{ key: "duties", value: "看告警" }],
				},
			},
		};
		card(req);
		expect(screen.getByText("看告警")).toBeInTheDocument();
		expect(screen.queryByTestId("confirm-card-line")).toBeNull();
	});

	it("结构化卡面：一句中文说明（时刻按本地时区）、原因、截止、键值与可折叠的详情", () => {
		const at = Date.now() + 3_600_000;
		const req = {
			...base,
			id: "cfm_3",
			title: 'Create schedule "检查备份"?',
			message: "The assistant wants to create the schedule …",
			oryn: {
				action: "set_schedule",
				targetLabel: "检查备份",
				card: {
					kind: "schedule_create",
					object: "检查备份",
					at,
					deadline: at,
					reason: "unattended",
					facts: [{ key: "mode", value: "thread" }],
					params: "look at the backup",
				},
			},
		};
		const { container } = card(req);
		expect(screen.getByTestId("confirm-card-line")).toHaveTextContent(
			`新建定时「检查备份」，${formatDateTime(at)} 运行一次`,
		);
		expect(screen.getByTestId("confirm-card-reason")).toHaveTextContent(
			"这一轮是自动发起的",
		);
		expect(screen.getByTestId("confirm-card-deadline")).toHaveTextContent(
			`${formatShortDateTime(at)} 前批准有效`,
		);
		expect(container.querySelector("dd")).toHaveTextContent("在这个对话里运行");
		const details = screen.getByTestId("confirm-card-details");
		expect(details.tagName).toBe("DETAILS");
		expect(details).toHaveTextContent("look at the backup");
		expect(screen.getByRole("button", { name: "允许" })).toBeEnabled();
	});

	it("api_call 卡：标题与说明都是中文（操作名来自控制面的中文名），带代码的说明显示译文，没有英文正文", () => {
		const req = {
			...base,
			id: "cfm_api",
			title: "Delete the project · 官网?",
			message:
				"If the project has an Oryn-hosted repository, that repository is the only copy and is deleted permanently.",
			oryn: {
				action: "api_call",
				targetLabel: "删除项目 · 官网",
				card: {
					kind: "api_call",
					object: "删除项目 · 官网",
					reason: "api_sensitive",
					facts: [
						{ key: "request", value: "DELETE /api/v1/projects/prj_1" },
						{
							key: "note",
							value:
								"If the project has an Oryn-hosted repository, that repository is the only copy and is deleted permanently.",
							code: "deleteProject",
						},
					],
				},
			},
		};
		const { container } = card(req);
		expect(container.querySelector("h3")?.textContent).toBe(
			"允许 Bot 执行「删除项目 · 官网」？",
		);
		const dialog = screen.getByRole("dialog");
		expect(dialog).toHaveTextContent("会被永久删除");
		expect(dialog).not.toHaveTextContent("Oryn-hosted");
		// 请求地址只在详情里，先收着，不看也能批
		const details = screen.getByTestId("confirm-card-request");
		expect(details).not.toHaveAttribute("open");
		expect(details).toHaveTextContent("DELETE /api/v1/projects/prj_1");
		expect(container.querySelector("dl")).not.toHaveTextContent("DELETE");
		expect(screen.getByRole("button", { name: /^允许/ })).toBeEnabled();
	});

	/** 接口操作的卡：`args` 是打码后的全部参数，`rows` 是列出来的键值，`params` 是放进「内容」的长参数。 */
	const apiCard = (
		id: string,
		args: unknown,
		rows: { key: string; value: string }[],
		params?: string,
	) => ({
		...base,
		id,
		title: "修改项目设置 · 官网？",
		message: "说明",
		oryn: {
			action: "api_call",
			card: {
				kind: "api_call",
				object: "修改项目设置 · 官网",
				reason: "api_condition",
				params,
				facts: [
					{
						key: "request",
						value: `PATCH /api/v1/projects/prj_1\n\n${JSON.stringify(args, null, 2)}`,
					},
					...rows,
				],
			},
		},
	});
	const button = (name: RegExp) => screen.queryByRole("button", { name });

	it("api_call 卡带参数：只列键值，JSON 与地址收在详情里；参数少的不用看也能批", () => {
		const { container } = card(
			apiCard("cfm_short", { body: { shallowClone: true } }, [
				{ key: "浅克隆", value: "是" },
			]),
		);
		expect(container.querySelector("dl")?.textContent).toBe("浅克隆是");
		expect(screen.queryByTestId("confirm-card-details")).toBeNull();
		const raw = screen.getByTestId("confirm-card-request");
		expect(raw).not.toHaveAttribute("open");
		expect(raw).toHaveTextContent("shallowClone");
		expect(button(/^允许/)).toBeEnabled();
	});

	it("原始参数长的要先看全文才能批，不管列成键值后还剩多长", () => {
		const args = Object.fromEntries(
			Array.from({ length: 12 }, (_, i) => [`k${i}`, i]),
		);
		card(apiCard("cfm_rows", args, [{ key: "名字", value: "x" }]));
		expect(button(/^允许/)).toBeNull();
		fireEvent.click(button(/看全文/) as HTMLElement);
		expect(screen.getByTestId("confirm-card-request")).toHaveAttribute("open");
		expect(button(/^允许/)).toBeInTheDocument();
	});

	it("长参数在「内容」里：看全文打开它，里面不再折一段", () => {
		const script = Array.from({ length: 200 }, (_, i) => `第 ${i} 行`).join(
			"\n",
		);
		card(
			apiCard(
				"cfm_script",
				{ setupScript: script },
				[],
				`初始化脚本：\n${script}`,
			),
		);
		const content = screen.getByTestId("confirm-card-details");
		expect(content.querySelector("summary")).toHaveTextContent("内容");
		expect(content).not.toHaveAttribute("open");
		expect(content).not.toHaveTextContent("PATCH");
		expect(content.querySelector(".md-code")).not.toBeNull();
		expect(content.querySelector("[data-folded]")).toBeNull();
		expect(button(/^允许/)).toBeNull();
		fireEvent.click(button(/看全文/) as HTMLElement);
		expect(content).toHaveAttribute("open");
		expect(button(/^允许/)).toBeInTheDocument();
	});

	it("过了批准截止：写明作废，不能再批", () => {
		const past = Date.now() - 60_000;
		const req = {
			...base,
			id: "cfm_4",
			oryn: {
				action: "set_schedule",
				targetLabel: "x",
				card: {
					kind: "schedule_create",
					object: "x",
					at: past,
					deadline: past,
				},
			},
		};
		card(req);
		expect(screen.getByTestId("confirm-card-deadline")).toHaveTextContent(
			"这张卡作废了",
		);
		expect(screen.getByRole("button", { name: "允许" })).toBeDisabled();
	});

	it("改配置文件：显示打码后的前后对比，改过的密钥标「已更改」", () => {
		const req = {
			...base,
			id: "cfm_5",
			oryn: {
				action: "api_call",
				targetLabel: "mcp.json",
				card: {
					kind: "config_put",
					object: "mcp.json",
					reason: "agent_config",
					diff: {
						path: "mcp.json",
						unified:
							'@@ -1,3 +1,3 @@\n {\n-  "token": "***"\n+  "token": "*** (changed)"\n }\n',
						beforeBytes: 20,
						afterBytes: 20,
					},
				},
			},
		};
		card(req);
		// 要做什么卡头已经写了，不再说第二遍
		expect(screen.getByRole("heading")).toHaveTextContent("mcp.json");
		expect(screen.queryByTestId("confirm-card-line")).toBeNull();
		const diff = screen.getByTestId("confirm-card-diff");
		expect(
			within(diff).getByRole("button", { name: "「mcp.json」的说明" }),
		).toBeInTheDocument();
		expect(diff).toHaveTextContent('"token": "*** （已更改）"');
	});
});

describe("UiRequestCard：全局助手的 MCP 授权卡（M43）", () => {
	const req = {
		type: "extension_ui_request",
		id: "cfm_mcp",
		method: "confirm",
		title: 'Authorize MCP server "notion"?',
		message: "Authorize https://mcp.notion.com/mcp in Oryn.",
		oryn: {
			action: "request_mcp_authorization",
			targetLabel: "notion",
			mcpKey: "o3f1c2a9b8e7d6054",
			serverUrl: "https://mcp.notion.com/mcp",
		},
	} as const;
	const AUTHORIZE_URL = "https://auth.example.com/oauth/authorize?state=x";

	const LOOPBACK =
		"http://127.0.0.1:47823/oryn/mcp/oauth/callback/o3f1c2a9b8e7d6054";

	/** `manual` 为真时 authorize 回手动回调结果，`/callback` 记下请求体并回 200。 */
	function mcpCard(manual = false) {
		vi.mocked(sendAskAnswer).mockClear();
		const calls: string[] = [];
		const bodies: unknown[] = [];
		const open = vi.fn<Window["open"]>(() => null);
		vi.stubGlobal("open", open);
		vi.stubGlobal(
			"fetch",
			vi.fn(async (input: Request) => {
				const path = new URL(input.url).pathname;
				calls.push(`${input.method} ${path}`);
				if (path.endsWith("/callback")) {
					bodies.push(await input.json());
					return Response.json({});
				}
				return Response.json({
					authorizeUrl: AUTHORIZE_URL,
					redirectUri: manual
						? LOOPBACK
						: "https://oryn.example.com/api/v1/public/mcp/oauth/callback",
					manual,
				});
			}),
		);
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		const view = render(
			<QueryClientProvider client={qc}>
				<UiRequestCard threadId="T-ui" req={req} queued={0} />
			</QueryClientProvider>,
		);
		return { view, calls, bodies, open };
	}

	it("标题用语言包文案，显示服务器地址与三个按钮", () => {
		const { view } = mcpCard();
		expect(view.container.querySelector("h3")?.textContent).toBe(
			"授权 MCP 服务器「notion」",
		);
		expect(screen.getByTestId("mcp-auth-card")).toHaveTextContent(
			"https://mcp.notion.com/mcp",
		);
		for (const name of ["去授权", "我已完成", "取消"])
			expect(screen.getByRole("button", { name })).toBeInTheDocument();
		// 不再是通用的「是 / 否」
		expect(screen.queryByRole("button", { name: "是" })).toBeNull();
		vi.unstubAllGlobals();
	});

	it("去授权：用 mcpKey 调 authorize 并打开返回的地址，不作答", async () => {
		const { calls, open } = mcpCard();
		fireEvent.click(screen.getByRole("button", { name: "去授权" }));
		await waitFor(() =>
			expect(open).toHaveBeenCalledWith(AUTHORIZE_URL, "_blank", "noopener"),
		);
		expect(calls).toEqual([
			"POST /api/v1/mcp/oauth/o3f1c2a9b8e7d6054/authorize",
		]);
		expect(sendAskAnswer).not.toHaveBeenCalled();
		vi.unstubAllGlobals();
	});

	it("去授权得到手动回调：弹出粘贴回调链接对话框，提交后关闭，不作答", async () => {
		const { calls, bodies, open } = mcpCard(true);
		fireEvent.click(screen.getByRole("button", { name: "去授权" }));
		await waitFor(() => expect(open).toHaveBeenCalledTimes(1));
		const dialog = await screen.findByTestId("mcp-oauth-manual");
		expect(screen.getByTestId("mcp-oauth-manual-redirect")).toHaveTextContent(
			LOOPBACK,
		);
		// 关掉后卡片里能重新打开
		fireEvent.click(
			within(screen.getByRole("dialog", { name: "粘贴回调链接" })).getByRole(
				"button",
				{ name: "取消" },
			),
		);
		await waitFor(() =>
			expect(screen.queryByTestId("mcp-oauth-manual")).toBeNull(),
		);
		fireEvent.click(screen.getByRole("button", { name: "粘贴回调链接" }));
		const again = await screen.findByTestId("mcp-oauth-manual");
		const link = `${LOOPBACK}?code=c&state=s`;
		fireEvent.change(within(again).getByLabelText("回调链接"), {
			target: { value: link },
		});
		fireEvent.click(screen.getByRole("button", { name: "完成授权" }));
		await waitFor(() =>
			expect(screen.queryByTestId("mcp-oauth-manual")).toBeNull(),
		);
		expect(calls).toEqual([
			"POST /api/v1/mcp/oauth/o3f1c2a9b8e7d6054/authorize",
			"POST /api/v1/mcp/oauth/o3f1c2a9b8e7d6054/callback",
		]);
		expect(bodies).toEqual([{ callbackUrl: link }]);
		expect(dialog).not.toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "粘贴回调链接" })).toBeNull();
		expect(sendAskAnswer).not.toHaveBeenCalled();
		vi.unstubAllGlobals();
	});

	it("我已完成作答 true，取消作答 false", () => {
		const { view, calls } = mcpCard();
		fireEvent.click(screen.getByRole("button", { name: "我已完成" }));
		expect(sendAskAnswer).toHaveBeenLastCalledWith("T-ui", {
			type: "extension_ui_response",
			id: "cfm_mcp",
			confirmed: true,
		});
		view.unmount();
		mcpCard();
		fireEvent.click(screen.getByRole("button", { name: "取消" }));
		expect(sendAskAnswer).toHaveBeenLastCalledWith("T-ui", {
			type: "extension_ui_response",
			id: "cfm_mcp",
			confirmed: false,
		});
		expect(sendAskAnswer).toHaveBeenCalledTimes(1);
		expect(calls).toEqual([]);
		vi.unstubAllGlobals();
	});
});

describe("UiRequestCard：重设计的 ask/form 卡片与 HTML/SVG/图片支持", () => {
	it("从运行中的 ask 工具还原完整 HTML（含内联 SVG、图片、选项拆分、number 与校验）并按规范回传 formData", () => {
		vi.mocked(sendAskAnswer).mockClear();
		resetThreadStores();
		getThreadStore("T-ui")
			.getState()
			.apply([
				{
					type: "frame",
					frame: {
						type: "tool_execution_start",
						toolCallId: "tc_ask_1",
						toolName: "ask",
						args: {
							html: `<form>
								<p>Sessions live in memory and are lost on restart.</p>
								<svg viewBox="0 0 100 30" aria-label="拓扑图"><rect x="1" y="1" width="98" height="28" fill="var(--surface)" stroke="var(--accent)" /></svg>
								<img src="https://example.com/mock.png" alt="参考截图">
								<fieldset>
									<legend>Session store</legend>
									<label><input type="radio" name="store" value="sqlite" checked> SQLite: one file, no new service</label>
									<label><input type="radio" name="store" value="redis"> Redis: shared across instances, needs ops</label>
								</fieldset>
								<label>Session lifetime (days) <input type="number" name="ttl_days" value="30" min="1" required></label>
							</form>`,
						},
					},
				},
			]);

		const { container } = card({
			type: "extension_ui_request",
			id: "f1",
			method: "form",
			sections: [
				{
					title: [{ text: "Session store" }],
					blocks: [
						{
							kind: "field",
							field: {
								kind: "choice",
								name: "store",
								multi: false,
								select: false,
								other: true,
								label: [],
								required: false,
								options: [
									{
										value: "sqlite",
										label: [{ text: "SQLite: one file, no new service" }],
										checked: true,
										disabled: false,
									},
									{
										value: "redis",
										label: [
											{ text: "Redis: shared across instances, needs ops" },
										],
										checked: false,
										disabled: false,
									},
								],
							},
						},
					],
				},
				{
					title: [],
					blocks: [
						{
							kind: "field",
							field: {
								kind: "text",
								name: "ttl_days",
								type: "number",
								multiline: false,
								label: [{ text: "Session lifetime (days)" }],
								value: "30",
								placeholder: "",
								required: true,
								min: 1,
								rows: 1,
							},
						},
					],
				},
			],
		});

		expect(screen.getByTestId("ask-form")).toHaveAttribute(
			"data-ask-source",
			"html",
		);
		// 内联 SVG 与图片都已渲染
		expect(container.querySelector("svg.ask-svg-graphic")).not.toBeNull();
		expect(container.querySelector('img[alt="参考截图"]')).not.toBeNull();
		// 选项标题与说明拆分清晰
		expect(screen.getByText("SQLite")).toBeVisible();
		expect(screen.getByText("one file, no new service")).toBeVisible();

		// 切换到 Redis 并输入越界值：输入时即时提示，但不再阻断提交（对齐 omp 19.2.0）
		fireEvent.click(screen.getByText("Redis"));
		const ttlInput = screen.getByLabelText(/Session lifetime/);
		fireEvent.change(ttlInput, { target: { value: "0" } });
		expect(screen.getByRole("alert")).toHaveTextContent("不能小于 1");

		fireEvent.click(screen.getByRole("button", { name: "提交" }));
		expect(sendAskAnswer).toHaveBeenCalledWith("T-ui", {
			type: "extension_ui_response",
			id: "f1",
			formData: { store: "redis", ttl_days: "0" },
		});

		// 改成合法值后提示消失，再次提交回传最新值
		vi.mocked(sendAskAnswer).mockClear();
		fireEvent.change(ttlInput, { target: { value: "14" } });
		expect(screen.queryByRole("alert")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "提交" }));
		expect(sendAskAnswer).toHaveBeenCalledWith("T-ui", {
			type: "extension_ui_response",
			id: "f1",
			formData: { store: "redis", ttl_days: "14" },
		});
	});

	it("原生 omp 19.2.0 { method: 'form', html } 帧直接解析渲染并按规范回传 data", () => {
		card({
			type: "extension_ui_request",
			id: "f-html",
			method: "form",
			html: `<form>
				<fieldset>
					<legend>Deploy target</legend>
					<label><input type="radio" name="env" value="staging" checked> Staging</label>
					<label><input type="radio" name="env" value="prod"> Prod</label>
				</fieldset>
			</form>`,
		});
		expect(screen.getByTestId("ask-form")).toHaveAttribute(
			"data-ask-source",
			"html",
		);
		fireEvent.click(screen.getByText("Prod"));
		fireEvent.click(screen.getByRole("button", { name: "提交" }));
		expect(sendAskAnswer).toHaveBeenCalledWith("T-ui", {
			type: "extension_ui_response",
			id: "f-html",
			data: { env: "prod" },
		});
	});

	it("外面已写明是谁在问时，表单不再有标题栏；还有别的在排队时留着写几件", () => {
		const req: ExtensionUiRequest = {
			type: "extension_ui_request",
			id: "f-titled",
			method: "form",
			html: '<form><label>名字 <input name="n"></label></form>',
		};
		const at = (queued: number) => (
			<QueryClientProvider client={new QueryClient()}>
				<UiRequestCard threadId="T-ui" req={req} queued={queued} titled />
			</QueryClientProvider>
		);
		const { rerender } = render(at(0));
		expect(screen.getByRole("dialog", { name: "请填写" })).toBeInTheDocument();
		expect(screen.queryByText("请填写")).toBeNull();
		rerender(at(2));
		expect(screen.getByText("请填写")).toBeInTheDocument();
		expect(screen.getByText("另有 2 个待答")).toBeInTheDocument();
	});
});
