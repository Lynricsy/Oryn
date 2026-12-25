/**
 * 首页执行位置选择器：新线程总是新 orb，运行中的 orb（含预热池）不供挑选、编号不出现；带 Docker 的类型显示「Docker」徽标。
 * Boxes 分组（M23）：选中 app 后请求带 `executor.kind = box`；选了 box 后「新 orb」不再是选中态；停着的 box 点不了；
 * box 页交来的 seed 立即预选（box 列表晚到也一样、首屏偏好是全局助手也发到工作线程）；box 不在了不发请求；服务端错误码走人话文案。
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
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Box } from "../api/box-queries";
import type { Orb, Provider } from "../api/client";
import type { Runner } from "../api/queries";
import i18n from "../i18n";
import { type DesktopHost, host, type LocalAgentInfo } from "../lib/host";
import { resetComposerDrafts } from "../state/composer-drafts";
import { resetComposerSync } from "../state/composer-sync";
import { patchHomeChoice } from "../state/home-choice";
import { resetThreadStores } from "../state/stores";
import { uiStore } from "../state/ui";
import { HomePage } from "./HomePage";

const PROVIDER: Provider = {
	id: "prov_1",
	name: "local",
	driver: "docker",
	capabilities: { freeze: true, snapshot: true },
	orbTypes: [
		{ name: "medium", cpus: 4, memoryMB: 8192 },
		{ name: "medium-docker", cpus: 4, memoryMB: 8192, features: ["docker"] },
	],
	defaultType: "medium",
	online: true,
	createdAt: 1,
} as Provider;

function orb(over: Partial<Orb> & Pick<Orb, "id">): Orb {
	return {
		providerId: "prov_1",
		type: "medium",
		cpus: 4,
		memoryMB: 8192,
		image: "oryn-orb:dev",
		state: "ready",
		stateChangedAt: 1,
		createdAt: 1,
		threadIds: [],
		...over,
	};
}

const ORBS: Orb[] = [
	orb({ id: "orb-work0000000000000001", threadIds: ["T-1"] }),
	orb({
		id: "orb-dock0000000000000002",
		threadIds: ["T-2"],
		type: "medium-docker",
		nestedDocker: true,
	}),
	orb({ id: "orb-pool0000000000000003", pool: "idle" }),
	orb({ id: "orb-warm0000000000000004", pool: "warming", state: "spawning" }),
];

function box(p: Partial<Box> & Pick<Box, "id" | "name">): Box {
	return {
		orbId: `orb-${p.id}`,
		state: "running",
		desired: "running",
		provider: "local",
		type: "medium",
		cpus: 4,
		memoryMB: 8192,
		createdAt: 1,
		apps: [],
		...p,
	};
}

const LIVE = {
	id: "bxr_1",
	commit: "c0ffee1",
	branch: "main",
	repo: "github.com/acme/x",
	root: "",
	source: true,
	sizeBytes: 1,
	state: "live",
	createdAt: 1,
	activatedAt: 1,
} as const;

const BOXES: Box[] = [
	box({
		id: "box_1",
		name: "workbench",
		apps: [
			{
				name: "bug-tracker",
				public: true,
				repo: "github.com/acme/x",
				root: "",
				source: true,
				port: 30000,
				live: LIVE,
				deploying: false,
				preview: false,
				services: [],
				createdAt: 1,
				updatedAt: 1,
			},
		],
	}),
	box({ id: "box_2", name: "lab", desired: "stopped", state: "stopped" }),
];

// 测试里替换桌面壳：host.desktop 在类型上只读
const desktopHost = host as { desktop: DesktopHost | null };
let posts: { path: string; body: unknown }[];
let runners: Runner[];
let boxesReply: () => Promise<Response>;
let threadReply: () => Response;
let defaultTarget: "assistant" | null;

beforeEach(() => {
	posts = [];
	runners = [];
	defaultTarget = null;
	boxesReply = async () => Response.json({ boxes: [] });
	threadReply = () =>
		Response.json(
			{
				thread: {
					id: "T-new",
					title: "",
					titleSource: "auto",
					state: "provisioning",
					stateChangedAt: 1,
					pinned: false,
					labels: [],
					unread: false,
					createdAt: 1,
					updatedAt: 1,
					kind: "work",
				},
			},
			{ status: 201 },
		);
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), "http://x"), init);
			const url = new URL(req.url, "http://x");
			if (req.method === "POST") {
				const text = await req.text();
				posts.push({
					path: url.pathname,
					body: text ? JSON.parse(text) : undefined,
				});
				if (url.pathname === "/api/v1/threads") return threadReply();
			}
			if (url.pathname === "/api/v1/providers")
				return Response.json({ providers: [PROVIDER] });
			if (url.pathname === "/api/v1/projects")
				return Response.json({ projects: [] });
			if (url.pathname === "/api/v1/orbs") return Response.json({ orbs: ORBS });
			if (url.pathname === "/api/v1/boxes") return boxesReply();
			if (url.pathname === "/api/v1/runners") return Response.json({ runners });
			if (url.pathname === "/api/v1/me")
				return Response.json({
					displayName: "me",
					createdAt: 1,
					auth: { kind: "web", deviceId: "dev_local" },
				});
			if (url.pathname === "/api/v1/settings/composer" && defaultTarget)
				return Response.json({ defaultTarget });
			return Response.json({ code: "not_found", message: "" }, { status: 404 });
		},
	);
});

afterEach(() => {
	desktopHost.desktop = null;
	vi.unstubAllGlobals();
	resetThreadStores();
	resetComposerSync();
	resetComposerDrafts();
	uiStore.getState().takeHomeSeed();
});

function renderHome() {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<HomePage />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const prompt = () =>
	screen.getByRole("textbox", { name: i18n.t("newThread.prompt") });
/** 弹层里主文字恰为 `text` 的选项按钮（前面的徽标、后面的说明不算）。 */
const option = (text: string) => {
	const b = screen
		.getAllByRole("button")
		.find(
			(x) =>
				x.closest("[data-floating]") &&
				[...x.querySelectorAll("span")].some((s) => s.textContent === text),
		);
	if (!b) throw new Error(`没有选项 ${text}`);
	return b;
};
const send = async (text: string) => {
	fireEvent.change(prompt(), { target: { value: text } });
	fireEvent.keyDown(prompt(), { key: "Enter" });
};

