/**
 * Bot 的电脑（右侧栏里的一层）：旧的整页地址转过来后停在桌面；没有电脑、不用电脑、绑定的那台不在、运行中、已冻结各有样子；
 * 唤醒、暂停、重置走 `bots/{id}/computer/*`；放大和收回不重连、不丢所选的屏；刷新失败时已读到的照常显示、能重试。
 * M45：共享电脑默认看这个 Bot 的屏，换屏写进 `?screen=`，不在列表里的值忽略；独立电脑没有换屏。
 * 走 mock 后端，桌面会话换成记录屏幕的假会话。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import type { ReactNode } from "react";
import {
	Link,
	MemoryRouter,
	Route,
	Routes,
	useLocation,
	useParams,
} from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb } from "../../api/client";
import { M9_IDS, M44_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { AssistantComputerPage } from "../../pages/AssistantComputerPage";
import { acceptOrbPush, indexStore } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { answerConfirm } from "../../test/confirm";
import ComputerLayer from "./ComputerLayer";
import { useComputerView } from "./computer-view";

// 预览不加载真正的 CodeMirror：换成带路径标签的文本域，便于判断查看器是否被卸载重挂
vi.mock("../editor/CodeEditor", () => ({
	default: ({ value, path }: { value: string; path: string }) => (
		<textarea aria-label={`editor:${path}`} value={value} readOnly />
	),
}));

// 桌面会话：只记下连的是哪块屏（真会话要 noVNC 与 WebSocket）
const dialed = vi.hoisted(() => [] as string[]);
vi.mock("../desktop/session", () => ({
	openDesktopSession: (
		_target: HTMLElement,
		_orbId: string,
		h: { onStatus(s: string): void },
		screen = "main",
	) => {
		dialed.push(screen);
		h.onStatus("connecting");
		return {
			setViewOnly() {},
			setScale() {},
			pointer() {},
			paste: () => true,
			sendKey() {},
			focus() {},
			setFocusOnClick() {},
			close() {},
		};
	},
}));

/** 当前地址的查询串（切屏写进 `?screen=`）。 */
function Search(): ReactNode {
	return <output data-testid="search">{useLocation().search}</output>;
}

/** 代替 Bot 页：按地址开着那一层。 */
function Host({ beside }: { beside: boolean }): ReactNode {
	const { botId = "" } = useParams();
	const [view, setView] = useComputerView({ botId, beside, onOpen: () => {} });
	return (
		<>
			<Link to={`/assistant/b/${botId}`}>对话</Link>
			{view && (
				<ComputerLayer
					botId={botId}
					back="返回侧栏"
					view={view}
					onView={setView}
					compact={!beside}
				/>
			)}
		</>
	);
}

let server: MockServer;
let failing: string | null = null;
let requests: { method: string; url: URL }[];

beforeEach(() => {
	server = new MockServer();
	requests = [];
	failing = null;
	dialed.length = 0;
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			// 文件预览的地址是相对路径：按 localhost 解析
			const req =
				input instanceof Request
					? input
					: new Request(
							typeof input === "string"
								? new URL(input, "http://localhost")
								: input,
							init,
						);
			if (failing && req.url.endsWith(failing))
				return new Response(null, { status: 500 });
			requests.push({ method: req.method, url: new URL(req.url) });
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	indexStore.setState({ orbs: {} });
	indexStore.getState().setAll([], 0);
	localStorage.clear();
});

/** 直接在 mock 上调接口（准备初始状态，不经页面）。 */
async function call(method: string, path: string, body?: unknown) {
	return server.handleFetch(
		new Request(`http://localhost/api/v1/${path}`, {
			method,
			...(body === undefined
				? {}
				: {
						body: JSON.stringify(body),
						headers: { "content-type": "application/json" },
					}),
		}),
	);
}

/** 主 Bot 的电脑动作，走旧的单例路径（`assistant/computer*` 是它的别名）。 */
async function prepare(action: "wake" | "pause") {
	await call("POST", `assistant/computer/${action}`);
}

