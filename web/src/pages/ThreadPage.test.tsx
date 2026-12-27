/**
 * 线程页布局（M7 4.2 / 4.3）：窄屏转录与面板各标签是同级标签（没有右抽屉），切走时转录纸面透明、inert 但保持挂载与布局；
 * medium 页头下一行是标签条，compact（手机）不占这一行、视图菜单在悬浮页头里；
 * expanded 三栏不变；折叠屏双段视口左段转录、右段面板常驻；compact 下输入坞托盘底角与屏幕圆角同心，往上翻历史时收成胶囊。
 * 转录、输入坞各节、页头与面板内容换成桩，只看页面自己的布局；标签条与视图菜单用真的。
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
import type { ReactNode } from "react";
import {
	MemoryRouter,
	type NavigateFunction,
	Route,
	Routes,
	useLocation,
	useNavigate,
} from "react-router";
import {
	afterEach,
	beforeEach,
	describe,
	expect,
	it,
	type MockInstance,
	vi,
} from "vitest";
import {
	api,
	type Entry,
	type Orb,
	type Thread,
	type WsThreadSnapshot,
} from "../api/client";
import type * as CompactThreadHeaderModule from "../components/thread/CompactThreadHeader";
import type * as RightPanelModule from "../components/thread/RightPanel";
import type * as ThreadHeaderModule from "../components/thread/ThreadHeader";
import { runAction } from "../lib/actions";
import { confirmStore } from "../lib/confirm";
import { useUnsaved } from "../lib/leave-page";
import { realtime } from "../realtime/socket";
import { patchComposerDraft } from "../state/composer-drafts";
import {
	getThreadStore,
	indexStore,
	resetThreadStores,
	TAIL_ENTRIES,
	type ThreadMessage,
} from "../state/stores";
import { toastsStore } from "../state/toasts";
import { activeBranch } from "../state/transcript";
import { uiStore } from "../state/ui";
import { answerConfirm } from "../test/confirm";
import { ThreadPage, ThreadScreen } from "./ThreadPage";

vi.mock("../realtime/socket", () => ({
	realtime: {
		cmd: vi.fn(async () => undefined),
		subscribe: () => () => {},
		focus: () => {},
		onBrowserRelayState: () => () => {},
		onBrowserRelayClients: () => () => {},
	},
}));
vi.mock("../components/desktop/session", () => ({
	openDesktopSession: () => ({
		setViewOnly: () => {},
		setScale: () => {},
		setFocusOnClick: () => {},
		close: () => {},
	}),
}));
vi.mock("../state/terminals", () => ({
	terminalHub: { attach: () => () => {} },
	useTerminals: () => false,
}));
// 转录桩：记下页面给的阅读方向回调，测试里直接报告「往上翻 / 往下翻」
let reportRead: ((dir: "back" | "forward") => void) | undefined;
vi.mock("../components/transcript/Transcript", () => ({
	Transcript: ({
		insetTop,
		onReadDirection,
		windowStart,
		onLoadEarlier,
		mainline,
	}: {
		insetTop: number;
		onReadDirection?: (dir: "back" | "forward") => void;
		windowStart?: number;
		onLoadEarlier?: () => Promise<void>;
		mainline?: boolean;
	}) => {
		reportRead = onReadDirection;
		return (
			<div
				data-testid="transcript"
				data-mainline={String(Boolean(mainline))}
				data-inset-top={insetTop}
				data-window-start={windowStart}
				data-load-earlier={String(Boolean(onLoadEarlier))}
			/>
		);
	},
}));
vi.mock("../components/transcript/WorkingFooter", () => ({
	WorkingFooter: () => null,
}));
vi.mock("../components/composer/Composer", () => ({
	Composer: ({ line, onOpen }: { line?: boolean; onOpen?: () => void }) => (
		<div data-composer="" data-testid="composer" data-line={String(!!line)}>
			<textarea data-testid="composer-input" />
			<button type="button" data-testid="composer-tool" onClick={onOpen} />
		</div>
	),
}));
vi.mock("../components/composer/DockTray", () => ({
	dockArrived: () => {},
	takeArrival: () => false,
	useDockMorph: () => "idle",
}));
vi.mock("../components/thread/Dialogs", () => ({
	PlanProposalDialog: () => null,
	ThreadDialogs: () => null,
	useSubagentTree: () => ({ nodes: [] }),
}));
vi.mock("../components/thread/EnvBanner", () => ({
	EnvBanner: () => <div data-testid="env-banner" />,
}));
vi.mock("../components/thread/ModeBar", () => ({
	AboveEditorWidgets: () => null,
	BelowEditorWidgets: () => null,
}));
vi.mock("../components/thread/RequestQueue", () => ({
	RequestQueue: () => null,
}));
vi.mock("../components/thread/ThreadHeader", async (orig) => ({
	...(await orig<typeof ThreadHeaderModule>()),
	ThreadHeader: ({
		sidebarToggle,
		veil,
	}: {
		sidebarToggle: boolean;
		veil?: number;
	}) => (
		<header
			data-testid="thread-header"
			data-sidebar-toggle={String(sidebarToggle)}
			data-veil={veil}
		>
			<input data-testid="header-edit" />
		</header>
	),
}));
vi.mock("../components/thread/CompactThreadHeader", async (orig) => ({
	...(await orig<typeof CompactThreadHeaderModule>()),
	CompactThreadHeader: ({
		veil,
		viewMenu,
		visible,
	}: {
		veil: number;
		viewMenu?: ReactNode;
		visible?: boolean;
	}) => (
		<header
			data-testid="thread-header"
			data-compact=""
			data-veil={veil}
			data-visible={String(visible)}
		>
			<input data-testid="header-edit" />
			{viewMenu}
		</header>
	),
}));
vi.mock("../components/thread/RightPanel", async (orig) => ({
	...(await orig<typeof RightPanelModule>()),
	RightPanel: ({ peer, onClose }: { peer?: boolean; onClose?: () => void }) => (
		<div
			data-testid="right-panel"
			data-peer={String(!!peer)}
			data-closable={String(!!onClose)}
		/>
	),
}));

const ID = "T-tp";
const initialWidth = window.innerWidth;

function rect(x: number, y: number, width: number, height: number) {
	return { x, y, left: x, top: y, width, height } as DOMRectReadOnly;
}

/** 测试里驱动路由跳转：渲染后 `navigateTo` 指向当前路由的 navigate。 */
let navigateTo: NavigateFunction;
/** 面板里有没保存的内容 */
function Dirty() {
	useUnsaved(true);
	return null;
}

