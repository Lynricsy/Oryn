/**
 * 设置 → Agent → 模型角色：上下移与拖动改 `cycleOrder`；模型写 `modelRoles`、显示名写 `modelTags.<role>.name`；
 * 新建 / 删除自定义 role；头像写 role 头像接口；config.yml 里的注释保留。
 */
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ModelCatalog } from "../../../api/model-catalog-queries";
import { fallbackEntryIssue } from "../../../components/settings/FallbackChainList";
import { readConfigDoc } from "../../../lib/omp-config";
import { answerConfirm } from "../../../test/confirm";
import { pickAvatarGlyph } from "../../../test/glyph-picker";
import { agentFetch, home, renderPage, resetHome } from "./agent-config-mock";
import RolesPage, {
	inheritedChain,
	knownRoles,
	moveRole,
	rolesConfig,
} from "./RolesPage";

vi.mock("../../../components/editor/CodeEditor", () => ({
	default: () => null,
}));

let rolePuts: unknown[] = [];
/** 置为 true 时下一次 config.yml PUT 挂起，直到调用 `releasePut`（模拟写入往返未返回）。 */
let holdNextPut = false;
let releasePut: () => void = () => {};

/** 在 omp-home 文件接口之外补上 role 头像与模型目录。 */
const fetchMock = vi.fn(
	async (input: RequestInfo | URL, init?: RequestInit) => {
		const req =
			input instanceof Request
				? input
				: new Request(new URL(String(input), "http://x"), init);
		const url = new URL(req.url, "http://x");
		if (url.pathname === "/api/v1/settings/role-identities") {
			if (req.method === "PUT") {
				const body = (await req.json()) as { role: string };
				rolePuts.push(body);
				return Response.json({ ...body, inCycle: true });
			}
			return Response.json({
				roles: [
					{ role: "smol", inCycle: true },
					{ role: "default", inCycle: true },
					{ role: "slow", inCycle: true },
					{ role: "gone", inCycle: false, avatarIcon: "🦊" },
				],
			});
		}
		if (url.pathname === "/api/v1/models/catalog")
			return Response.json({
				models: [
					{
						provider: "openai",
						id: "gpt-5",
						selector: "openai/gpt-5",
						name: "GPT-5",
						kind: "chat",
						thinking: ["low", "medium", "high"],
					},
					{
						provider: "r",
						id: "auto-router:low",
						selector: "r/auto-router:low",
						name: "Auto Router Low",
						kind: "chat",
						thinking: ["low", "high"],
					},
				],
				fetchedAt: 1,
				stale: false,
			});
		if (
			holdNextPut &&
			req.method === "PUT" &&
			url.pathname.endsWith("/config.yml")
		) {
			holdNextPut = false;
			await new Promise<void>((resolve) => {
				releasePut = resolve;
			});
		}
		return agentFetch(input, init);
	},
);

function lastConfig(): Record<string, unknown> | undefined {
	const put = home.puts.filter((p) => p.path === "config.yml").at(-1);
	return put ? readConfigDoc(put.body).toJS() : undefined;
}

function roleRow(role: string): HTMLElement {
	const li = document.querySelector<HTMLElement>(`li[data-role="${role}"]`);
	if (!li) throw new Error(`no row ${role}`);
	return li;
}

