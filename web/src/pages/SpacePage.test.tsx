/**
 * Space 页（M9）：expanded 聊天 + 右列（进度图 → 定时 → 线程分段）；窄屏「聊天 | 线程」标签；线程分段随索引实时变化；
 * 加入 / 移出空间。聊天本身（`ThreadScreen`）换成桩，只看页面自己的布局与数据。数据走 mock 后端。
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
	BrowserRouter,
	MemoryRouter,
	type NavigateFunction,
	Route,
	Routes,
	useNavigate,
} from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Thread } from "../api/client";
import { confirmStore } from "../lib/confirm";
import { useIntentNavigation } from "../lib/intent";
import { threads as fixtureThreads, M9_IDS } from "../mock/fixtures";
import { MockServer } from "../mock/server";
import {
	type AppNotification,
	notificationsStore,
} from "../state/notifications";
import { indexStore } from "../state/stores";
import { loadSideColumns, uiStore } from "../state/ui";
import { answerConfirm } from "../test/confirm";
import { pickOption } from "../test/select";
import { SpacePage } from "./SpacePage";
import type * as ThreadPageModule from "./ThreadPage";

vi.mock("./ThreadPage", async (orig) => ({
	...(await orig<typeof ThreadPageModule>()),
	ThreadScreen: ({
		threadId,
		variant,
		header,
		subheader,
		edgeRight,
	}: {
		edgeRight?: boolean;
		threadId: string;
		variant: string;
		header?: (l: ThreadPageModule.ScreenHeaderLayout) => ReactNode;
		subheader?: ReactNode;
	}) => (
		<div
			data-testid="screen"
			data-thread={threadId}
			data-variant={variant}
			data-edge-right={edgeRight}
		>
			{header?.({
				sidebarToggle: false,
				veil: 64,
			})}
			{subheader}
		</div>
	),
}));

let server: MockServer;
const initialWidth = window.innerWidth;

beforeEach(() => {
	server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
	indexStore.getState().setAll(
		fixtureThreads.filter((t) => !t.archivedAt),
		1,
	);
});

afterEach(async () => {
	cleanup();
	// 卸载时守卫在退自己那条历史：退完再进下一条，不然那一步会落到下一条的页面上
	await vi.waitFor(() =>
		expect(window.history.state?.orynBackGuard).toBeUndefined(),
	);
	vi.unstubAllGlobals();
	window.innerWidth = initialWidth;
	localStorage.clear();
	uiStore.setState(loadSideColumns());
	indexStore.getState().setAll([], 0);
	notificationsStore.setState({ items: [], toasts: [], unread: 0 });
});

const API = "/api/v1/threads";

let go: NavigateFunction;
function Nav() {
	go = useNavigate();
	return null;
}

function Notifications({ spaceId }: { spaceId: string }) {
	const notify = useIntentNavigation();
	return (
		<>
			<button type="button" onClick={() => notify(`/space/${spaceId}`)}>
				打开通知
			</button>
			<button type="button" onClick={() => notify("/assistant")}>
				助手通知
			</button>
		</>
	);
}

function mount(width: number, id: string = M9_IDS.space) {
	window.innerWidth = width;
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[`/space/${id}`]}>
				<Notifications spaceId={id} />
				<Routes>
					<Route path="/space/:spaceId" element={<SpacePage />} />
					<Route path="/assistant" element={<div>助手页</div>} />
					<Route path="/" element={<div>首页</div>} />
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 这条线程来提问，返回这一下有没有弹提示。 */
function asks(threadId: string): boolean {
	const s = notificationsStore.getState;
	const id = `ntf_${s().items.length}_${threadId}`;
	act(() =>
		s().onNotification({
			id,
			kind: "input",
			threadId,
			title: "要不要继续？",
			body: "",
			url: `/t/${threadId}`,
			createdAt: Date.now(),
			deliveries: [],
		} as AppNotification),
	);
	const shown = s().toasts.some((n) => n.id === id);
	act(() => s().dismissToast(id));
	return shown;
}