function Nav() {
	navigateTo = useNavigate();
	return null;
}

/** 右面板的 Artifacts 标签（M14）读线程的 artifact 列表，需要 QueryClient；rerender 沿用同一个 wrapper。 */
function queryWrapper() {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return ({ children }: { children: ReactNode }) => (
		<QueryClientProvider client={client}>{children}</QueryClientProvider>
	);
}

function renderPage(width: number) {
	window.innerWidth = width;
	return render(
		<MemoryRouter initialEntries={[`/t/${ID}`]}>
			<Nav />
			<Routes>
				<Route path="/t/:threadId" element={<ThreadPage />} />
			</Routes>
		</MemoryRouter>,
		{ wrapper: queryWrapper() },
	);
}

const pane = () => screen.getByTestId("transcript-pane");
const tabIds = () =>
	Array.from(
		screen.getByTestId("thread-tabs").querySelectorAll("[data-panel-tab]"),
	).map((b) => b.getAttribute("data-panel-tab"));

beforeEach(async () => {
	// 上一条用例停在面板里时，撤掉返回标记是异步的：等它落定，不带进这一条
	await waitFor(() =>
		expect(window.history.state?.orynBackGuard).toBeUndefined(),
	);
	getThreadStore(ID)
		.getState()
		.patchLocal({ thread: { id: ID } as Thread, snapshotReceived: true });
	uiStore.setState({
		threadTab: "agent",
		panelTab: "info",
		panelOpen: true,
		panelMax: false,
	});
});

afterEach(() => {
	window.innerWidth = initialWidth;
	delete window.viewport;
	resetThreadStores();
});

describe("旁边打开线程", () => {
	const OTHER = "T-0193a1b2-0000-7000-8000-0000000000ee";
	const open = () => act(() => uiStore.getState().openBeside(ID, OTHER));
	const back = () => act(() => uiStore.getState().closeBeside());
	afterEach(back);

	it("宽屏：右栏本来收着也展开，对话照常用；关掉后又收着", async () => {
		uiStore.setState({ panelOpen: false });
		renderPage(1440);
		expect(screen.queryByTestId("right-panel")).toBeNull();
		open();
		expect(screen.getByTestId("right-panel")).toBeInTheDocument();
		expect(pane()).not.toHaveAttribute("inert");
		back();
		await waitFor(() => expect(screen.queryByTestId("right-panel")).toBeNull());
	});

	it("宽屏：右栏最大化时让出对话，关掉后还是最大化", () => {
		uiStore.setState({ panelTab: "changes", panelMax: true });
		renderPage(1440);
		expect(pane()).toHaveAttribute("inert");
		open();
		expect(pane()).not.toHaveAttribute("inert");
		back();
		expect(pane()).toHaveAttribute("inert");
	});

	it("手机：盖住整页，关掉回到对话而不是面板", () => {
		renderPage(390);
		open();
		expect(screen.getByTestId("right-panel")).toBeInTheDocument();
		expect(pane()).toHaveAttribute("inert");
		back();
		expect(screen.queryByTestId("right-panel")).toBeNull();
		expect(pane()).not.toHaveAttribute("inert");
	});

	it("换到别的线程时关掉", async () => {
		renderPage(1440);
		open();
		act(() => void navigateTo(`/t/${OTHER}`));
		await waitFor(() => expect(uiStore.getState().beside).toBeNull());
	});
});

describe("线程动作", () => {
	const thread: Thread = {
		id: ID,
		orbId: "orb-tp",
		title: "测试线程",
		titleSource: "user",
		state: "idle",
		stateChangedAt: 1,
		pinned: false,
		unread: false,
		labels: [],
		createdAt: 1,
		updatedAt: 1,
	};

	beforeEach(() => {
		getThreadStore(ID).setState({ thread });
		vi.mocked(realtime.cmd).mockClear();
	});

	afterEach(() => uiStore.getState().close());

	it("中止只在回合运行时发给当前线程，回合结束后立即失效", () => {
		renderPage(700);
		expect(runAction("abortRun")).toBe(false);
		act(() =>
			getThreadStore(ID).setState({
				running: true,
				turn: {
					current: { id: "t1", text: "", verifiable: true },
					since: 0,
					prior: null,
				},
			}),
		);
		act(() => {
			expect(runAction("abortRun")).toBe(true);
		});
		act(() => getThreadStore(ID).setState({ running: false }));
		expect(runAction("abortRun")).toBe(false);
		expect(
			vi.mocked(realtime.cmd).mock.calls.map((c) => c.slice(0, 2)),
		).toEqual([[ID, { type: "abort", orynTurn: "t1" }]]);
	});

	it("手机切模型先展开输入坞；切到面板后不能把选择器开在隐藏的转录上", () => {
		renderPage(390);
		act(() => reportRead?.("back"));
		act(() => {
			runAction("switchModel");
		});
		expect(screen.getByTestId("dock-tray")).toHaveAttribute(
			"data-dock",
			"open",
		);
		expect(uiStore.getState().dialog).toEqual({ kind: "model" });
		act(() => {
			uiStore.getState().close();
			uiStore.getState().setThreadTab("files");
		});
		expect(runAction("switchModel")).toBe(false);
		expect(uiStore.getState().dialog).toBeNull();
	});

	it("有活动叶才能从当前分支 fork，分享走独立对话框", () => {
		renderPage(700);
		expect(runAction("fork")).toBe(false);
		act(() => getThreadStore(ID).setState({ leafEntryId: "e1" }));
		act(() => {
			runAction("fork");
		});
		expect(uiStore.getState().dialog).toEqual({ kind: "fork" });
		act(() => uiStore.getState().close());
		act(() => {
			runAction("share");
		});
		expect(uiStore.getState().dialog).toEqual({ kind: "share" });
	});

	it("不反向取消归档；有 worktree 的线程归档前保留移除确认", () => {
		const worktree = { repo: "/repo", dir: "/work/tp", branch: "topic" };
		const store = getThreadStore(ID);
		store.setState({ thread: { ...thread, worktree, archivedAt: 2 } });
		renderPage(700);
		expect(runAction("archive")).toBe(false);
		act(() => store.setState({ thread: { ...thread, worktree } }));
		act(() => {
			runAction("archive");
		});
		expect(screen.getByTestId("archive-dialog")).toHaveTextContent("/work/tp");
	});

	it("看着已归档的线程时它被移出归档：提示一句；本来没归档的不提示", () => {
		toastsStore.setState({ toasts: [] });
		const store = getThreadStore(ID);
		store.setState({ thread: { ...thread, archivedAt: 2 } });
		renderPage(700);
		expect(toastsStore.getState().toasts).toEqual([]);
		act(() => store.setState({ thread }));
		expect(toastsStore.getState().toasts.map((x) => x.text)).toEqual([
			expect.stringContaining("已移出归档"),
		]);
		act(() => store.setState({ thread: { ...thread, title: "改名" } }));
		expect(toastsStore.getState().toasts).toHaveLength(1);
	});

	it.each(["只读", "协调"] as const)("%s对话不接受工作线程动作", (kind) => {
		getThreadStore(ID).setState({
			thread: kind === "只读" ? { ...thread, orbId: undefined } : thread,
			running: true,
			leafEntryId: "e1",
		});
		render(
			<MemoryRouter>
				<ThreadScreen
					threadId={ID}
					variant={kind === "协调" ? "coordinator" : "thread"}
				/>
			</MemoryRouter>,
			{ wrapper: queryWrapper() },
		);
		expect(runAction("abortRun")).toBe(false);
		expect(runAction("switchModel")).toBe(false);
		expect(runAction("fork")).toBe(false);
		expect(runAction("share")).toBe(false);
		expect(runAction("archive")).toBe(false);
	});
});

