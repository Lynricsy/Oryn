/**
 * 「助手」分区侧栏（M9.6）：会话按最近活动排列、未读点；首行「新对话」（协调宿主不可用时禁用并提示）；
 * 归档当前对话后回到 /assistant（按完成那一刻的路由判断）；链接的 textContent 只等于标题；「已归档」折叠组按
 * kind=assistant 拉取，归档后立即同步。
 * M48：「它派出的」分组（当前 Bot 的 worker，活的在前、其余最多 3 条 +「再显示 N 个」）与 `revealBotWorkers`。
 * M19：最上面是主线的置顶行（助手的名字与头像、未读点），主线不在对话列表里；索引里还没有主线时调一次
 * `GET assistant/main` 让服务端建出来（协调宿主不可用时不调）。
 * M48：顶部「N 件等你」（所有 Bot 的 attention.waiting），N 为 0 时不显示。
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
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import { revealBotWorkers } from "../../lib/bot-workers";
import { installContextMenu } from "../../lib/context-menu/dispatch";
import { closeContextMenu } from "../../lib/context-menu/store";
import { indexStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { ContextMenuHost } from "../ui/ContextMenu";
import { AssistantPane } from "./AssistantPane";

function th(id: string, p: Partial<Thread> = {}): Thread {
	return {
		id,
		title: id,
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 1,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 1,
		updatedAt: 1,
		kind: "assistant",
		...p,
	};
}

function Where() {
	const loc = useLocation();
	return <span data-testid="where">{loc.pathname}</span>;
}

let available = true;
/** 助手身份的名字（`GET settings/assistant-identity`）；空串 = 没设 */
let assistantName = "";
const requests: { method: string; url: URL; body?: unknown }[] = [];
/** 非空时，下一个 PATCH 先等它放行（手动 resolve）。 */
let holdPatch: Promise<void> | null = null;
/** 本测试里已归档的对话：`GET threads` 一并返回（服务端视角）。 */
const archivedNow: Thread[] = [];
/** `GET assistant/attention` 的 waiting */
let waiting: object[] = [];

function mount(path = "/assistant/A-old") {
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route
						path="*"
						element={
							<>
								<AssistantPane />
								<Where />
							</>
						}
					/>
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const where = () => screen.getByTestId("where").textContent;
const pane = () => screen.getByTestId("sidebar-assistant");
const newButton = () => screen.getByRole("button", { name: "新对话" });

beforeEach(() => {
	available = true;
	assistantName = "";
	holdPatch = null;
	archivedNow.length = 0;
	requests.length = 0;
	waiting = [];
	indexStore.getState().setAll(
		[
			th("A-old", { title: "旧的对话", lastMessageAt: 10 }),
			th("A-new", {
				title: "🧭 NAV: 新的对话",
				lastMessageAt: 30,
				unread: true,
			}),
			th("A-mid", { title: "", lastMessageAt: 20 }),
			th("A-gone", { title: "归档过的", archivedAt: 5 }),
			th("W-1", { title: "工作线程", kind: "work", lastMessageAt: 40 }),
		],
		1,
	);
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const url = new URL(req.url, "http://x");
			const body = req.method === "GET" ? undefined : await req.text();
			requests.push({
				method: req.method,
				url,
				body: body ? JSON.parse(body) : undefined,
			});
			if (url.pathname === "/api/v1/assistant/attention")
				return Response.json({ waiting, running: {}, upcoming: [] });
			if (url.pathname === "/api/v1/coordinator")
				return Response.json(
					available
						? { available: true }
						: { available: false, reason: "缺 omp" },
				);
			if (url.pathname === "/api/v1/settings/assistant-identity")
				return Response.json(assistantName ? { name: assistantName } : {});
			if (url.pathname === "/api/v1/assistant/main")
				return Response.json({
					thread: th("M-main", {
						title: "Main",
						titleSource: "user",
						main: true,
						unread: true,
						lastMessageAt: 60,
					}),
				});
			if (url.pathname === "/api/v1/assistant/conversations")
				return Response.json(
					{ thread: th("A-created", { title: "", lastMessageAt: 50 }) },
					{ status: 201 },
				);
			const patch = /^\/api\/v1\/threads\/([^/]+)$/.exec(url.pathname);
			if (patch?.[1] && req.method === "PATCH") {
				const id = patch[1];
				if (holdPatch) {
					const gate = holdPatch;
					holdPatch = null;
					await gate;
				}
				const cur = indexStore.getState().threads[id] ?? th(id);
				archivedNow.push({ ...cur, archivedAt: 99 });
				return Response.json(th(id, { archivedAt: 99 }));
			}
			if (url.pathname === "/api/v1/threads")
				return Response.json({
					threads: [
						...archivedNow,
						th("A-gone", { title: "归档过的", archivedAt: 5 }),
						th("W-arch", {
							title: "归档的工作线程",
							kind: "work",
							archivedAt: 6,
						}),
					],
				});
			return Response.json({});
		}),
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	indexStore.getState().setAll([], 0);
	window.innerWidth = 1024;
});

