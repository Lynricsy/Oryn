/**
 * 首页新建对话框：role 胶囊里的思考强度按对象的模型列出；首屏默认对象与全局助手（M13 5.4：三个胶囊随对象收起 / 展开、
 * 舞台 `data-target`、助手发送新建助手对话、普通发送带 role、Ctrl+S 打开 role 胶囊、Ctrl+P 轮换 role）；系统分享预填。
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
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type * as AnnotateLib from "../components/composer/image-annotate";
import i18n from "../i18n";
import type * as AttachmentsLib from "../lib/attachments";
import type { Attachment } from "../lib/attachments";
import { setSendKey } from "../lib/composer";
import { GLYPH } from "../lib/composer-glyphs";
import { encodeSyncState } from "../lib/composer-sync-state";
import {
	getComposerDraft,
	resetComposerDrafts,
} from "../state/composer-drafts";
import { setJournalSession } from "../state/composer-journal";
import {
	onComposerDraftEvent,
	resetComposerSync,
	type ServerComposerDraft,
} from "../state/composer-sync";
import {
	getHomeChoice,
	patchHomeChoice,
	reloadHomeChoice,
} from "../state/home-choice";
import {
	connectionStore,
	indexStore,
	resetThreadStores,
} from "../state/stores";
import { uiStore } from "../state/ui";
import { resetWithheld } from "../state/withheld";
import { FakeWithheld } from "../test/withheld";
import { HomePage } from "./HomePage";

const { loadImage } = vi.hoisted(() => ({ loadImage: vi.fn() }));
const upload = vi.hoisted(() => vi.fn());
vi.mock("../lib/attachments", async (orig) => {
	const lib = await orig<typeof AttachmentsLib>();
	upload.mockImplementation(lib.uploadAttachment);
	return { ...lib, uploadAttachment: upload };
});

vi.mock("../components/composer/image-annotate", async (orig) => ({
	...(await orig<typeof AnnotateLib>()),
	loadAnnotatorImage: loadImage,
}));

/**
 * 中央模型目录里的一个对话模型。`thinkingDefault`：档位 = 模型自带默认档位，null = 已知没有。
 */
const chat = (
	provider: string,
	id: string,
	name: string,
	thinking?: string[],
	thinkingDefault: string | null = null,
) => ({
	provider,
	id,
	selector: `${provider}/${id}`,
	name,
	kind: "chat",
	...(thinking ? { thinking } : {}),
	thinkingDefault: thinkingDefault ?? "",
});

/** 首屏偏好的默认对象（`GET settings/composer`）；null = 接口 404（按 default role 处理）。 */
let defaultTarget: "role" | "assistant" | null = null;
/** 收到的写请求：路径 + JSON 请求体。 */
let posts: { path: string; body: unknown }[] = [];
/** 写请求记下后先等这道闸门再应答：换成未决的 Promise 即让创建请求一直在途。 */
let postGate: Promise<void> = Promise.resolve();
/** 为 true 时下一个写请求以 500 失败（之后复位）。 */
let failNextPost = false;
let remoteDraft: ServerComposerDraft | undefined;
/** 首页草稿的保存：挂起到它完成，或直接失败；`saves` 是收到几次。 */
let saveGate: Promise<void> = Promise.resolve();
let saveDown = false;
let saves = 0;
let deletes: string[] = [];
/** `GET providers` / `GET projects` 的响应。 */
let providerList: Record<string, unknown> = {};
/** 有一个能新建环境的节点、没有机型：执行位置不显示具体落点。 */
const ONE_PROVIDER = {
	providers: [
		{
			id: "prov_1",
			name: "local",
			driver: "docker",
			online: true,
			orbTypes: [],
			createdAt: 1,
		},
	],
};
/** `GET runners`；null = 接口 404。 */
let runnerList: unknown[] | null = null;
/** 为 true 时模型目录里没有对话模型。 */
let noModels = false;
let projectList: unknown[] = [];
const IDENTITY_ROLES = [
	{ role: "smol", inCycle: true },
	{ role: "default", inCycle: true, selector: "openai/gpt-x" },
	{ role: "slow", inCycle: true },
];
/** `GET settings/role-identities` 的 role 列表。 */
let identityRoles: unknown[] = IDENTITY_ROLES;

const THREAD = {
	id: "T-new",
	title: "",
	titleSource: "auto",
	state: "starting",
	stateChangedAt: 1,
	pinned: false,
	labels: [],
	unread: false,
	createdAt: 1,
	updatedAt: 1,
};

const fetchMock = vi.fn(
	async (input: RequestInfo | URL, init?: RequestInit) => {
		const req =
			input instanceof Request ? input : new Request(String(input), init);
		const url = new URL(req.url, "http://x");
		if (url.pathname === "/api/v1/composer/home-draft" && remoteDraft) {
			if (req.method === "GET") return Response.json(remoteDraft);
			if (req.method === "PUT") {
				const { text, state, baseRev } = await req.json();
				saves++;
				await saveGate;
				if (saveDown) return new Response(null, { status: 500 });
				if (baseRev !== remoteDraft.rev)
					return Response.json({ saved: false, draft: remoteDraft });
				remoteDraft = { ...remoteDraft, text, state, rev: baseRev + 1 };
				return Response.json({ saved: true, draft: remoteDraft });
			}
		}
		if (req.method === "DELETE") deletes.push(url.pathname);
		if (req.method === "POST") {
			const text = await req.text();
			posts.push({
				path: url.pathname,
				body: text ? JSON.parse(text) : undefined,
			});
			await postGate;
			if (failNextPost) {
				failNextPost = false;
				return Response.json(
					{ code: "internal", message: "坏了" },
					{
						status: 500,
					},
				);
			}
			if (url.pathname === "/api/v1/assistant/conversations")
				return Response.json(
					{ thread: { ...THREAD, id: "T-asst", kind: "assistant" } },
					{ status: 201 },
				);
			if (url.pathname === "/api/v1/threads")
				return Response.json(
					{ thread: { ...THREAD, kind: "work" } },
					{ status: 201 },
				);
			// 新建项目：落进项目列表（创建后刷新列表能读到）
			if (url.pathname === "/api/v1/projects") {
				const body = posts.at(-1)?.body as Record<string, unknown>;
				const created = { ...body, id: "prj_new", createdAt: 9, updatedAt: 9 };
				projectList = [...projectList, created];
				return Response.json(created, { status: 201 });
			}
			if (url.pathname === "/api/v1/chat-secrets")
				return Response.json(
					{
						secret: {
							id: "e-home01",
							scope: "thread",
							length: 14,
							createdAt: 1,
							updatedAt: 1,
						},
						reused: false,
					},
					{ status: 201 },
				);
		}
		if (url.pathname === "/api/v1/providers")
			return Response.json(providerList);
		if (url.pathname === "/api/v1/projects")
			return Response.json({ projects: projectList });
		if (url.pathname === "/api/v1/orbs") return Response.json({ orbs: [] });
		if (url.pathname === "/api/v1/settings/composer" && defaultTarget)
			return Response.json({ defaultTarget });
		if (url.pathname === "/api/v1/settings/role-identities")
			return Response.json({
				roles: identityRoles,
				defaultThinkingLevel: "high",
			});
		if (url.pathname === "/api/v1/runners" && runnerList)
			return Response.json({ runners: runnerList });
		if (url.pathname === "/api/v1/models/catalog" && noModels)
			return Response.json({
				models: [{ ...chat("local", "tiny", "Tiny"), kind: "tiny" }],
				fetchedAt: 0,
				stale: false,
			});
		if (url.pathname === "/api/v1/models/catalog")
			return Response.json({
				models: [
					chat("openai", "gpt-x", "GPT X", ["low", "high"]),
					chat("openai", "gpt-lite", "GPT Lite", ["low"]),
					chat("acme", "plain", "Plain"),
					// 模型自带默认档位 medium：切模型时沿用起始档位，自带默认不覆盖
					chat(
						"factory-droid",
						"claude-opus-5-5",
						"Claude Opus 5.5",
						["low", "medium", "high"],
						"medium",
					),
				],
				fetchedAt: 0,
				stale: false,
			});
		// `#` 引用候选：每个项目只有一条 #7，网页 URL 指向各自的仓库
		const refs = /^\/api\/v1\/projects\/([^/]+)\/github\/refs$/.exec(
			url.pathname,
		);
		if (refs) {
			const repo = refs[1] === "prj_a" ? "acme/widgets" : "acme/other";
			return Response.json({
				refs: [
					{
						number: 7,
						kind: "issue",
						title: "Login broken",
						state: "open",
						url: `https://github.com/${repo}/issues/7`,
						updatedAt: 1,
					},
				],
			});
		}
		return Response.json({ code: "not_found", message: "" }, { status: 404 });
	},
);