beforeEach(() => {
	resetHome({});
	rolePuts = [];
	holdNextPut = false;
	vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

describe("RolesPage", () => {
	it("标注作用范围；下移「快速」：PUT config.yml 的 cycleOrder 随之改变", async () => {
		renderPage(<RolesPage />);
		expect(
			screen.getByText("保存后写进 config.yml，下发到 orb，也下发给全局助手。"),
		).toBeInTheDocument();
		const down = await screen.findByRole("button", { name: "下移 快速" });
		await waitFor(() => expect(down).toBeEnabled());
		expect(screen.getByRole("button", { name: "上移 快速" })).toBeDisabled();
		fireEvent.click(down);
		await waitFor(() =>
			expect(lastConfig()).toEqual({
				cycleOrder: ["default", "smol", "slow"],
			}),
		);
	});

	it("首次写入返回前连点两次「下移 快速」：两次都在最新顺序上生效，快速到末位", async () => {
		renderPage(<RolesPage />);
		const down = await screen.findByRole("button", { name: "下移 快速" });
		await waitFor(() => expect(down).toBeEnabled());
		holdNextPut = true;
		fireEvent.click(down);
		await waitFor(() => expect(holdNextPut).toBe(false));
		// 第一次 PUT 未返回：界面仍是旧顺序，按钮仍可点
		fireEvent.click(down);
		releasePut();
		await waitFor(() =>
			expect(home.puts.filter((p) => p.path === "config.yml")).toHaveLength(2),
		);
		expect(lastConfig()).toEqual({ cycleOrder: ["default", "slow", "smol"] });
	});

	it("首次写入返回前拖动：按目标行的 role 在最新顺序里定位", async () => {
		renderPage(<RolesPage />);
		const down = await screen.findByRole("button", { name: "下移 快速" });
		await waitFor(() => expect(down).toBeEnabled());
		holdNextPut = true;
		fireEvent.click(down);
		await waitFor(() => expect(holdNextPut).toBe(false));
		// 界面仍是 smol、default、slow；最新顺序已是 default、smol、slow。把 slow 拖到 default 上
		fireEvent.dragStart(roleRow("slow"));
		fireEvent.dragOver(roleRow("default"));
		fireEvent.drop(roleRow("default"));
		releasePut();
		await waitFor(() =>
			expect(home.puts.filter((p) => p.path === "config.yml")).toHaveLength(2),
		);
		expect(lastConfig()).toEqual({ cycleOrder: ["slow", "default", "smol"] });
	});

	it("拖动排序：把「快速」拖到「思考」上，写回 cycleOrder，保留注释", async () => {
		home.files["config.yml"] =
			"# 我的配置\ncycleOrder: [smol, default, slow] # 轮换\n";
		renderPage(<RolesPage />);
		await waitFor(() =>
			expect(screen.getByRole("button", { name: "下移 快速" })).toBeEnabled(),
		);
		const handle = roleRow("smol");
		expect(handle).toHaveAttribute("draggable", "true");
		fireEvent.dragStart(handle);
		fireEvent.dragOver(roleRow("slow"));
		fireEvent.drop(roleRow("slow"));
		await waitFor(() =>
			expect(lastConfig()).toEqual({
				cycleOrder: ["default", "slow", "smol"],
			}),
		);
		const body = home.puts.at(-1)?.body ?? "";
		expect(body).toContain("# 我的配置");
		expect(body).toContain("# 轮换");
	});

	it("模型与显示名：选择器选中即提交，写 modelRoles 与 modelTags", async () => {
		renderPage(<RolesPage />);
		fireEvent.click(await screen.findByRole("button", { name: "设置 默认" }));
		const model = screen.getByRole("button", { name: "默认 的模型" });
		await waitFor(() => expect(model).toBeEnabled());
		expect(model).toHaveAttribute("aria-haspopup", "dialog");
		fireEvent.click(model);
		const gpt = await waitFor(() => {
			const el = document.querySelector<HTMLElement>(
				'[data-model-picker] button[data-model="openai/gpt-5"]',
			);
			if (!el) throw new Error("no gpt-5 row");
			return el;
		});
		fireEvent.click(gpt);
		// 触发按钮显示目录里的名字与选择器
		await waitFor(() => expect(model).toHaveTextContent("GPT-5"));
		expect(model).toHaveTextContent("openai/gpt-5");
		await waitFor(() =>
			expect(lastConfig()).toEqual({
				modelRoles: { default: "openai/gpt-5" },
			}),
		);
		const name = screen.getByLabelText("default 的显示名");
		fireEvent.change(name, { target: { value: "主力" } });
		fireEvent.keyDown(name, { key: "Enter" });
		await waitFor(() =>
			expect(lastConfig()).toEqual({
				modelRoles: { default: "openai/gpt-5" },
				modelTags: { default: { name: "主力" } },
			}),
		);
		expect(roleRow("default")).toHaveTextContent("主力");
	});

	it("模型模式：通配与 :level 后缀经「使用 …」原样提交；清除写空", async () => {
		home.files["config.yml"] = "modelRoles:\n  default: openai/gpt-5\n";
		renderPage(<RolesPage />);
		fireEvent.click(await screen.findByRole("button", { name: "设置 默认" }));
		const model = screen.getByRole("button", { name: "默认 的模型" });
		await waitFor(() => expect(model).toBeEnabled());
		fireEvent.click(model);
		const search = await screen.findByRole("textbox", {
			name: "搜索或输入模型模式（provider/id、通配、@角色）",
		});
		fireEvent.change(search, { target: { value: "anthropic/*:high" } });
		fireEvent.click(
			screen.getByRole("button", { name: /^使用 anthropic\/\*:high/ }),
		);
		await waitFor(() =>
			expect(lastConfig()).toEqual({
				modelRoles: { default: "anthropic/*:high" },
			}),
		);
		expect(model).toHaveTextContent("anthropic/*:high");
		fireEvent.click(screen.getByRole("button", { name: "清除默认 的模型" }));
		await waitFor(() => expect(lastConfig()).toEqual({}));
	});

	it("思考级别：`:level` 后缀仍选中模型行，检视栏改级别写回后缀；直接选模型行去掉后缀", async () => {
		home.files["config.yml"] = "modelRoles:\n  default: openai/gpt-5:high\n";
		renderPage(<RolesPage />);
		fireEvent.click(await screen.findByRole("button", { name: "设置 默认" }));
		const model = screen.getByRole("button", { name: "默认 的模型" });
		await waitFor(() => expect(model).toBeEnabled());
		fireEvent.click(model);
		const levels = await screen.findByRole("radiogroup", { name: "思考级别" });
		expect(
			document.querySelector(
				'[data-model-picker] button[data-model="openai/gpt-5"]',
			),
		).toHaveAttribute("aria-current");
		expect(
			within(levels).getByRole("radio", { checked: true }),
		).toHaveTextContent("高");
		fireEvent.click(within(levels).getByRole("radio", { name: /^低/ }));
		await waitFor(() =>
			expect(lastConfig()).toEqual({
				modelRoles: { default: "openai/gpt-5:low" },
			}),
		);
		fireEvent.click(model);
		const gpt = await waitFor(() => {
			const el = document.querySelector<HTMLElement>(
				'[data-model-picker] button[data-model="openai/gpt-5"]',
			);
			if (!el) throw new Error("no gpt-5 row");
			return el;
		});
		fireEvent.click(gpt);
		await waitFor(() =>
			expect(lastConfig()).toEqual({
				modelRoles: { default: "openai/gpt-5" },
			}),
		);
	});

	it("思考级别：目录 id 字面以档位名结尾时整串是模型，改级别在其后追加", async () => {
		home.files["config.yml"] = "modelRoles:\n  default: r/auto-router:low\n";
		renderPage(<RolesPage />);
		fireEvent.click(await screen.findByRole("button", { name: "设置 默认" }));
		const model = screen.getByRole("button", { name: "默认 的模型" });
		await waitFor(() => expect(model).toBeEnabled());
		fireEvent.click(model);
		// 目录读到之前还认不出字面 id，等它读到
		await waitFor(() =>
			expect(
				document.querySelector(
					'[data-model-picker] button[data-model="r/auto-router:low"]',
				),
			).toHaveAttribute("aria-current"),
		);
		const levels = screen.getByRole("radiogroup", { name: "思考级别" });
		expect(within(levels).queryByRole("radio", { checked: true })).toBeNull();
		fireEvent.click(within(levels).getByRole("radio", { name: /^高/ }));
		await waitFor(() =>
			expect(lastConfig()).toEqual({
				modelRoles: { default: "r/auto-router:low:high" },
			}),
		);
		// 回显：仍选中字面 id 的模型行，级别勾在「高」
		fireEvent.click(model);
		await waitFor(() =>
			expect(
				within(screen.getByRole("radiogroup", { name: "思考级别" })).getByRole(
					"radio",
					{ checked: true },
				),
			).toHaveTextContent("高"),
		);
		expect(
			document.querySelector(
				'[data-model-picker] button[data-model="r/auto-router:low"]',
			),
		).toHaveAttribute("aria-current");
	});

	it("失败回退链：从目录选、手填、上移、移除；写 retry.fallbackChains.<role>，删空时删除键并保留其余配置", async () => {
		home.files["config.yml"] = "# 我的配置\nretry:\n  maxRetries: 3 # 次数\n";
		renderPage(<RolesPage />);
		fireEvent.click(await screen.findByRole("button", { name: "设置 默认" }));
		const dialog = await screen.findByRole("dialog", { name: "设置 默认" });
		expect(
			within(dialog).getByText(
				"逗号分隔：按顺序选第一个可用的模型（不是请求失败后的回退）。",
				{ exact: false },
			),
		).toBeInTheDocument();
		expect(within(dialog).getByTestId("fallback-note")).toHaveTextContent(
			"未设置：失败时只在当前模型上重试，不换模型。",
		);
		const add = within(dialog).getByRole("button", {
			name: "为 默认 添加回退模型",
		});
		await waitFor(() => expect(add).toBeEnabled());

		// 从目录选
		fireEvent.click(add);
		const gpt = await waitFor(() => {
			const el = document.querySelector<HTMLElement>(
				'[data-model-picker] button[data-model="openai/gpt-5"]',
			);
			if (!el) throw new Error("no gpt-5 row");
			return el;
		});
		fireEvent.click(gpt);
		await waitFor(() =>
			expect(lastConfig()).toEqual({
				retry: { maxRetries: 3, fallbackChains: { default: ["openai/gpt-5"] } },
			}),
		);

		// 手填不在目录里的模型：给警告，照样保存
		fireEvent.click(add);
		const search = await screen.findByRole("textbox", {
			name: "搜索或输入模型模式（provider/id、通配、@角色）",
		});
		fireEvent.change(search, { target: { value: "acme/never-heard" } });
		fireEvent.click(
			screen.getByRole("button", { name: /^使用 acme\/never-heard/ }),
		);
		await waitFor(() =>
			expect(lastConfig()).toMatchObject({
				retry: {
					fallbackChains: { default: ["openai/gpt-5", "acme/never-heard"] },
				},
			}),
		);
		const unknown = await waitFor(() => {
			const el = dialog.querySelector<HTMLElement>(
				'li[data-fallback="acme/never-heard"]',
			);
			if (!el) throw new Error("no row");
			return el;
		});
		expect(unknown).toHaveTextContent(
			"模型目录里没有这个模型，运行时会跳过它。",
		);
		expect(
			dialog.querySelector('li[data-fallback="openai/gpt-5"]'),
		).not.toHaveTextContent("模型目录里没有");

		// 上移
		fireEvent.click(
			within(dialog).getByRole("button", { name: "上移 acme/never-heard" }),
		);
		await waitFor(() =>
			expect(lastConfig()).toMatchObject({
				retry: {
					fallbackChains: { default: ["acme/never-heard", "openai/gpt-5"] },
				},
			}),
		);

		// 全部移除：删掉键，retry 的其余键与注释保留
		fireEvent.click(
			within(dialog).getByRole("button", { name: "移除 acme/never-heard" }),
		);
		await waitFor(() =>
			expect(
				within(dialog).queryByRole("button", {
					name: "移除 acme/never-heard",
				}),
			).toBeNull(),
		);
		fireEvent.click(
			within(dialog).getByRole("button", { name: "移除 openai/gpt-5" }),
		);
		await waitFor(() =>
			expect(lastConfig()).toEqual({ retry: { maxRetries: 3 } }),
		);
		const body = home.puts.at(-1)?.body ?? "";
		expect(body).toContain("# 我的配置");
		expect(body).toContain("# 次数");
	});

	it("失败回退链：其他对话角色沿用「默认」的链；@role 在对话角色里给警告；空列表显示为不回退", async () => {
		home.files["config.yml"] =
			'retry:\n  fallbackChains:\n    default: [openai/gpt-5]\n    slow: []\n    smol: ["@ghost"]\n';
		renderPage(<RolesPage />);
		fireEvent.click(await screen.findByRole("button", { name: "设置 思考" }));
		let dialog = await screen.findByRole("dialog", { name: "设置 思考" });
		expect(within(dialog).getByTestId("fallback-note")).toHaveTextContent(
			"config.yml 里是空列表：不回退，也不沿用「默认」角色的回退链。",
		);
		fireEvent.click(
			within(dialog)
				.getAllByRole("button", { name: "关闭" })
				.at(-1) as HTMLElement,
		);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

		fireEvent.click(screen.getByRole("button", { name: "设置 快速" }));
		dialog = await screen.findByRole("dialog", { name: "设置 快速" });
		expect(within(dialog).queryByTestId("fallback-note")).toBeNull();
		expect(
			dialog.querySelector('li[data-fallback="@ghost"]'),
		).toHaveTextContent("会话请求失败时不展开 @role");
		fireEvent.click(
			within(dialog)
				.getAllByRole("button", { name: "关闭" })
				.at(-1) as HTMLElement,
		);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

		fireEvent.click(screen.getByRole("button", { name: "设置 视觉" }));
		dialog = await screen.findByRole("dialog", { name: "设置 视觉" });
		expect(within(dialog).getByTestId("fallback-note")).toHaveTextContent(
			"未设置，沿用「默认」角色的回退链：openai/gpt-5",
		);
	});

	it("新建自定义 role 加到轮换末尾；删除时清掉 cycleOrder、modelRoles 与 modelTags", async () => {
		home.files["config.yml"] =
			"modelRoles:\n  review: openai/gpt-5\nmodelTags:\n  review:\n    name: 审查\nretry:\n  fallbackChains:\n    review: [openai/gpt-5]\n";
		renderPage(<RolesPage />);
		// 只在 modelRoles 里的自定义 role 列在「其他角色」，可加入轮换
		const others = await screen.findByTestId("roles-others");
		expect(within(others).getByText("审查")).toBeInTheDocument();

		const create = screen.getByRole("button", { name: "新建角色" });
		await waitFor(() => expect(create).toBeEnabled());
		fireEvent.click(create);
		const dialog = await screen.findByRole("dialog");
		const id = within(dialog).getByLabelText(/^角色 ID/);
		fireEvent.change(id, { target: { value: "review" } });
		fireEvent.click(within(dialog).getByRole("button", { name: "创建" }));
		expect(within(dialog).getByText("已有同名条目。")).toBeInTheDocument();
		fireEvent.change(id, { target: { value: "draft" } });
		fireEvent.click(within(dialog).getByRole("button", { name: "创建" }));
		await waitFor(() =>
			expect(lastConfig()).toMatchObject({
				cycleOrder: ["smol", "default", "slow", "draft"],
			}),
		);
		// 新建后直接打开它的设置对话框：先关掉
		const draftDialog = await screen.findByRole("dialog", {
			name: "设置 draft",
		});
		const closes = within(draftDialog).getAllByRole("button", {
			name: "关闭",
		});
		fireEvent.click(closes[closes.length - 1] as HTMLElement);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

		fireEvent.click(screen.getByRole("button", { name: "设置 审查" }));
		const dialogReview = await screen.findByRole("dialog", {
			name: "设置 审查",
		});
		fireEvent.click(
			within(dialogReview).getByRole("button", { name: "删除这个角色" }),
		);
		const asked = await answerConfirm(true);
		expect(asked.title).toBe("删除角色「审查」？");
		expect(asked.danger).toBe(true);
		await waitFor(() =>
			expect(lastConfig()).toEqual({
				cycleOrder: ["smol", "default", "slow", "draft"],
			}),
		);
	});

	it("头像：选字形写 role 头像接口；遗留项可清除头像", async () => {
		renderPage(<RolesPage />);
		fireEvent.click(await screen.findByRole("button", { name: "设置 思考" }));
		pickAvatarGlyph(await screen.findByRole("dialog"), "🦊");
		await waitFor(() =>
			expect(rolePuts).toEqual([{ role: "slow", avatarIcon: "🦊" }]),
		);
		const gone = await waitFor(() => roleRow("gone"));
		fireEvent.click(within(gone).getByRole("button", { name: "清除头像" }));
		await waitFor(() => expect(rolePuts).toHaveLength(2));
		expect(rolePuts[1]).toEqual({ role: "gone" });
	});

	it("config.yml 读取失败：不把还在用的 role 当成遗留头像，重试后照常列出", async () => {
		home.files["config.yml"] = "cycleOrder: [default, gone]\n";
		const real = globalThis.fetch;
		// 头像接口先答完，config.yml 才失败：「没有遗留头像」不是因为头像还没读到
		let avatarsRead = () => {};
		const avatars = new Promise<void>((resolve) => {
			avatarsRead = resolve;
		});
		let down = true;
		vi.stubGlobal(
			"fetch",
			async (input: Request | string, init?: RequestInit) => {
				const url = input instanceof Request ? input.url : input;
				if (down && url.endsWith("/config.yml")) {
					await avatars;
					return Response.json(
						{ code: "internal", message: "boom" },
						{ status: 500 },
					);
				}
				const res = await real(input, init);
				if (url.endsWith("/role-identities")) avatarsRead();
				return res;
			},
		);
		renderPage(<RolesPage />);
		const cycle = within(document.getElementById("role-cycle") as HTMLElement);
		expect(await cycle.findByText("没能读取这部分内容")).toBeInTheDocument();
		expect(screen.queryByText("遗留头像")).toBeNull();
		down = false;
		fireEvent.click(cycle.getByRole("button", { name: "重试" }));
		await waitFor(() => roleRow("gone"));
		expect(screen.queryByText("遗留头像")).toBeNull();
	});

	it("默认思考档位：缺省显示「高」，选别的写 config.yml 的 defaultThinkingLevel 并保留注释", async () => {
		home.files["config.yml"] =
			"# 我的配置\ncycleOrder: [smol, default] # 轮换\n";
		renderPage(<RolesPage />);
		const level = await screen.findByRole("combobox", {
			name: "默认思考档位",
		});
		await waitFor(() => expect(level).toBeEnabled());
		expect(level).toHaveTextContent("高");
		fireEvent.click(level);
		fireEvent.click(await screen.findByRole("option", { name: "超高" }));
		await waitFor(() =>
			expect(lastConfig()).toEqual({
				cycleOrder: ["smol", "default"],
				defaultThinkingLevel: "xhigh",
			}),
		);
		const body = home.puts.at(-1)?.body ?? "";
		expect(body).toContain("# 我的配置");
		expect(body).toContain("# 轮换");
		await waitFor(() => expect(level).toHaveTextContent("超高"));
	});
});

describe("rolesConfig / knownRoles / moveRole", () => {
	it("缺省 cycleOrder；已知 role 依次是轮换、modelRoles 其余键、内置 role", () => {
		const cfg = rolesConfig(
			readConfigDoc("modelRoles:\n  zeta: a/b\n  smol: [x/y, z/w]\n"),
		);
		expect(cfg.cycle).toEqual(["smol", "default", "slow"]);
		expect(cfg.models).toEqual({ zeta: "a/b", smol: "x/y, z/w" });
		expect(knownRoles(cfg).slice(0, 5)).toEqual([
			"smol",
			"default",
			"slow",
			"zeta",
			"vision",
		]);
	});

	it("moveRole：越界收拢，位置不变返回 null", () => {
		expect(moveRole(["a", "b", "c"], "a", 5)).toEqual(["b", "c", "a"]);
		expect(moveRole(["a", "b", "c"], "c", 0)).toEqual(["c", "a", "b"]);
		expect(moveRole(["a", "b"], "a", 0)).toBeNull();
		expect(moveRole(["a", "b"], "x", 0)).toBeNull();
	});

	it("inheritedChain：default、已有链（含空列表）与模型种类角色不沿用", () => {
		const chains = { default: ["a/b", "c/d"], slow: [] };
		expect(inheritedChain("smol", chains)).toEqual(["a/b", "c/d"]);
		expect(inheritedChain("default", chains)).toBeUndefined();
		expect(inheritedChain("slow", chains)).toBeUndefined();
		expect(inheritedChain("web", chains)).toBeUndefined();
		expect(inheritedChain("smol", { default: [] })).toBeUndefined();
	});

	it("fallbackEntryIssue：目录、服务商通配、@role 的判定", () => {
		const catalog = {
			models: [
				{
					provider: "openai",
					id: "gpt-5",
					selector: "openai/gpt-5",
					name: "GPT-5",
					kind: "chat",
				},
			],
			fetchedAt: 1,
			stale: false,
		} as unknown as ModelCatalog;
		const ctx = { catalog, roles: ["smol"], owner: "default" };
		expect(fallbackEntryIssue("openai/gpt-5:high", ctx)).toBeUndefined();
		expect(fallbackEntryIssue("openai/gpt-9", ctx)).toBe("unknownModel");
		expect(fallbackEntryIssue("openai/*", ctx)).toBeUndefined();
		expect(fallbackEntryIssue("acme/*", ctx)).toBe("unknownProvider");
		expect(fallbackEntryIssue("@smol", ctx)).toBe("roleAlias");
		expect(
			fallbackEntryIssue("@smol", { ...ctx, owner: "judge" }),
		).toBeUndefined();
		expect(fallbackEntryIssue("@nope", { ...ctx, owner: "judge" })).toBe(
			"unknownRole",
		);
		expect(
			fallbackEntryIssue("acme/x", { ...ctx, catalog: undefined }),
		).toBeUndefined();
	});
});