/** 「现在」里某一节列着的线程；收着的归档先展开。 */
const sectionIds = (section: "running" | "stopped" | "archived" | "failed") => {
	const el = screen.queryByTestId(`space-${section}`);
	if (!el) return [];
	const fold = section === "archived" && within(el).getAllByRole("button")[0];
	if (fold && fold.getAttribute("aria-expanded") === "false")
		fireEvent.click(fold);
	return Array.from(el.querySelectorAll("[data-thread-card]")).map((c) =>
		c.getAttribute("data-thread-card"),
	);
};
const tab = (name: RegExp) =>
	fireEvent.click(
		within(screen.getByTestId("space-rail")).getByRole("tab", { name }),
	);

describe("SpacePage", () => {
	it("expanded：协调聊天 + 侧栏（等你的 → 在做 → 停下 → 走势，笔记和定时各一页）；页头是名称与目标", async () => {
		mount(1280);
		const chat = await screen.findByTestId("screen");
		expect(chat).toHaveAttribute("data-thread", M9_IDS.spaceChat);
		expect(chat).toHaveAttribute("data-variant", "coordinator");
		expect(
			within(chat).getByRole("heading", { name: "发布 M9" }),
		).toBeVisible();
		expect(screen.getByTestId("space-goal")).toHaveTextContent(
			"Space、全局助手与定时三件事",
		);
		const side = screen.getByTestId("space-side");
		const progress = await within(side).findByTestId("space-progress");
		expect(progress.querySelectorAll("[data-day]")).toHaveLength(30);
		expect(sectionIds("running")).toEqual([M9_IDS.spaceWorking]);
		expect(sectionIds("stopped")).toEqual([M9_IDS.spaceIdle]);
		const order = Array.from(
			side.querySelectorAll(
				"[data-testid=space-progress],[data-testid=space-waiting],[data-testid=space-running],[data-testid=space-stopped]",
			),
		).map((e) => e.getAttribute("data-testid"));
		expect(order).toEqual([
			"space-waiting",
			"space-running",
			"space-stopped",
			"space-progress",
		]);
		tab(/^定时/);
		await waitFor(() =>
			expect(
				within(side)
					.getByTestId("space-schedules")
					.querySelectorAll("[data-schedule]"),
			).toHaveLength(1),
		);
		tab(/^笔记/);
		expect(await within(side).findByTestId("space-owner-notes")).toBeVisible();
	});

	it("「现在」上的数字：等回答的线程加协调者的提问；去回答翻到对话里的那张", async () => {
		mount(1280);
		const now = within(await screen.findByTestId("space-rail"));
		const waiting = await now.findByTestId("space-waiting");
		expect(await within(waiting).findByTestId("space-asked")).toHaveTextContent(
			"2 个",
		);
		expect(now.getByRole("tab", { name: "现在 3" })).toBeVisible();
		const cur = indexStore.getState().threads[M9_IDS.spaceNeedsYou] as Thread;
		act(() => indexStore.getState().upsertThread({ ...cur, state: "working" }));
		expect(now.getByRole("tab", { name: "现在 2" })).toBeVisible();
	});

	it("没启动起来的线程排在最前，能重试；点开在侧栏里看，返回还在原处", async () => {
		mount(1280);
		await screen.findByTestId("space-threads");
		const cur = indexStore.getState().threads[M9_IDS.spaceWorking] as Thread;
		act(() =>
			indexStore.getState().upsertThread({
				...cur,
				state: "error",
				error: {
					kind: "orb_failed",
					cause: "image_pull_denied",
					reason: "denied",
				},
			}),
		);
		expect(sectionIds("failed")).toEqual([M9_IDS.spaceWorking]);
		expect(sectionIds("running")).toEqual([]);
		const failed = screen.getByTestId("space-failed");
		expect(within(failed).getByRole("button", { name: "重试" })).toBeEnabled();
		fireEvent.click(within(failed).getAllByRole("button")[0] as HTMLElement);
		const rail = screen.getByTestId("space-rail");
		expect(rail.querySelector(".rail-layer")).not.toBeNull();
		fireEvent.click(screen.getByTestId("rail-back"));
		expect(rail.querySelector(".rail-layer")).toBeNull();
	});

	it("没启动起来给哪个按钮和线程页一样：box 去它自己的页面，保存的环境走恢复，机器不见了重新查找", async () => {
		mount(1280);
		await screen.findByTestId("space-threads");
		const cur = indexStore.getState().threads[M9_IDS.spaceWorking] as Thread;
		const base = indexStore.getState().orbs[cur.orbId ?? ""] as Orb;
		const fail = (
			kind: "orb_failed" | "agent_failed",
			over: Partial<Thread>,
			orb?: Partial<Orb>,
		) =>
			act(() => {
				const next = { ...cur, ...over };
				if (orb)
					indexStore
						.getState()
						.upsertOrb({ ...base, ...orb, id: next.orbId ?? "" } as Orb);
				indexStore.getState().upsertThread({
					...next,
					state: "error",
					error: {
						kind,
						reason: next.workspace ? "restore_failed: import_failed" : "x",
					},
				});
			});
		const posted: string[] = [];
		const real = globalThis.fetch;
		vi.stubGlobal("fetch", (input: Request) => {
			if (input.method === "POST") posted.push(new URL(input.url).pathname);
			return real(input);
		});
		const card = () => within(screen.getByTestId("space-failed"));
		const retry = () => card().queryByRole("button", { name: "重试" });

		fail(
			"orb_failed",
			{ orbId: "orb-gone-box" },
			{ box: true, state: "failed" },
		);
		expect(card().getByRole("link", { name: "去 Boxes 页" })).toHaveAttribute(
			"href",
			"/boxes",
		);
		expect(retry()).toBeNull();

		fail(
			"agent_failed",
			{ orbId: "orb-gone-box" },
			{ box: true, state: "ready" },
		);
		expect(card().queryByRole("link")).toBeNull();
		fireEvent.click(retry() as HTMLElement);
		await waitFor(() => expect(posted).toEqual([`${API}/${cur.id}/wake`]));

		posted.length = 0;
		fail("agent_failed", {
			orbId: undefined,
			workspace: {
				state: "restore_failed",
				archiveId: "wsa_1",
				savedAt: 1,
				sizeBytes: 1,
				errorCode: "import_failed",
			} as Thread["workspace"],
		});
		expect(screen.getByTestId("space-failed")).not.toHaveTextContent(
			"import_failed",
		);
		fireEvent.click(retry() as HTMLElement);
		await waitFor(() =>
			expect(posted).toEqual([`${API}/${cur.id}/workspace/restore`]),
		);

		posted.length = 0;
		fail(
			"orb_failed",
			{ orbId: "orb-lost", workspace: undefined },
			{
				state: "failed",
				missing: {
					kind: "lost",
					since: 1,
					reason: "store_mismatch",
					detail: "",
				},
			},
		);
		expect(retry()).toBeNull();
		fireEvent.click(card().getByRole("button", { name: "重新查找" }));
		await waitFor(() =>
			expect(posted).toEqual(["/api/v1/orbs/orb-lost/resume"]),
		);
	});

	it("expanded：右上角同一个按钮收起、打开右列，聊天成为最右侧纸面，写到一半的内容与开合都留着；和线程页右栏分开记", async () => {
		const threadPanel = uiStore.getState().panelOpen;
		const { unmount } = mount(1280);
		const chat = await screen.findByTestId("screen");
		const open = () => within(chat).queryByRole("button", { name: "打开侧栏" });
		expect(open()).toBeNull();
		fireEvent.click(await screen.findByRole("button", { name: "加入线程" }));
		fireEvent.change(screen.getByRole("textbox", { name: "搜索线程" }), {
			target: { value: "写到一半" },
		});

		const side = screen.getByTestId("space-side");
		const collapse = within(side).getByRole("button", { name: "收起侧栏" });
		collapse.focus();
		fireEvent.click(collapse);
		await waitFor(() => expect(side).not.toBeVisible());
		expect(chat).toHaveAttribute("data-edge-right", "true");
		expect(open()).toHaveFocus();
		expect(uiStore.getState().panelOpen).toBe(threadPanel);

		fireEvent.click(open() as HTMLElement);
		expect(side).toBeVisible();
		await waitFor(() =>
			expect(within(side).getByRole("tab", { name: /^现在/ })).toHaveFocus(),
		);
		expect(chat).toHaveAttribute("data-edge-right", "false");
		expect(screen.getByRole("textbox", { name: "搜索线程" })).toHaveValue(
			"写到一半",
		);

		// 重新载入后仍收着
		fireEvent.click(collapse);
		await waitFor(() => expect(side).not.toBeVisible());
		unmount();
		uiStore.setState(loadSideColumns());
		mount(1280);
		await screen.findByTestId("screen");
		expect(screen.queryByTestId("space-side")).toBeNull();
	});

	it.each([1280, 390])(
		"更多菜单里选通知档位，立即保存（%i 宽）",
		async (width) => {
			mount(width);
			const open = async () => {
				fireEvent.click(
					width === 390
						? await screen.findByTestId("space-title")
						: await screen.findByRole("button", { name: "空间操作" }),
				);
				fireEvent.click(await screen.findByRole("menuitem", { name: /^通知/ }));
			};
			await open();
			expect(
				await screen.findByRole("menuitemradio", { name: "只通知要紧的" }),
			).toHaveAttribute("aria-checked", "true");
			fireEvent.click(screen.getByRole("menuitemradio", { name: "不通知" }));
			await waitFor(() =>
				expect(
					server.automation.spaces.find((s) => s.id === M9_IDS.space)
						?.notifyLevel,
				).toBe("off"),
			);
			await waitFor(async () => {
				if (!screen.queryByRole("menuitemradio")) await open();
				expect(
					screen.getByRole("menuitemradio", { name: "不通知" }),
				).toHaveAttribute("aria-checked", "true");
			});
		},
	);

	it("线程分段随索引实时变化", async () => {
		mount(1280);
		await screen.findByTestId("space-threads");
		const cur = indexStore.getState().threads[M9_IDS.spaceWorking] as Thread;
		act(() =>
			indexStore.getState().upsertThread({ ...cur, state: "awaiting_input" }),
		);
		expect(sectionIds("running")).toEqual([]);
		expect(screen.getByRole("tab", { name: "现在 4" })).toBeVisible();
		act(() =>
			indexStore.getState().upsertThread({
				...cur,
				archivedAt: Date.now(),
				shippedAt: Date.now(),
			}),
		);
		expect(sectionIds("archived")).toEqual([M9_IDS.spaceWorking]);
	});

	it("卡片菜单「移出空间」：PATCH spaceId 为空，卡片离开", async () => {
		mount(1280);
		await screen.findByTestId("space-threads");
		const card = document.querySelector(
			`[data-thread-card="${M9_IDS.spaceIdle}"]`,
		) as HTMLElement;
		fireEvent.click(within(card).getByRole("button", { name: "线程操作" }));
		fireEvent.click(await screen.findByRole("menuitem", { name: "移出空间" }));
		await waitFor(() =>
			expect(
				document.querySelector(`[data-thread-card="${M9_IDS.spaceIdle}"]`),
			).toBeNull(),
		);
		expect(server.threads.get(M9_IDS.spaceIdle)?.spaceId).toBeUndefined();
	});

	it("归档确认框开着时线程跑完换了分段：框还在", async () => {
		mount(1280);
		await screen.findByTestId("space-threads");
		const cur = {
			...(indexStore.getState().threads[M9_IDS.spaceWorking] as Thread),
			worktree: { repo: "/r", dir: "/w", branch: "b" },
		};
		act(() => indexStore.getState().upsertThread(cur));
		const card = document.querySelector(
			`[data-thread-card="${M9_IDS.spaceWorking}"]`,
		) as HTMLElement;
		fireEvent.click(within(card).getByRole("button", { name: "线程操作" }));
		fireEvent.click(await screen.findByRole("menuitem", { name: /已交付/ }));
		await screen.findByRole("dialog");
		act(() => indexStore.getState().upsertThread({ ...cur, state: "idle" }));
		expect(sectionIds("stopped")).toContain(M9_IDS.spaceWorking);
		expect(screen.getByRole("dialog")).toBeInTheDocument();
	});

	it("「加入线程」：搜索自己的工作线程，点选即加入", async () => {
		mount(1280);
		fireEvent.click(await screen.findByRole("button", { name: "加入线程" }));
		const search = screen.getByRole("textbox", { name: "搜索线程" });
		fireEvent.change(search, { target: { value: "上游" } });
		// 协调对话不是候选
		fireEvent.click(
			screen.getByRole("button", { name: /每天早上同步上游并跑测试/ }),
		);
		await waitFor(() =>
			expect(
				document.querySelector(
					`[data-thread-card="${M9_IDS.scheduledThread}"]`,
				),
			).not.toBeNull(),
		);
		expect(server.threads.get(M9_IDS.scheduledThread)?.spaceId).toBe(
			M9_IDS.space,
		);
	});

	it("手机：页头是名称、项目与目标，右边圆钮打开侧栏、那一页左上角返回，标题菜单里有编辑、归档、删除", async () => {
		mount(390);
		const chat = await screen.findByTestId("screen");
		const pane = screen.getByTestId("space-chat");
		const title = within(chat).getByTestId("space-title");
		expect(title).toHaveTextContent("发布 M9");
		await waitFor(() => expect(title).toHaveTextContent("Oryn"));
		expect(title).toHaveTextContent("Space、全局助手与定时三件事");
		fireEvent.click(title);
		const menu = screen.getByTestId("title-menu");
		for (const name of ["编辑", "归档", "删除空间"])
			expect(within(menu).getByRole("menuitem", { name })).toBeEnabled();
		// 方向键在菜单项之间走（同宽屏的共享菜单）
		within(menu).getByRole("menuitem", { name: "编辑" }).focus();
		fireEvent.keyDown(document.activeElement as Element, { key: "End" });
		expect(
			within(menu).getByRole("menuitem", { name: "删除空间" }),
		).toHaveFocus();
		fireEvent.keyDown(menu, { key: "Escape" });
		fireEvent.click(within(chat).getByRole("button", { name: /^打开侧栏/ }));
		expect(screen.getByTestId("space-side")).toBeVisible();
		expect(pane).toHaveAttribute("inert");
		fireEvent.click(screen.getByRole("button", { name: "返回对话" }));
		expect(pane).not.toHaveAttribute("inert");
	});

	it("medium：「聊天 | 概览」两项标签；切到概览时聊天保持挂载、仍在布局中（透明 + inert，不用 display:none）", async () => {
		mount(800);
		const chat = await screen.findByTestId("screen");
		const tabs = within(chat).getByTestId("space-tabs");
		expect(
			within(tabs)
				.getAllByRole("tab")
				.map((x) => x.textContent),
		).toEqual(["聊天", "概览"]);
		expect(screen.queryByTestId("space-side")).toBeNull();
		const pane = screen.getByTestId("space-chat");
		expect(pane).toBe(chat.parentElement);
		expect(pane).not.toHaveAttribute("inert");
		fireEvent.click(within(tabs).getByRole("tab", { name: "概览" }));
		expect(screen.getByTestId("space-side")).toBeVisible();
		expect(screen.getByTestId("screen")).toBe(chat);
		// display:none 会让虚拟转录把在屏行测成 0、切回来阅读位置漂移（同 ThreadPage 的转录面板）
		expect(pane).not.toHaveClass("hidden");
		expect(pane).toHaveClass("absolute", "inset-0", "opacity-0");
		expect(pane).toHaveAttribute("inert");
		expect(pane.parentElement).toHaveClass("relative");
		// 切回聊天（用线程页上那组可见的标签；聊天里那组此刻是 inert 的）：回到常规布局
		const visibleTabs = screen
			.getAllByTestId("space-tabs")
			.find((x) => !pane.contains(x)) as HTMLElement;
		fireEvent.click(within(visibleTabs).getByRole("tab", { name: "聊天" }));
		expect(pane).not.toHaveAttribute("inert");
		expect(pane).not.toHaveClass("opacity-0");
	});

	const openRunning = async () => {
		const row = (await screen.findByTestId("space-running")).querySelector(
			"[data-thread-card] button",
		);
		fireEvent.click(row as HTMLElement);
		await screen.findByTestId("worker-layer");
	};

	it("侧栏里点开的线程来提问：看得见时不弹提示，收起侧栏后要弹，再展开又不弹", async () => {
		mount(1280);
		await openRunning();
		expect(asks(M9_IDS.spaceWorking)).toBe(false);
		const side = screen.getByTestId("space-side");
		fireEvent.click(
			within(side).getAllByRole("button", { name: "收起侧栏" })[0] as Element,
		);
		await waitFor(() => expect(side).not.toBeVisible());
		expect(asks(M9_IDS.spaceWorking)).toBe(true);
		fireEvent.click(screen.getByRole("button", { name: "打开侧栏" }));
		expect(screen.getByTestId("worker-layer")).toBeVisible();
		expect(asks(M9_IDS.spaceWorking)).toBe(false);
	});

	it("窄屏切回聊天后那一层还挂着：来提问要弹，切回去又不弹", async () => {
		mount(800);
		const pane = await screen.findByTestId("space-chat");
		const pick = (name: string) =>
			fireEvent.click(
				within(
					screen
						.getAllByTestId("space-tabs")
						.find((x) => !x.closest("[inert]")) as HTMLElement,
				).getByRole("tab", { name }),
			);
		await waitFor(() => screen.getByTestId("space-tabs"));
		pick("概览");
		await openRunning();
		expect(asks(M9_IDS.spaceWorking)).toBe(false);
		pick("聊天");
		expect(pane).not.toHaveAttribute("inert");
		expect(asks(M9_IDS.spaceWorking)).toBe(true);
		pick("概览");
		expect(asks(M9_IDS.spaceWorking)).toBe(false);
	});

	it("手机上从那一层返回：来提问要弹", async () => {
		mount(390);
		fireEvent.click(await screen.findByRole("button", { name: /^打开侧栏/ }));
		await openRunning();
		expect(asks(M9_IDS.spaceWorking)).toBe(false);
		fireEvent.click(screen.getByTestId("rail-back"));
		await waitFor(() =>
			expect(screen.queryByTestId("worker-layer")).toBeNull(),
		);
		expect(asks(M9_IDS.spaceWorking)).toBe(true);
	});

	it("同一 Space 的通知从线程标签回到原聊天", async () => {
		mount(390);
		const chat = await screen.findByTestId("screen");
		fireEvent.click(within(chat).getByRole("button", { name: /^打开侧栏/ }));
		await screen.findByTestId("space-progress");
		expect(chat.parentElement).toHaveAttribute("inert");
		fireEvent.click(screen.getByText("打开通知"));
		expect(screen.getByTestId("screen")).toBe(chat);
		expect(chat.parentElement).not.toHaveAttribute("inert");
	});

	it("删除空间的回包不覆盖在途期间打开的通知", async () => {
		let resume!: () => void;
		// tsconfig 的 lib 是 ES2023，手动延后删除响应。
		const gate = new Promise<void>((resolve) => {
			resume = resolve;
		});
		const handle = server.handleFetch.bind(server);
		vi.spyOn(server, "handleFetch").mockImplementation(async (req) => {
			if (req.method === "DELETE") await gate;
			return handle(req);
		});
		mount(390);
		fireEvent.click(await screen.findByTestId("space-title"));
		fireEvent.click(screen.getByRole("menuitem", { name: "删除空间" }));
		await answerConfirm(true);
		fireEvent.click(screen.getByText("助手通知"));
		await act(async () => resume());
		await waitFor(() =>
			expect(server.threads.has(M9_IDS.spaceChat)).toBe(false),
		);
		expect(screen.getByText("助手页")).toBeVisible();
	});

	describe("编辑途中换到另一个 Space", () => {
		const A = M9_IDS.space;
		const B = "spc_01JD0000000000000000SPC002";
		let writes: { path: string; body: unknown }[];
		/** 写请求的应答等它放行；缺省立即放行 */
		let gate: Promise<void> | undefined;

		/** 历史是 B → A，停在 A；两个 Space 都已在缓存里。`Router` 用浏览器历史时才有真的后退事件。 */
		async function openA(Router: typeof MemoryRouter | typeof BrowserRouter) {
			window.innerWidth = 1280;
			server.automation.spaces.push({
				id: B,
				name: "另一个空间",
				goal: "另一个目标",
				notifyLevel: "important",
				reviewMode: "off",
				threadId: M9_IDS.spaceIdle,
				createdAt: 1,
				updatedAt: 1,
			});
			writes = [];
			gate = undefined;
			const handle = server.handleFetch.bind(server);
			vi.spyOn(server, "handleFetch").mockImplementation(async (req) => {
				if (req.method !== "GET")
					writes.push({
						path: `${req.method} ${new URL(req.url).pathname}`,
						body: await req.clone().json(),
					});
				const res = await handle(req);
				if (req.method !== "GET") await gate;
				return res;
			});
			window.history.replaceState(null, "", "/");
			render(
				<QueryClientProvider
					client={
						new QueryClient({ defaultOptions: { queries: { retry: false } } })
					}
				>
					<Router>
						<Nav />
						<Routes>
							<Route path="/space/:spaceId" element={<SpacePage />} />
							<Route path="/" element={<div>首页</div>} />
						</Routes>
					</Router>
				</QueryClientProvider>,
			);
			act(() => void go(`/space/${B}`));
			await screen.findByRole("heading", { name: "另一个空间" });
			act(() => void go(`/space/${A}`));
			await screen.findByRole("heading", { name: "发布 M9" });
		}
		const edit = () => {
			fireEvent.click(screen.getByTestId("space-goal"));
			return within(screen.getByRole("dialog", { name: "编辑空间" }));
		};
		const dialog = () => screen.queryByRole("dialog", { name: "编辑空间" });
		const heading = (name: string) =>
			screen.findByRole("heading", { name, hidden: true });

		it("一次越过多步的后退：编辑还开着，名称、目标、项目都只写回原来的 Space", async () => {
			await openA(MemoryRouter);
			const form = edit();
			fireEvent.change(form.getByLabelText(/名称/), {
				target: { value: "发布 M10" },
			});
			fireEvent.change(form.getByLabelText(/目标/), {
				target: { value: "新目标" },
			});
			pickOption(form.getByRole("combobox"), "无项目");
			// MemoryRouter 的后退不经过浏览器历史，等于越过了拦截
			act(() => void go(-1));
			await heading("另一个空间");
			expect(form.getByLabelText(/名称/)).toHaveValue("发布 M10");
			fireEvent.click(form.getByRole("button", { name: "保存" }));
			await waitFor(() => expect(dialog()).toBeNull());
			expect(writes).toEqual([
				{
					path: `PATCH /api/v1/spaces/${A}`,
					body: { name: "发布 M10", goal: "新目标", projectId: "" },
				},
			]);
			// 再编辑 B：看到的是 B 自己的值
			const other = edit();
			expect(other.getByLabelText(/名称/)).toHaveValue("另一个空间");
			expect(other.getByLabelText(/目标/)).toHaveValue("另一个目标");
		});

		it("后退时有改动：先确认；取消就留在原页且内容还在，放弃才关，不发请求", async () => {
			await openA(BrowserRouter);
			const form = edit();
			fireEvent.change(form.getByLabelText(/名称/), {
				target: { value: "发布 M10" },
			});
			act(() => window.history.back());
			expect((await answerConfirm(false)).title).toBe(
				"放弃对「发布 M9」的修改？",
			);
			expect(window.location.pathname).toBe(`/space/${A}`);
			expect(form.getByLabelText(/名称/)).toHaveValue("发布 M10");

			act(() => window.history.back());
			await answerConfirm(true);
			await waitFor(() => expect(dialog()).toBeNull());
			expect(window.location.pathname).toBe(`/space/${A}`);
			expect(writes).toEqual([]);
		});

		it("改过按 Esc 也先确认，取消则内容还在；没改过直接关", async () => {
			await openA(BrowserRouter);
			const form = edit();
			fireEvent.keyDown(form.getByLabelText(/名称/), { key: "Escape" });
			expect(dialog()).toBeNull();
			const again = edit();
			fireEvent.change(again.getByLabelText(/名称/), {
				target: { value: "发布 M10" },
			});
			fireEvent.keyDown(again.getByLabelText(/名称/), { key: "Escape" });
			await answerConfirm(false);
			expect(again.getByLabelText(/名称/)).toHaveValue("发布 M10");
			fireEvent.keyDown(again.getByLabelText(/名称/), { key: "Escape" });
			await answerConfirm(true);
			await waitFor(() => expect(dialog()).toBeNull());
			expect(writes).toEqual([]);
		});

		it("新建定时填到一半：后退先确认，取消则还在原页且内容还在", async () => {
			await openA(BrowserRouter);
			tab(/^定时/);
			fireEvent.click(await screen.findByRole("button", { name: "新建定时" }));
			const name = within(screen.getByRole("dialog")).getByLabelText(/名称/);
			fireEvent.change(name, { target: { value: "每周巡检" } });
			act(() => window.history.back());
			expect((await answerConfirm(false)).title).toBe("放弃对这条定时的修改？");
			expect(window.location.pathname).toBe(`/space/${A}`);
			expect(name).toHaveValue("每周巡检");
			act(() => window.history.back());
			await answerConfirm(true);
			await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
			expect(window.location.pathname).toBe(`/space/${A}`);
		});

		it("没有改动：后退直接换页并关掉编辑", async () => {
			await openA(BrowserRouter);
			edit();
			act(() => window.history.back());
			await waitFor(() => expect(dialog()).toBeNull());
			await heading("另一个空间");
			expect(confirmStore.getState().pending).toBeNull();
		});

		it("离开前已经确认过的跳转：不再问，编辑随之关掉", async () => {
			await openA(MemoryRouter);
			fireEvent.change(edit().getByLabelText(/名称/), {
				target: { value: "发布 M10" },
			});
			act(() => void go(`/space/${B}`));
			await heading("另一个空间");
			expect(dialog()).toBeNull();
			expect(confirmStore.getState().pending).toBeNull();
			expect(writes).toEqual([]);
		});

		it("请求已发出、返回前换到 B 并打开编辑：只写 A，迟到的结果不关掉 B 的编辑", async () => {
			await openA(MemoryRouter);
			let resume!: () => void;
			gate = new Promise<void>((resolve) => {
				resume = resolve;
			});
			const form = edit();
			fireEvent.change(form.getByLabelText(/名称/), {
				target: { value: "发布 M10" },
			});
			fireEvent.click(form.getByRole("button", { name: "保存" }));
			await waitFor(() => expect(writes).toHaveLength(1));
			fireEvent.click(form.getByRole("button", { name: "取消" }));
			act(() => void go(-1));
			await heading("另一个空间");
			const other = edit();
			fireEvent.change(other.getByLabelText(/名称/), {
				target: { value: "B 的新名字" },
			});
			await act(async () => resume());
			await waitFor(() =>
				expect(server.automation.spaces.find((s) => s.id === A)?.name).toBe(
					"发布 M10",
				),
			);
			await act(async () => {});
			expect(other.getByLabelText(/名称/)).toHaveValue("B 的新名字");
			expect(writes.map((w) => w.path)).toEqual([`PATCH /api/v1/spaces/${A}`]);
		});

		it("填到一半的新定时、打开的线程选择器不带到另一个 Space", async () => {
			await openA(MemoryRouter);
			fireEvent.click(await screen.findByRole("button", { name: "加入线程" }));
			tab(/^定时/);
			fireEvent.click(await screen.findByRole("button", { name: "新建定时" }));
			expect(screen.getByRole("dialog")).toBeInTheDocument();
			act(() => void go(-1));
			await heading("另一个空间");
			expect(screen.queryByRole("dialog")).toBeNull();
			expect(screen.queryByRole("textbox", { name: "搜索线程" })).toBeNull();
		});
	});

	it("找不到 Space：带顶栏的「找不到」页，能回首页", async () => {
		mount(1280, "spc_01JD0000000000000000NOPE00");
		expect(await screen.findByText("找不到这个空间，可能已删除")).toBeVisible();
		expect(screen.getByRole("heading", { name: "空间" })).toBeVisible();
		expect(screen.getByRole("button", { name: "回首页" })).toBeVisible();
	});
});