const convLinks = () =>
	within(pane())
		.getAllByRole("link")
		.filter(
			(a) =>
				a.getAttribute("href")?.startsWith("/assistant/") &&
				a.dataset.testid !== "assistant-main-row" &&
				a.dataset.testid !== "assistant-computer-row",
		);
const mainRow = () => screen.getByTestId("assistant-main-row");
const mainRequests = () =>
	requests.filter((r) => r.url.pathname === "/api/v1/assistant/main");

describe("AssistantPane", () => {
	it("离屏保留首批索引快照，再激活时主线、对话和派出的线程一起追上", () => {
		indexStore.setState({ threads: {}, loaded: false });
		const qc = new QueryClient();
		const tree = (active: boolean) => (
			<QueryClientProvider client={qc}>
				<MemoryRouter initialEntries={["/assistant/A"]}>
					<AssistantPane active={active} />
				</MemoryRouter>
			</QueryClientProvider>
		);
		const { rerender } = render(tree(false));
		const update = (version: string) =>
			indexStore.getState().setAll(
				[
					th("A", { title: `对话${version}` }),
					th("M", { main: true, unread: version === "新" }),
					th("W", {
						kind: "work",
						originBotId: "bot_primary",
						title: `派出${version}`,
					}),
				],
				1,
			);
		act(() => update("旧"));
		const row = screen.getByRole("link", { current: "page" });
		act(() => update("新"));
		expect(row.textContent).toBe("对话旧");
		expect(screen.getByText("派出旧")).toBeInTheDocument();
		expect(within(mainRow()).queryByRole("img", { name: "未读" })).toBeNull();
		rerender(tree(true));
		expect(row.textContent).toBe("对话新");
		expect(screen.getByText("派出新")).toBeInTheDocument();
		expect(within(mainRow()).getByRole("img", { name: "未读" })).toBeTruthy();
	});

	it("增量补丁让会话与派出的线程移入、移出当前 Bot", async () => {
		const other = { botId: "bot_else" };
		const work = { kind: "work", originBotId: "bot_primary" } as const;
		mount("/assistant/b/bot_primary");
		await waitFor(() => expect(mainRow()).toBeInTheDocument());
		const store = indexStore.getState();
		act(() => store.upsertThread(th("other", { ...other, title: "外部对话" })));
		expect(screen.queryByText("外部对话")).toBeNull();
		act(() => store.patch([th("W-1", work), th("A-old", other)], [], 2));
		expect(screen.getByText("W-1")).toBeVisible();
		expect(screen.queryByText("旧的对话")).toBeNull();
		act(() => store.patch([th("other", { title: "移入的对话" })], ["W-1"], 3));
		expect(screen.getByText("移入的对话")).toBeVisible();
		expect(screen.queryByText("W-1")).toBeNull();
	});

	it("顶部的收件箱一行：和线程分区同一个，有等你的才写件数", async () => {
		const w = (threadId: string) => ({
			kind: "worker",
			botId: "bot_primary",
			threadId,
			state: "awaiting_input",
			title: threadId,
			summary: "",
			createdAt: 1,
		});
		waiting = [w("W-1"), { ...w("W-2"), kind: "confirm" }];
		// 派出的线程按线程算一次，不再按 Bot 的等待项重复算
		indexStore.getState().upsertThread({
			...(Object.values(indexStore.getState().threads)[0] as Thread),
			id: "W-1",
			kind: undefined,
			state: "awaiting_input",
			archivedAt: undefined,
			snoozedUntil: undefined,
		});
		const { unmount } = mount();
		const entry = await screen.findByTestId("inbox-entry");
		expect(entry).toHaveAttribute("href", "/inbox");
		await waitFor(() =>
			expect(screen.getByTestId("inbox-waiting")).toHaveTextContent("2 件等你"),
		);
		// 在滚动区之外（同线程分区的收件箱入口）
		expect(pane().contains(entry)).toBe(false);
		unmount();
		waiting = [];
		indexStore.getState().setAll([], 1);
		mount();
		await waitFor(() => expect(newButton()).toBeEnabled());
		expect(screen.getByTestId("inbox-entry")).toBeVisible();
		expect(screen.queryByTestId("inbox-waiting")).toBeNull();
	});

	it("只列未归档的助手对话、最近活动在前；链接文字只等于标题；未读的带未读点", () => {
		mount();
		const links = convLinks();
		expect(links.map((a) => a.getAttribute("href"))).toEqual([
			"/assistant/A-new",
			"/assistant/A-mid",
			"/assistant/A-old",
		]);
		expect(links.map((a) => a.textContent)).toEqual([
			"新的对话",
			"新对话",
			"旧的对话",
		]);
		expect(within(links[0] as HTMLElement).getByRole("img", { name: "未读" }));
		expect(within(links[2] as HTMLElement).queryByRole("img")).toBeNull();
		// 当前对话是选中行
		expect(links[2]).toHaveAttribute("aria-current", "page");
	});

	it("没有分区标题行：第一行是主线，其下是「助手的电脑」，再下是「新对话」", async () => {
		mount();
		await waitFor(() => expect(pane().firstElementChild).toBe(mainRow()));
		const computerRow = screen.getByTestId("assistant-computer-row");
		expect(mainRow().nextElementSibling).toBe(computerRow);
		expect(computerRow).toHaveAttribute(
			"href",
			"/assistant/b/bot_primary?computer=1",
		);
		expect(computerRow).toHaveTextContent("助手的电脑");
		expect(computerRow.nextElementSibling).toBe(newButton());
	});

	it("主线：索引里没有时调一次 GET assistant/main；置顶行带助手的名字与未读点，不在对话列表里", async () => {
		assistantName = "小管家";
		mount();
		await waitFor(() => expect(mainRow()).toHaveTextContent("小管家"));
		expect(mainRequests()).toHaveLength(1);
		expect(mainRow()).toHaveAttribute("href", "/assistant/b/bot_primary");
		expect(within(mainRow()).getByRole("img", { name: "未读" })).toBeTruthy();
		expect(convLinks().map((a) => a.getAttribute("href"))).not.toContain(
			"/assistant/M-main",
		);
	});

	it("主线：没设名字时用「全局助手」；已在索引里时不请求", async () => {
		indexStore
			.getState()
			.upsertThread(
				th("M-main", { title: "Main", main: true, lastMessageAt: 60 }),
			);
		mount();
		expect(mainRow()).toHaveTextContent("全局助手");
		await waitFor(() => expect(newButton()).toBeEnabled());
		expect(mainRequests()).toHaveLength(0);
	});

	it("主线：协调宿主不可用时不建", async () => {
		available = false;
		mount();
		await waitFor(() => expect(newButton()).toBeDisabled());
		expect(mainRequests()).toHaveLength(0);
		expect(screen.queryByTestId("assistant-main-row")).toBeNull();
	});

	it("新建：创建后跳到新对话、列表多一行", async () => {
		mount();
		await waitFor(() => expect(newButton()).toBeEnabled());
		fireEvent.click(newButton());
		await waitFor(() => expect(where()).toBe("/assistant/A-created"));
		expect(convLinks()[0]).toHaveAttribute("href", "/assistant/A-created");
		expect(
			requests.some(
				(r) =>
					r.method === "POST" &&
					r.url.pathname === "/api/v1/assistant/conversations",
			),
		).toBe(true);
	});

	it("协调宿主不可用：「新对话」禁用并出现警告", async () => {
		available = false;
		mount();
		await waitFor(() => expect(newButton()).toBeDisabled());
		expect(screen.getByText("全局助手暂不可用")).toBeVisible();
		expect(screen.getByText("缺 omp")).toBeVisible();
	});

	it("归档当前对话后回到它所属 Bot 的落地页；归档别的对话不跳转", async () => {
		mount("/assistant/A-old");
		fireEvent.click(screen.getByRole("button", { name: "归档「新的对话」" }));
		await waitFor(() =>
			expect(convLinks().map((a) => a.getAttribute("href"))).not.toContain(
				"/assistant/A-new",
			),
		);
		expect(where()).toBe("/assistant/A-old");
		fireEvent.click(screen.getByRole("button", { name: "归档「旧的对话」" }));
		await waitFor(() => expect(where()).toBe("/assistant/b/bot_primary"));
		expect(
			requests
				.filter((r) => r.method === "PATCH")
				.map((r) => [r.url.pathname, r.body]),
		).toEqual([
			["/api/v1/threads/A-new", { archived: true }],
			["/api/v1/threads/A-old", { archived: true }],
		]);
	});

	it("归档请求未完成时已切到别的对话：完成后留在新选的对话上，不回 landing", async () => {
		let release = () => {};
		holdPatch = new Promise<void>((r) => {
			release = r;
		});
		mount("/assistant/A-old");
		fireEvent.click(screen.getByRole("button", { name: "归档「旧的对话」" }));
		// 链接的可及名带未读点（「新的对话 未读」）
		fireEvent.click(within(pane()).getByRole("link", { name: /^新的对话/ }));
		expect(where()).toBe("/assistant/A-new");
		await act(async () => release());
		await waitFor(() =>
			expect(convLinks().map((a) => a.getAttribute("href"))).not.toContain(
				"/assistant/A-old",
			),
		);
		await act(async () => {});
		expect(where()).toBe("/assistant/A-new");
	});

	it("「已归档」展开着时归档一个对话：它立即出现在组里（不折叠、不重新挂载）", async () => {
		mount("/assistant/A-old");
		fireEvent.click(within(pane()).getByRole("button", { name: /已归档/ }));
		await within(pane()).findByRole("link", { name: "归档过的" });
		fireEvent.click(screen.getByRole("button", { name: "归档「新的对话」" }));
		// 只剩一个指向 A-new 的链接，且它在已归档组里（行上没有归档按钮）
		await waitFor(() => {
			const rows = within(pane())
				.getAllByRole("link")
				.filter((a) => a.getAttribute("href") === "/assistant/A-new");
			expect(rows).toHaveLength(1);
			expect(
				within(rows[0]?.parentElement as HTMLElement).queryByRole("button"),
			).toBeNull();
		});
	});

	it("空列表提示", () => {
		indexStore.getState().setAll([], 1);
		mount("/assistant");
		expect(within(pane()).getByText("还没有对话")).toBeVisible();
	});

	it("「已归档」展开才拉取，只按 kind=assistant 取、只列助手对话，行上没有归档按钮", async () => {
		mount();
		const fold = within(pane()).getByRole("button", { name: /已归档/ });
		expect(requests.some((r) => r.url.pathname === "/api/v1/threads")).toBe(
			false,
		);
		fireEvent.click(fold);
		const gone = await within(pane()).findByRole("link", { name: "归档过的" });
		expect(gone).toHaveAttribute("href", "/assistant/A-gone");
		const list = requests.find((r) => r.url.pathname === "/api/v1/threads");
		expect(list?.url.searchParams.get("archived")).toBe("true");
		expect(list?.url.searchParams.get("kind")).toBe("assistant");
		expect(within(pane()).queryByText("归档的工作线程")).toBeNull();
		expect(
			within(pane()).queryByRole("button", { name: "归档「归档过的」" }),
		).toBeNull();
	});

	it("右键菜单：主线只有打开 / 已读 / 复制链接；对话行另有改名、归档、删除，归档走侧栏同一路径", async () => {
		const off = installContextMenu();
		try {
			indexStore
				.getState()
				.upsertThread(
					th("M-main", { title: "Main", main: true, lastMessageAt: 60 }),
				);
			mount("/assistant/A-old");
			render(<ContextMenuHost />);
			const menuItems = () =>
				within(screen.getByTestId("context-menu"))
					.getAllByRole("menuitem")
					.map((b) => b.textContent);
			fireEvent.contextMenu(mainRow(), { clientX: 10, clientY: 10 });
			expect(menuItems()).toEqual([
				"打开",
				"在新标签页打开",
				"标为未读",
				"复制链接",
			]);
			act(() => closeContextMenu());
			const old = convLinks().find(
				(a) => a.getAttribute("href") === "/assistant/A-old",
			) as HTMLElement;
			fireEvent.contextMenu(old, { clientX: 10, clientY: 10 });
			for (const name of ["打开", "标为未读", "归档", "改名", "删除对话"])
				expect(menuItems()).toContain(name);
			fireEvent.click(screen.getByRole("menuitem", { name: "归档" }));
			// 归档当前对话：与行尾按钮一样回 landing
			await waitFor(() => expect(where()).toBe("/assistant/b/bot_primary"));
			expect(
				requests
					.filter((r) => r.method === "PATCH")
					.map((r) => [r.url.pathname, r.body]),
			).toEqual([["/api/v1/threads/A-old", { archived: true }]]);
		} finally {
			off();
			act(() => closeContextMenu());
		}
	});
});

