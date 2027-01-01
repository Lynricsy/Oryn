/**
 * 「线程」分区侧栏：线程树与链接文字契约；空间分组、线程内定时的时钟标记、定时运行的折叠行（M9，数据走 mock 后端，
 * 夹具同截图）；M9.6 起不再有「全局助手」固定行与底部「已连接 + 图标」行。
 */

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	createEvent,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, useNavigate } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import { botCards } from "../../lib/attention";
import { confirmStore } from "../../lib/confirm";
import { installContextMenu } from "../../lib/context-menu/dispatch";
import { closeContextMenu } from "../../lib/context-menu/store";
import { inboxItems } from "../../lib/inbox";
import { parseTitleCard } from "../../lib/title";
import {
	threads as fixtureThreads,
	M9_IDS,
	M39_IDS,
	MAIN_THREAD,
	projects,
} from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { connectionStore, indexStore } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { queryWrapper } from "../../test/query";
import { ContextMenuHost } from "../ui/ContextMenu";
import { groupThreads, ThreadRow, ThreadsPane } from "./ThreadsPane";

const NOW = 1_800_000_000_000;

function th(id: string, p: Partial<Thread> = {}): Thread {
	return {
		id,
		title: id,
		titleSource: "auto",
		state: "idle",
		stateChangedAt: NOW,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: NOW,
		updatedAt: NOW,
		lastMessageAt: NOW,
		...p,
	};
}