beforeEach(() => {
	defaultTarget = null;
	posts = [];
	postGate = Promise.resolve();
	failNextPost = false;
	saveGate = Promise.resolve();
	saveDown = false;
	saves = 0;
	deletes = [];
	identityRoles = IDENTITY_ROLES;
	providerList = ONE_PROVIDER;
	runnerList = null;
	noModels = false;
	projectList = [];
	vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
	vi.unstubAllGlobals();
	remoteDraft = undefined;
	resetComposerSync();
	resetComposerDrafts();
	resetWithheld();
	resetThreadStores();
	uiStore.getState().takeHomeSeed();
});

function Where() {
	return <span data-testid="where">{useLocation().pathname}</span>;
}

function renderHome(
	client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	}),
) {
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<HomePage />
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const capsule = () => screen.getByRole("button", { name: /^对象：/ });
const stage = () => document.querySelector(".home-stage") as HTMLElement;
const pills = () => screen.queryByTestId("home-pills");

/** 打开 role 胶囊（没开时），在选择器的目录里点该模型（目录读到后才有这一行）。 */
async function pickModel(selector: string) {
	if (!screen.queryByTestId("role-capsule-popover")) fireEvent.click(capsule());
	const row = await vi.waitFor(() => {
		const el = document.querySelector<HTMLElement>(
			`[data-model="${selector}"]`,
		);
		if (!el) throw new Error("模型列表未就绪");
		return el;
	});
	fireEvent.click(row);
}

/** 级别选项的级别名（去掉检视栏给 role 预设级别加的「预设」标注）。 */
const levelName = (r: HTMLElement) =>
	r.textContent?.replace(i18n.t("modelPicker.preset"), "") ?? null;

/** 打开 role 胶囊，读检视栏里思考级别的选项（跟着高亮项，默认高亮选中项；没有这一节时为 null）。 */
function thinkingLevels(): (string | null)[] | null {
	if (!screen.queryByTestId("role-capsule-popover")) fireEvent.click(capsule());
	const group = screen.queryByRole("radiogroup", { name: "思考级别" });
	return group ? within(group).getAllByRole("radio").map(levelName) : null;
}

/** 思考级别里选中的那一档（没有选中项时 undefined）。 */
const checkedLevel = () => {
	const on = screen
		.getAllByRole("radio")
		.find((r) => r.getAttribute("aria-checked") === "true");
	return on ? levelName(on) : undefined;
};

/** 胶囊右下角思考级别角标画的级别（没有角标时 undefined；弹层里 role 行的级别图形不算）。 */
const cornerLevel = () =>
	document
		.querySelector(".home-tray [role=img][data-level].absolute")
		?.getAttribute("data-level") ?? undefined;

function prompt(): HTMLTextAreaElement {
	return screen.getByRole("textbox", {
		name: i18n.t("newThread.prompt"),
	}) as HTMLTextAreaElement;
}

describe("首页草稿", () => {
	it("未等保存就切走，从项目页回来仍能接着写", () => {
		const view = renderHome();
		fireEvent.change(prompt(), { target: { value: "还没写完" } });
		view.unmount();
		uiStore.getState().seedHome({ text: "", projectId: "prj_a" });
		renderHome();
		expect(prompt()).toHaveValue("还没写完");
		act(() => uiStore.getState().seedHome({ text: "补充" }));
		expect(prompt()).toHaveValue("还没写完\n\n补充");
	});

	it("读取远端、保存本机修改，另一设备更新后用最新版本创建", async () => {
		remoteDraft = {
			rev: 3,
			text: "手机起草",
			state: "",
			updatedAt: 1,
			conflicts: [],
			withheld: { rev: 0, items: [], redactions: [], recalls: [] },
		};
		renderHome();
		await waitFor(() => expect(prompt()).toHaveValue("手机起草"));
		fireEvent.change(prompt(), { target: { value: "电脑接着写" } });
		await waitFor(() => expect(remoteDraft?.text).toBe("电脑接着写"));
		remoteDraft = { ...remoteDraft, rev: 5, text: "手机定稿" };
		act(() =>
			onComposerDraftEvent({
				type: "composer.draft",
				threadId: "home",
				cause: "saved",
				rev: 5,
				device: "b",
			}),
		);
		await waitFor(() => expect(prompt()).toHaveValue("手机定稿"));
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent("/t/T-new"),
		);
		expect(posts[0]?.body).toMatchObject({
			prompt: "手机定稿",
			homeDraft: { rev: 5, edited: false },
		});
		expect(prompt()).toHaveValue("");
	});
});

describe("首页的不可发送附件（T28）", () => {
	const image = {
		key: "k1",
		name: "shot.png",
		size: 3,
		attachment: {
			id: "att_SHOT",
			name: "shot.png",
			mime: "image/png",
			size: 3,
			sha256: "0",
			createdAt: 1,
		},
	};
	it("草稿里有打过码的原图：建线程时不带它，其他附件照常", async () => {
		const notes = {
			...image,
			key: "k2",
			name: "n.txt",
			attachment: { ...image.attachment, id: "att_NOTES", mime: "text/plain" },
		};
		remoteDraft = {
			rev: 3,
			text: "看看",
			state: encodeSyncState([], [image, notes]),
			updatedAt: 1,
			conflicts: [],
			withheld: {
				rev: 1,
				items: [{ ref: "att_SHOT", marks: ["m1"], redacted: false }],
				redactions: [],
				recalls: [],
			},
		};
		renderHome();
		await screen.findByText(i18n.t("attachments.withheldUnfinished"));
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]?.body).toMatchObject({ attachments: ["att_NOTES"] });
	});

	it("附件条上能编辑图片：打码与副本的来源都登记在首页，副本换下原图", async () => {
		const c = document.createElement("canvas");
		c.width = 40;
		c.height = 30;
		loadImage.mockResolvedValue({ source: c, width: 40, height: 30 });
		const server = new FakeWithheld();
		const paths: string[] = [];
		vi.stubGlobal("fetch", async (input: Request, init?: RequestInit) => {
			const res = input instanceof Request && (await server.handle(input));
			if (!res) return fetchMock(input, init);
			paths.push(new URL(input.url).pathname);
			return res;
		});
		remoteDraft = {
			rev: 3,
			text: "看看",
			state: encodeSyncState([], [image]),
			updatedAt: 1,
			conflicts: [],
			withheld: { rev: 0, items: [], redactions: [], recalls: [] },
		};
		renderHome();
		const button = (name: string) => screen.findByRole("button", { name });
		fireEvent.click(
			await button(i18n.t("imageAnnotator.open", { name: "shot.png" })),
		);
		const canvas = await screen.findByTestId("annotator-canvas");
		vi.spyOn(canvas, "getBoundingClientRect").mockReturnValue(
			new DOMRect(0, 0, 40, 30),
		);
		fireEvent.click(await button(i18n.t("imageAnnotator.tool.redact")));
		const at = { button: 0, pointerId: 1 };
		fireEvent.pointerDown(canvas, { ...at, clientX: 5, clientY: 5 });
		fireEvent.pointerUp(canvas, { ...at, clientX: 30, clientY: 20 });
		await waitFor(() =>
			expect(server.record().items.map((i) => i.ref)).toEqual(
				expect.arrayContaining(["k1", "att_SHOT"]),
			),
		);
		expect(paths).toContain("/api/v1/composer/home-draft/image-history");
		expect(paths).toContain("/api/v1/composer/home-draft/withheld");

		// 完成：来源也登记在首页，副本换下原图
		fireEvent.click(await button(i18n.t("imageAnnotator.done")));
		await screen.findByText("shot-annotated.png");
		expect(paths).toContain("/api/v1/composer/home-draft/derivations");
		expect(server.derived[0]).toMatchObject({
			parents: ["k1", "att_SHOT"],
			redacted: true,
		});
		expect(screen.queryByText("shot.png")).toBeNull();
		expect(screen.queryByTestId("annotator-canvas")).toBeNull();
		// 打码的边界写在附件条下面
		expect(screen.getByTestId("redacted-scope")).toBeInTheDocument();
	});
});