describe("ThreadPage 窄屏同级标签", () => {
	it("medium：页头下一行标签条依次是 agent / changes / files / terminal / info，转录留白加上这一行", () => {
		renderPage(700);
		expect(tabIds()).toEqual(["agent", "changes", "files", "terminal", "info"]);
		expect(document.querySelector('[data-panel-tab="agent"]')).toHaveAttribute(
			"aria-selected",
			"true",
		);
		expect(screen.getByTestId("transcript")).toHaveAttribute(
			"data-inset-top",
			"104",
		);
		expect(screen.getByTestId("thread-header")).toHaveAttribute(
			"data-veil",
			"104",
		);
		// 窄屏没有面板列，面板开关状态不渲染面板
		expect(screen.queryByTestId("right-panel")).toBeNull();
	});

	it("compact：不占标签条那一行，页头里的视图菜单切到终端；转录纸面 inert（透明、仍在布局）且保持挂载、面板作为同级页出现、没有抽屉遮罩；切回 agent 后还是同一个转录", () => {
		renderPage(390);
		expect(screen.queryByTestId("thread-tabs")).toBeNull();
		expect(screen.getByTestId("transcript")).toHaveAttribute(
			"data-inset-top",
			"78",
		);
		const transcript = screen.getByTestId("transcript");
		fireEvent.click(screen.getByTestId("thread-view-menu"));
		fireEvent.click(
			document.querySelector('[data-view="terminal"]') as HTMLElement,
		);
		expect(uiStore.getState()).toMatchObject({
			threadTab: "terminal",
			panelTab: "terminal",
		});
		expect(pane()).toHaveAttribute("inert");
		expect(screen.getByTestId("transcript")).toBe(transcript);
		const panel = screen.getByTestId("right-panel");
		expect(panel).toHaveAttribute("data-peer", "true");
		expect(panel).toHaveAttribute("data-closable", "false");
		expect(document.querySelector(".fixed.inset-0")).toBeNull();
		// 面板自己的视图菜单接手，转录页头里那一个卸掉（改动的后台检查只跑一份）
		expect(screen.queryByTestId("thread-view-menu")).toBeNull();

		act(() => uiStore.getState().setThreadTab("agent"));
		expect(pane()).not.toHaveAttribute("inert");
		expect(screen.getByTestId("transcript")).toBe(transcript);
		expect(screen.queryByTestId("right-panel")).toBeNull();
		expect(screen.getByTestId("thread-view-menu")).toBeInTheDocument();
	});

	it("compact：切到面板标签时转录页头收到 visible=false（iOS 原生页头当帧让位），切回对话恢复", () => {
		renderPage(390);
		const header = () => screen.getByTestId("thread-header");
		expect(header()).toHaveAttribute("data-visible", "true");
		act(() => uiStore.getState().setThreadTab("terminal"));
		expect(header()).toHaveAttribute("data-visible", "false");
		act(() => uiStore.getState().setThreadTab("agent"));
		expect(header()).toHaveAttribute("data-visible", "true");
	});

	it("medium 同样是同级标签，打开面板（如终端入口）直接切到该标签", () => {
		renderPage(700);
		expect(tabIds()[0]).toBe("agent");
		act(() => {
			const ui = uiStore.getState();
			ui.setPanel(true);
			ui.setPanelTab("terminal");
		});
		expect(uiStore.getState().threadTab).toBe("terminal");
		expect(pane()).toHaveAttribute("inert");
	});

	it("手机上在面板里按返回：先回到对话，不离开线程", async () => {
		renderPage(390);
		act(() => uiStore.getState().openPanel("files"));
		expect(pane()).toHaveAttribute("inert");
		act(() => window.history.back());
		await waitFor(() => expect(uiStore.getState().threadTab).toBe("agent"));
		expect(pane()).not.toHaveAttribute("inert");
		// 拦截用的历史标记也撤掉了：再按就是真的离开
		await waitFor(() =>
			expect(window.history.state?.orynBackGuard).toBeUndefined(),
		);
	});

	it("手机上面板里有没保存的内容时按返回：先问，同意了才回到对话", async () => {
		renderPage(390);
		act(() => uiStore.getState().openPanel("files"));
		const dirty = render(<Dirty />);
		act(() => window.history.back());
		await waitFor(() => expect(confirmStore.getState().pending).not.toBeNull());
		expect(uiStore.getState().threadTab).toBe("files");
		await answerConfirm(true);
		await waitFor(() => expect(uiStore.getState().threadTab).toBe("agent"));
		dirty.unmount();
	});

	it("进入线程回到 agent 标签", () => {
		uiStore.setState({ threadTab: "files", panelTab: "files" });
		renderPage(390);
		expect(uiStore.getState().threadTab).toBe("agent");
		expect(pane()).not.toHaveAttribute("inert");
	});

	it("布局跨断点让同一线程重新挂载：打开的对话框与当前标签保持；真的切到别的线程才关闭、回到 agent", async () => {
		const OTHER = "T-tp-other";
		getThreadStore(OTHER)
			.getState()
			.patchLocal({ thread: { id: OTHER } as Thread, snapshotReceived: true });
		window.innerWidth = 390;
		// 外壳在手机断点换成另一套结构：这里用不同的包裹元素让线程页卸载再挂载
		const tree = (Wrap: "div" | "section") => (
			<MemoryRouter initialEntries={[`/t/${ID}`]}>
				<Nav />
				<Wrap>
					<Routes>
						<Route path="/t/:threadId" element={<ThreadPage />} />
					</Routes>
				</Wrap>
			</MemoryRouter>
		);
		const { rerender } = render(tree("div"), { wrapper: queryWrapper() });
		act(() => {
			uiStore.getState().open({ kind: "tree" });
			uiStore.setState({ threadTab: "files", panelTab: "files" });
		});
		rerender(tree("section"));
		// 等可能被误弹的返回标记真正触发 popstate
		await act(() => new Promise((r) => setTimeout(r, 50)));
		expect(uiStore.getState().dialog).toEqual({ kind: "tree" });
		expect(uiStore.getState().threadTab).toBe("files");
		act(() => navigateTo(`/t/${OTHER}`));
		expect(uiStore.getState().dialog).toBeNull();
		expect(uiStore.getState().threadTab).toBe("agent");
	});

	it.each([390, 1280])(
		"%i 宽：标题改到一半切到别的线程，输入的内容不带过去",
		(width) => {
			const OTHER = "T-tp-other";
			getThreadStore(OTHER)
				.getState()
				.patchLocal({
					thread: { id: OTHER } as Thread,
					snapshotReceived: true,
				});
			renderPage(width);
			fireEvent.change(screen.getByTestId("header-edit"), {
				target: { value: "给原线程起的名字" },
			});
			act(() => navigateTo(`/t/${OTHER}`));
			expect(screen.getByTestId("header-edit")).toHaveValue("");
		},
	);

	it("排队消息改到一半切到别的线程：两边排队 id 相同也不会改到另一个线程", async () => {
		const OTHER = "T-tp-queue";
		getThreadStore(OTHER)
			.getState()
			.patchLocal({ thread: { id: OTHER } as Thread, snapshotReceived: true });
		// Core 的排队 id 每个线程各自从 1 数起
		for (const [id, text] of [
			[ID, "原线程的排队消息"],
			[OTHER, "另一个线程的排队消息"],
		] as const)
			getThreadStore(id)
				.getState()
				.apply([
					{
						type: "frame",
						frame: {
							type: "queue_update",
							steering: [],
							followUp: [{ id: "f1", text, editable: true, timestamp: 1 }],
						},
					},
				]);
		renderPage(1280);
		const bar = () => within(screen.getByTestId("queue-bar"));
		fireEvent.click(bar().getByRole("button", { expanded: false }));
		fireEvent.click(bar().getByRole("button", { name: "编辑" }));
		fireEvent.change(bar().getByRole("textbox"), {
			target: { value: "改到一半" },
		});
		act(() => navigateTo(`/t/${OTHER}`));
		expect(bar().queryByRole("textbox")).toBeNull();
		expect(bar().getByText("另一个线程的排队消息")).toBeInTheDocument();

		vi.mocked(realtime.cmd).mockClear();
		fireEvent.click(bar().getByRole("button", { expanded: false }));
		fireEvent.click(bar().getByRole("button", { name: "编辑" }));
		const field = bar().getByRole("textbox");
		expect(field).toHaveValue("另一个线程的排队消息");
		fireEvent.keyDown(field, { key: "Enter", ctrlKey: true });
		await waitFor(() =>
			expect(
				vi
					.mocked(realtime.cmd)
					.mock.calls.filter(([, f]) => f.type === "queue_edit"),
			).toEqual([
				[
					OTHER,
					{
						type: "queue_edit",
						queueId: "f1",
						text: "另一个线程的排队消息",
					},
				],
			]),
		);
	});

	it("compact 下输入坞托盘底角与屏幕圆角同心，medium 不贴边不加", () => {
		const { unmount } = renderPage(390);
		const tray = () => document.querySelector(".glass-dock") as HTMLElement;
		expect(tray()).toHaveClass("dc-bl", "dc-br");
		unmount();
		renderPage(700);
		expect(tray()).not.toHaveClass("dc-bl");
	});

	describe("compact：输入框平时一行", () => {
		const line = () => screen.getByTestId("composer").dataset.line;
		const tray = () => screen.getByTestId("dock-tray");
		const input = () => screen.getByTestId("composer-input");
		/** 等失焦后的判断跑完 */
		const settle = () => act(() => new Promise<void>((r) => setTimeout(r, 5)));

		/** 点一下对话正文 */
		const tapTranscript = () => {
			const el = screen.getByTestId("transcript");
			fireEvent.pointerDown(el);
			fireEvent.pointerUp(el);
			fireEvent.click(el);
		};

		it("点进输入框就展开，焦点还在同一个输入框；离开后收回", async () => {
			renderPage(390);
			expect(line()).toBe("true");
			const el = input();
			act(() => el.focus());
			expect(line()).toBe("false");
			expect(document.activeElement).toBe(el);
			expect(input()).toBe(el);
			// 按着的时候不收：正文挪位会让这一下点空
			fireEvent.pointerDown(screen.getByTestId("transcript"));
			act(() => el.blur());
			await settle();
			expect(line()).toBe("false");
			tapTranscript();
			await settle();
			expect(line()).toBe("true");
		});

		it("点坞里的按钮、开着菜单时失焦不算离开；菜单关了再点外面才收", async () => {
			renderPage(390);
			act(() => input().focus());
			fireEvent.pointerDown(screen.getByTestId("composer-tool"));
			act(() => input().blur());
			await settle();
			expect(line()).toBe("false");

			const menu = document.createElement("div");
			menu.setAttribute("role", "menu");
			document.body.append(menu);
			tapTranscript();
			await settle();
			expect(line()).toBe("false");
			menu.remove();
			tapTranscript();
			await settle();
			expect(line()).toBe("true");
		});

		it("往上翻：收回一行、交出焦点、各节折起；还能直接点进去写，翻回来才铺开", () => {
			renderPage(390);
			act(() => input().focus());
			act(() => reportRead?.("back"));
			expect(line()).toBe("true");
			expect(tray()).toHaveAttribute("data-dock", "folded");
			expect(document.activeElement).not.toBe(input());
			act(() => input().focus());
			expect(line()).toBe("false");
			expect(tray()).toHaveAttribute("data-dock", "folded");
			act(() => reportRead?.("forward"));
			expect(tray()).toHaveAttribute("data-dock", "open");
		});

		it("切模型时展开：选择器只开在展开的输入框里", () => {
			renderPage(390);
			expect(line()).toBe("true");
			act(() => {
				uiStore.getState().open({ kind: "model" });
			});
			expect(line()).toBe("false");
			act(() => uiStore.getState().close());
		});

		it("带回草稿或收到引用时展开；medium 一直是展开的", () => {
			const page = renderPage(390);
			act(() => patchComposerDraft(ID, { quote: { text: "引用的话" } }));
			expect(line()).toBe("false");
			act(() => patchComposerDraft(ID, { quote: null }));
			page.unmount();
			renderPage(700);
			expect(line()).toBe("false");
			act(() => reportRead?.("back"));
			expect(tray()).not.toHaveAttribute("data-dock");
			expect(tray()).not.toHaveAttribute("data-cards");
		});

		it("电脑上往上翻：等着回答的卡片收起、由状态行写着，正在卡里写时不收；光标留在输入框", () => {
			renderPage(1280);
			act(() =>
				getThreadStore(ID)
					.getState()
					.apply([
						{
							type: "frame",
							frame: {
								type: "extension_ui_request",
								id: "ask-1",
								method: "ask",
								questions: [
									{
										id: "q1",
										question: "用哪个？",
										options: [{ label: "甲" }, { label: "乙" }],
									},
								],
							},
						},
					]),
			);
			const card = document.querySelector<HTMLElement>("[data-dock-decision]");
			if (!card) throw new Error("没有卡片");
			card.tabIndex = -1;
			act(() => card.focus());
			act(() => reportRead?.("back"));
			expect(tray()).not.toHaveAttribute("data-cards");
			act(() => input().focus());
			act(() => reportRead?.("back"));
			expect(tray()).toHaveAttribute("data-cards", "folded");
			expect(document.activeElement).toBe(input());
			fireEvent.click(screen.getByRole("button", { name: "去回答" }));
			expect(tray()).not.toHaveAttribute("data-cards");
		});
		it.each([
			["手机", 390, true],
			["电脑", 1280, false],
		])(
			"%s上 agent 用电脑：小画面在时状态行不重复，收起了才由它写；桌面开在旁边时两处都没有",
			(_, width, folds) => {
				const orb = {
					id: "orb-desk",
					state: "ready",
					stateChangedAt: 1,
					threadIds: [ID],
					desktop: {
						displayReady: true,
						browser: "running",
						control: { state: "agent", userHeld: false, agentUsing: true },
					},
				} as unknown as Orb;
				// jsdom 不排版：让各节都算露着，才数得出提示有几条
				vi.spyOn(Element.prototype, "scrollHeight", "get").mockReturnValue(20);
				getThreadStore(ID)
					.getState()
					.patchLocal({ thread: { id: ID, orbId: orb.id } as Thread, orb });
				indexStore.getState().upsertOrb(orb);
				renderPage(width);
				const card = () => screen.queryByTestId("desktop-live-card");
				const words = () =>
					screen.queryByRole("button", { name: "正在用电脑" });
				expect(card()).toBeInTheDocument();
				expect(words()).toBeNull();
				act(() => reportRead?.("back"));
				expect(tray().dataset.dock === "folded").toBe(folds);
				expect(words() !== null).toBe(folds);
				// 环境横幅与排队各一条；小画面不算
				if (folds) expect(screen.getByText("2 条提示")).toBeInTheDocument();
				act(() => reportRead?.("forward"));
				expect(words()).toBeNull();
				fireEvent.click(
					screen.getByRole("button", { name: "打开桌面实时查看" }),
				);
				expect(uiStore.getState().panelTab).toBe("desktop");
				// 手机上桌面全屏盖在上面，底下的对话不变
				if (!folds) expect(card()).toBeNull();
				expect(words()).toBeNull();
				vi.restoreAllMocks();
			},
		);

		it("主线往上翻时卡片也收成一行，点它放回来；平时没有这一行", () => {
			window.innerWidth = 1280;
			render(
				<MemoryRouter initialEntries={[`/assistant/${ID}`]}>
					<ThreadScreen
						threadId={ID}
						variant="coordinator"
						header={() => null}
						mainline
					/>
				</MemoryRouter>,
				{ wrapper: queryWrapper() },
			);
			act(() =>
				getThreadStore(ID)
					.getState()
					.apply([
						{
							type: "frame",
							frame: {
								type: "extension_ui_request",
								id: "ask-1",
								method: "ask",
								questions: [
									{
										id: "q1",
										question: "用哪个？",
										options: [{ label: "甲" }],
									},
								],
							},
						},
					]),
			);
			const line = () => document.querySelector("[data-status-line]");
			expect(document.querySelector("[data-dock-decision]")).not.toBeNull();
			expect(line()).toBeNull();
			act(() => reportRead?.("back"));
			expect(tray()).toHaveAttribute("data-cards", "folded");
			expect(line()).toHaveTextContent("用哪个？");
			fireEvent.click(screen.getByRole("button", { name: "去回答" }));
			expect(tray()).not.toHaveAttribute("data-cards");
			expect(line()).toBeNull();
		});
	});
});