describe("AssistantPane：多 Bot（M44）", () => {
	const bot = (
		id: string,
		name: string,
		isPrimary = false,
		computerBinding = "shared",
	) => ({
		id,
		shortId: isPrimary ? "primary" : "abcdefgh",
		isPrimary,
		createdBy: "owner",
		computerBinding,
		createdAt: 1,
		name,
	});
	/** `binding`：研究员的电脑绑定 */
	const stubBots = (binding = "shared") => {
		const inner = globalThis.fetch;
		vi.stubGlobal(
			"fetch",
			async (input: RequestInfo | URL, init?: RequestInit) => {
				const req = input instanceof Request ? input : new Request(input, init);
				const path = new URL(req.url, "http://x").pathname;
				if (path === "/api/v1/bots")
					return Response.json({
						// 主 Bot 的名字以助手身份为准（这里没设 → 「全局助手」），列表里的不用
						bots: [
							bot("bot_primary", "管家", true),
							bot("bot_r", "研究员", false, binding),
							// 两个专职 Bot 都没设头像：头像条上靠名字首字区分
							bot("bot_w", "写手"),
						],
					});
				if (path === "/api/v1/bots/bot_r/main")
					return Response.json({
						thread: th("R-main", {
							title: "Main",
							main: true,
							botId: "bot_r",
							unread: true,
						}),
					});
				return inner(req);
			},
		);
	};
	const strip = () => screen.queryByTestId("bot-strip");
	const stripBots = () =>
		Array.from(
			(strip() as HTMLElement).querySelectorAll<HTMLElement>("a[data-bot]"),
		);

	it("只有主 Bot 时不显示头像条", async () => {
		mount();
		await waitFor(() => expect(newButton()).toBeEnabled());
		expect(strip()).toBeNull();
	});

	it("头像条主 Bot 在前、当前 Bot 选中、末尾是管理入口；主线有未读的 Bot 带未读点；切换后列表与主线换成该 Bot 的", async () => {
		stubBots();
		indexStore.getState().upsertThread(
			th("R-chat", {
				title: "研究员的对话",
				botId: "bot_r",
				lastMessageAt: 70,
			}),
		);
		mount("/assistant/A-old");
		await waitFor(() => expect(strip()).not.toBeNull());
		const chips = stripBots();
		// 头像条只画头像：名字在读屏名字（sr-only）与悬停卡片里
		expect(chips.map((a) => a.querySelector(".sr-only")?.textContent)).toEqual([
			"全局助手",
			"研究员",
			"写手",
		]);
		expect(
			within(strip() as HTMLElement)
				.getByRole("link", { name: "研究员" })
				.getAttribute("data-bot"),
		).toBe("bot_r");
		// 没设头像：主 Bot 是 sparkle，专职 Bot 是各自的名字首字
		const avatarText = chips.map(
			(a) => a.querySelector("[data-avatar=default]")?.textContent,
		);
		expect(avatarText).toEqual(["", "研", "写"]);
		expect(chips[0]?.querySelector("[data-avatar=default] svg")).not.toBeNull();
		expect(chips[0]).toHaveAttribute("aria-current", "true");
		expect(screen.getByTestId("bot-strip-manage")).toHaveAttribute(
			"href",
			"/settings/bots",
		);
		expect(convLinks().map((a) => a.getAttribute("href"))).not.toContain(
			"/assistant/R-chat",
		);
		fireEvent.click(chips[1] as HTMLElement);
		await waitFor(() => expect(where()).toBe("/assistant/b/bot_r"));
		await waitFor(() =>
			expect(mainRow()).toHaveAttribute("href", "/assistant/b/bot_r"),
		);
		expect(mainRow()).toHaveTextContent("研究员");
		expect(
			convLinks()
				.map((a) => a.getAttribute("href"))
				.filter((h) => !h?.startsWith("/assistant/b/")),
		).toEqual(["/assistant/R-chat"]);
		// 研究员的主线有未读：头像条上它带未读点，且已是当前项
		const r = stripBots()[1];
		expect(r).toHaveAttribute("aria-current", "true");
		expect(
			within(r as HTMLElement).getByRole("img", { name: "未读" }),
		).toBeTruthy();
		// 专职 Bot 绑定不是 none：电脑入口指向它自己的电脑
		expect(screen.getByTestId("assistant-computer-row")).toHaveAttribute(
			"href",
			"/assistant/b/bot_r?computer=1",
		);
	});

	it("专职 Bot 绑定 none 时不显示电脑入口；开着它的电脑时当前 Bot 仍是它", async () => {
		stubBots("none");
		mount("/assistant/b/bot_r?computer=1");
		await waitFor(() =>
			expect(mainRow()).toHaveAttribute("href", "/assistant/b/bot_r"),
		);
		// 列表（含绑定）已到
		await waitFor(() => expect(strip()).not.toBeNull());
		expect(screen.queryByTestId("assistant-computer-row")).toBeNull();
	});

	it("新建对话带当前 Bot 的 botId", async () => {
		stubBots();
		mount("/assistant/b/bot_r");
		await waitFor(() => expect(newButton()).toBeEnabled());
		fireEvent.click(newButton());
		await waitFor(() => expect(where()).toBe("/assistant/A-created"));
		const post = requests.find(
			(r) =>
				r.method === "POST" &&
				r.url.pathname === "/api/v1/assistant/conversations",
		);
		expect(post?.body).toEqual({ botId: "bot_r" });
	});
});