let client: QueryClient;
function mount(path = "/assistant/computer", beside = true) {
	client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route
						path="/assistant/computer"
						element={<AssistantComputerPage />}
					/>
					<Route
						path="/assistant/b/:botId/computer"
						element={<AssistantComputerPage />}
					/>
					<Route
						path="/assistant/b/:botId"
						element={<Host beside={beside} />}
					/>
				</Routes>
				<Search />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const posts = (action: string, botId: string = M44_IDS.primary) =>
	requests.filter(
		(r) =>
			r.method === "POST" &&
			r.url.pathname === `/api/v1/bots/${botId}/computer/${action}`,
	);
const stateText = () => screen.getByTestId("computer-state");
const controls = () => screen.getByTestId("computer-status");
/** 页头更多菜单里的「重置」。 */
async function openReset() {
	fireEvent.click(within(controls()).getByRole("button", { name: "更多操作" }));
	fireEvent.click(await screen.findByRole("menuitem", { name: "重置" }));
}

const openTab = (name: string) =>
	fireEvent.click(screen.getByRole("tab", { name }));

describe("助手的电脑", () => {
	it("还没有电脑：一句话加「启动」，启动后停在桌面", async () => {
		mount();
		const empty = await screen.findByTestId("computer-empty");
		expect(empty).toHaveTextContent("还没有电脑");
		fireEvent.click(within(empty).getByRole("button", { name: "启动" }));
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		expect(posts("wake")).toHaveLength(1);
		await waitFor(() => expect(dialed).toEqual(["main"]));
		openTab("概览");
		const overview = screen.getByTestId("computer-overview");
		expect(overview).toHaveTextContent("local");
		expect(overview).toHaveTextContent("medium");
		expect(screen.queryByTestId("computer-empty")).toBeNull();
	});

	it("运行中：文件页签列出电脑的文件（请求不带 thread），暂停后变为已冻结、电源钮与文件页签都给唤醒", async () => {
		await prepare("wake");
		mount();
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		expect(
			within(controls()).queryByRole("button", { name: "唤醒" }),
		).toBeNull();
		fireEvent.click(screen.getByRole("tab", { name: "文件" }));
		await screen.findByText("工作区");
		const fsReqs = requests.filter((r) => r.url.pathname.includes("/fs/"));
		expect(fsReqs.length).toBeGreaterThan(0);
		expect(fsReqs.every((r) => !r.url.searchParams.has("thread"))).toBe(true);

		fireEvent.click(within(controls()).getByRole("button", { name: "暂停" }));
		await waitFor(() => expect(stateText()).toHaveTextContent("已冻结"));
		expect(posts("pause")).toHaveLength(1);
		expect(
			within(controls()).queryByRole("button", { name: "暂停" }),
		).toBeNull();
		expect(
			screen.getByText("电脑没在运行，唤醒后可以浏览文件"),
		).toBeInTheDocument();

		fireEvent.click(within(controls()).getByRole("button", { name: "唤醒" }));
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		expect(posts("wake")).toHaveLength(1);
	});

	it("每次打开都停在桌面，不记上次的标签", async () => {
		await prepare("wake");
		const first = mount();
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		openTab("文件");
		first.unmount();
		mount();
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		expect(screen.getByRole("tab", { name: "桌面" })).toHaveAttribute(
			"aria-selected",
			"true",
		);
	});

	it("放大再收回：桌面不重连，标签还在；从别处点回对话就收回", async () => {
		await prepare("wake");
		mount();
		await waitFor(() => expect(dialed).toEqual(["main"]));
		const panel = screen.getByTestId("desktop-panel");
		expect(panel).toHaveAttribute("data-layout", "rail");
		fireEvent.click(screen.getByRole("button", { name: "放大" }));
		expect(screen.getByTestId("search")).toHaveTextContent("?computer=full");
		expect(screen.getByTestId("desktop-panel")).toBe(panel);
		expect(panel).toHaveAttribute("data-layout", "page");
		fireEvent.click(screen.getByRole("button", { name: "收回" }));
		expect(panel).toHaveAttribute("data-layout", "rail");
		expect(dialed).toEqual(["main"]);

		fireEvent.click(screen.getByRole("button", { name: "放大" }));
		fireEvent.click(screen.getByRole("link", { name: "对话" }));
		await waitFor(() => expect(panel).toHaveAttribute("data-layout", "rail"));
	});

	it("窄屏：打开后参数从地址里去掉，返回手势不会再退回来", async () => {
		await prepare("wake");
		mount("/assistant/computer", false);
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		expect(screen.getByTestId("search")).toBeEmptyDOMElement();
		fireEvent.click(screen.getByRole("button", { name: "返回侧栏" }));
		expect(screen.queryByTestId("computer-layer")).toBeNull();
	});

	it("刷新失败：写明没能刷新，已读到的照常能用；重试后提示消失", async () => {
		await prepare("wake");
		mount();
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		failing = `/api/v1/bots/${M44_IDS.primary}/computer`;
		await act(() => client.refetchQueries());
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent("没能刷新");
		expect(stateText()).toHaveTextContent("就绪");
		expect(screen.getByTestId("desktop-panel")).toBeInTheDocument();
		failing = null;
		fireEvent.click(within(alert).getByRole("button", { name: "重试" }));
		await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
	});

	it("启动失败：桌面写出原因，就地能唤醒", async () => {
		await prepare("wake");
		mount();
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		const orb = [...server.orbs.values()].find((o) => o.computer) as Orb;
		act(() =>
			acceptOrbPush({
				...orb,
				state: "failed",
				failureReason: "磁盘满了",
				stateChangedAt: Date.now() + 1000,
			}),
		);
		const cover = await screen.findByTestId("desktop-failed");
		expect(cover).toHaveTextContent("磁盘满了");
		const before = posts("wake").length;
		fireEvent.click(within(cover).getByRole("button", { name: "唤醒" }));
		await waitFor(() => expect(posts("wake")).toHaveLength(before + 1));
	});

	it("已冻结：桌面页签显示休眠遮罩，遮罩上的唤醒调 bots/{id}/computer/wake", async () => {
		await prepare("wake");
		await prepare("pause");
		mount();
		await waitFor(() => expect(stateText()).toHaveTextContent("已冻结"));
		const cover = await screen.findByTestId("desktop-asleep");
		fireEvent.click(within(cover).getByRole("button", { name: "唤醒" }));
		await waitFor(() => expect(posts("wake")).toHaveLength(1));
		await waitFor(() =>
			expect(screen.queryByTestId("desktop-asleep")).toBeNull(),
		);
	});

	it("重置：先弹确认，取消不动；确认后删除电脑并回到「还没有电脑」", async () => {
		await prepare("wake");
		mount();
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		const orbId = [...server.orbs.values()].find((o) => o.computer)?.id;
		expect(orbId).toBeTruthy();

		await openReset();
		expect((await answerConfirm(false)).title).toBe("重置助手的电脑？");
		expect(posts("reset")).toHaveLength(0);

		await openReset();
		await answerConfirm(true);
		await screen.findByTestId("computer-empty");
		expect(posts("reset")).toHaveLength(1);
		expect(server.orbs.has(orbId as string)).toBe(false);
	});

	it("无关 orb 的实时推送不重置文件树与预览（审查 WU2-03）", async () => {
		await prepare("wake");
		mount();
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		fireEvent.click(screen.getByRole("tab", { name: "文件" }));
		const tree = await screen.findByRole("tree");
		fireEvent.click(await within(tree).findByRole("treeitem", { name: "src" }));
		fireEvent.click(
			await within(tree).findByRole("treeitem", { name: "main.ts" }),
		);
		const editorLabel = "editor:/home/user/workspace/repo/src/main.ts";
		const editor = await screen.findByLabelText(editorLabel);
		const fsCount = (op: string) =>
			requests.filter((r) => r.url.pathname.endsWith(`/fs/${op}`)).length;
		const before = ["roots", "list", "file"].map(fsCount);

		// 别的线程的 orb 冻结：页面随 orb 索引重渲染
		act(() => {
			acceptOrbPush({
				id: "orb-unrelated",
				state: "frozen",
				stateChangedAt: Date.now(),
				threadIds: [],
			} as unknown as Orb);
		});
		await act(async () => {
			await new Promise((r) => setTimeout(r, 50));
		});

		// 不重取根、目录与文件；展开的目录与打开的预览原样留着
		expect(["roots", "list", "file"].map(fsCount)).toEqual(before);
		expect(
			within(screen.getByRole("tree")).getByRole("treeitem", { name: "src" }),
		).toHaveAttribute("aria-expanded", "true");
		expect(screen.queryByLabelText(editorLabel)).toBe(editor);
	});
});

describe("专职 Bot 的电脑（M44）", () => {
	const bot = M44_IDS.researcher;
	const path = `/assistant/b/${bot}/computer`;

	it("共享电脑：页头是该 Bot 的名字，启动走 bots/{id}/computer/wake，起的是共享的那台", async () => {
		mount(path);
		expect(
			await screen.findByRole("heading", { name: "研究员的电脑" }),
		).toBeInTheDocument();
		const empty = await screen.findByTestId("computer-empty");
		fireEvent.click(within(empty).getByRole("button", { name: "启动" }));
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		expect(posts("wake", bot)).toHaveLength(1);
		openTab("概览");
		expect(screen.getByTestId("computer-overview")).toHaveTextContent(
			"共享电脑",
		);
		// 主 Bot 看到的是同一台
		const primary = (await (
			await call("GET", "assistant/computer")
		)?.json()) as { orbId?: string };
		expect(primary.orbId).toBe(server.assistant.sharedComputer.orbId);
	});

	it("不用电脑：只有「这个 Bot 不用电脑」与 Bot 设置入口，没有启动钮", async () => {
		await call("PUT", `bots/${bot}/computer/binding`, { binding: "none" });
		mount(path);
		const unused = await screen.findByTestId("computer-unused");
		expect(unused).toHaveTextContent("这个 Bot 不用电脑");
		expect(
			within(unused).getByRole("link", { name: "Bot 设置" }),
		).toHaveAttribute("href", `/settings/bots/${bot}`);
		expect(within(unused).queryByRole("button", { name: "启动" })).toBeNull();
		expect(screen.queryByTestId("computer-state")).toBeNull();
	});

	it("自己的电脑：重置后改绑到新建的那台；那台不在了时不能启动，只指向设置", async () => {
		await call("PUT", `bots/${bot}/computer/binding`, { binding: "own" });
		const first = (await (await call("GET", `bots/${bot}`))?.json()) as {
			computerBinding: string;
		};
		mount(path);
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		openTab("概览");
		expect(screen.getByTestId("computer-overview")).toHaveTextContent(
			"它自己的电脑",
		);
		await openReset();
		const asked = await answerConfirm(true);
		expect(asked.title).toBe("重置「研究员」的电脑？");
		expect(asked.body).toContain("马上新建一台空白的电脑");
		await waitFor(() => expect(posts("reset", bot)).toHaveLength(1));
		const after = (await (await call("GET", `bots/${bot}`))?.json()) as {
			computerBinding: string;
		};
		expect(after.computerBinding).not.toBe(first.computerBinding);
		expect(server.orbs.has(first.computerBinding)).toBe(false);
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));

		// 绑定的那台被删（例如在 orb 列表里删了）：不重建，只指向设置
		server.orbs.delete(after.computerBinding);
		cleanup();
		mount(path);
		const gone = await screen.findByTestId("computer-gone");
		expect(gone).toHaveTextContent("绑定的电脑已不在");
		expect(within(gone).queryByRole("button", { name: "启动" })).toBeNull();
		const wake = await call("POST", `bots/${bot}/computer/wake`);
		expect(wake?.status).toBe(409);
	});
});