describe("首页思考强度按对象的模型能力列出", () => {
	it("default role：选中实际生效的那一档（gpt-x 没有自带默认，起始为配置的 high），不写「默认」", async () => {
		renderHome();
		await waitFor(() => expect(thinkingLevels()).toEqual(["自动", "低", "高"]));
		expect(checkedLevel()).toBe("高");
	});

	it("切模型沿用起始档位（Core 19）：支持 high、自带 medium 时仍是 high，自带默认档位不覆盖", async () => {
		renderHome();
		await pickModel("factory-droid/claude-opus-5-5");
		expect(thinkingLevels()).toEqual(["自动", "低", "中", "高"]);
		expect(checkedLevel()).toBe("高");
		expect(cornerLevel()).toBe("high");
	});

	it("起始档位按目标模型收窄：只支持 low 时选中低", async () => {
		renderHome();
		await pickModel("openai/gpt-lite");
		expect(thinkingLevels()).toEqual(["自动", "低"]);
		expect(checkedLevel()).toBe("低");
		expect(cornerLevel()).toBe("low");
	});

	it("指定目录里的模型：列出它支持的级别（加自动），选中实际生效的那一档", async () => {
		renderHome();
		await pickModel("openai/gpt-x");
		expect(thinkingLevels()).toEqual(["自动", "低", "高"]);
		expect(checkedLevel()).toBe("高");
		expect(cornerLevel()).toBe("high");
	});

	it("模型不能调节思考：没有思考强度一节，也没有角标", async () => {
		renderHome();
		await pickModel("acme/plain");
		expect(thinkingLevels()).toBeNull();
		expect(cornerLevel()).toBeUndefined();
	});

	it("选别的档带上 thinking 并画成角标；换模型后回到新模型上实际生效的级别", async () => {
		renderHome();
		await pickModel("openai/gpt-x");
		thinkingLevels();
		fireEvent.click(screen.getByRole("radio", { name: "低" }));
		expect(cornerLevel()).toBe("low");
		expect(capsule()).not.toHaveTextContent("低");
		// gpt-lite 只支持 low：配置的 high 收窄到 low
		await pickModel("openai/gpt-lite");
		expect(thinkingLevels()).toEqual(["自动", "低"]);
		expect(checkedLevel()).toBe("低");
	});

	it("选回实际生效的那一档：请求不带 thinkingLevel", async () => {
		renderHome();
		await pickModel("openai/gpt-x");
		thinkingLevels();
		fireEvent.click(screen.getByRole("radio", { name: "低" }));
		fireEvent.click(screen.getByRole("radio", { name: "高" }));
		fireEvent.change(prompt(), { target: { value: "跑一下" } });
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]?.body).not.toHaveProperty("thinkingLevel");
	});

	it("首页没有单独的模型胶囊与思考级别圆圈", () => {
		renderHome();
		expect(screen.queryByRole("button", { name: "默认模型" })).toBeNull();
		expect(screen.queryByRole("button", { name: /思考级别：/ })).toBeNull();
	});
});

describe("首屏对象与全局助手（M13 5.4）", () => {
	it("默认对象为 assistant：执行位置、项目、Profile 胶囊不在 DOM 中，托盘 data-target=assistant", async () => {
		defaultTarget = "assistant";
		renderHome();
		await waitFor(() => expect(stage().dataset.target).toBe("assistant"));
		expect(pills()).toBeNull();
		expect(screen.queryByRole("button", { name: /^无项目/ })).toBeNull();
		expect(capsule()).toHaveAccessibleName("对象：全局助手");
	});

	it("标题点名对象：全局助手与 role 带圆形头像；default role 不是别名时不点名", async () => {
		defaultTarget = "assistant";
		renderHome();
		const heading = () => screen.getByRole("heading", { level: 1 });
		const who = () => screen.queryByTestId("home-heading-who");
		await waitFor(() => expect(who()).toHaveTextContent("全局助手"));
		expect(who()?.querySelector("[data-avatar-shape=circle]")).not.toBeNull();
		expect(heading()).toHaveTextContent(/，想让\s*全局助手\s*做点什么？$/);

		fireEvent.click(capsule());
		fireEvent.click(screen.getByRole("button", { name: /^快速/ }));
		expect(who()).toHaveTextContent("快速");
		// 内置 role 的默认头像是 Nerd Font 字形，也算进文本
		expect(heading()).toHaveTextContent(/，想让.?快速\s*做点什么？$/u);

		fireEvent.click(capsule());
		fireEvent.click(screen.getByRole("button", { name: /^默认/ }));
		expect(who()).toBeNull();
		expect(heading()).toHaveTextContent(/，要做点什么？$/);
	});

	it("切到 role 后三胶囊出现，data-target 随选择变化；切回助手后收起", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		try {
			defaultTarget = "assistant";
			renderHome();
			await waitFor(() => expect(stage().dataset.target).toBe("assistant"));
			fireEvent.click(capsule());
			fireEvent.click(screen.getByRole("button", { name: /^快速/ }));
			expect(stage().dataset.target).toBe("role");
			expect(pills()).not.toBeNull();
			expect(pills()?.className).toContain("home-pills-in");
			expect(
				screen.getByRole("button", { name: "无项目" }),
			).toBeInTheDocument();

			fireEvent.click(capsule());
			fireEvent.click(screen.getByRole("button", { name: /^全局助手/ }));
			expect(stage().dataset.target).toBe("assistant");
			// leaving：先淡出，FADE_MS 后才离开 DOM
			expect(pills()?.className).toContain("home-pills-out");
			act(() => {
				vi.advanceTimersByTime(200);
			});
			expect(pills()).toBeNull();
		} finally {
			vi.useRealTimers();
		}
	});

	it("助手发送：POST assistant/conversations，请求体含 prompt，然后跳到 /assistant/:id", async () => {
		defaultTarget = "assistant";
		renderHome();
		await waitFor(() => expect(stage().dataset.target).toBe("assistant"));
		fireEvent.change(prompt(), { target: { value: "帮我整理下周计划" } });
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent(
				"/assistant/T-asst",
			),
		);
		expect(posts).toEqual([
			{
				path: "/api/v1/assistant/conversations",
				body: { prompt: "帮我整理下周计划" },
			},
		]);
	});

	it("普通发送：新建线程带所选 role", async () => {
		renderHome();
		fireEvent.click(capsule());
		fireEvent.click(screen.getByRole("button", { name: /^思考/ }));
		fireEvent.change(prompt(), { target: { value: "修个 bug" } });
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]).toMatchObject({
			path: "/api/v1/threads",
			body: { prompt: "修个 bug", role: "slow" },
		});
		expect(posts[0]?.body).not.toHaveProperty("model");
	});

	it("Ctrl+S 打开 role 胶囊，再按一次关上", () => {
		renderHome();
		fireEvent.keyDown(window, { key: "s", ctrlKey: true });
		expect(screen.getByTestId("role-capsule-popover")).toBeInTheDocument();
		expect(capsule()).toHaveAttribute("aria-expanded", "true");
		fireEvent.keyDown(window, { key: "s", ctrlKey: true });
		expect(screen.queryByTestId("role-capsule-popover")).toBeNull();
	});

	it("Ctrl+P 在 cycleOrder 的 role 间轮换（跳过没配置模型的），浮出角色轨，并屏蔽打印", async () => {
		identityRoles = [
			{ role: "smol", inCycle: true, selector: "openai/gpt-lite" },
			{ role: "default", inCycle: true, selector: "openai/gpt-x" },
			{ role: "slow", inCycle: true },
		];
		defaultTarget = "assistant";
		renderHome();
		await waitFor(() => expect(stage().dataset.target).toBe("assistant"));
		const press = (shiftKey = false) => {
			const ev = new KeyboardEvent("keydown", {
				key: "p",
				ctrlKey: true,
				shiftKey,
				bubbles: true,
				cancelable: true,
			});
			act(() => {
				window.dispatchEvent(ev);
			});
			return ev;
		};
		// 全局助手不在轨道里：从第一个可用 role 开始
		await waitFor(() => {
			expect(press().defaultPrevented).toBe(true);
			expect(capsule()).toHaveAccessibleName("对象：快速");
		});
		const track = screen.getByRole("radiogroup", { name: "角色模型" });
		expect(within(track).getByRole("radio", { name: "快速" })).toHaveAttribute(
			"aria-checked",
			"true",
		);
		expect(within(track).getByRole("radio", { name: "思考" })).toHaveAttribute(
			"aria-disabled",
			"true",
		);
		// 没配置模型的「思考」被跳过：快速 → 默认 → 快速
		press();
		expect(stage().dataset.target).toBe("role");
		expect(within(track).getByRole("radio", { name: "默认" })).toHaveAttribute(
			"aria-checked",
			"true",
		);
		press(true);
		expect(capsule()).toHaveAccessibleName("对象：快速");

		fireEvent.change(prompt(), { target: { value: "修个 bug" } });
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]).toMatchObject({
			path: "/api/v1/threads",
			body: { prompt: "修个 bug", role: "smol" },
		});
	});
});