describe("ThreadPage expanded", () => {
	it("跨线程通知只退出遮挡聊天的最大化，随后重开面板不被同一意图反复收起", () => {
		const other = "T-second";
		getThreadStore(other).getState().patchLocal({ snapshotReceived: true });
		uiStore.setState({ panelMax: true, panelTab: "files" });
		renderPage(1280);
		expect(pane()).toHaveAttribute("inert");
		act(() => navigateTo(`/t/${other}`, { state: { orynIntent: true } }));
		expect(pane()).not.toHaveAttribute("inert");
		expect(uiStore.getState().panelOpen).toBe(true);
		expect(uiStore.getState().panelTab).toBe("files");
		act(() => uiStore.getState().togglePanelMax());
		expect(pane()).toHaveAttribute("inert");
		act(() =>
			navigateTo(`/t/${other}`, { replace: true, state: { orynIntent: true } }),
		);
		expect(pane()).not.toHaveAttribute("inert");
	});

	it("三栏不变：没有同级标签条，面板列可关闭，最右侧纸面（面板）右侧两角同心", () => {
		renderPage(1280);
		expect(screen.queryByTestId("thread-tabs")).toBeNull();
		expect(document.querySelector('[data-panel-tab="agent"]')).toBeNull();
		expect(screen.getByTestId("transcript")).toHaveAttribute(
			"data-inset-top",
			"64",
		);
		const panel = screen.getByTestId("right-panel");
		expect(panel).toHaveAttribute("data-peer", "false");
		expect(panel).toHaveAttribute("data-closable", "true");
		expect(panel.parentElement).toHaveClass("sheet", "dc-tr", "dc-br");
		expect(pane().firstElementChild).not.toHaveClass("dc-tr");
		expect(screen.getByTestId("thread-header")).toHaveAttribute(
			"data-sidebar-toggle",
			"false",
		);
	});

	it("面板列关闭时转录纸面是最右侧，右侧两角同心", () => {
		uiStore.setState({ panelOpen: false });
		renderPage(1280);
		expect(screen.queryByTestId("right-panel")).toBeNull();
		expect(pane().firstElementChild).toHaveClass("sheet", "dc-tr", "dc-br");
	});
});

