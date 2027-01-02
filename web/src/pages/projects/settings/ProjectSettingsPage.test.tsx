/**
 * 项目设置（M24）：宽屏左导航与重定向、窄屏分组列表；各分组的表单与卡片——概览（基本信息、归档、删除）、
 * 环境（上次初始化、快照与预热、新线程选项与脚本）、Agent（项目级配置、项目记忆）、GitHub、定时任务。
 * fetch 桩与路由见 projects-test-kit。
 */
import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../../api/client";
import i18n from "../../../i18n";
import { answerConfirm } from "../../../test/confirm";
import {
	CORE,
	kit,
	mount,
	ORYN,
	orb,
	resetKit,
	SETUP,
	where,
	writesOnly,
} from "../projects-test-kit";

// 编辑器换成 textarea：这里测 Agent 配置卡片的接线，CodeMirror 本身另有测试
vi.mock("../../../components/editor/CodeEditor", () => ({
	default: ({
		value,
		path,
		onChange,
	}: {
		value: string;
		path: string;
		onChange: (v: string) => void;
	}) => (
		<textarea
			aria-label={`editor:${path}`}
			value={value}
			onChange={(e) => onChange(e.target.value)}
		/>
	),
}));

const OVERVIEW = `/projects/${ORYN.id}/settings/overview`;
const ENV = `/projects/${ORYN.id}/settings/environment`;

const saveEnvForm = () => screen.getByRole("button", { name: "保存" });
const saveBar = () => screen.queryByTestId("save-bar");

let width: number;
beforeEach(() => {
	resetKit();
	width = window.innerWidth;
	window.innerWidth = 1280;
});