describe("执行位置胶囊直接显示默认落点", () => {
	const provider = (name: string, types: string[], defaultType?: string) => ({
		id: `prov_${name}`,
		name,
		driver: "docker",
		online: true,
		createdAt: 1,
		defaultType,
		orbTypes: types.map((n) => ({ name: n, cpus: 2, memoryMB: 2048 })),
	});
	const twoProviders = () => [
		provider("local", ["small", "medium"], "medium"),
		provider("remote", ["big"], "big"),
	];
	beforeEach(() => {
		providerList = {
			providers: twoProviders(),
			orbDefaults: { provider: "local" },
		};
		projectList = [
			{
				id: "prj_1",
				name: "oryn",
				shallowClone: false,
				defaultProvider: "remote",
				defaultOrbType: "big",
				createdAt: 1,
				updatedAt: 1,
			},
		];
	});
	const executorPill = () =>
		screen.findByRole("button", { name: /^(local|remote|新 orb)/ });
	async function expectFollowDefault() {
		fireEvent.change(prompt(), { target: { value: "跑一下" } });
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]?.body).toHaveProperty("executor", { kind: "new_orb" });
	}

	it("没有项目：按 orb_defaults 的 provider 与它的 defaultType 显示，请求仍不带 provider", async () => {
		renderHome();
		await waitFor(async () =>
			expect(await executorPill()).toHaveAccessibleName("local · medium"),
		);
		await expectFollowDefault();
	});

	it("项目默认优先于 orb_defaults；选别的类型带上它，选回默认落点恢复跟随", async () => {
		renderHome();
		fireEvent.click(await screen.findByRole("button", { name: "无项目" }));
		fireEvent.click(await screen.findByRole("button", { name: /^oryn/ }));
		await waitFor(async () =>
			expect(await executorPill()).toHaveAccessibleName("remote · big"),
		);
		fireEvent.click(await executorPill());
		fireEvent.click(screen.getByRole("button", { name: /^local\s*small/ }));
		expect(await executorPill()).toHaveAccessibleName("local · small");
		fireEvent.click(await executorPill());
		fireEvent.click(screen.getByRole("button", { name: /^remote\s*big/ }));
		await expectFollowDefault();
	});

	/** 选项目 oryn、local · small 与 gpt-lite，写一句话。 */
	async function choose() {
		fireEvent.click(await screen.findByRole("button", { name: "无项目" }));
		fireEvent.click(await screen.findByRole("button", { name: /^oryn/ }));
		await screen.findByRole("button", { name: "remote · big" });
		fireEvent.click(await executorPill());
		fireEvent.click(screen.getByRole("button", { name: /^local\s*small/ }));
		await pickModel("openai/gpt-lite");
		fireEvent.change(prompt(), { target: { value: "跑一下" } });
	}

	it("选好的项目、机器和模型：离开再回来、刷新都不变；发出后只留项目和机器", async () => {
		const first = renderHome();
		await choose();
		first.unmount();
		const second = renderHome();
		expect(await executorPill()).toHaveAccessibleName("local · small");
		expect(capsule()).toHaveAccessibleName("对象：Lite");
		second.unmount();
		// 刷新：内存里的都没了，从本机存储读
		reloadHomeChoice();
		renderHome();
		expect(await executorPill()).toHaveAccessibleName("local · small");
		await screen.findByRole("button", { name: "oryn" });
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]?.body).toMatchObject({
			projectId: "prj_1",
			executor: { kind: "new_orb", provider: "local", type: "small" },
			model: { provider: "openai", id: "gpt-lite" },
		});
		await waitFor(() =>
			expect(getHomeChoice()).toMatchObject({
				projectId: "prj_1",
				executor: { provider: "local", type: "small" },
				target: null,
			}),
		);
	});

	it("上次选的项目和机器已经没有了：改回默认并说明，不带着旧的发出去", async () => {
		const first = renderHome();
		await choose();
		first.unmount();
		projectList = [];
		providerList = {
			providers: [
				{ ...twoProviders()[0], disabledAt: 5 },
				...twoProviders().slice(1),
			],
		};
		renderHome();
		expect(await screen.findByTestId("home-dropped")).toHaveTextContent(
			"项目、local",
		);
		expect(screen.getByRole("button", { name: "无项目" })).toBeVisible();
		expect(await executorPill()).toHaveAccessibleName("remote · big");
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]?.body).not.toHaveProperty("projectId");
		expect(posts[0]?.body).toHaveProperty("executor", { kind: "new_orb" });
	});

	it("上次选的机器离线了：改回默认并说明", async () => {
		patchHomeChoice({
			executor: { kind: "new_orb", provider: "remote", type: "big" },
		});
		providerList = {
			...providerList,
			providers: [twoProviders()[0], { ...twoProviders()[1], online: false }],
		};
		renderHome();
		expect(await screen.findByTestId("home-dropped")).toHaveTextContent(
			"remote",
		);
		expect(await executorPill()).toHaveAccessibleName("local · medium");
	});

	it("从另一个项目过来新建：上次选的机器不跟过去，按那个项目的默认", async () => {
		const first = renderHome();
		await choose();
		first.unmount();
		projectList = [
			...projectList,
			{ ...(projectList[0] as object), id: "prj_2", name: "docs" },
		];
		uiStore.getState().seedHome({ text: "", projectId: "prj_2" });
		renderHome();
		expect(
			await screen.findByRole("button", { name: "remote · big" }),
		).toBeVisible();
	});

	it("上次选了全局助手没发：从项目点「新线程」照样是那个项目的工作线程", async () => {
		patchHomeChoice({ target: { kind: "assistant" } });
		uiStore.getState().seedHome({ text: "修一下", projectId: "prj_1" });
		renderHome();
		await screen.findByRole("button", { name: "oryn" });
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		expect(posts[0]).toMatchObject({
			path: "/api/v1/threads",
			body: { projectId: "prj_1" },
		});
	});

	it("分享时选了「不选项目」：不沿用上次的项目和机器", async () => {
		patchHomeChoice({
			projectId: "prj_1",
			executor: { kind: "new_orb", provider: "remote", type: "big" },
		});
		uiStore.getState().seedHome({ text: "看看这个", projectId: null });
		renderHome();
		expect(await screen.findByRole("button", { name: "无项目" })).toBeVisible();
		expect(
			await screen.findByRole("button", { name: "local · medium" }),
		).toBeVisible();
	});

	it("上次的项目刚归档，这次从别的项目过来：留着新项目，不当成失效清掉", async () => {
		patchHomeChoice({ projectId: "prj_old" });
		reloadHomeChoice();
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false, staleTime: 60_000 } },
		});
		client.setQueryData(["projects"], { projects: projectList });
		uiStore.getState().seedHome({ text: "", projectId: "prj_1" });
		renderHome(client);
		expect(await screen.findByRole("button", { name: "oryn" })).toBeVisible();
		expect(getHomeChoice().projectId).toBe("prj_1");
		expect(screen.queryByTestId("home-dropped")).toBeNull();
	});

	it("手机上模型、机器、项目都写出名字", async () => {
		const width = window.innerWidth;
		window.innerWidth = 390;
		try {
			renderHome();
			await waitFor(async () =>
				expect(await executorPill()).toHaveTextContent("local"),
			);
			await waitFor(() => expect(capsule()).toHaveTextContent("X"));
			expect(screen.getByRole("button", { name: "无项目" })).toHaveTextContent(
				"无项目",
			);
		} finally {
			window.innerWidth = width;
		}
	});

	it("多个 provider 又没有任何默认：只写「新 orb」", async () => {
		providerList = { providers: twoProviders() };
		renderHome();
		await screen.findByRole("button", { name: "无项目" });
		await act(async () => {});
		expect(await executorPill()).toHaveAccessibleName("新 orb");
	});
});