describe("ThreadPage 双段视口", () => {
	it("左段转录按段宽固定，右段面板隔着铰链常驻、不可关闭；不走同级标签", () => {
		window.viewport = {
			segments: [rect(0, 0, 500, 800), rect(530, 0, 500, 800)],
		};
		renderPage(1030);
		const primary = document.querySelector('[data-pane="primary"]');
		const secondary = document.querySelector(
			'[data-pane="secondary"]',
		) as HTMLElement;
		expect(primary).toBe(pane());
		expect(primary).toHaveStyle({ width: "500px" });
		expect((primary as HTMLElement).style.flexGrow).toBe("0");
		expect(secondary).toHaveStyle({ marginLeft: "30px" });
		expect(secondary.style.flexGrow).toBe("1");
		const panel = screen.getByTestId("right-panel");
		expect(secondary).toContainElement(panel);
		expect(panel).toHaveAttribute("data-peer", "false");
		expect(panel).toHaveAttribute("data-closable", "false");
		expect(screen.getAllByTestId("right-panel")).toHaveLength(1);
		expect(screen.queryByTestId("thread-tabs")).toBeNull();
		expect(screen.getByTestId("thread-header")).toHaveAttribute(
			"data-sidebar-toggle",
			"true",
		);
	});
});

function Where() {
	const { pathname, search, hash, state } = useLocation();
	return (
		<span data-testid="where" data-intent={state?.orynIntent}>
			{pathname + search + hash}
		</span>
	);
}