describe("AssistantPane：它派出的（M48）", () => {
	const worker = (id: string, p: Partial<Thread> = {}) =>
		th(id, { kind: "work", originBotId: "bot_primary", ...p });
	const group = () => screen.queryByTestId("bot-workers");
	const workerLinks = () =>
		within(group() as HTMLElement)
			.queryAllByRole("link")
			.map((a) => a.getAttribute("href"));
	const seed = () => {
		for (const t of [
			worker("W-idle1", { title: "空闲一", lastMessageAt: 50 }),
			worker("W-idle2", { title: "空闲二", lastMessageAt: 40 }),
			worker("W-idle3", { title: "空闲三", lastMessageAt: 30 }),
			worker("W-idle4", { title: "空闲四", lastMessageAt: 20 }),
			worker("W-idle5", { title: "空闲五", lastMessageAt: 10 }),
			worker("W-run", {
				title: "🧪 TEST: 在跑",
				state: "working",
				activity: "跑测试",
			}),
			worker("W-ask", { title: "等你", state: "awaiting_input" }),
			worker("W-arch", { title: "已归档", archivedAt: 5 }),
			worker("W-r", { title: "研究员的", originBotId: "bot_r", botOnly: true }),
		])
			indexStore.getState().upsertThread(t);
	};

	afterEach(() => {
		uiStore.setState({ sidebarOpen: false, sidebarCollapsed: false });
	});

	it("没有 worker 时不渲染分组", async () => {
		mount();
		await waitFor(() => expect(newButton()).toBeEnabled());
		expect(group()).toBeNull();
	});

	it("活的在前按状态排、其余按最近活动最多 3 条；「再显示 N 个」展开；链接文字只等于标题", () => {
		seed();
		mount();
		expect(group()).toHaveAttribute("id", "bot-workers");
		expect(workerLinks()).toEqual([
			"/t/W-ask",
			"/t/W-run",
			"/t/W-idle1",
			"/t/W-idle2",
			"/t/W-idle3",
		]);
		const run = within(group() as HTMLElement).getByRole("link", {
			name: /在跑/,
		});
		expect(run.textContent).toBe("在跑");
		const more = screen.getByTestId("bot-workers-more");
		expect(more).toHaveTextContent("再显示 2 个");
		fireEvent.click(more);
		expect(workerLinks()).toHaveLength(7);
		expect(screen.queryByTestId("bot-workers-more")).toBeNull();
		// 会话列表不受影响
		expect(convLinks().map((a) => a.getAttribute("href"))).not.toContain(
			"/t/W-run",
		);
	});

	it("worker 状态变化时重新排序", () => {
		seed();
		mount();
		act(() =>
			indexStore.getState().upsertThread(
				worker("W-idle3", {
					title: "空闲三",
					state: "error",
					lastMessageAt: 30,
				}),
			),
		);
		expect(workerLinks().slice(0, 3)).toEqual([
			"/t/W-ask",
			"/t/W-idle3",
			"/t/W-run",
		]);
	});

	it("revealBotWorkers：派出的线程树滚进侧栏可视区；compact 打开下沉侧栏", () => {
		seed();
		window.innerWidth = 390;
		const scrollTo = vi.fn();
		const rect = vi
			.spyOn(HTMLElement.prototype, "getBoundingClientRect")
			.mockImplementation(function (this: HTMLElement) {
				const [top, bottom] =
					this.dataset.testid === "bot-workers" ? [500, 700] : [0, 300];
				return { top, bottom } as DOMRect;
			});
		mount("/assistant/b/bot_primary");
		const p = pane();
		p.scrollTo = scrollTo;
		Object.defineProperty(p, "scrollTop", { value: 20, configurable: true });
		act(() => revealBotWorkers("bot_primary"));
		expect(uiStore.getState().sidebarOpen).toBe(true);
		expect(workerLinks()).toHaveLength(5);
		expect(screen.getByRole("region", { name: "它派出的" })).toBe(group());
		expect(scrollTo).toHaveBeenCalledWith(
			expect.objectContaining({ top: 516 }),
		);
		expect(where()).toBe("/assistant/b/bot_primary");
		rect.mockRestore();
	});

	it("revealBotWorkers 请求的不是当前 Bot：导航到该 Bot 的主线页", async () => {
		seed();
		mount("/assistant/A-old");
		act(() => revealBotWorkers("bot_r"));
		await waitFor(() => expect(where()).toBe("/assistant/b/bot_r"));
		// Bot 线程不进线程侧栏：点开留在助手分区（派出它的 Bot 下），不跳到线程分区
		await waitFor(() =>
			expect(workerLinks()).toEqual(["/assistant/b/bot_r/t/W-r"]),
		);
	});
});