describe("系统分享选了「新线程」：经 seedHome 预填新建线程框", () => {
	const shot: Attachment = {
		id: "att_s1",
		name: "shot.png",
		mime: "image/png",
		size: 2048,
		sha256: "0".repeat(64),
		createdAt: 0,
	};

	function prompt(): HTMLTextAreaElement {
		return screen.getByRole("textbox", {
			name: i18n.t("newThread.prompt"),
		}) as HTMLTextAreaElement;
	}

	it("文字进输入框、附件成为条目，种子随即取走", () => {
		uiStore.getState().seedHome({
			text: "https://example.com/post",
			attachments: [shot],
		});
		renderHome();
		expect(prompt().value).toBe("https://example.com/post");
		expect(screen.getByText("shot.png")).toBeInTheDocument();
		expect(uiStore.getState().homeSeed).toBeNull();
	});

	it("执行位置是线上的 box 时写明改动马上生效", async () => {
		uiStore.getState().seedHome({
			text: "",
			executor: { kind: "box", boxId: "box_1" },
		});
		renderHome();
		expect(
			await screen.findByText(i18n.t("newThread.boxLive")),
		).toBeInTheDocument();
	});

	it("首屏偏好是全局助手时切回工作线程：分享来的线程附件可以发送", async () => {
		defaultTarget = "assistant";
		renderHome();
		await waitFor(() => expect(stage().dataset.target).toBe("assistant"));
		act(() => {
			uiStore.getState().seedHome({
				text: "分享的文字",
				attachments: [shot],
			});
		});
		expect(prompt().value).toBe("分享的文字");
		await waitFor(() => expect(stage().dataset.target).not.toBe("assistant"));
		expect(screen.getByText("shot.png")).toBeInTheDocument();
		expect(
			screen.queryByText(i18n.t("attachments.notForAssistant")),
		).toBeNull();
	});
});

describe("首页输入框与线程页同一套能力", () => {
	it("发送键设成 ⌘/Ctrl+Enter：回车只换行，Ctrl+回车才发送", async () => {
		setSendKey("mod");
		try {
			renderHome();
			fireEvent.change(prompt(), { target: { value: "第一行" } });
			// 未被拦下的回车交给浏览器换行
			expect(fireEvent.keyDown(prompt(), { key: "Enter" })).toBe(true);
			expect(screen.getByTestId("where")).toHaveTextContent("/");
			fireEvent.keyDown(prompt(), { key: "Enter", ctrlKey: true });
			await waitFor(() => expect(posts).toHaveLength(1));
			expect(posts[0]?.body).toHaveProperty("prompt", "第一行");
		} finally {
			setSendKey("enter");
		}
	});

	it("写长了跟着长高，到四成窗口高为止", () => {
		let content = 202;
		const spy = vi
			.spyOn(HTMLTextAreaElement.prototype, "scrollHeight", "get")
			.mockImplementation(() => content);
		try {
			renderHome();
			expect(prompt().style.height).toBe("202px");
			content = 5000;
			fireEvent.change(prompt(), { target: { value: "很长" } });
			expect(prompt().style.height).toBe(
				`${Math.round(window.innerHeight * 0.4)}px`,
			);
		} finally {
			spy.mockRestore();
		}
	});

	it("放大编辑：接着同一份内容和光标写，Esc 收起后还在", () => {
		renderHome();
		fireEvent.change(prompt(), { target: { value: "写一段长说明" } });
		prompt().setSelectionRange(2, 2);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("composerExpand.open") }),
		);
		const layer = screen.getByTestId("composer-expanded");
		expect(layer).toContainElement(prompt());
		expect(prompt()).toHaveValue("写一段长说明");
		expect(prompt().selectionStart).toBe(2);
		fireEvent.keyDown(prompt(), { key: "Escape" });
		expect(screen.queryByTestId("composer-expanded")).toBeNull();
		expect(prompt()).toHaveFocus();
		expect(prompt().selectionStart).toBe(2);
	});
});

describe("首页输入框中文输入法回车确认不误发送", () => {
	it("组字期间及 Safari 补发的 keyCode=229 Enter 不触发新建发送，确认后再次 Enter 才发送", async () => {
		renderHome();
		const el = screen.getByRole("textbox", {
			name: i18n.t("newThread.prompt"),
		}) as HTMLTextAreaElement;

		// 场景 1：compositionstart 与 compositionend 之间（即使 isComposing=false）
		fireEvent.compositionStart(el);
		fireEvent.change(el, { target: { value: "hello" } });
		fireEvent.keyDown(el, { key: "Enter", keyCode: 13, isComposing: false });
		await act(async () => {
			await Promise.resolve();
		});
		expect(posts).toHaveLength(0);

		// 场景 2：Safari/WKWebView 在 compositionend 后补发 keyCode=229
		fireEvent.compositionEnd(el, { data: "hello" });
		fireEvent.keyDown(el, { key: "Enter", keyCode: 229, isComposing: false });
		await act(async () => {
			await Promise.resolve();
		});
		expect(posts).toHaveLength(0);

		// 确认完成后再次按 Enter 应正常发送
		fireEvent.keyDown(el, { key: "Enter", keyCode: 13 });
		await waitFor(() => {
			expect(posts.some((p) => p.path === "/api/v1/threads")).toBe(true);
		});
	});
});

/** 让之后的写请求挂起，返回放行函数（tsconfig 的 lib 不含 Promise.withResolvers）。 */
function holdPosts(): () => void {
	let release: () => void = () => undefined;
	postGate = new Promise<void>((r) => {
		release = r;
	});
	return release;
}
const settle = () =>
	act(async () => {
		await new Promise((r) => setTimeout(r, 20));
	});