describe("ThreadPage：协调对话经 /t/<id> 打开时重定向（M9）", () => {
	function open(thread: Partial<Thread>, spaces: unknown = { spaces: [] }) {
		indexStore
			.getState()
			.setAll([{ id: "T-c", title: "c", ...thread } as Thread], 1);
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false, staleTime: Infinity } },
		});
		qc.setQueryData(["spaces", "list", { archived: false }], spaces);
		return render(
			<QueryClientProvider client={qc}>
				<MemoryRouter initialEntries={["/t/T-c"]}>
					<Nav />
					<Routes>
						<Route path="/t/:threadId" element={<ThreadPage />} />
						<Route path="*" element={<Where />} />
					</Routes>
				</MemoryRouter>
			</QueryClientProvider>,
		);
	}

	afterEach(() => indexStore.getState().setAll([], 0));

	it("助手对话 → /assistant/<id>", () => {
		open({ kind: "assistant" });
		expect(screen.getByTestId("where")).toHaveTextContent("/assistant/T-c");
	});

	it("专职 Bot 通知规范跳转保留事项、片段和意图", () => {
		open({ kind: "assistant", main: true, botId: "bot_r" });
		act(() =>
			navigateTo("/t/T-c?item=12#detail", { state: { orynIntent: true } }),
		);
		const where = screen.getByTestId("where");
		expect(where).toHaveTextContent("/assistant/b/bot_r?item=12#detail");
		expect(where).toHaveAttribute("data-intent", "true");
	});

	it("专职 Bot 的主线（通知点击的 /t/<id>）→ /assistant/b/<botId>；主 Bot 的主线保持 /assistant/<id>（M44）", () => {
		const view = open({ kind: "assistant", main: true, botId: "bot_r" });
		expect(screen.getByTestId("where")).toHaveTextContent("/assistant/b/bot_r");
		view.unmount();
		open({ kind: "assistant", main: true, botId: "bot_primary" });
		expect(screen.getByTestId("where")).toHaveTextContent("/assistant/T-c");
	});

	it("Space 聊天 → /space/<spaceId>（取线程的 spaceId）", () => {
		open({ kind: "space", spaceId: "spc_X" });
		expect(screen.getByTestId("where")).toHaveTextContent("/space/spc_X");
	});

	it("Space 聊天没带 spaceId 时按 Space 列表反查", () => {
		open(
			{ kind: "space" },
			{ spaces: [{ id: "spc_Y", name: "y", goal: "", threadId: "T-c" }] },
		);
		expect(screen.getByTestId("where")).toHaveTextContent("/space/spc_Y");
	});

	it("工作线程不重定向", () => {
		getThreadStore("T-c")
			.getState()
			.patchLocal({ thread: { id: "T-c" } as Thread, snapshotReceived: true });
		open({ kind: "work" });
		expect(screen.queryByTestId("where")).toBeNull();
		expect(screen.getByTestId("transcript-pane")).toBeInTheDocument();
	});
});