describe("共享电脑的屏幕（M45）", () => {
	const bot = M44_IDS.researcher;
	const short = M44_IDS.researcherShort;
	const switcher = () => screen.getByTestId("screen-switcher");
	const option = (id: string) =>
		switcher().querySelector(`[data-screen="${id}"]`) as HTMLElement;

	it("专职 Bot 默认看自己的屏；切换器列出两块屏的 Bot 与状态，切到 main 写进 ?screen=", async () => {
		await prepare("wake");
		mount(`/assistant/b/${bot}/computer`);
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		await screen.findByTestId("screen-switcher");
		expect(switcher()).toHaveAccessibleName("屏幕");
		expect(within(switcher()).getAllByRole("tab")).toHaveLength(2);
		expect(option(short)).toHaveAttribute("aria-selected", "true");
		await waitFor(() => expect(option(short)).toHaveTextContent("研究员"));
		expect(option(short)).toHaveTextContent("已休眠");
		expect(option("main")).toHaveTextContent("运行中");
		// 连的是研究员的屏；它已 park，舞台只说正在启动，不显示 main 屏
		expect(dialed.at(-1)).toBe(short);
		expect(screen.getByTestId("desktop-screen-starting")).toBeInTheDocument();

		fireEvent.click(option("main"));
		await waitFor(() => expect(dialed.at(-1)).toBe("main"));
		expect(option("main")).toHaveAttribute("aria-selected", "true");
		expect(screen.getByTestId("search")).toHaveTextContent(
			"?computer=1&screen=main",
		);
		// 放大时还是这块屏，不重连
		const dials = dialed.length;
		fireEvent.click(screen.getByRole("button", { name: "放大" }));
		expect(screen.getByTestId("search")).toHaveTextContent(
			"?computer=full&screen=main",
		);
		fireEvent.click(screen.getByRole("button", { name: "收回" }));
		expect(dialed).toHaveLength(dials);
		expect(screen.queryByTestId("desktop-screen-starting")).toBeNull();

		// 切回自己的屏：查询参数去掉
		fireEvent.keyDown(option("main"), { key: "ArrowRight" });
		await waitFor(() => expect(dialed.at(-1)).toBe(short));
		expect(screen.getByTestId("search").textContent).toBe("?computer=1");
	});

	it("旧地址带 ?screen= 打开指定的屏；不在列表里的值忽略，退回这个 Bot 的屏", async () => {
		await prepare("wake");
		const first = mount(`/assistant/computer?screen=${short}`);
		await waitFor(() => expect(dialed.at(-1)).toBe(short));
		expect(option(short)).toHaveAttribute("aria-selected", "true");
		first.unmount();
		mount("/assistant/computer?screen=nosuch");
		await waitFor(() => expect(dialed.at(-1)).toBe("main"));
		expect(option("main")).toHaveAttribute("aria-selected", "true");
	});

	it("自己的电脑：只有 main，没有切换器", async () => {
		await call("PUT", `bots/${bot}/computer/binding`, { binding: "own" });
		mount(`/assistant/b/${bot}/computer`);
		await waitFor(() => expect(dialed.at(-1)).toBe("main"));
		expect(screen.queryByTestId("screen-switcher")).toBeNull();
	});
});