afterEach(() => {
	window.innerWidth = width;
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("项目设置：导航", () => {
	it("宽屏打开 /settings 落到概览，左导航 8 组", async () => {
		mount(`/projects/${ORYN.id}/settings`);
		await waitFor(() => expect(where()).toHaveTextContent(OVERVIEW));
		const nav = await screen.findByTestId("project-settings-nav");
		expect(within(nav).getAllByRole("link")).toHaveLength(8);
		expect(within(nav).getByRole("link", { name: "概览" })).toHaveAttribute(
			"aria-current",
			"page",
		);
		expect(
			screen.getByRole("heading", { level: 1, name: "概览" }),
		).toBeInTheDocument();
	});

	it("不认识的分组落到概览", async () => {
		mount(`/projects/${ORYN.id}/settings/bogus`);
		await waitFor(() => expect(where()).toHaveTextContent(OVERVIEW));
	});

	it("窄屏：/settings 是分组列表，点「环境」进入该组", async () => {
		window.innerWidth = 390;
		mount(`/projects/${ORYN.id}/settings`);
		const list = await screen.findByTestId("project-settings-list");
		expect(within(list).getAllByRole("link")).toHaveLength(8);
		expect(screen.queryByTestId("project-settings-nav")).toBeNull();
		fireEvent.click(within(list).getByRole("link", { name: "环境" }));
		await waitFor(() => expect(where()).toHaveTextContent(ENV));
		expect(await screen.findByLabelText(/^初始化脚本/)).toBeInTheDocument();
		expect(screen.queryByTestId("project-settings-list")).toBeNull();
	});
});

describe("项目设置：概览", () => {
	it("编辑后保存：只发改过的字段，面包屑跟着改名", async () => {
		mount(OVERVIEW);
		const name = await screen.findByLabelText("名称");
		fireEvent.change(name, { target: { value: "oryn2" } });
		fireEvent.click(screen.getByRole("button", { name: "保存" }));
		await waitFor(() => expect(kit.writes).toHaveLength(1));
		expect(writesOnly()).toEqual([
			[
				"PATCH",
				`/api/v1/projects/${ORYN.id}`,
				{
					name: "oryn2",
					ifUpdatedAt: ORYN.updatedAt,
				},
			],
		]);
		expect(where()).toHaveTextContent(OVERVIEW);
		const crumbs = screen.getByRole("navigation", { name: "位置" });
		await waitFor(() =>
			expect(
				within(crumbs).getByRole("link", { name: "oryn2" }),
			).toHaveAttribute("href", `/projects/${ORYN.id}`),
		);
	});

	it("没改过没有保存条；改了写明哪几项，同一行的只列一次；「还原」回到服务端值，不发请求", async () => {
		mount(OVERVIEW);
		const name = await screen.findByLabelText("名称");
		expect(saveBar()).toBeNull();
		fireEvent.change(name, { target: { value: "scratch" } });
		fireEvent.click(screen.getByRole("button", { name: "单独设" }));
		fireEvent.change(screen.getByLabelText("名字"), { target: { value: "A" } });
		fireEvent.change(screen.getByLabelText("邮箱"), {
			target: { value: "a@x" },
		});
		expect(saveBar()).toHaveTextContent("名称、提交署名");
		fireEvent.click(screen.getByRole("button", { name: "还原" }));
		expect(screen.getByLabelText("名称")).toHaveValue("oryn");
		expect(screen.queryByLabelText("邮箱")).toBeNull();
		await waitFor(() => expect(saveBar()).toBeNull());
		expect(kit.writes).toEqual([]);
	});

	it("改回原样：保存条收起", async () => {
		mount(OVERVIEW);
		const name = await screen.findByLabelText("名称");
		fireEvent.change(name, { target: { value: "oryn2" } });
		expect(saveBar()).not.toBeNull();
		fireEvent.change(name, { target: { value: "oryn" } });
		await waitFor(() => expect(saveBar()).toBeNull());
	});

	it("没存成：保存条不收，写明原因，写的还在；再点一次存成才收", async () => {
		const send = globalThis.fetch;
		let broken = true;
		vi.stubGlobal("fetch", async (req: Request, init?: RequestInit) =>
			broken && req.method === "PATCH"
				? Response.json(
						{ code: "internal", message: "磁盘满了" },
						{ status: 500 },
					)
				: send(req, init),
		);
		mount(OVERVIEW);
		const name = await screen.findByLabelText("名称");
		fireEvent.change(name, { target: { value: "oryn2" } });
		fireEvent.click(screen.getByRole("button", { name: "保存" }));
		const bar = saveBar() as HTMLElement;
		expect(await within(bar).findByRole("alert")).toBeInTheDocument();
		expect(name).toHaveValue("oryn2");
		broken = false;
		fireEvent.click(screen.getByRole("button", { name: "保存" }));
		await waitFor(() => expect(saveBar()).toBeNull());
		expect(writesOnly()).toHaveLength(1);
	});

	it("提交署名选「单独设」：两项都填才能保存，条里写着为什么不能存", async () => {
		mount(OVERVIEW);
		fireEvent.change(await screen.findByLabelText("基线分支"), {
			target: { value: "dev" },
		});
		fireEvent.click(screen.getByRole("button", { name: "单独设" }));
		expect(saveEnvForm()).toBeDisabled();
		expect(saveBar()).toHaveTextContent("名字和邮箱要一起填");
		fireEvent.change(screen.getByLabelText("名字"), { target: { value: "A" } });
		expect(saveEnvForm()).toBeDisabled();
		fireEvent.change(screen.getByLabelText("邮箱"), {
			target: { value: "a@x" },
		});
		fireEvent.click(saveEnvForm());
		await waitFor(() => expect(kit.writes).toHaveLength(1));
		expect(kit.writes[0]?.body).toEqual({
			baseBranch: "dev",
			gitAuthorName: "A",
			gitAuthorEmail: "a@x",
			ifUpdatedAt: ORYN.updatedAt,
		});
	});

	it("提交署名：删空一项不会自己收起；改回「跟随全局」发空串清除；别处改了跟着变", async () => {
		kit.projects = [
			{ ...ORYN, gitAuthorName: "A", gitAuthorEmail: "a@x" },
			CORE,
		];
		const { refetch } = mount(OVERVIEW);
		const git = await screen.findByLabelText("名字");
		fireEvent.change(git, { target: { value: "" } });
		fireEvent.change(screen.getByLabelText("邮箱"), { target: { value: "" } });
		expect(screen.getByLabelText("名字")).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "跟随全局" }));
		expect(screen.queryByLabelText("名字")).toBeNull();
		fireEvent.click(saveEnvForm());
		await waitFor(() => expect(kit.writes).toHaveLength(1));
		expect(kit.writes[0]?.body).toMatchObject({
			gitAuthorName: "",
			gitAuthorEmail: "",
		});
		kit.projects = kit.projects.map((p) =>
			p.id === ORYN.id
				? {
						...p,
						gitAuthorName: "B",
						gitAuthorEmail: "b@x",
						updatedAt: p.updatedAt + 1,
					}
				: p,
		);
		await act(refetch);
		await waitFor(() => expect(screen.getByLabelText("名字")).toHaveValue("B"));
	});

	it("介绍里用输入法选字按回车不提交；平常的回车提交，不换行", async () => {
		mount(OVERVIEW);
		const box = await screen.findByLabelText("介绍");
		fireEvent.change(box, { target: { value: "ni hao" } });
		fireEvent.keyDown(box, { key: "Enter", isComposing: true });
		fireEvent.keyDown(box, { key: "Enter", keyCode: 229 });
		await act(async () => {});
		expect(kit.writes).toEqual([]);
		fireEvent.change(box, { target: { value: "你好\n世界" } });
		expect(box).toHaveValue("你好 世界");
		expect(fireEvent.keyDown(box, { key: "Enter" })).toBe(false);
		await waitFor(() => expect(kit.writes).toHaveLength(1));
		expect(kit.writes[0]?.body).toMatchObject({ description: "你好 世界" });
	});

	it("弹层里选字形后保存发送该字形；选「自动」发送空串清除", async () => {
		mount(OVERVIEW);
		// jsdom 量不出尺寸：给虚拟滚动的网格一个可见高度（afterEach 里还原）
		vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(288);
		vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(340);
		const openPicker = async () => {
			fireEvent.click(
				await screen.findByRole("button", { name: i18n.t("projects.icon") }),
			);
			return screen.getByRole("dialog", { name: i18n.t("projects.icon") });
		};
		let picker = await openPicker();
		expect(
			within(picker).getByRole("button", { name: "language go" }),
		).toHaveAttribute("aria-pressed", "true");
		fireEvent.click(
			within(picker).getByRole("button", { name: "language rust" }),
		);
		expect(screen.queryByRole("dialog")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "保存" }));
		await waitFor(() => expect(kit.writes).toHaveLength(1));
		picker = await openPicker();
		fireEvent.click(
			within(picker).getByRole("button", { name: i18n.t("projects.iconAuto") }),
		);
		fireEvent.click(screen.getByRole("button", { name: "保存" }));
		await waitFor(() => expect(kit.writes).toHaveLength(2));
		expect(kit.writes.map((w) => w.body)).toEqual([
			expect.objectContaining({ icon: "\u{f1617}" }),
			expect.objectContaining({ icon: "" }),
		]);
	});

	it("图标搜索无结果时回车被弹层拦下，不提交外层表单，也不选字形", async () => {
		mount(OVERVIEW);
		fireEvent.click(
			await screen.findByRole("button", { name: i18n.t("projects.icon") }),
		);
		const picker = screen.getByRole("dialog", {
			name: i18n.t("projects.icon"),
		});
		const search = within(picker).getByRole("searchbox");
		fireEvent.change(search, { target: { value: "zzzqqq" } });
		// keyDown 返回 false = 默认动作（表单的隐式提交）被取消
		expect(fireEvent.keyDown(search, { key: "Enter" })).toBe(false);
		expect(screen.getByRole("dialog")).toBeInTheDocument();
	});

	it("归档：确认框写明后果，确认后 PATCH archived=true 并出现归档提示", async () => {
		mount(OVERVIEW);
		fireEvent.click(await screen.findByRole("button", { name: "归档" }));
		const req = await answerConfirm(true);
		expect(req.title).toBe("归档项目 oryn？");
		expect(req.body).toBe(i18n.t("projectSettings.archiveConfirmBody"));
		await waitFor(() =>
			expect(writesOnly()).toEqual([
				["PATCH", `/api/v1/projects/${ORYN.id}`, { archived: true }],
			]),
		);
		expect(await screen.findByTestId("project-archived")).toBeInTheDocument();
		// 危险区换成「取消归档」，点了直接生效（可逆，不确认）
		fireEvent.click(
			within(screen.getByTestId("project-danger")).getByRole("button", {
				name: "取消归档",
			}),
		);
		await waitFor(() => expect(kit.writes).toHaveLength(2));
		expect(kit.writes[1]?.body).toEqual({ archived: false });
	});

	it("归档时取消确认：不发请求", async () => {
		mount(OVERVIEW);
		fireEvent.click(await screen.findByRole("button", { name: "归档" }));
		await answerConfirm(false);
		expect(kit.writes).toEqual([]);
	});

	it("删除：确认后 DELETE 并回项目总览", async () => {
		mount(OVERVIEW);
		fireEvent.click(await screen.findByRole("button", { name: "删除" }));
		const req = await answerConfirm(true);
		expect(req.title).toBe("删除项目 oryn？");
		expect(req.body).toBe(i18n.t("projectSettings.deleteHint"));
		await waitFor(() => expect(where()).toHaveTextContent(/^\/projects$/));
		expect(writesOnly()).toEqual([
			["DELETE", `/api/v1/projects/${ORYN.id}`, undefined],
		]);
	});

	it("删除在途时已经走到别的页面：结果回来后不被带去列表页", async () => {
		let release = () => {};
		const gate = new Promise<void>((r) => {
			release = r;
		});
		const send = globalThis.fetch;
		vi.stubGlobal("fetch", async (req: Request, init?: RequestInit) => {
			if (req.method === "DELETE") await gate;
			return send(req, init);
		});
		mount(OVERVIEW);
		fireEvent.click(await screen.findByRole("button", { name: "删除" }));
		await answerConfirm(true);
		fireEvent.click(
			document.querySelector(`a[href="${ENV}"]`) as HTMLAnchorElement,
		);
		await waitFor(() => expect(where()).toHaveTextContent(ENV));
		await act(async () => {
			release();
			await new Promise((r) => setTimeout(r, 30));
		});
		expect(writesOnly()).toHaveLength(1);
		expect(where()).toHaveTextContent(ENV);
	});

	it("删除时取消确认：不发请求", async () => {
		mount(OVERVIEW);
		fireEvent.click(await screen.findByRole("button", { name: "删除" }));
		await answerConfirm(false);
		expect(kit.writes).toEqual([]);
		expect(where()).toHaveTextContent(OVERVIEW);
	});
});