it.each([
	["/guided-goal", "guided-goal", ""],
	["/guided-goal  提升首屏速度", "guided-goal", "提升首屏速度"],
	["/precise 检查渲染性能", "precise", "检查渲染性能"],
])("%s 以指定模式创建线程，不把命令作为首条消息", async (input, mode, text) => {
	renderHome();
	await screen.findByRole("button", { name: "local · medium" });
	fireEvent.change(prompt(), { target: { value: input } });
	expect(screen.getByTestId("home-start-mode-chip")).toBeVisible();
	const button = screen.getByRole("button", { name: i18n.t("composer.send") });
	expect(button).toBeEnabled();
	fireEvent.click(button);
	await waitFor(() => expect(posts).toHaveLength(1));
	expect(posts[0]).toMatchObject({
		path: "/api/v1/threads",
		body: { prompt: text, startMode: mode },
	});
});

it("只有引导访谈可以不写开场任务", async () => {
	renderHome();
	await screen.findByRole("button", { name: "local · medium" });
	for (const value of ["/goal", "/precise", "/plan", "/loop"]) {
		fireEvent.change(prompt(), { target: { value } });
		expect(
			screen.getByRole("button", { name: i18n.t("composer.send") }),
		).toBeDisabled();
	}
	await send("/guided-goal");
	await waitFor(() =>
		expect(posts[0]?.body).toMatchObject({
			startMode: "guided-goal",
			prompt: "",
		}),
	);
});

it("运行中的 orb 不可选、编号不出现；只有声明 docker 的类型带徽标", async () => {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<HomePage />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	// 唯一的 provider：胶囊直接显示它和它的 defaultType
	fireEvent.click(
		await screen.findByRole("button", { name: "local · medium" }),
	);
	// 已有 orb（普通、Docker、预热池）都不出现，编号也不出现
	await screen.findAllByRole("button", { name: /^local/ });
	for (const o of ORBS)
		expect(screen.queryByText(new RegExp(o.id.slice(0, 12)))).toBeNull();
	expect(screen.queryByText(i18n.t("newThread.newOrb"))).not.toBeNull();
	// 新 orb 的类型：只有声明了 docker 特性的类型带徽标
	const types = screen
		.getAllByRole("button", { name: /^local/ })
		.map((b) => b.textContent ?? "");
	expect(types.filter((s) => s.includes("Docker"))).toHaveLength(1);
	expect(types.find((s) => s.includes("medium-docker"))).toContain("Docker");
});