describe("从「等你的」进来", () => {
	const ended = () =>
		toastsStore.getState().toasts.some((x) => x.text === "这个请求已经结束");
	/** 进来以后清单读过几次 */
	const reads = () =>
		requests.filter((r) => r.url.pathname.endsWith("/assistant/attention"))
			.length;
	const computer = () =>
		[...server.orbs.values()].find((o) => o.computer) as Orb;
	const push = () =>
		act(() =>
			acceptOrbPush({ ...computer(), stateChangedAt: Date.now() + 1000 }),
		);
	const enter = () => mount("/assistant/b/bot_primary?computer=1&ask=1");
	const settle = () =>
		act(async () => {
			await new Promise((r) => setTimeout(r, 50));
		});
	/** 这件事答掉了 */
	const finish = async () => {
		server.attention.deskAsks.length = 0;
		await act(() => client.invalidateQueries());
	};

	beforeEach(() => toastsStore.setState({ toasts: [] }));

	it("电脑停着、请求还在：留在桌面页给「唤醒」，不说已经结束", async () => {
		await prepare("wake");
		await prepare("pause");
		// 停着时屏上没有控制状态，服务端改按对话里的请求列出
		server.attention.deskAsks.splice(0, 1, {
			kind: "ask",
			botId: M44_IDS.primary,
			threadId: M9_IDS.main,
			requestId: "ui-login",
			title: "需要你操作桌面（登录）：登录 GitHub",
			summary: "",
			createdAt: Date.now(),
			request: {
				type: "extension_ui_request",
				id: "ui-login",
				method: "select",
				title: "需要你操作桌面（登录）：登录 GitHub",
				options: ["完成", "跳过"],
			},
		});
		enter();
		await waitFor(() => expect(stateText()).toHaveTextContent("已冻结"));
		await waitFor(() => expect(reads()).toBeGreaterThan(0));
		await settle();
		expect(ended()).toBe(false);
		expect(screen.getByRole("tab", { name: "桌面" })).toHaveAttribute(
			"aria-selected",
			"true",
		);
		const cover = await screen.findByTestId("desktop-asleep");
		expect(
			within(cover).getByRole("button", { name: "唤醒" }),
		).toBeInTheDocument();
		// 这之后才答掉：说一声
		await finish();
		await waitFor(() => expect(ended()).toBe(true));
	});

	it("屏上的状态晚到：先不说已经结束，到了就露出登录卡", async () => {
		await prepare("wake");
		enter();
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		await waitFor(() => expect(reads()).toBeGreaterThan(0));
		await settle();
		expect(ended()).toBe(false);
		server.desktop.setAsk(computer().id, {
			threadId: M9_IDS.main,
			requestId: "ui-login",
			kind: "sign_in",
			reason: "登录 GitHub",
		});
		push();
		expect(
			await screen.findByRole("button", { name: "我来登录" }),
		).toBeInTheDocument();
		await waitFor(() =>
			expect(screen.getByTestId("search").textContent).toBe("?computer=1"),
		);
		expect(ended()).toBe(false);
	});

	it("清单没读到：不下结论；请求不在清单里：说已经结束", async () => {
		await prepare("wake");
		server.attention.deskAsks.length = 0;
		failing = "/assistant/attention?botId=bot_primary";
		enter();
		await waitFor(() => expect(stateText()).toHaveTextContent("就绪"));
		await settle();
		expect(ended()).toBe(false);
		cleanup();
		failing = null;
		enter();
		await waitFor(() => expect(ended()).toBe(true));
		// 先提示，地址下一拍才改
		await waitFor(() =>
			expect(screen.getByTestId("search").textContent).toBe("?computer=1"),
		);
	});
});