describe("ThreadPage：Bot 线程在派出它的 Bot 下打开", () => {
	function open(path: string, thread: Partial<Thread>) {
		indexStore.getState().setAll(
			// 服务端对工作线程省略 `kind`
			[{ id: "T-b", title: "b", ...thread } as Thread],
			1,
		);
		getThreadStore("T-b")
			.getState()
			.patchLocal({ thread: { id: "T-b" } as Thread, snapshotReceived: true });
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false, staleTime: Infinity } },
		});
		return render(
			<QueryClientProvider client={qc}>
				<MemoryRouter initialEntries={[path]}>
					<Nav />
					<Where />
					<Routes>
						<Route path="/t/:threadId" element={<ThreadPage />} />
						<Route
							path="/assistant/b/:botId/t/:threadId"
							element={<ThreadPage />}
						/>
					</Routes>
				</MemoryRouter>
			</QueryClientProvider>,
		);
	}

	afterEach(() => indexStore.getState().setAll([], 0));

	it("经 /t/<id>（通知、收件箱、命令面板）打开 → /assistant/b/<originBotId>/t/<id>，在那里照常显示线程", () => {
		open("/t/T-b", { botOnly: true, originBotId: "bot_r" });
		expect(screen.getByTestId("where")).toHaveTextContent(
			"/assistant/b/bot_r/t/T-b",
		);
		expect(screen.getByTestId("transcript-pane")).toBeInTheDocument();
	});

	it("不是 Bot 线程却走了 Bot 下的地址 → /t/<id>", () => {
		open("/assistant/b/bot_r/t/T-b", { originBotId: "bot_r" });
		expect(screen.getByTestId("where")).toHaveTextContent("/t/T-b");
	});
});

describe("ThreadScreen 协调对话：启动失败", () => {
	const TID = "T-coord-failed";

	it("agent 没能启动时给出原因与「重试」；正常时不显示环境提示", () => {
		render(
			<MemoryRouter initialEntries={[`/assistant/${TID}`]}>
				<ThreadScreen
					threadId={TID}
					variant="coordinator"
					header={() => null}
				/>
			</MemoryRouter>,
			{ wrapper: queryWrapper() },
		);
		act(() =>
			getThreadStore(TID)
				.getState()
				.patchLocal({ thread: { id: TID } as Thread, snapshotReceived: true }),
		);
		expect(screen.queryByTestId("env-banner")).toBeNull();
		act(() =>
			getThreadStore(TID)
				.getState()
				.patchLocal({
					thread: {
						id: TID,
						error: { kind: "agent_failed", reason: "exit 1" },
					} as Thread,
				}),
		);
		expect(screen.getByTestId("env-banner")).toBeInTheDocument();
	});
});

describe("ThreadScreen 主线：查看过程", () => {
	const TID = "T-mainline-process";
	afterEach(() => uiStore.getState().setProcess(null));

	it("切到过程视图时转录不按气泡显示、顶部有「返回聊天」；点它回到聊天；离开页面复位", () => {
		// 有条目才挂转录（否则是加载中）
		getThreadStore(TID).setState({
			entries: [
				{
					seq: 1,
					file: "s.jsonl",
					entryId: "e1",
					type: "message",
					payload: {
						type: "message",
						message: { role: "user", content: "在吗" },
					},
				},
			],
		});
		const view = render(
			<MemoryRouter initialEntries={[`/assistant/${TID}`]}>
				<ThreadScreen
					threadId={TID}
					variant="coordinator"
					header={() => null}
					mainline
				/>
			</MemoryRouter>,
			{ wrapper: queryWrapper() },
		);
		const transcript = () => screen.getByTestId("transcript");
		expect(transcript()).toHaveAttribute("data-mainline", "true");
		expect(screen.queryByTestId("process-pill")).toBeNull();

		act(() => uiStore.getState().setProcess(TID));
		expect(transcript()).toHaveAttribute("data-mainline", "false");
		fireEvent.click(screen.getByTestId("process-pill"));
		expect(uiStore.getState().processFor).toBeNull();
		expect(screen.queryByTestId("process-pill")).toBeNull();
		expect(transcript()).toHaveAttribute("data-mainline", "true");

		act(() => uiStore.getState().setProcess(TID));
		view.unmount();
		expect(uiStore.getState().processFor).toBeNull();
	});
});