function Back() {
	const navigate = useNavigate();
	return (
		<button type="button" onClick={() => navigate(-1)}>
			返回
		</button>
	);
}
describe("侧边栏线程树", () => {
	it("标题没带图标：图标的位置放在做的 role 的头像，没有记录放默认 Agent 的；有图标的照旧", () => {
		const face = (over: Partial<Thread>) => {
			const { container, unmount } = render(
				<MemoryRouter>
					<ThreadRow thread={th("a", over)} />
				</MemoryRouter>,
				{ wrapper: queryWrapper() },
			);
			const el = container.querySelector("[data-row-face]");
			const got = [
				el?.getAttribute("data-row-face"),
				el?.getAttribute("title"),
				container.querySelector("[data-glyph]")?.getAttribute("data-glyph"),
			];
			unmount();
			return got;
		};
		expect(face({ title: "补全脚本", modelRole: "smol" })).toEqual([
			"role",
			"快速",
			undefined,
		]);
		expect(face({ title: "补全脚本" })).toEqual(["agent", "Agent", undefined]);
		expect(face({ title: "🔌 WS: 重连", modelRole: "smol" })).toEqual([
			undefined,
			undefined,
			"🔌",
		]);
	});

	it("子行导航保留原生辅助操作；选中按路径段判定，重复点当前页不会多占一条历史", () => {
		const child = th("ab", { parentThreadId: "a" });
		render(
			<MemoryRouter initialEntries={["/t/A/?view=1#top"]}>
				<ThreadRow thread={th("a")} childMap={new Map([["a", [child]]])} />
				<Back />
			</MemoryRouter>,
			{ wrapper: queryWrapper() },
		);
		const parent = screen.getByRole("link", { current: "page" });
		const next = screen.getByText("ab").closest("a") as HTMLAnchorElement;
		expect(parent).toHaveAttribute("href", "/t/a");
		expect(next).toHaveAttribute("href", "/t/ab");
		// 在原生默认动作前记录链接是否拦截了组合键；不要让 jsdom 真的加载文档。
		let intercepted = false;
		document.addEventListener(
			"click",
			(event) => {
				intercepted = event.defaultPrevented;
				event.preventDefault();
			},
			{ once: true },
		);
		fireEvent.click(next, { metaKey: true });
		expect(intercepted).toBe(false);
		expect(parent).toHaveAttribute("aria-current", "page");
		next.focus();
		fireEvent.click(next);
		expect(next).toHaveFocus();
		expect(screen.getByRole("link", { current: "page" })).toBe(next);
		fireEvent.click(next);
		fireEvent.click(screen.getByRole("button", { name: "返回" }));
		expect(screen.getByRole("link", { current: "page" })).toBe(parent);
	});

	it("子线程再派出子线程：孙线程也渲染并逐级缩进（W10）", () => {
		const g = groupThreads(
			[
				th("parent"),
				th("child", { parentThreadId: "parent" }),
				th("grandchild", { parentThreadId: "child" }),
			],
			NOW,
		);
		const root = g.byProject[0]?.threads[0] as Thread;
		render(
			<MemoryRouter>
				<ThreadRow thread={root} childMap={g.children} />
			</MemoryRouter>,
			{ wrapper: queryWrapper() },
		);
		const links = screen.getAllByRole("link");
		// 契约：链接 textContent 只等于标题卡解析后的标题文字
		expect(links.map((a) => a.textContent)).toEqual(
			["parent", "child", "grandchild"].map((s) => parseTitleCard(s).text),
		);
		expect(links.map((a) => a.style.paddingLeft)).toEqual([
			"0.5rem",
			"1.5rem",
			"2.5rem",
		]);
	});

	it("尚未结束的子代理挂在线程下、排在子线程前：头像带状态，意图不进链接文字；点开是它的整页", () => {
		const client = new QueryClient({
			defaultOptions: { queries: { enabled: false, retry: false } },
		});
		const parent = th("a", {
			state: "working",
			subagents: [
				{
					id: "RaceAudit",
					agent: "scout",
					status: "running",
					description: "审计重连竞争",
					intent: "读 hub.go 的加锁顺序",
				},
				{ id: "Queued", agent: "task", status: "pending" },
			],
		});
		const { container } = render(
			<QueryClientProvider client={client}>
				<MemoryRouter initialEntries={["/t/other"]}>
					<ThreadRow
						thread={parent}
						childMap={new Map([["a", [th("ab", { parentThreadId: "a" })]]])}
					/>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		expect(screen.getAllByRole("link").map((a) => a.textContent)).toEqual([
			"a",
			"审计重连竞争",
			"Queued",
			"ab",
		]);
		expect(screen.getByRole("img", { name: "运行中" })).toBeInTheDocument();
		expect(screen.getByRole("img", { name: "排队中" })).toBeInTheDocument();
		expect(
			container
				.querySelector('[data-subagent="RaceAudit"] [data-activity]')
				?.getAttribute("data-activity"),
		).toBe("读 hub.go 的加锁顺序");

		const race = screen.getByText("审计重连竞争").closest("a");
		expect(race).toHaveAttribute("href", "/t/a/agent/RaceAudit");
		// 组合键（新标签）交给浏览器：不在本页跳转
		fireEvent.click(race as HTMLAnchorElement, { ctrlKey: true });
		expect(race).not.toHaveAttribute("aria-current");

		fireEvent.click(race as HTMLAnchorElement);
		expect(race).toHaveAttribute("aria-current", "page");
		// 选中的是子代理那一行，所属线程行不跟着选中；也不开对话框
		expect(screen.getByText("a").closest("a")).not.toHaveAttribute(
			"aria-current",
		);
		expect(uiStore.getState().dialog).toBeNull();
	});

	it("标题卡图标、时间、子线程计数、活动行都不进链接文字", () => {
		const g = groupThreads(
			[
				th("p", {
					title: "🔌 SOCK: 重构 WebSocket 重连",
					state: "working",
					activity: "读取 socket.ts",
					childCount: 2,
					childDoneCount: 1,
				}),
				th("c", { title: "fork：共用 orb", parentThreadId: "p", unread: true }),
			],
			NOW,
		);
		const root = g.byProject[0]?.threads[0] as Thread;
		const { container } = render(
			<MemoryRouter>
				<ThreadRow thread={root} childMap={g.children} now={NOW} />
			</MemoryRouter>,
			{ wrapper: queryWrapper() },
		);
		const links = screen.getAllByRole("link");
		expect(links.map((a) => a.textContent)).toEqual([
			"重构 WebSocket 重连",
			"fork：共用 orb",
		]);
		expect(links.map((a) => a.style.paddingLeft)).toEqual(["0.5rem", "1.5rem"]);
		expect(
			container.querySelector("[data-glyph]")?.getAttribute("data-glyph"),
		).toBe("🔌");
		expect(
			container.querySelector("[data-count]")?.getAttribute("data-count"),
		).toBe("1/2");
		expect(
			container.querySelector("[data-activity]")?.getAttribute("data-activity"),
		).toBe("读取 socket.ts");
	});

	it("idle 且有未推送提交：状态位换成推送提醒，链接文字仍只是标题；工作中则不提醒", () => {
		const work = {
			state: "unpushed",
			unpushed: 3,
			uncommitted: 5,
			sampledAt: NOW - 2 * 60_000,
		} as const;
		const { rerender } = render(
			<MemoryRouter>
				<ThreadRow thread={th("w", { workState: work })} now={NOW} />
			</MemoryRouter>,
			{ wrapper: queryWrapper() },
		);
		const mark = screen.getByRole("img", { name: /3 个提交未推送/ });
		expect(mark.getAttribute("data-work")).toBe("push");
		expect(mark.getAttribute("title")).toMatch(
			/^空闲 · 3 个提交未推送 · 5 个文件未提交 · 采样于 /,
		);
		expect(screen.getByRole("link").textContent).toBe("w");
		rerender(
			<MemoryRouter>
				<ThreadRow
					thread={th("w", { workState: work, state: "working" })}
					now={NOW}
				/>
			</MemoryRouter>,
			{ wrapper: queryWrapper() },
		);
		expect(screen.queryByRole("img", { name: /未推送/ })).toBeNull();
	});

	it("右键线程行：出现线程菜单，链接文字仍只是标题（M22）", () => {
		const off = installContextMenu();
		try {
			const g = groupThreads(
				[th("p", { title: "🔌 SOCK: 重连" }), th("c", { parentThreadId: "p" })],
				NOW,
			);
			const root = g.byProject[0]?.threads[0] as Thread;
			render(
				<MemoryRouter>
					<ThreadRow thread={root} childMap={g.children} now={NOW} />
					<ContextMenuHost />
				</MemoryRouter>,
				{ wrapper: queryWrapper() },
			);
			const links = screen.getAllByRole("link");
			expect(links[0]?.hasAttribute("data-ctx-touch")).toBe(true);
			const ev = createEvent.contextMenu(links[0] as Element, {
				clientX: 10,
				clientY: 10,
			});
			fireEvent(links[0] as Element, ev);
			expect(ev.defaultPrevented).toBe(true);
			const menu = within(screen.getByTestId("context-menu"));
			for (const name of ["打开", "置顶", "稍后提醒", "改名", "删除线程"])
				expect(menu.getByRole("menuitem", { name })).toBeTruthy();
			expect(screen.getAllByRole("link").map((a) => a.textContent)).toEqual([
				"重连",
				"c",
			]);
		} finally {
			off();
			act(() => closeContextMenu());
		}
	});
});

describe("线程分区（M9 / M9.6）", () => {
	let server: MockServer;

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
		connectionStore.setState({ status: "open" });
		uiStore.setState({
			sidebarOpen: true,
			expandedStacks: {},
			expandedSections: {},
			collapsedSpaces: {},
		});
	});

	afterEach(() => {
		vi.unstubAllGlobals();
		indexStore.getState().setAll([], 0);
	});

	function mount(path = "/") {
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		return render(
			<QueryClientProvider client={qc}>
				<MemoryRouter initialEntries={[path]}>
					<ThreadsPane />
				</MemoryRouter>
			</QueryClientProvider>,
		);
	}

	it("同一线程在「等你的线程」和项目里同步选中，折叠再展开仍选中", () => {
		indexStore.getState().setAll([th("ask", { state: "awaiting_input" })], 1);
		mount();
		fireEvent.click(screen.getAllByText("ask")[0] as HTMLElement);
		const selected = () => screen.getAllByRole("link", { current: "page" });
		expect(selected()).toHaveLength(2);
		const fold = screen.getByRole("button", { name: /等你的线程/ });
		fireEvent.click(fold);
		expect(selected()).toHaveLength(1);
		fireEvent.click(fold);
		expect(selected()).toHaveLength(2);
	});

	describe("项目分组线程过多时自动折叠", () => {
		const many = (n: number, projectId?: string) =>
			Array.from({ length: n }, (_, i) =>
				th(`${projectId ?? "np"}-${i}`, {
					projectId,
					lastPromptAt: NOW - i,
				}),
			);
		const titles = () =>
			screen
				.getAllByRole("link")
				.filter((link) => link.getAttribute("href")?.startsWith("/t/"))
				.map((link) => link.textContent);

		it("超出上限只显示最近的 8 个，点「还有 N 个线程」展开全部、「收起」恢复；各项目互不影响", () => {
			indexStore.getState().setAll([...many(12), ...many(3, "p1")], 1);
			mount();
			expect(titles()).toEqual([
				...Array.from({ length: 8 }, (_, i) => `np-${i}`),
				"p1-0",
				"p1-1",
				"p1-2",
			]);
			const more = screen.getByRole("button", { name: "还有 4 个线程" });
			expect(more).toHaveAttribute("aria-expanded", "false");
			fireEvent.click(more);
			expect(titles()).toHaveLength(15);
			fireEvent.click(screen.getByRole("button", { name: "收起" }));
			expect(titles()).toHaveLength(11);
			// 分组标题的计数仍是全部线程数
			expect(screen.getByRole("button", { name: /无项目/ })).toHaveTextContent(
				"12",
			);
		});

		it("只多出 1 个时直接全部显示，不出折叠行", () => {
			indexStore.getState().setAll(many(9), 1);
			mount();
			expect(titles()).toHaveLength(9);
			expect(screen.queryByRole("button", { name: /还有/ })).toBeNull();
		});

		it("当前打开的线程（含其子线程）落在折叠区时仍显示其根行", () => {
			const list = many(12);
			const child = th("kid", { parentThreadId: "np-10", lastPromptAt: NOW });
			indexStore.getState().setAll([...list, child], 1);
			mount("/t/kid");
			expect(titles()).toEqual([
				...Array.from({ length: 8 }, (_, i) => `np-${i}`),
				"np-10",
				"kid",
			]);
			expect(
				screen.getByRole("button", { name: "还有 3 个线程" }),
			).toBeVisible();
			expect(screen.getByRole("link", { current: "page" })).toHaveAttribute(
				"href",
				"/t/kid",
			);
		});

		it("地址里的线程 id 是畸形转义时侧栏照常渲染折叠", () => {
			indexStore.getState().setAll(many(12), 1);
			mount("/t/%");
			expect(titles()).toHaveLength(8);
			expect(
				screen.getByRole("button", { name: "还有 4 个线程" }),
			).toBeVisible();
		});
	});

	it("流式更新不改变提示顺序，收到新提示或提示时间重新并列时恢复正确顺序", () => {
		const store = indexStore.getState();
		const a = th("a", { lastPromptAt: NOW + 1, pinned: true });
		const b = th("b", { lastPromptAt: NOW + 2, pinned: true });
		store.setAll([a, b], 1);
		mount();
		const order = () =>
			screen
				.getAllByRole("link")
				.filter((link) => link.getAttribute("href")?.startsWith("/t/"))
				.map((link) => link.textContent);
		expect(order()).toEqual(["b", "a"]);
		act(() =>
			store.upsertThread({ ...a, title: "changed", lastMessageAt: NOW + 4 }),
		);
		expect(order()).toEqual(["b", "changed"]);
		act(() => store.upsertThread({ ...a, lastPromptAt: NOW + 3 }));
		expect(order()).toEqual(["a", "b"]);
		act(() => store.setAll([{ ...b, lastPromptAt: NOW + 1 }, a], 2));
		expect(order()).toEqual(["b", "a"]);
	});

	const stack = () =>
		document.querySelector<HTMLElement>(
			`[data-schedule-stack="${M9_IDS.projectSchedule}"]`,
		) as HTMLElement;

	it("未活动分组在折叠期间收到新标题，展开后显示最新行", () => {
		const old = th("old", { lastMessageAt: 1 });
		indexStore.getState().setAll([old], 1);
		mount();
		act(() =>
			indexStore.getState().patch([{ ...old, title: "新标题" }], [], 2),
		);
		expect(screen.queryByRole("link", { name: /新标题/ })).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: /未活动/ }));
		expect(screen.getByRole("link", { name: /新标题/ })).toHaveAttribute(
			"href",
			"/t/old",
		);
	});

	it("空间分组：Space 名链到 Space 页，计数 = 未归档工作线程数，聊天未读带未读点", async () => {
		mount();
		const link = await screen.findByRole("link", { name: /发布 M9/ });
		expect(link).toHaveAttribute("href", `/space/${M9_IDS.space}`);
		// 自选图标在行首，首字不再出现
		expect(link).toHaveTextContent(/^🚢发布 M9$/u);
		const row = within(link.parentElement as HTMLElement);
		expect(row.getByText("3")).toBeVisible();
		expect(row.getByRole("img", { name: "未读" })).toBeVisible();
		// 协调对话本身不作为线程行出现
		expect(
			screen
				.queryAllByRole("link")
				.some((a) => a.getAttribute("href") === `/t/${M9_IDS.spaceChat}`),
		).toBe(false);
	});

	const spaceBox = () =>
		document.querySelector<HTMLElement>(
			`[data-space="${M9_IDS.space}"]`,
		) as HTMLElement;
	const threadLinks = (root: HTMLElement) =>
		within(root)
			.queryAllByRole("link")
			.filter((a) => a.getAttribute("href")?.startsWith("/t/"));

	it("空间的线程只列在空间下；箭头收起后等待输入的状态上卷到空间行，点箭头不跳转", async () => {
		const base = { spaceId: M9_IDS.space, projectId: projects[0]?.id };
		indexStore
			.getState()
			.setAll(
				[
					th("plain", base),
					th("parent", base),
					th("kid", { parentThreadId: "parent", state: "awaiting_input" }),
				],
				1,
			);
		mount();
		const toggle = await screen.findByRole("button", {
			name: "「发布 M9」的线程",
		});
		expect(toggle).toHaveAttribute("aria-expanded", "true");
		expect(threadLinks(spaceBox()).map((a) => a.getAttribute("href"))).toEqual([
			"/t/plain",
			"/t/parent",
			"/t/kid",
		]);
		// 项目分组不重复列，也不留空分组
		expect(screen.getAllByRole("link", { name: /plain/ })).toHaveLength(1);
		expect(
			screen.queryByRole("button", {
				name: new RegExp(`^${projects[0]?.name}`),
			}),
		).toBeNull();
		const row = within(spaceBox()).getByRole("link", { name: /发布 M9/ });
		const head = within(row.parentElement as HTMLElement);
		expect(head.queryByTitle("等待输入")).toBeNull();
		fireEvent.click(toggle);
		expect(toggle).toHaveAttribute("aria-expanded", "false");
		expect(threadLinks(spaceBox())).toEqual([]);
		expect(head.getByTitle("等待输入")).toBeVisible();
		expect(row).not.toHaveAttribute("aria-current");
	});

	it("只有项目与空间的项目不同的线程标出项目，标记不进链接文字", async () => {
		const [own, other] = projects;
		indexStore
			.getState()
			.setAll(
				[
					th("same", { spaceId: M9_IDS.space, projectId: own?.id }),
					th("foreign", { spaceId: M9_IDS.space, projectId: other?.id }),
				],
				1,
			);
		mount();
		const mark = await screen.findByRole("img", { name: other?.name });
		expect(mark.closest("a")).toHaveAttribute("href", "/t/foreign");
		expect(mark.closest("a")?.textContent).toBe("foreign");
		expect(screen.queryByRole("img", { name: own?.name })).toBeNull();
	});

	it("移出空间的线程回到项目分组", async () => {
		const a = th("moved", { spaceId: M9_IDS.space });
		indexStore.getState().setAll([a], 1);
		mount();
		await waitFor(() => expect(threadLinks(spaceBox())).toHaveLength(1));
		act(() => indexStore.getState().upsertThread({ ...a, spaceId: undefined }));
		expect(threadLinks(spaceBox())).toEqual([]);
		expect(screen.getByRole("link", { name: /moved/ })).toBeVisible();
	});

	it("没有「全局助手」固定行与底部连接行；助手对话也不作为线程行出现", async () => {
		mount();
		await screen.findByRole("link", { name: /发布 M9/ });
		expect(screen.queryByRole("link", { name: /全局助手/ })).toBeNull();
		expect(
			screen
				.queryAllByRole("link")
				.some(
					(a) =>
						a.getAttribute("href") === "/assistant" ||
						a.getAttribute("href") === `/t/${M9_IDS.assistant}`,
				),
		).toBe(false);
		expect(screen.queryByTestId("sidebar-footer")).toBeNull();
		expect(screen.queryByText("已连接")).toBeNull();
	});

	it("线程内定时：行尾时钟标记（不进链接文字）", () => {
		mount();
		const row = screen
			.getAllByRole("link")
			.find(
				(a) => a.getAttribute("href") === `/t/${M9_IDS.scheduledThread}`,
			) as HTMLElement;
		expect(within(row).getByRole("img", { name: "有定时" })).toBeVisible();
		expect(row.textContent).toBe("每天早上同步上游并跑测试");
	});

	it("定时折叠：一行 = 定时名 + 汇总状态 + 未读点 + 运行数；点开是各次运行与「全部运行」", async () => {
		mount();
		await waitFor(() => expect(stack()).toHaveTextContent("nightly"));
		const head = within(stack()).getByRole("button");
		expect(head).toHaveAttribute("aria-expanded", "false");
		// 第 1 次运行已归档，不在索引里
		expect(head).toHaveTextContent("2");
		expect(within(head).getByTitle("工作中")).toBeVisible();
		expect(within(head).getByRole("img", { name: "未读" })).toBeVisible();
		// 运行线程本身不作为项目里的普通行出现
		expect(
			screen
				.queryAllByRole("link")
				.some((a) => a.getAttribute("href") === `/t/${M9_IDS.run2}`),
		).toBe(false);
		fireEvent.click(head);
		expect(head).toHaveAttribute("aria-expanded", "true");
		const links = within(stack()).getAllByRole("link");
		expect(links.map((a) => a.getAttribute("href"))).toEqual([
			`/t/${M9_IDS.run3}`,
			`/t/${M9_IDS.run2}`,
			`/automations?schedule=${M9_IDS.projectSchedule}`,
		]);
		expect(links[2]).toHaveTextContent("全部运行");
		fireEvent.click(head);
		expect(within(stack()).queryAllByRole("link")).toEqual([]);
	});

	it("等你的线程与出错的两组在最上、子线程平铺；父行状态图标上卷；收件箱入口写几件在等你（计入 Bot 卡与提问）", async () => {
		mount();
		const group = (name: string) =>
			screen.getByRole("button", { name }).closest("div.mb-2") as HTMLElement;
		const hrefs = (g: HTMLElement) =>
			within(g)
				.getAllByRole("link")
				.map((a) => a.getAttribute("href"));
		// 标题上没有数：这里只列线程，和收件箱的件数对不上
		const asking = group("等你的线程");
		const failed = group("出错");
		// 含置顶线程与 Space 派生的线程
		expect(hrefs(asking)).toEqual(
			[M9_IDS.spaceNeedsYou, "T-0193a1b2-0000-7000-8000-00000000a004"].map(
				(id) => `/t/${id}`,
			),
		);
		// 含孙线程与工作区恢复失败的线程（M39）
		expect(hrefs(failed)).toEqual(
			[
				"T-0193a1b2-0000-7000-8000-00000000a0f1",
				"T-0193a1b2-0000-7000-8000-00000000a005",
				M39_IDS.restoreFailed,
			].map((id) => `/t/${id}`),
		);
		// 排在空间分组之前
		const scroll = screen.getByTestId("threads-scroll");
		expect([...scroll.children].slice(0, 2)).toEqual([asking, failed]);
		// 孙线程出错 → 主线程（祖父）行在项目分组里显示出错
		const main = within(scroll)
			.getAllByRole("link")
			.find(
				(a) => a.getAttribute("href") === `/t/${MAIN_THREAD}`,
			) as HTMLElement;
		expect(within(main).getByTitle("出错")).toBeVisible();
		const entry = screen.getByTestId("inbox-entry");
		expect(entry).toHaveAttribute("href", "/inbox");
		const cards = botCards(server.attention.snapshot("").waiting).length;
		expect(cards).toBeGreaterThan(0);
		const threads = inboxItems(fixtureThreads, Date.now());
		const you =
			threads.filter((i) => i.state === "you").length +
			cards +
			server.ownerQuestions.open.length;
		// 出错的不算在等你的数里
		expect(threads.some((i) => i.state === "stopped")).toBe(true);
		await waitFor(() =>
			expect(screen.getByTestId("inbox-waiting")).toHaveAccessibleName(
				`答 ${you} 件等你的`,
			),
		);
	});

	it("出错的线程写一句原因：认得出的说人话，认不出的取原文第一行", () => {
		const row = (error: Thread["error"]) => {
			const { container, unmount } = render(
				<MemoryRouter>
					<ThreadRow thread={th("e", { state: "error", error })} now={NOW} />
				</MemoryRouter>,
				{ wrapper: queryWrapper() },
			);
			const text = container.querySelector("[data-failure]")?.textContent;
			unmount();
			return text;
		};
		expect(row({ reason: "docker: denied", cause: "image_pull_denied" })).toBe(
			"环境镜像拉不下来，请检查镜像名和权限",
		);
		expect(row({ reason: "boom", kind: "agent_crashed" })).toBe(
			"上一轮异常结束",
		);
		expect(row({ reason: "\nquota exceeded\nat x", cause: "unknown" })).toBe(
			"quota exceeded",
		);
	});

	it("全部归档不再确认，合成一条提示，撤销后都回到「不活跃」", async () => {
		toastsStore.setState({ toasts: [] });
		mount();
		const inactive = () =>
			groupThreads(Object.values(indexStore.getState().threads), Date.now())
				.inactive.map((t) => t.id)
				.sort();
		const before = inactive();
		expect(before.length).toBeGreaterThan(1);
		fireEvent.click(screen.getByRole("button", { name: "全部归档" }));
		expect(confirmStore.getState().pending).toBeNull();
		await waitFor(() =>
			expect(toastsStore.getState().toasts.map((x) => x.text)).toEqual([
				`已归档 ${before.length} 个线程`,
			]),
		);
		expect(inactive()).toEqual([]);
		act(() => toastsStore.getState().toasts[0]?.action?.run());
		await waitFor(() => expect(inactive()).toEqual(before));
	});
});