describe("首页创建请求在途时不重复发起（WP1-01）", () => {
	it("提交后接着写的带进新线程的输入框，首页不留下已发的那条", async () => {
		const release = holdPosts();
		remoteDraft = {
			rev: 1,
			text: "旧稿",
			state: "",
			updatedAt: 1,
			conflicts: [],
			withheld: { rev: 0, items: [], redactions: [], recalls: [] },
		};
		renderHome();
		await waitFor(() => expect(prompt()).toHaveValue("旧稿"));
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		fireEvent.change(prompt(), { target: { value: "旧稿，另外加个用例" } });
		release();
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent("/t/T-new"),
		);
		expect(prompt()).toHaveValue("");
		expect(getComposerDraft("T-new").text).toBe("，另外加个用例");
	});

	describe("草稿正在保存时点发送", () => {
		const threads = () => posts.filter((p) => p.path === "/api/v1/threads");
		/** 改成「修登录」、等它开始保存（应答挂着）再点发送；返回放行函数。 */
		const sendWhileSaving = async (file?: string) => {
			remoteDraft = {
				rev: 1,
				text: "旧稿",
				state: "",
				updatedAt: 1,
				conflicts: [],
				withheld: { rev: 0, items: [], redactions: [], recalls: [] },
			};
			let release = () => {};
			saveGate = new Promise<void>((r) => {
				release = r;
			});
			const view = renderHome();
			await waitFor(() => expect(prompt()).toHaveValue("旧稿"));
			if (file) {
				upload.mockResolvedValueOnce({
					id: "att_NOTES",
					name: file,
					mime: "text/plain",
					size: 3,
					sha256: "0",
					createdAt: 1,
				});
				fireEvent.change(screen.getByTestId("attach-file-input"), {
					target: { files: [new File(["abc"], file, { type: "text/plain" })] },
				});
				await waitFor(() =>
					expect(getComposerDraft("home").attachments).toHaveLength(1),
				);
			}
			// 附件在正文里有占位，删掉占位就是移除它
			const el = prompt() as HTMLTextAreaElement;
			fireEvent.change(el, {
				target: { value: el.value.replace("旧稿", "修登录") },
			});
			await waitFor(() => expect(saves).toBe(1));
			fireEvent.keyDown(prompt(), { key: "Enter" });
			return Object.assign(release, { view });
		};
		const type = (value: string) =>
			fireEvent.change(prompt(), { target: { value } });

		it("接着打字：点的那一刻的内容照发，后写的带进新线程；连点只建一条", async () => {
			const release = await sendWhileSaving();
			type("修登录，再");
			fireEvent.keyDown(prompt(), { key: "Enter" });
			// 等保存的时候一直在打字，不再排新的保存，发送不会一直等下去
			await act(() => new Promise((r) => setTimeout(r, 600)));
			type("修登录，再改首页");
			release();
			await waitFor(() =>
				expect(screen.getByTestId("where")).toHaveTextContent("/t/T-new"),
			);
			expect(threads()).toHaveLength(1);
			expect(threads()[0]?.body).toMatchObject({
				prompt: "修登录",
				homeDraft: { rev: 2, edited: false },
			});
			expect(saves).toBe(1);
			expect(prompt()).toHaveValue("");
			expect(getComposerDraft("T-new").text).toBe("，再改首页");
		});

		it.each([
			[
				"删掉附件",
				() =>
					fireEvent.click(
						screen.getByRole("button", {
							name: i18n.t("attachments.remove", { name: "notes.txt" }),
						}),
					),
			],
			[
				"改发给全局助手",
				() => patchHomeChoice({ target: { kind: "assistant" } }),
			],
		])(
			"等的时候%s：发出的那条照样带着，不删已上传的文件",
			async (_, change) => {
				const release = await sendWhileSaving("notes.txt");
				act(() => void change());
				release();
				await waitFor(() => expect(threads()).toHaveLength(1));
				expect(threads()[0]?.body).toMatchObject({
					attachments: ["att_NOTES"],
				});
				expect(deletes).toEqual([]);
			},
		);

		it("切走再回来又点一次：不发第二条，已发的不留下、也不带进新线程", async () => {
			const release = await sendWhileSaving();
			const answer = holdPosts();
			release();
			await waitFor(() => expect(threads()).toHaveLength(1));
			release.view.unmount();
			renderHome();
			type("修登录，再改首页");
			fireEvent.keyDown(prompt(), { key: "Enter" });
			await screen.findByText(i18n.t("composer.sync.changed"));
			answer();
			await waitFor(() => expect(prompt()).toHaveValue(""));
			expect(threads()).toHaveLength(1);
			expect(getComposerDraft("T-new").text).toBe("，再改首页");
		});

		describe("新建成了、还没跳过去", () => {
			let jump: () => void;
			beforeEach(() => {
				Object.assign(document, {
					startViewTransition: (go: () => void) => {
						let end = () => {};
						jump = () => {
							go();
							end();
						};
						return {
							finished: new Promise<void>((r) => {
								end = r;
							}),
						};
					},
				});
			});
			afterEach(() => {
				Reflect.deleteProperty(document, "startViewTransition");
			});
			const arrive = async (file?: string) => {
				const release = await sendWhileSaving(file);
				act(() => prompt().focus());
				type(`${(prompt() as HTMLTextAreaElement).value}，再改首页`);
				release();
				await waitFor(() => expect(threads()).toHaveLength(1));
				await settle();
				return release.view;
			};

			it("这时刷新：本机底稿里只有接着写的，发出的那份不会再放回来", async () => {
				setJournalSession("s1");
				await arrive();
				const kept = JSON.stringify({ ...localStorage });
				expect(kept).toContain("，再改首页");
				expect(kept).not.toContain("修登录");
			});

			const addLater = async () => {
				upload.mockResolvedValueOnce({
					id: "att_LATER",
					name: "later.txt",
					mime: "text/plain",
					size: 3,
					sha256: "0",
					createdAt: 1,
				});
				fireEvent.change(screen.getByTestId("attach-file-input"), {
					target: {
						files: [new File(["abc"], "later.txt", { type: "text/plain" })],
					},
				});
				await waitFor(() =>
					expect(
						getComposerDraft("home").attachments.map((a) => a.attachment?.id),
					).toContain("att_LATER"),
				);
			};
			const ids = (id: string) =>
				getComposerDraft(id).attachments.map((a) => a.attachment?.id);

			it.each([undefined, "notes.txt"])(
				"这时加的附件只进新线程，回到首页一个都没有（首条带着 %s）",
				async (first) => {
					const view = await arrive(first);
					await addLater();
					view.unmount();
					expect(ids("T-new")).toEqual(["att_LATER"]);
					renderHome();
					await settle();
					expect(ids("home")).toEqual([]);
					expect(screen.queryByText(/later\.txt|notes\.txt/)).toBeNull();
				},
			);

			it("离开以后别的设备加的附件，回到首页还在", async () => {
				(await arrive()).unmount();
				const phone = {
					key: "p1",
					name: "phone.png",
					size: 3,
					attachment: {
						id: "att_PHONE",
						name: "phone.png",
						mime: "image/png",
						size: 3,
						sha256: "0",
						createdAt: 1,
					},
				};
				if (remoteDraft)
					remoteDraft = {
						...remoteDraft,
						rev: 9,
						text: "看图",
						state: encodeSyncState([], [phone]),
					};
				onComposerDraftEvent({
					type: "composer.draft",
					threadId: "home",
					cause: "saved",
					rev: 9,
					device: "b",
				});
				await waitFor(() => expect(ids("home")).toEqual(["att_PHONE"]));
				renderHome();
				await settle();
				expect(ids("home")).toEqual(["att_PHONE"]);
			});

			it("接着打的字、别的设备这时写的首页草稿：各归各的", async () => {
				await arrive();
				type("");
				if (remoteDraft)
					remoteDraft = { ...remoteDraft, rev: 9, text: "手机新写的" };
				act(() =>
					onComposerDraftEvent({
						type: "composer.draft",
						threadId: "home",
						cause: "saved",
						rev: 9,
						device: "b",
					}),
				);
				await settle();
				type("，再改设置");
				act(() => jump());
				await waitFor(() => expect(prompt()).toHaveValue("手机新写的"));
				expect(getComposerDraft("T-new").text).toBe("，再改设置");
			});

			it("没跳成就按了返回：首页还能再发", async () => {
				await arrive();
				act(() => void window.dispatchEvent(new PopStateEvent("popstate")));
				expect(prompt()).toHaveValue("");
				expect(getComposerDraft("T-new").text).toBe("，再改首页");
				jump();
				type("另一件事");
				fireEvent.keyDown(prompt(), { key: "Enter" });
				await waitFor(() => expect(threads()).toHaveLength(2));
				expect(threads()[1]?.body).toMatchObject({ prompt: "另一件事" });
			});
		});

		it("保存失败：照常发出", async () => {
			const release = await sendWhileSaving();
			saveDown = true;
			type("修登录，再改首页");
			release();
			await waitFor(() => expect(threads()).toHaveLength(1));
			expect(threads()[0]?.body).toMatchObject({ prompt: "修登录" });
		});

		it.each(["修登录", "修登录，再改首页"])(
			"别的设备同时改了：不发、不覆盖那一版，提示接着打字也在（框里是「%s」）",
			async (now) => {
				const release = await sendWhileSaving();
				if (now !== "修登录") type(now);
				if (remoteDraft)
					remoteDraft = { ...remoteDraft, rev: 7, text: "手机定稿" };
				release();
				const alert = await screen.findByText(i18n.t("composer.sync.changed"));
				expect(threads()).toHaveLength(0);
				expect(remoteDraft?.text).toBe("手机定稿");
				expect(prompt()).toHaveValue(now === "修登录" ? "手机定稿" : now);
				type("又打了几个字");
				expect(alert).toBeInTheDocument();
			},
		);

		it("没建成：字都留在框里，提示接着打字也在，再发一次就好", async () => {
			const release = await sendWhileSaving();
			type("修登录，再改首页");
			failNextPost = true;
			release();
			const alert = await screen.findByRole("alert");
			expect(prompt()).toHaveValue("修登录，再改首页");
			type("修登录，再改首页吧");
			expect(alert).toBeInTheDocument();
			fireEvent.keyDown(prompt(), { key: "Enter" });
			await waitFor(() => expect(threads()).toHaveLength(2));
			expect(threads()[1]?.body).toMatchObject({
				prompt: "修登录，再改首页吧",
			});
			expect(screen.queryByRole("alert")).toBeNull();
		});
	});

	it("断网时按发送：连上后才新建，只建一条；取消后不发，内容还在", async () => {
		connectionStore.setState({ status: "reconnecting" });
		try {
			renderHome();
			fireEvent.change(prompt(), { target: { value: "地铁里写的" } });
			fireEvent.keyDown(prompt(), { key: "Enter" });
			const waiting = await screen.findByTestId("home-offline");
			fireEvent.click(within(waiting).getByRole("button"));
			act(() => connectionStore.setState({ status: "open" }));
			await settle();
			expect(posts).toHaveLength(0);
			expect(prompt()).toHaveValue("地铁里写的");

			act(() => connectionStore.setState({ status: "reconnecting" }));
			fireEvent.keyDown(prompt(), { key: "Enter" });
			fireEvent.keyDown(prompt(), { key: "Enter" });
			await screen.findByTestId("home-offline");
			act(() => connectionStore.setState({ status: "open" }));
			await waitFor(() => expect(posts).toHaveLength(1));
			await settle();
			expect(posts).toHaveLength(1);
			expect(posts[0]?.body).toMatchObject({ prompt: "地铁里写的" });
		} finally {
			connectionStore.setState({ status: "idle" });
		}
	});

	it("工作线程：首个 POST /threads 在途时再按 Enter，只发一个请求", async () => {
		const release = holdPosts();
		renderHome();
		fireEvent.change(prompt(), { target: { value: "修个 bug" } });
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await settle();
		release();
		await settle();
		expect(posts.filter((p) => p.path === "/api/v1/threads")).toHaveLength(1);
	});

	it("全局助手：首个 POST /assistant/conversations 在途时再按 Enter，只发一个请求", async () => {
		const release = holdPosts();
		defaultTarget = "assistant";
		renderHome();
		await waitFor(() => expect(stage().dataset.target).toBe("assistant"));
		fireEvent.change(prompt(), { target: { value: "帮我整理下周计划" } });
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() => expect(posts).toHaveLength(1));
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await settle();
		release();
		await settle();
		expect(
			posts.filter((p) => p.path === "/api/v1/assistant/conversations"),
		).toHaveLength(1);
	});

	it("创建失败后放开：再按 Enter 可以重新发送", async () => {
		failNextPost = true;
		renderHome();
		fireEvent.change(prompt(), { target: { value: "修个 bug" } });
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await screen.findByRole("alert");
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() =>
			expect(posts.filter((p) => p.path === "/api/v1/threads")).toHaveLength(2),
		);
	});
});