const SNAP = (
	over: Partial<Schemas["ProjectSnapshot"]> &
		Pick<Schemas["ProjectSnapshot"], "id" | "state">,
): Schemas["ProjectSnapshot"] => ({
	providerId: "prov_1",
	providerName: "local",
	type: "medium",
	configHash: "h",
	depth: 0,
	lineageAt: Date.now() - 2 * 3_600_000,
	createdAt: 1,
	useCount: 0,
	...over,
});

describe("项目设置：环境", () => {
	it("保存只发改过的字段", async () => {
		mount(ENV);
		fireEvent.change(await screen.findByLabelText(/^初始化脚本/), {
			target: { value: "make deps" },
		});
		fireEvent.click(saveEnvForm());
		await waitFor(() => expect(kit.writes).toHaveLength(1));
		expect(writesOnly()).toEqual([
			[
				"PATCH",
				`/api/v1/projects/${ORYN.id}`,
				{
					setupScript: "make deps",
					ifUpdatedAt: ORYN.updatedAt,
				},
			],
		]);
	});

	it("默认浏览器 Profile：选中后保存带它的 id", async () => {
		mount(ENV);
		fireEvent.click(
			await screen.findByRole("combobox", {
				name: "浏览器 Profile",
			}),
		);
		fireEvent.click(await screen.findByRole("option", { name: "工作账号" }));
		fireEvent.click(saveEnvForm());
		await waitFor(() => expect(kit.writes).toHaveLength(1));
		expect(kit.writes[0]?.body).toEqual(
			expect.objectContaining({ defaultBrowserProfileId: "bpf_A" }),
		);
	});

	it("没跑过初始化：直接写没跑过", async () => {
		mount(ENV);
		await waitFor(() =>
			expect(screen.getByTestId("env-setup")).toHaveTextContent("没跑过"),
		);
	});

	it("上次初始化：多久、去看线程；别的项目的不算；仓库里也有脚本时写明", async () => {
		kit.orbs = [
			orb({
				id: "orb-old",
				threadIds: ["T-9"],
				lastSetup: { ...SETUP, id: "run_0", finishedAt: 5, ok: false },
			}),
			orb({
				id: "orb-1",
				threadIds: ["T-1", "T-2"],
				lastSetup: { ...SETUP, durationMs: 263_000 },
			}),
			// 别的项目的 orb 不算（它的 setup 更晚、还失败了）
			orb({
				id: "orb-x",
				projectId: CORE.id,
				threadIds: ["T-x"],
				lastSetup: { ...SETUP, id: "run_x", finishedAt: 99_000, ok: false },
			}),
		];
		mount(ENV);
		const cell = await screen.findByTestId("env-setup");
		await waitFor(() => expect(cell).toHaveTextContent("4 分 23 秒"));
		expect(within(cell).getByRole("link", { name: "看线程" })).toHaveAttribute(
			"href",
			"/t/T-1",
		);
		expect(screen.getByText("仓库里还有一份")).toBeInTheDocument();
	});

	it("上次初始化失败：写失败，原因完整写在下面", async () => {
		const error = "setup exited with status 1: npm ERR! code ERESOLVE";
		kit.orbs = [
			orb({ id: "orb-1", lastSetup: { ...SETUP, ok: false, error } }),
		];
		mount(ENV);
		expect(await screen.findByTestId("env-setup-error")).toHaveTextContent(
			error,
		);
		expect(screen.getByTestId("env-setup")).toHaveTextContent("失败");
	});

	it("两段脚本切着看：都没存的内容都在，条里两个都列出", async () => {
		mount(ENV);
		fireEvent.change(await screen.findByLabelText("初始化脚本"), {
			target: { value: "make deps" },
		});
		const setup = screen.getByLabelText("初始化脚本");
		expect(screen.getByLabelText("唤醒脚本")).not.toBeVisible();
		fireEvent.click(screen.getByRole("button", { name: "唤醒" }));
		expect(setup).not.toBeVisible();
		fireEvent.change(screen.getByLabelText("唤醒脚本"), {
			target: { value: "make warm" },
		});
		expect(saveBar()).toHaveTextContent("初始化脚本、唤醒脚本");
		fireEvent.click(screen.getByRole("button", { name: "初始化" }));
		expect(screen.getByLabelText("初始化脚本")).toBe(setup);
		expect(setup).toHaveValue("make deps");
	});

	it("快照开关：关掉后保存，PATCH 带 snapshots=false", async () => {
		mount(ENV);
		const toggle = await screen.findByRole("switch", {
			name: "从快照启动",
		});
		expect(toggle).toBeChecked();
		fireEvent.click(toggle);
		expect(toggle).not.toBeChecked();
		fireEvent.click(saveEnvForm());
		await waitFor(() => expect(kit.writes).toHaveLength(1));
		expect(kit.writes[0]?.body).toEqual(
			expect.objectContaining({ snapshots: false }),
		);
	});

	it("预热步进器：0–3，到上限后「增加」禁用，保存带 warmOrbs", async () => {
		kit.projects = [{ ...ORYN, warmOrbs: 2 }, CORE];
		mount(ENV);
		const value = await screen.findByTestId("warm-orbs-value");
		const inc = screen.getByRole("button", { name: "多一台" });
		const dec = screen.getByRole("button", { name: "少一台" });
		expect(value).toHaveTextContent("2");
		for (let i = 0; i < 3; i++) fireEvent.click(dec);
		expect(value).toHaveTextContent("0");
		expect(dec).toBeDisabled();
		for (let i = 0; i < 3; i++) fireEvent.click(inc);
		expect(value).toHaveTextContent("3");
		expect(inc).toBeDisabled();
		fireEvent.click(inc);
		expect(value).toHaveTextContent("3");
		// 占资源的提醒留在外面
		expect(screen.getByText("每台都常驻占内存")).toBeVisible();
		fireEvent.click(saveEnvForm());
		await waitFor(() => expect(kit.writes).toHaveLength(1));
		expect(kit.writes[0]?.body).toEqual(
			expect.objectContaining({ warmOrbs: 3 }),
		);
	});

	it("快照：份数与总大小；每种规格一行；不用了的收着，点开写为什么", async () => {
		kit.snapshots = [
			SNAP({ id: "s-b", state: "building", type: "large" }),
			SNAP({
				id: "s-r",
				state: "ready",
				baseCommit: "abc1234def5678",
				useCount: 7,
				sizeBytes: 1_240_000_000,
			}),
			SNAP({
				id: "s-x",
				state: "retired",
				type: "small",
				retireReason: "superseded",
			}),
		];
		mount(ENV);
		const rows = await screen.findByTestId("env-rows");
		const row = (type: string) =>
			rows.querySelector(`[data-env-row="prov_1/${type}"]`) as HTMLElement;
		expect(row("large")).toHaveTextContent("在做");
		expect(row("medium")).toHaveTextContent("能直接启动");
		expect(row("medium")).toHaveTextContent("1.2 GB，用过 7 次");
		// 只有一个节点：不写节点名
		expect(row("medium")).not.toHaveTextContent("local");
		expect(row("small")).toBeNull();
		const cell = screen.getByTestId("env-snapshots");
		expect(cell).toHaveTextContent("1 份");
		expect(cell).toHaveTextContent("1.2 GB");
		expect(screen.getByTestId("snapshots-retired")).not.toBeVisible();
		fireEvent.click(screen.getByRole("button", { name: "不用了的快照 1" }));
		expect(screen.getByText("换成新的了")).toBeVisible();
	});

	it("关着快照：写关着；还留着的那份写没在用", async () => {
		kit.projects = [{ ...ORYN, snapshots: false }, CORE];
		kit.snapshots = [SNAP({ id: "s-r", state: "ready" })];
		mount(ENV);
		const rows = await screen.findByTestId("env-rows");
		expect(rows).toHaveTextContent("没在用");
		expect(rows).not.toHaveTextContent("能直接启动");
		expect(screen.getByTestId("env-snapshots")).toHaveTextContent("关着");
	});

	it("清除快照：取消确认不发请求；确认后 DELETE，菜单跟着没了", async () => {
		kit.snapshots = [
			SNAP({ id: "s-r", state: "ready", baseCommit: "abc1234def" }),
		];
		mount(ENV);
		const clear = async () => {
			fireEvent.click(
				await screen.findByRole("button", { name: "快照的更多操作" }),
			);
			fireEvent.click(
				await screen.findByRole("menuitem", { name: "清除快照…" }),
			);
		};
		await clear();
		expect((await answerConfirm(false)).title).toBe("清除「oryn」的快照？");
		expect(kit.writes).toEqual([]);
		await clear();
		await answerConfirm(true);
		await waitFor(() => expect(kit.writes).toHaveLength(1));
		expect(writesOnly()).toEqual([
			["DELETE", `/api/v1/projects/${ORYN.id}/snapshots`, undefined],
		]);
		await waitFor(() =>
			expect(
				screen.queryByRole("button", { name: "快照的更多操作" }),
			).toBeNull(),
		);
		expect(screen.getByTestId("snapshots-retired")).toHaveTextContent(
			"手动清的",
		);
	});

	it("预热：只数等着用的那几台", async () => {
		kit.projects = [{ ...ORYN, warmOrbs: 1 }, CORE];
		kit.orbs = [
			orb({ id: "orb-pool", threadIds: [], pool: "idle", state: "frozen" }),
			orb({ id: "orb-work" }),
		];
		mount(ENV);
		const cell = await screen.findByTestId("env-pool");
		await waitFor(() => expect(cell).toHaveTextContent("1 台"));
		expect(cell).toHaveTextContent("medium");
	});

	it("预热开了却一台都没有：小问号里写为什么不补", async () => {
		kit.projects = [{ ...ORYN, warmOrbs: 1 }, CORE];
		mount(ENV);
		const cell = await screen.findByTestId("env-pool");
		await waitFor(() => expect(cell).toHaveTextContent("还没补上"));
		fireEvent.click(within(cell).getByRole("button", { name: "预热的说明" }));
		expect(screen.getByRole("tooltip")).toHaveTextContent("72 小时");
	});
});