describe("ThreadScreen 尾部订阅：活动叶落在窗口之前（M19）", () => {
	const TID = "T-tail";
	const msg = (seq: number, parent?: string): Entry => ({
		seq,
		file: "s.jsonl",
		entryId: `e${seq}`,
		...(parent ? { parentId: parent } : {}),
		type: "message",
		ts: seq,
		payload: {
			type: "message",
			id: `e${seq}`,
			message: { role: seq % 2 ? "user" : "assistant", content: `m${seq}` },
		},
	});
	// 主会话 1200 条线性链
	const chain = Array.from({ length: 1200 }, (_, i) =>
		msg(i + 1, i ? `e${i}` : undefined),
	);
	// Core 切叶后落盘的离分支记录：activeLeafId 指向窗口之外的 e300
	const leafRecord: Entry = {
		seq: 1201,
		file: "s.jsonl",
		entryId: "lr1",
		parentId: "e1200",
		type: "custom",
		ts: 1201,
		payload: {
			type: "custom",
			customType: "oryn-leaf",
			id: "lr1",
			activeLeafId: "e300",
		},
	};
	const snap = (over: Partial<WsThreadSnapshot>): WsThreadSnapshot => ({
		type: "thread.snapshot",
		threadId: TID,
		thread: { id: TID } as Thread,
		agent: { status: "none", pendingUi: [], subagents: [], live: [] },
		lastSeq: 1200,
		transcriptRev: 0,
		fullReplay: false,
		...over,
	});
	/** 服务端磁盘上的全部条目：REST 向前翻页从这里按 `before` / `limit` 取。 */
	let disk: Entry[] = chain;
	let getSpy: MockInstance<typeof api.GET>;
	/** 发出的向前翻页请求数（页面别处的 GET 不计）。 */
	const pageRequests = () =>
		getSpy.mock.calls.filter(
			(call: unknown[]) => call[0] === "/api/v1/threads/{id}/entries",
		).length;

	beforeEach(() => {
		disk = chain;
		getSpy = vi.spyOn(api, "GET").mockImplementation((async (
			path: string,
			init: { params: { query: { before: number; limit: number } } },
		) => {
			if (path !== "/api/v1/threads/{id}/entries")
				return {
					error: { code: "not_found", message: "" },
					response: new Response(null, { status: 404 }),
				};
			const { before, limit } = init.params.query;
			const older = disk.filter((e) => e.seq < before);
			const page = older.slice(Math.max(0, older.length - limit));
			return {
				data: { entries: page, hasMore: older.length > page.length },
				response: new Response(null, { status: 200 }),
			};
		}) as never);
	});

	afterEach(() => getSpy.mockRestore());

	const apply = (m: ThreadMessage) =>
		act(() => getThreadStore(TID).getState().apply([m]));

	function mountTail() {
		return render(
			<MemoryRouter initialEntries={[`/t/${TID}`]}>
				<ThreadScreen threadId={TID} variant="thread" />
			</MemoryRouter>,
			{ wrapper: queryWrapper() },
		);
	}

	/** 主线（当前会话文件）末端的条目 id。 */
	function tip(): string | undefined {
		const s = getThreadStore(TID).getState();
		const files = activeBranch(s.entries, s.leafEntryId);
		const main = files[files.length - 1] ?? [];
		return main[main.length - 1]?.entryId;
	}

	/** 尾窗补发：快照（windowStart = 末 600 条之前）后按每批 200 条送达。 */
	function replayTail(rev: number, leaf: string) {
		const last = disk.length;
		const windowStart = last - 600;
		apply({
			type: "thread.snapshot",
			snapshot: snap({
				lastSeq: last,
				transcriptRev: rev,
				windowStart,
				leafEntryId: leaf,
			}),
		});
		for (let i = windowStart; i < last; i += 200)
			apply({
				type: "entries",
				msg: { entries: disk.slice(i, i + 200), leafEntryId: leaf },
			});
	}

	/** 已向前翻页加载全部 1200 条后，在回退里切到 e300：Core 切叶 → transcript.reset → 以新版本重订阅。 */
	function rewindToE300(withLeafRecord: boolean) {
		mountTail();
		replayTail(0, "e1200");
		apply({
			type: "entries.earlier",
			page: { entries: chain.slice(0, 600), hasMore: false },
		});
		expect(tip()).toBe("e1200");
		if (withLeafRecord) disk = [...chain, leafRecord];
		apply({ type: "transcript.reset", transcriptRev: 1 });
		replayTail(1, "e300");
	}

	it("有 oryn-leaf 离分支记录：重订阅的尾窗不含活动叶时自动向前补页，主线以 e300 为末端", async () => {
		rewindToE300(true);
		await waitFor(() => expect(tip()).toBe("e300"));
		// 一页（102–601）即覆盖 e300，补到为止
		expect(pageRequests()).toBe(1);
		expect(getThreadStore(TID).getState().windowStart).toBe(101);
	});

	it("无离分支记录：同样补页，主线以 e300 为末端而不是被放弃的 e1200", async () => {
		rewindToE300(false);
		await waitFor(() => expect(tip()).toBe("e300"));
		expect(pageRequests()).toBe(1);
	});

	it("活动叶在尾窗内：补发途中与补发完毕都不向前翻页", async () => {
		mountTail();
		replayTail(0, "e1200");
		await act(async () => {});
		expect(tip()).toBe("e1200");
		expect(getThreadStore(TID).getState().windowStart).toBe(600);
		expect(pageRequests()).toBe(0);
	});

	it("活动叶不在任何一页里：补到窗口开头为止", async () => {
		mountTail();
		replayTail(0, "gone");
		await waitFor(() =>
			expect(getThreadStore(TID).getState().windowStart).toBe(0),
		);
		expect(pageRequests()).toBe(2);
	});
});

describe("ThreadPage 打开普通线程：尾部订阅（F15-02）", () => {
	it("和助手主线一样只订阅最近 TAIL_ENTRIES 条，转录拿到窗口起点与向前翻页", () => {
		const subscribe = vi.spyOn(realtime, "subscribe");
		getThreadStore(ID).getState().patchLocal({ windowStart: 4400 });
		renderPage(1440);
		expect(subscribe).toHaveBeenCalledWith(ID, { tail: TAIL_ENTRIES });
		const transcript = screen.getByTestId("transcript");
		expect(transcript).toHaveAttribute("data-window-start", "4400");
		expect(transcript).toHaveAttribute("data-load-earlier", "true");
	});
});

describe("对话被外层标签切走（手机上停在 Space 的「线程」）", () => {
	it("放开焦点让通知照常弹，订阅留着；切回来恢复焦点", () => {
		const unsub = vi.fn();
		const subscribe = vi
			.spyOn(realtime, "subscribe")
			.mockReturnValue(unsub as never);
		const focus = vi.spyOn(realtime, "focus");
		subscribe.mockClear();
		focus.mockClear();
		const at = (hidden: boolean) => (
			<MemoryRouter>
				<ThreadScreen threadId={ID} variant="coordinator" hidden={hidden} />
			</MemoryRouter>
		);
		const { rerender, unmount } = render(at(false), {
			wrapper: queryWrapper(),
		});
		expect(focus).toHaveBeenLastCalledWith(ID);
		rerender(at(true));
		expect(focus).toHaveBeenLastCalledWith(null);
		expect(unsub).not.toHaveBeenCalled();
		rerender(at(false));
		expect(focus).toHaveBeenLastCalledWith(ID);
		expect(subscribe).toHaveBeenCalledTimes(1);
		unmount();
		expect(focus).toHaveBeenLastCalledWith(null);
		expect(unsub).toHaveBeenCalledTimes(1);
		subscribe.mockRestore();
		focus.mockRestore();
	});
});