describe("首页 # 引用", () => {
	const bound = (id: string, name: string, repo: string) => ({
		id,
		name,
		repoUrl: `https://github.com/${repo}`,
		shallowClone: false,
		createdAt: 1,
		updatedAt: 1,
		github: {
			repoId: 1,
			fullName: repo,
			bound: true,
			listen: { reviews: true, comments: true, ci: true },
		},
	});

	it("选中的引用带上候选所在仓库：换到另一个项目再发送，仍指向原仓库", async () => {
		projectList = [
			bound("prj_a", "widgets", "acme/widgets"),
			bound("prj_b", "other", "acme/other"),
		];
		renderHome();
		fireEvent.click(await screen.findByRole("button", { name: "无项目" }));
		fireEvent.click(await screen.findByRole("button", { name: /^widgets/ }));
		fireEvent.change(prompt(), { target: { value: "看下#" } });
		await screen.findByRole("option", { name: /#7/ });
		fireEvent.keyDown(prompt(), { key: "Enter" });
		// 选中即换成引用占位（同仓库只写 `#7`），发送时展开成 `issue://`
		expect(prompt().value).toBe(`看下 ${GLYPH.issue}\u2009#7 `);
		fireEvent.click(screen.getByRole("button", { name: /^widgets/ }));
		fireEvent.click(await screen.findByRole("button", { name: /^other/ }));
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() =>
			expect(posts.filter((p) => p.path === "/api/v1/threads")).toHaveLength(1),
		);
		expect(posts[0]?.body).toMatchObject({
			projectId: "prj_b",
			prompt: expect.stringContaining("issue://acme/widgets/7"),
		});
	});
});

describe("项目弹层的排序", () => {
	const prj = (id: string, name: string, createdAt: number) => ({
		id,
		name,
		shallowClone: false,
		createdAt,
		updatedAt: createdAt,
	});

	it("按最近一次提示排序（没有线程按创建时间），已归档不列；「无项目」在头、「新建项目」在尾", async () => {
		projectList = [
			prj("prj_a", "alpha", 1),
			prj("prj_b", "beta", 50),
			prj("prj_c", "gamma", 2),
			{ ...prj("prj_x", "old", 99), archivedAt: 100 },
		];
		const th = (id: string, projectId: string) => ({
			id,
			projectId,
			title: id,
			titleSource: "auto" as const,
			state: "idle" as const,
			stateChangedAt: 1,
			pinned: false,
			labels: [],
			unread: false,
			createdAt: 1,
			updatedAt: 1,
		});
		indexStore.getState().setAll(
			[
				// gamma 最近收到提示；alpha 的线程只是 agent 刚回复过（lastMessageAt 新、提示旧）
				{ ...th("T1", "prj_c"), lastPromptAt: 80 },
				{ ...th("T2", "prj_a"), lastPromptAt: 10, lastMessageAt: 999 },
			],
			1,
		);
		renderHome();
		fireEvent.click(await screen.findByRole("button", { name: "无项目" }));
		const list = await screen.findByTestId("home-project-list");
		await waitFor(() =>
			expect(within(list).getAllByRole("button")).toHaveLength(3),
		);
		const rows = within(list).getAllByRole("button");
		["gamma", "beta", "alpha"].forEach((name, i) => {
			expect(rows[i]).toHaveAccessibleName(name);
		});
		const all = screen
			.getAllByRole("button")
			.filter((b) => b.closest("[data-floating]"));
		expect(all.at(0)).toHaveAccessibleName("无项目");
		expect(all.at(-1)).toHaveAccessibleName(i18n.t("projects.new"));
	});
});

describe("项目弹层里新建项目", () => {
	it("在对话框里创建后选中新项目，新线程带上它；不离开首页", async () => {
		renderHome();
		fireEvent.click(await screen.findByRole("button", { name: "无项目" }));
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("projects.new") }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: i18n.t("projects.new"),
		});
		fireEvent.change(within(dialog).getByLabelText("名称"), {
			target: { value: "fresh" },
		});
		fireEvent.click(within(dialog).getByRole("button", { name: "创建" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(posts[0]).toEqual({
			path: "/api/v1/projects",
			body: { name: "fresh", shallowClone: false },
		});
		expect(
			await screen.findByRole("button", { name: /^fresh/ }),
		).toBeInTheDocument();
		expect(screen.getByTestId("where")).toHaveTextContent(/^\/$/);
		fireEvent.change(prompt(), { target: { value: "开工" } });
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() =>
			expect(posts.filter((p) => p.path === "/api/v1/threads")).toHaveLength(1),
		);
		expect(posts.find((p) => p.path === "/api/v1/threads")?.body).toMatchObject(
			{ projectId: "prj_new" },
		);
	});

	it("保存途中取消、改选别的项目并重开表单：迟到的成功不改选择、不关新表单", async () => {
		projectList = [
			{
				id: "prj_1",
				name: "oryn",
				shallowClone: false,
				createdAt: 1,
				updatedAt: 1,
			},
		];
		const release = holdPosts();
		renderHome();
		fireEvent.click(await screen.findByRole("button", { name: "无项目" }));
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("projects.new") }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: i18n.t("projects.new"),
		});
		fireEvent.change(within(dialog).getByLabelText("名称"), {
			target: { value: "late" },
		});
		fireEvent.click(within(dialog).getByRole("button", { name: "创建" }));
		await waitFor(() => expect(posts).toHaveLength(1));
		fireEvent.click(within(dialog).getByRole("button", { name: "取消" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		fireEvent.click(screen.getByRole("button", { name: "无项目" }));
		fireEvent.click(await screen.findByRole("button", { name: /^oryn/ }));
		fireEvent.click(screen.getByRole("button", { name: "oryn" }));
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("projects.new") }),
		);
		await screen.findByRole("dialog", { name: i18n.t("projects.new") });
		const before = fetchMock.mock.calls.length;
		release();
		// 旧表单在创建成功后先刷新项目列表、再回调：等到刷新请求发出，再给回调留一轮宏任务
		await waitFor(() =>
			expect(
				fetchMock.mock.calls
					.slice(before)
					.some(([input]) =>
						String(input instanceof Request ? input.url : input).endsWith(
							"/api/v1/projects",
						),
					),
			).toBe(true),
		);
		await settle();
		expect(
			screen.getByRole("dialog", { name: i18n.t("projects.new") }),
		).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "oryn" })).toBeInTheDocument();
	});

	it("取消：不发请求，仍是无项目", async () => {
		renderHome();
		fireEvent.click(await screen.findByRole("button", { name: "无项目" }));
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("projects.new") }),
		);
		const dialog = await screen.findByRole("dialog", {
			name: i18n.t("projects.new"),
		});
		fireEvent.click(within(dialog).getByRole("button", { name: "取消" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(posts).toHaveLength(0);
		expect(screen.getByRole("button", { name: "无项目" })).toBeInTheDocument();
	});
});