describe("这台电脑", () => {
	it("单列一组、没有 Runners 标题；选中目录后胶囊只显示目录，请求带本机 runner", async () => {
		runners = [
			{
				id: "prov_me",
				name: "my-desktop",
				deviceId: "dev_local",
				online: true,
				orbId: "orb_prov_me",
				os: "windows",
				dirs: [],
				features: ["fs", "any-dir"],
				createdAt: 1,
			},
		];
		const info: LocalAgentInfo = { enabled: true, state: "running" };
		desktopHost.desktop = {
			info: vi.fn(),
			setSettings: vi.fn(),
			checkUpdate: vi.fn(),
			installUpdate: vi.fn(),
			changeServer: vi.fn(),
			localAgent: {
				info: vi.fn(async () => info),
				setEnabled: vi.fn(async () => info),
				pickFolder: vi.fn(async () => ({ path: "D:/proj", git: false })),
			},
		};
		renderHome();
		fireEvent.click(
			await screen.findByRole("button", { name: "local · medium" }),
		);
		fireEvent.click(await screen.findByText(i18n.t("runner.chooseFolder")));
		const pill = await screen.findByRole("button", { name: "D:/proj" });
		expect(pill).toHaveTextContent(/^proj$/);
		expect(pill.getAttribute("aria-label")).not.toContain(
			i18n.t("runner.thisComputer"),
		);
		// 只有本机 runner：它在「这台电脑」组里，不另列「Runners」标题，也不作为普通 runner 行出现
		const body = screen.getByTestId("executor-options-body");
		expect(
			within(body).getByText(i18n.t("runner.thisComputer")),
		).toBeInTheDocument();
		expect(within(body).queryByText(i18n.t("runner.group"))).toBeNull();
		expect(within(body).queryByText("my-desktop")).toBeNull();
		await send("跑一下测试");
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]?.body).toMatchObject({
			executor: { kind: "runner", runnerId: "prov_me", dir: "D:/proj" },
		});
	});
});

describe("Boxes 执行位置（M23）", () => {
	const pill = (name: string | RegExp) => screen.findByRole("button", { name });

	it("选中 app 后请求带 box 执行位置；新 orb 不再是选中态", async () => {
		boxesReply = async () => Response.json({ boxes: BOXES });
		renderHome();
		fireEvent.click(await pill("local · medium"));
		await screen.findByText(i18n.t("boxes.picker.label"));
		fireEvent.click(option("bug-tracker"));
		fireEvent.click(await pill("workbench · bug-tracker"));
		const selected = screen
			.getAllByRole("button")
			.filter(
				(b) =>
					b.textContent?.startsWith("local") &&
					b.className.split(" ").includes("bg-hover"),
			);
		expect(selected).toHaveLength(0);
		fireEvent.click(await pill("workbench · bug-tracker"));
		await send("看看日志");
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]).toMatchObject({
			path: "/api/v1/threads",
			body: {
				prompt: "看看日志",
				executor: { kind: "box", boxId: "box_1", app: "bug-tracker" },
			},
		});
		expect(posts[0]?.body).not.toHaveProperty("browserProfileId");
	});

	it.each([
		["应用已经删掉", { boxId: "box_1", app: "old-app" }],
		["机器停着", { boxId: "box_2" }],
	])("上次用的%s：改回默认并说明，照样能发", async (_, box) => {
		patchHomeChoice({ box });
		boxesReply = async () => Response.json({ boxes: BOXES });
		renderHome();
		expect(await screen.findByTestId("home-dropped")).toBeVisible();
		expect(await pill("local · medium")).toBeVisible();
		await send("看看日志");
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]?.body).toHaveProperty("executor", { kind: "new_orb" });
	});

	it("上次用的 runner 离线了：改回默认并说明", async () => {
		const r: Runner = {
			id: "prov_nas",
			name: "nas",
			online: false,
			orbId: "orb_prov_nas",
			dirs: [],
			features: [],
			createdAt: 1,
		};
		runners = [r];
		patchHomeChoice({
			runner: {
				runnerId: r.id,
				runnerName: r.name,
				local: false,
				dir: { path: "/w", name: "w", git: false },
				mode: "current",
				name: "",
			},
		});
		renderHome();
		expect(await screen.findByTestId("home-dropped")).toHaveTextContent(r.name);
		expect(await pill("local · medium")).toBeVisible();
	});

	it("停着的 box 的行看得见、点不了", async () => {
		boxesReply = async () => Response.json({ boxes: BOXES });
		renderHome();
		fireEvent.click(await pill("local · medium"));
		await screen.findByText(i18n.t("boxes.picker.label"));
		const lab = option("lab");
		expect(lab).toBeDisabled();
		fireEvent.click(lab);
		expect(
			screen.getByRole("button", { name: "local · medium" }),
		).toBeInTheDocument();
		expect(screen.getByTestId("executor-options-body")).toBeInTheDocument();
	});

	it("seed 带执行位置、box 列表晚到：仍预选，发送时执行位置正确", async () => {
		let release: () => void = () => undefined;
		const gate = new Promise<void>((r) => {
			release = r;
		});
		boxesReply = async () => {
			await gate;
			return Response.json({ boxes: BOXES });
		};
		uiStore.getState().seedHome({
			text: "",
			executor: { kind: "box", boxId: "box_1", app: "bug-tracker" },
		});
		renderHome();
		// 列表没到：胶囊先显示 …
		expect(await pill("…")).toBeInTheDocument();
		await act(async () => release());
		expect(await pill("workbench · bug-tracker")).toBeInTheDocument();
		await send("修一下");
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]).toMatchObject({
			path: "/api/v1/threads",
			body: { executor: { kind: "box", boxId: "box_1", app: "bug-tracker" } },
		});
	});

	it("首屏偏好是全局助手、seed 带执行位置：发到工作线程而不是助手", async () => {
		defaultTarget = "assistant";
		boxesReply = async () => Response.json({ boxes: BOXES });
		uiStore.getState().seedHome({
			text: "",
			executor: { kind: "box", boxId: "box_1" },
		});
		renderHome();
		expect(await pill(/^workbench · /)).toBeInTheDocument();
		await send("在机器上看看");
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]).toMatchObject({
			path: "/api/v1/threads",
			body: { executor: { kind: "box", boxId: "box_1" } },
		});
	});

	it("box 列表到了却没有这台 box：不发请求，打开执行位置弹层并说明", async () => {
		boxesReply = async () => Response.json({ boxes: BOXES });
		uiStore.getState().seedHome({
			text: "",
			executor: { kind: "box", boxId: "box_gone" },
		});
		renderHome();
		expect(await pill(i18n.t("boxes.picker.gone"))).toBeInTheDocument();
		await send("hello");
		expect(await screen.findByRole("alert")).toHaveTextContent(
			i18n.t("boxes.picker.gone"),
		);
		expect(screen.getByTestId("executor-options-body")).toBeInTheDocument();
		expect(posts).toHaveLength(0);
	});

	it("服务端回 box_stopped：显示人话文案", async () => {
		boxesReply = async () => Response.json({ boxes: BOXES });
		threadReply = () =>
			Response.json(
				{ code: "box_stopped", message: "this box is stopped" },
				{ status: 409 },
			);
		uiStore.getState().seedHome({
			text: "",
			executor: { kind: "box", boxId: "box_1" },
		});
		renderHome();
		await pill(/^workbench · /);
		await send("hello");
		expect(await screen.findByRole("alert")).toHaveTextContent(
			i18n.t("errors.box_stopped"),
		);
	});
});