describe("项目设置：Agent", () => {
	const agentCard = async () =>
		(
			await screen.findByRole("heading", {
				name: i18n.t("projectsPage.agentConfig.title"),
			})
		).closest("section") as HTMLElement;

	it("列出该项目的配置；编辑保存走项目接口，写入警告逐条显示在卡片下", async () => {
		kit.agentFiles = {
			[ORYN.id]: { "mcp.json": "{}\n", "rules/a.md": "a\n" },
			[CORE.id]: { "AGENTS.md": "core\n" },
		};
		mount(`/projects/${ORYN.id}/settings/agent`);
		const card = await agentCard();
		expect(card).toHaveTextContent(i18n.t("projectsPage.agentConfig.hint"));
		expect(card).toHaveTextContent(
			i18n.t("projectsPage.agentConfig.secretHint"),
		);
		expect(card).toHaveTextContent(i18n.t("projectsPage.agentConfig.pushHint"));
		const scope = within(card);
		expect(await scope.findByText("rules")).toBeInTheDocument();
		expect(scope.queryByText("AGENTS.md")).toBeNull();
		// 不用点：默认打开第一个文件
		const editor = await scope.findByLabelText("editor:mcp.json");
		expect(editor).toHaveValue("{}\n");
		fireEvent.change(editor, {
			target: { value: '{\n  "token": "Bearer ghp_x"\n}\n' },
		});
		fireEvent.click(scope.getByRole("button", { name: "保存" }));
		expect(
			await scope.findByText("mcp.json:2 — looks like a key"),
		).toBeInTheDocument();
		expect(writesOnly()).toEqual([
			[
				"PUT",
				`/api/v1/projects/${ORYN.id}/agent-config/files/mcp.json`,
				'{\n  "token": "Bearer ghp_x"\n}\n',
			],
		]);
	});

	it("项目记忆开关：PUT 本项目的开关", async () => {
		kit.memoryProjects = [
			{
				projectId: ORYN.id,
				name: ORYN.name,
				enabled: false,
				overridden: false,
			},
			{ projectId: CORE.id, name: CORE.name, enabled: true, overridden: false },
		];
		mount(`/projects/${ORYN.id}/settings/agent`);
		const toggle = await screen.findByRole("switch", {
			name: i18n.t("memoryPage.projects.toggle", { name: ORYN.name }),
		});
		expect(
			screen.queryByRole("switch", {
				name: i18n.t("memoryPage.projects.toggle", { name: CORE.name }),
			}),
		).toBeNull();
		fireEvent.click(toggle);
		await waitFor(() =>
			expect(writesOnly()).toEqual([
				["PUT", `/api/v1/memory/projects/${ORYN.id}`, { enabled: true }],
			]),
		);
	});

	it("记忆列表里没有本项目（已归档）：只给说明", async () => {
		mount(`/projects/${ORYN.id}/settings/agent`);
		expect(
			await screen.findByText(i18n.t("projectSettings.memory.archived")),
		).toBeInTheDocument();
	});

	it("崩溃后自动续跑：缺省继承全局（显示全局值）；选「关」发 false，改回继承发 null", async () => {
		mount(`/projects/${ORYN.id}/settings/agent`);
		const select = await screen.findByRole("combobox", {
			name: new RegExp(`^${i18n.t("projectSettings.autoResume.title")}`),
		});
		await waitFor(() => expect(select).toHaveTextContent("继承全局（开）"));
		fireEvent.click(select);
		fireEvent.click(await screen.findByRole("option", { name: "关" }));
		await waitFor(() =>
			expect(writesOnly()).toEqual([
				["PATCH", `/api/v1/projects/${ORYN.id}`, { agentAutoResume: false }],
			]),
		);
		await waitFor(() => expect(select).toHaveTextContent("关"));
		fireEvent.click(select);
		fireEvent.click(
			await screen.findByRole("option", { name: "继承全局（开）" }),
		);
		await waitFor(() =>
			expect(writesOnly()).toEqual([
				["PATCH", `/api/v1/projects/${ORYN.id}`, { agentAutoResume: false }],
				["PATCH", `/api/v1/projects/${ORYN.id}`, { agentAutoResume: null }],
			]),
		);
		await waitFor(() => expect(select).toHaveTextContent("继承全局（开）"));
	});
});

describe("项目设置：GitHub 与定时任务", () => {
	it("仓库不在 GitHub 上：空态与去概览改地址的入口", async () => {
		mount(`/projects/${CORE.id}/settings/github`);
		expect(
			await screen.findByText(i18n.t("projectSettings.github.noneTitle")),
		).toBeInTheDocument();
		expect(
			screen.getByRole("link", {
				name: i18n.t("projectSettings.github.editRepo"),
			}),
		).toHaveAttribute("href", `/projects/${CORE.id}/settings/overview`);
		expect(screen.queryByTestId("project-gates")).toBeNull();
	});

	it("定时任务分组：渲染该项目的定时列表", async () => {
		mount(`/projects/${ORYN.id}/settings/schedules`);
		const box = await screen.findByTestId(`project-schedules-${ORYN.id}`);
		expect(
			await within(box).findByText(i18n.t("projects.noSchedules")),
		).toBeInTheDocument();
	});
});