describe("首页输入框的占位与密钥", () => {
	const lines = (n: number) =>
		Array.from({ length: n }, (_, i) => `line ${i + 1}`).join("\n");

	it("长粘贴折叠成占位，新建线程的提示词是展开后的原文", async () => {
		renderHome();
		const notHandled = fireEvent.paste(prompt(), {
			clipboardData: { getData: () => lines(12), files: [] },
		});
		expect(notHandled).toBe(false);
		await waitFor(() => expect(prompt().value).toBe(`${GLYPH.paste}\u2009#1`));
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() =>
			expect(posts.filter((p) => p.path === "/api/v1/threads")).toHaveLength(1),
		);
		expect(posts[0]?.body).toMatchObject({ prompt: lines(12) });
	});

	it("密钥询问待决时按 Enter 不建线程，焦点交回面板", async () => {
		renderHome();
		fireEvent.change(prompt(), { target: { value: "部署用 hunter2hunter2" } });
		prompt().setSelectionRange(4, 18);
		fireEvent.keyDown(prompt(), { key: "k", ctrlKey: true, shiftKey: true });
		const input = await screen.findByTestId("secret-dialog-value");
		// 面板不是模态的：用户点回输入框按回车
		prompt().focus();
		fireEvent.keyDown(prompt(), { key: "Enter" });
		expect(document.activeElement).toBe(input);
		// 再按一次 Ctrl+Shift+K 也不叠第二个面板
		fireEvent.keyDown(prompt(), { key: "k", ctrlKey: true, shiftKey: true });
		expect(screen.getAllByTestId("secret-prompt")).toHaveLength(1);
		await act(async () => {
			await Promise.resolve();
		});
		expect(posts.filter((p) => p.path === "/api/v1/threads")).toHaveLength(0);
	});

	it("选中文字 Ctrl+Shift+K 转成密钥（还没有线程：不带 threadId），提示词里是 @s:<id>", async () => {
		renderHome();
		fireEvent.change(prompt(), { target: { value: "部署用 hunter2hunter2" } });
		prompt().setSelectionRange(4, 18);
		fireEvent.keyDown(prompt(), { key: "k", ctrlKey: true, shiftKey: true });
		const input = (await screen.findByTestId(
			"secret-dialog-value",
		)) as HTMLInputElement;
		expect(input.value).toBe("hunter2hunter2");
		await act(async () => {
			fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		});
		await waitFor(() =>
			expect(prompt().value).toBe(`部署用 ${GLYPH.secret}\u2009#1 `),
		);
		expect(posts[0]).toEqual({
			path: "/api/v1/chat-secrets",
			body: { value: "hunter2hunter2", scope: "thread" },
		});
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await waitFor(() =>
			expect(posts.filter((p) => p.path === "/api/v1/threads")).toHaveLength(1),
		);
		expect(posts[1]?.body).toMatchObject({ prompt: "部署用 @s:e-home01" });
	});

	it("回形针菜单里有「插入密钥…」", async () => {
		renderHome();
		fireEvent.click(screen.getByTestId("attach-menu"));
		fireEvent.click(screen.getByTestId("attach-insert-secret"));
		expect(await screen.findByTestId("secret-dialog-value")).toBeTruthy();
	});
});

describe("首次使用", () => {
	const guide = () => screen.queryByRole("region", { name: "开始使用还差" });
	const threads = () => posts.filter((p) => p.path === "/api/v1/threads");
	const type = (text: string) => {
		fireEvent.change(prompt(), { target: { value: text } });
		fireEvent.keyDown(prompt(), { key: "Enter" });
	};

	it("缺什么说什么；没有模型时不发送、内容留着；在别处接好后直接能发", async () => {
		providerList = { providers: [] };
		runnerList = [];
		noModels = true;
		renderHome();
		await waitFor(() => expect(guide()).toHaveTextContent("接一台机器"));
		expect(guide()).toHaveTextContent("接一个模型");
		type("修个 bug");
		await screen.findByText(i18n.t("setup.needModel"));
		noModels = false;
		fireEvent.keyDown(prompt(), { key: "Enter" });
		await screen.findByText(i18n.t("setup.needMachine"));
		await waitFor(() => expect(guide()).not.toHaveTextContent("接一个模型"));
		expect(prompt()).toHaveValue("修个 bug");
		expect(threads()).toHaveLength(0);
	});

	it("只建了名字、还没在机器上启动的不算接好；连上之后指引自己消失", async () => {
		vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
		try {
			const node = { id: "p", name: "local", online: false, orbTypes: [] };
			const mine = { id: "r", name: "laptop", online: false, dirs: [] };
			providerList = { providers: [{ ...node, createdAt: 1 }] };
			runnerList = [{ ...mine, features: [], createdAt: 1 }];
			renderHome();
			await vi.waitFor(() => expect(guide()).toHaveTextContent("接一台机器"));
			providerList = ONE_PROVIDER;
			await act(async () => {
				vi.advanceTimersByTime(5_000);
			});
			await vi.waitFor(() => expect(guide()).toBeNull());
		} finally {
			vi.useRealTimers();
		}
	});

	it("只接了自己的电脑：不再提示接机器；没选它就发送时打开执行位置", async () => {
		providerList = { providers: [] };
		runnerList = [
			{
				id: "prov_r",
				name: "laptop",
				online: true,
				dirs: [],
				features: [],
				createdAt: 1,
			},
		];
		renderHome();
		await act(async () => {});
		type("修个 bug");
		await screen.findByText(i18n.t("setup.pickMachine"));
		expect(guide()).toBeNull();
		expect(threads()).toHaveLength(0);
	});

	it("都接好了：没有指引，照常发送", async () => {
		renderHome();
		type("修个 bug");
		await waitFor(() => expect(threads()).toHaveLength(1));
		expect(guide()).toBeNull();
	});
});