describe("从 Space 协调对话 /new 过来", () => {
	const seed = () =>
		uiStore.getState().seedHome({
			text: "",
			projectId: "prj_a",
			space: { id: "spc_A", name: "登录改造" },
		});

	it("托盘里写明加入哪个 Space，发送的请求带 spaceId 与 Space 的项目", async () => {
		seed();
		renderHome();
		expect(await screen.findByTestId("home-space-chip")).toHaveTextContent(
			"登录改造",
		);
		await send("修登录");
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]).toMatchObject({
			path: "/api/v1/threads",
			body: { projectId: "prj_a", spaceId: "spc_A" },
		});
	});

	it("点 chip 的关闭钮后再发送：不带 spaceId", async () => {
		seed();
		renderHome();
		const chip = await screen.findByTestId("home-space-chip");
		fireEvent.click(
			within(chip).getByRole("button", { name: i18n.t("space.detachNew") }),
		);
		expect(screen.queryByTestId("home-space-chip")).toBeNull();
		await send("修登录");
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]?.body).not.toHaveProperty("spaceId");
	});
});

describe("从项目待办派发", () => {
	const seed = () =>
		uiStore.getState().seedHome({
			text: "补测试\n细节",
			projectId: "prj_a",
			todoId: "ptd_A",
		});

	it("种子带 todoId：托盘里有「来自待办」，发送的请求带 todoId", async () => {
		seed();
		renderHome();
		const chip = await screen.findByTestId("home-todo-chip");
		expect(chip).toHaveTextContent("来自待办");
		expect(chip).toHaveTextContent("补测试");
		expect(chip).not.toHaveTextContent("细节");
		await waitFor(() => expect(prompt()).toHaveValue("补测试\n细节"));
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]).toMatchObject({
			path: "/api/v1/threads",
			body: { projectId: "prj_a", todoId: "ptd_A" },
		});
	});

	it("点 chip 的关闭钮后再发送：不带 todoId", async () => {
		seed();
		renderHome();
		const chip = await screen.findByTestId("home-todo-chip");
		fireEvent.click(
			within(chip).getByRole("button", { name: "不关联这条待办" }),
		);
		expect(screen.queryByTestId("home-todo-chip")).toBeNull();
		await waitFor(() => expect(prompt()).toHaveValue("补测试\n细节"));
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]?.body).toMatchObject({ projectId: "prj_a" });
		expect(posts[0]?.body).not.toHaveProperty("todoId");
	});
});
