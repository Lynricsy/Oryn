/**
 * 房间页（M46）：走 mock 后端。时间线（作者切换才出头行、主人气泡、系统行、只读卡与私聊链接、在想的成员）、
 * 打开即 `room.watch` 与已读、`@` 补全（键盘选中）、回复某帖带 `replyToSeq`、归档的房间禁用输入、成员不足的提示、
 * 归档走确认；白板在右侧栏里；侧栏「房间」组（头像叠、未读点、忙碌标记、新建房间）。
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
import { Link, MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../api/client";
import { AssistantPane } from "../components/layout/AssistantPane";
import { ShellDialogs } from "../components/layout/ShellDialogs";
import { setSendKey } from "../lib/composer";
import { confirmStore, settleConfirm } from "../lib/confirm";
import { M44_IDS, M46_IDS } from "../mock/fixtures";
import { MockServer } from "../mock/server";
import { clearKeptDrafts } from "../state/kept-drafts";
import { indexStore } from "../state/stores";
import { toastsStore } from "../state/toasts";
import { uiStore } from "../state/ui";
import { RoomPage } from "./RoomPage";

const watch = vi.hoisted(() => ({
	rooms: [] as string[],
	unwatched: [] as string[],
}));

vi.mock("../realtime/socket", () => ({
	realtime: {
		watchRoom: (id: string) => {
			watch.rooms.push(id);
			return () => watch.unwatched.push(id);
		},
		onRoomsChanged: () => () => undefined,
		onRoomMessage: () => () => undefined,
	},
}));

let server: MockServer;
let requests: { method: string; path: string; body?: unknown }[] = [];

function Where() {
	return <span data-testid="where">{useLocation().pathname}</span>;
}

beforeEach(() => {
	server = new MockServer();
	requests = [];
	watch.rooms = [];
	watch.unwatched = [];
	vi.stubGlobal(
		"ResizeObserver",
		class {
			observe() {}
			unobserve() {}
			disconnect() {}
		},
	);
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const path = new URL(req.url, "http://x").pathname;
			const text = req.method === "GET" ? "" : await req.clone().text();
			requests.push({
				method: req.method,
				path,
				body: text ? JSON.parse(text) : undefined,
			});
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	setSendKey("enter");
	act(() => {
		clearKeptDrafts();
		uiStore.getState().setBotSide(false);
	});
	vi.unstubAllGlobals();
});

function mount(path: string) {
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Link to={path} replace state={{ orynIntent: true }}>
					打开通知
				</Link>
				<Routes>
					<Route
						path="/assistant/rooms/:roomId"
						element={
							<>
								<AssistantPane />
								<ShellDialogs />
								<RoomPage />
							</>
						}
					/>
					<Route path="*" element={<Where />} />
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const timeline = () => screen.getByTestId("room-timeline");
const composer = () =>
	screen.getByLabelText("在房间里发言", { selector: "textarea" });
const posts = () =>
	requests.filter((r) => r.method === "POST" && r.path.endsWith("/messages"));

describe("RoomPage", () => {
	it("同房间通知回到底部；在途旧页完成不再恢复旧位置，也不丢草稿", async () => {
		// 让第二页在点通知以后才到（tsconfig 的 lib 是 ES2023）。
		let resume!: () => void;
		const gate = new Promise<void>((resolve) => {
			resume = resolve;
		});
		const fetchPage = server.handleFetch.bind(server);
		vi.spyOn(server, "handleFetch").mockImplementation(async (req) => {
			const url = new URL(req.url);
			if (!url.pathname.endsWith("/messages")) return fetchPage(req);
			if (url.searchParams.has("cursor")) await gate;
			url.searchParams.set("limit", "4");
			return fetchPage(new Request(url, req));
		});
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		const el = await screen.findByTestId("room-timeline");
		Object.defineProperties(el, {
			clientHeight: { value: 400 },
			scrollHeight: { value: 1600 },
		});
		fireEvent.change(composer(), { target: { value: "还没发" } });
		fireEvent.wheel(el, { deltaY: -100 });
		el.scrollTop = 70;
		fireEvent.scroll(el);
		fireEvent.click(screen.getByText("打开通知"));
		resume();
		await waitFor(() =>
			expect(el.querySelectorAll("[data-seq]")).toHaveLength(8),
		);
		expect(el.scrollTop).toBeGreaterThanOrEqual(1200);
		expect(composer()).toHaveValue("还没发");
	});

	it("手机页头：第二行是人数与话题；标题菜单里点白板直接到侧栏的白板页，点通知回到对话", async () => {
		const width = window.innerWidth;
		window.innerWidth = 390;
		try {
			mount(`/assistant/rooms/${M46_IDS.launch}`);
			await waitFor(() =>
				expect(screen.getByTestId("room-title")).toHaveTextContent(
					/v2\.3 发布前对齐.*3.*发布说明/,
				),
			);
			fireEvent.click(screen.getByTestId("room-title"));
			const menu = screen.getByTestId("title-menu");
			expect(within(menu).getByText("归档房间")).toBeInTheDocument();
			fireEvent.click(within(menu).getByText("白板 v3"));
			expect(screen.getByRole("tab", { name: "白板" })).toHaveAttribute(
				"aria-selected",
				"true",
			);
			expect(screen.getByTestId("room-side")).toBeVisible();
			fireEvent.click(screen.getByText("打开通知"));
			expect(screen.getByTestId("room-side")).not.toBeVisible();
		} finally {
			window.innerWidth = width;
		}
	});

	it("时间线：作者切换才出头行、主人气泡、系统行、只读卡、在想的成员；打开即观看并推进已读", async () => {
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		expect(await screen.findByTestId("room-title")).toHaveTextContent(
			"v2.3 发布前对齐",
		);
		await waitFor(() =>
			expect(timeline().querySelectorAll("[data-seq]")).toHaveLength(8),
		);
		// 研究员连续两帖只有一个头行；全局助手的卡与之后的回复被主人隔开，各自一个头行；在想的两个成员各一个
		const authors = within(timeline())
			.getAllByTestId("room-author")
			.map((n) => n.textContent);
		expect(authors).toEqual([
			"研究员",
			"写手",
			"全局助手",
			"全局助手",
			"研究员",
			"写手",
		]);
		expect(
			timeline().querySelector('[data-seq="1"]')?.getAttribute("data-kind"),
		).toBe("system");
		expect(
			timeline().querySelector('[data-seq="2"]')?.getAttribute("data-kind"),
		).toBe("owner");
		const card = screen.getByTestId("room-card");
		expect(card).toHaveAttribute("data-state", "pending");
		expect(within(card).getByTestId("room-card-state")).toHaveTextContent(
			"待你批准",
		);
		expect(within(card).getByRole("link")).toHaveAttribute(
			"href",
			`/assistant/b/${M44_IDS.primary}`,
		);
		// 卡片自己就是一块，不套气泡
		expect(card.closest("[data-testid=room-bubble]")).toBeNull();
		// 引文和它的回复在同一个气泡里
		const reply = timeline().querySelector('[data-seq="8"]') as HTMLElement;
		expect(
			within(within(reply).getByTestId("room-bubble")).getByRole("button", {
				name: /先别发/,
			}),
		).toBeInTheDocument();
		// 房间里没有作答路径
		expect(within(card).queryByRole("button")).toBeNull();
		expect(screen.getAllByTestId("room-working")).toHaveLength(2);
		// `@名字` 在 Bot 的正文里是芯片
		expect(
			within(timeline())
				.getAllByTestId("room-mention")
				.map((n) => n.textContent),
		).toContain("@全局助手");
		expect(watch.rooms).toEqual([M46_IDS.launch]);
		await waitFor(() =>
			expect(
				requests.find((r) => r.path.endsWith(`${M46_IDS.launch}/read`))?.body,
			).toEqual({ seq: 8 }),
		);
	});

	it("刚说完话又在想的 Bot：点接在它自己的话后面，不被别的在想的隔开", async () => {
		const fetchPage = server.handleFetch.bind(server);
		vi.spyOn(server, "handleFetch").mockImplementation(async (req) =>
			req.method === "GET" && new URL(req.url).pathname.endsWith("/messages")
				? Response.json({
						items: [
							{
								seq: 1,
								authorKind: "bot",
								botId: M46_IDS.writer,
								kind: "text",
								text: "第二节改好了",
								depth: 1,
								createdAt: 1,
							},
						],
					})
				: fetchPage(req),
		);
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		const dots = await screen.findAllByTestId("room-working");
		expect(dots.map((el) => el.dataset["bot"])).toEqual([
			M46_IDS.writer,
			M44_IDS.researcher,
		]);
	});

	it("Bot 写的线程、事项和文件库文件能打开：引用按它主线对话的可见性解析", async () => {
		const fetchPage = server.handleFetch.bind(server);
		const file = "~/library/shared/afl_01JZZZZZZZZZZZZZZZZZZZZZZZ/周报 1.pdf";
		vi.spyOn(server, "handleFetch").mockImplementation(async (req) => {
			const { pathname } = new URL(req.url);
			if (pathname.endsWith("/refs/resolve"))
				return Response.json({
					refs: [
						{
							ref: "oryn://thread/T-9",
							kind: "thread",
							status: "ok",
							id: "T-9",
							title: "修登录",
							href: "/t/T-9",
						},
					],
				});
			if (req.method !== "GET" || !pathname.endsWith("/messages"))
				return fetchPage(req);
			return Response.json({
				items: [
					{
						seq: 1,
						authorKind: "bot",
						botId: M44_IDS.researcher,
						kind: "text",
						text: `见 [登录线程](oryn://thread/T-9)，材料是 [周报](<${file}>)。`,
						depth: 1,
						createdAt: 1,
					},
				],
			});
		});
		const main = {
			id: "T-main",
			kind: "assistant",
			main: true,
			botId: M44_IDS.researcher,
			title: "",
			state: "idle",
			updatedAt: 1,
		} as unknown as Thread;
		act(() => indexStore.getState().setAll([main], 1));
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		const thread = await within(
			await screen.findByTestId("room-timeline"),
		).findByRole("link", { name: /登录线程/ });
		expect(thread.getAttribute("href")).toBe("/t/T-9");
		expect(requests.map((r) => r.path)).toContain(
			"/api/v1/threads/T-main/refs/resolve",
		);
		expect(
			within(timeline())
				.getByRole("link", { name: /周报/ })
				.getAttribute("href"),
		).toBe("/api/v1/assistant/files/afl_01JZZZZZZZZZZZZZZZZZZZZZZZ/content");
	});

	it("@ 补全：所有人 + 活跃成员，↓ / Enter 选中后换成 @名字；回复某帖时带 replyToSeq", async () => {
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		await screen.findByTestId("room-card");
		const input = composer();
		fireEvent.change(input, { target: { value: "@", selectionStart: 1 } });
		const menu = await screen.findByRole("listbox", { name: "点名成员" });
		expect(
			within(menu)
				.getAllByRole("option")
				.map((o) => o.getAttribute("data-mention")),
		).toEqual(["所有人", "全局助手", "研究员", "写手"]);
		fireEvent.keyDown(input, { key: "ArrowDown" });
		fireEvent.keyDown(input, { key: "ArrowDown" });
		fireEvent.keyDown(input, { key: "Enter" });
		expect(input).toHaveValue("@研究员 ");
		expect(screen.queryByRole("listbox", { name: "点名成员" })).toBeNull();
		// 回复写手那一帖
		const row = timeline().querySelector<HTMLElement>('[data-seq="5"]');
		if (!row) throw new Error("没有第 5 行");
		fireEvent.click(within(row).getByRole("button", { name: "回复写手" }));
		expect(screen.getByTestId("room-reply-bar")).toHaveTextContent("回复写手");
		fireEvent.change(input, {
			target: { value: "@研究员 帮写手看一下", selectionStart: 11 },
		});
		fireEvent.keyDown(input, { key: "Enter" });
		await waitFor(() => expect(posts()).toHaveLength(1));
		expect(posts()[0]?.body).toEqual({
			text: "@研究员 帮写手看一下",
			replyToSeq: 5,
		});
		await waitFor(() => expect(input).toHaveValue(""));
		expect(screen.queryByTestId("room-reply-bar")).toBeNull();
		await waitFor(() =>
			expect(timeline().querySelectorAll("[data-seq]")).toHaveLength(9),
		);
	});

	it("输入法组字中的 Enter 不选中也不发送", async () => {
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		await screen.findByTestId("room-card");
		const input = composer();
		fireEvent.change(input, { target: { value: "@写", selectionStart: 2 } });
		await screen.findByRole("listbox", { name: "点名成员" });
		fireEvent.keyDown(input, { key: "Enter", isComposing: true });
		expect(input).toHaveValue("@写");
		expect(posts()).toHaveLength(0);
	});

	it("发送键设成 Ctrl/⌘+回车：回车只换行，Ctrl+回车才发；选词的回车不发", async () => {
		act(() => setSendKey("mod"));
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		await screen.findByTestId("room-card");
		const input = composer();
		fireEvent.change(input, { target: { value: "先写一半" } });
		// 没被拦下 = 交给浏览器换行
		expect(fireEvent.keyDown(input, { key: "Enter" })).toBe(true);
		fireEvent.keyDown(input, {
			key: "Enter",
			ctrlKey: true,
			isComposing: true,
		});
		expect(posts()).toHaveLength(0);
		expect(screen.getByRole("button", { name: "发送" })).toHaveAttribute(
			"title",
			"发送 · Ctrl+Enter",
		);
		fireEvent.keyDown(input, { key: "Enter", ctrlKey: true });
		await waitFor(() => expect(posts()).toHaveLength(1));
	});

	it("放大编辑：同一份草稿，发出后收起", async () => {
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		await screen.findByTestId("room-card");
		fireEvent.change(composer(), { target: { value: "很长的一段" } });
		fireEvent.click(screen.getByRole("button", { name: "放大编辑" }));
		const dialog = screen.getByTestId("composer-expanded");
		expect(composer()).toHaveValue("很长的一段");
		fireEvent.click(within(dialog).getByRole("button", { name: "发送" }));
		await waitFor(() => expect(posts()).toHaveLength(1));
		expect(screen.queryByTestId("composer-expanded")).toBeNull();
	});

	it("粘贴密钥先问怎么保护：答完之前不插入也不发送；保护后正文只有引用", async () => {
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		await screen.findByTestId("room-card");
		const input = composer();
		fireEvent.change(input, { target: { value: "用这个部署：" } });
		const key = `ghp_${"a1B2c3D4e5".repeat(3)}f6G7h8`;
		const paste = () =>
			fireEvent.paste(input, {
				clipboardData: { files: [], getData: () => key },
			});
		paste();
		await screen.findByTestId("secret-prompt");
		// 房间里有几个 Bot，「仅本线程」的密钥只有一个能用：不给这一项
		expect(screen.queryByTestId("secret-scope-thread")).toBeNull();
		fireEvent.keyDown(input, { key: "Enter" });
		expect(posts()).toHaveLength(0);
		// 取消：什么都不插入
		fireEvent.click(screen.getByRole("button", { name: "取消" }));
		await waitFor(() =>
			expect(screen.queryByTestId("secret-prompt")).toBeNull(),
		);
		expect(input).toHaveValue("用这个部署：");
		paste();
		await screen.findByTestId("secret-prompt");
		fireEvent.change(screen.getByTestId("secret-dialog-name"), {
			target: { value: "deploy-token" },
		});
		fireEvent.click(screen.getByTestId("secret-dialog-confirm"));
		await waitFor(() =>
			expect(input).toHaveValue("用这个部署： @s:deploy-token "),
		);
		fireEvent.keyDown(input, { key: "Enter" });
		await waitFor(() => expect(posts()).toHaveLength(1));
		expect(JSON.stringify(posts())).not.toContain(key);
	});

	it("成员不足 2 个：提示不会叫醒任何 Bot，仍能发言", async () => {
		mount(`/assistant/rooms/${M46_IDS.left}`);
		expect(await screen.findByTestId("room-dock-notice")).toHaveTextContent(
			"成员不足，消息不会叫醒任何 Bot",
		);
		expect(composer()).not.toBeDisabled();
	});

	it("归档的房间：输入禁用并提示；没有回复钮", async () => {
		mount(`/assistant/rooms/${M46_IDS.archived}`);
		expect(await screen.findByTestId("room-dock-notice")).toHaveTextContent(
			"房间已归档",
		);
		expect(composer()).toBeDisabled();
		await waitFor(() =>
			expect(timeline().querySelectorAll("[data-seq]")).toHaveLength(2),
		);
		expect(
			within(timeline()).queryByRole("button", { name: /^回复/ }),
		).toBeNull();
	});

	it("设置菜单归档：直接归档、不弹确认，提示里能撤销", async () => {
		toastsStore.setState({ toasts: [] });
		mount(`/assistant/rooms/${M46_IDS.empty}`);
		await screen.findByTestId("room-title");
		fireEvent.click(screen.getByRole("button", { name: "房间设置" }));
		fireEvent.click(await screen.findByRole("menuitem", { name: "归档房间" }));
		expect(await screen.findByTestId("room-dock-notice")).toHaveTextContent(
			"房间已归档",
		);
		expect(confirmStore.getState().pending).toBeNull();
		await waitFor(() => expect(toastsStore.getState().toasts).toHaveLength(1));
		const [toast] = toastsStore.getState().toasts;
		expect(toast?.text).toContain("研究员、写手");
		act(() => toast?.action?.run());
		await waitFor(() =>
			expect(
				requests.some((r) => r.path.endsWith(`${M46_IDS.empty}/unarchive`)),
			).toBe(true),
		);
		await waitFor(() =>
			expect(screen.queryByText("房间已归档", { exact: false })).toBeNull(),
		);
	});
});

describe("白板", () => {
	const boardWrites = () =>
		requests.filter(
			(r) =>
				(r.method === "PUT" && r.path.endsWith("/board")) ||
				r.path.endsWith("/board/restore"),
		);
	/** 从页头打开侧栏的白板页 */
	async function openBoard(name: string) {
		fireEvent.click(await screen.findByRole("button", { name }));
		expect(screen.getByRole("tab", { name: "白板" })).toHaveAttribute(
			"aria-selected",
			"true",
		);
		return screen.getByTestId("room-rail");
	}

	it("查看：页头带 v3；Markdown 正文与最近一次的作者（Bot 名）", async () => {
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		const rail = await openBoard("白板（v3）");
		expect(
			await within(rail).findByRole("heading", { name: "待办" }),
		).toBeTruthy();
		await waitFor(() =>
			expect(within(rail).getByTestId("room-board-meta")).toHaveTextContent(
				/v3.*写手/,
			),
		);
	});

	it("编辑：Esc 只退出编辑；超长禁用保存；⌘/Ctrl+Enter 带 baseVersion 保存，收起侧栏后页头是 v1", async () => {
		mount(`/assistant/rooms/${M46_IDS.empty}`);
		const rail = await openBoard("白板");
		fireEvent.click(await within(rail).findByRole("button", { name: "编辑" }));
		let field = within(rail).getByLabelText("白板正文");
		fireEvent.keyDown(field, { key: "Escape" });
		expect(within(rail).queryByLabelText("白板正文")).toBeNull();
		fireEvent.click(within(rail).getByRole("button", { name: "编辑" }));
		field = within(rail).getByLabelText("白板正文");
		fireEvent.change(field, { target: { value: "字".repeat(4001) } });
		expect(within(rail).getByTestId("room-board-count")).toHaveTextContent(
			"超出上限 1 个字符",
		);
		expect(within(rail).getByRole("button", { name: "保存" })).toBeDisabled();
		fireEvent.change(field, { target: { value: "## 结论\n- 先发 beta" } });
		fireEvent.keyDown(field, { key: "Enter", ctrlKey: true });
		await waitFor(() => expect(boardWrites()).toHaveLength(1));
		expect(boardWrites()[0]?.body).toEqual({
			text: "## 结论\n- 先发 beta",
			baseVersion: 0,
		});
		expect(
			await within(rail).findByRole("heading", { name: "结论" }),
		).toBeTruthy();
		fireEvent.click(screen.getByTestId("rail-collapse"));
		expect(
			await screen.findByRole("button", { name: "白板（v1）" }),
		).toBeTruthy();
	});

	it("冲突：保存时白板已被成员更新，草稿保留；基于最新版继续后带新的 baseVersion 再存", async () => {
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		const rail = await openBoard("白板（v3）");
		fireEvent.click(await within(rail).findByRole("button", { name: "编辑" }));
		const field = within(rail).getByLabelText("白板正文");
		fireEvent.change(field, { target: { value: "我的草稿" } });
		server.rooms.botWriteBoard(M46_IDS.launch, M46_IDS.writer, "写手的新版");
		fireEvent.click(within(rail).getByRole("button", { name: "保存" }));
		const conflict = await within(rail).findByTestId("room-board-conflict");
		await waitFor(() =>
			expect(conflict).toHaveTextContent(
				"白板已被更新（现在是 v4），你的草稿还在。",
			),
		);
		expect(field).toHaveValue("我的草稿");
		fireEvent.click(
			within(conflict).getByRole("button", { name: "基于最新版继续" }),
		);
		expect(within(rail).queryByTestId("room-board-conflict")).toBeNull();
		expect(field).toHaveValue("我的草稿");
		fireEvent.click(within(rail).getByRole("button", { name: "保存" }));
		await waitFor(() => expect(boardWrites()).toHaveLength(2));
		expect(boardWrites()[1]?.body).toEqual({
			text: "我的草稿",
			baseVersion: 4,
		});
		expect(await within(rail).findByText("我的草稿")).toBeTruthy();
	});

	it("改过没存的草稿：换分页、收起侧栏再回来还在；取消先问；没改过的编辑不留", async () => {
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		const rail = await openBoard("白板（v3）");
		const tab = (name: string) =>
			fireEvent.click(within(rail).getByRole("tab", { name }));
		const edit = async () =>
			fireEvent.click(
				await within(rail).findByRole("button", { name: "编辑" }),
			);
		await edit();
		tab("动态");
		tab("白板");
		expect(within(rail).queryByLabelText("白板正文")).toBeNull();
		await edit();
		fireEvent.change(within(rail).getByLabelText("白板正文"), {
			target: { value: "写到一半" },
		});
		tab("现在");
		fireEvent.click(screen.getByTestId("rail-collapse"));
		await openBoard("白板（v3）");
		expect(within(rail).getByLabelText("白板正文")).toHaveValue("写到一半");
		fireEvent.click(within(rail).getByRole("button", { name: "取消" }));
		expect(confirmStore.getState().pending).not.toBeNull();
		await act(async () => settleConfirm(true));
		expect(within(rail).queryByLabelText("白板正文")).toBeNull();
		expect(boardWrites()).toHaveLength(0);
	});

	it("保存在途又接着写：存好后留在编辑，再存带新的版本", async () => {
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		const rail = await openBoard("白板（v3）");
		fireEvent.click(await within(rail).findByRole("button", { name: "编辑" }));
		const write = (value: string) =>
			fireEvent.change(within(rail).getByLabelText("白板正文"), {
				target: { value },
			});
		write("第一段");
		let release!: () => void;
		const gate = new Promise<void>((r) => {
			release = r;
		});
		const handle = server.handleFetch.bind(server);
		vi.spyOn(server, "handleFetch").mockImplementation(async (req) => {
			if (req.method === "PUT") await gate;
			return handle(req);
		});
		fireEvent.click(within(rail).getByRole("button", { name: "保存" }));
		await waitFor(() => expect(boardWrites()).toHaveLength(1));
		write("第一段，又一句");
		await act(async () => release());
		await waitFor(() =>
			expect(within(rail).getByRole("button", { name: "保存" })).toBeEnabled(),
		);
		expect(within(rail).getByLabelText("白板正文")).toHaveValue(
			"第一段，又一句",
		);
		expect(within(rail).queryByTestId("room-board-conflict")).toBeNull();
		fireEvent.click(within(rail).getByRole("button", { name: "保存" }));
		await waitFor(() => expect(boardWrites()).toHaveLength(2));
		expect(boardWrites()[1]?.body).toEqual({
			text: "第一段，又一句",
			baseVersion: 4,
		});
		await waitFor(() =>
			expect(within(rail).queryByLabelText("白板正文")).toBeNull(),
		);
	});

	it("历史：展开看正文，恢复旧版带当前版本作 baseVersion，成为新的一版", async () => {
		mount(`/assistant/rooms/${M46_IDS.launch}`);
		const rail = await openBoard("白板（v3）");
		fireEvent.click(
			await within(rail).findByRole("button", { name: "历史版本" }),
		);
		const list = await within(rail).findByTestId("room-board-versions");
		const rows = within(list).getAllByRole("listitem");
		expect(rows.map((r) => r.getAttribute("data-version"))).toEqual([
			"3",
			"2",
			"1",
		]);
		expect(within(rows[0] as HTMLElement).getByText("当前")).toBeTruthy();
		const v1 = rows[2] as HTMLElement;
		fireEvent.click(within(v1).getByRole("button", { name: "展开 v1" }));
		expect(
			await within(v1).findByRole("heading", { name: "分工" }),
		).toBeTruthy();
		fireEvent.click(within(v1).getByRole("button", { name: "恢复这一版" }));
		await waitFor(() => expect(boardWrites()).toHaveLength(1));
		expect(boardWrites()[0]?.body).toEqual({ version: 1, baseVersion: 3 });
		await waitFor(() =>
			expect(within(rail).getByTestId("room-board-meta")).toHaveTextContent(
				/v4.*恢复自 v1/,
			),
		);
	});

	it("归档的房间只读：没有编辑，历史里没有恢复", async () => {
		mount(`/assistant/rooms/${M46_IDS.archived}`);
		const rail = await openBoard("白板（v1）");
		expect(
			await within(rail).findByText("复盘结论：回滚预案要提前在预发演练一遍。"),
		).toBeTruthy();
		expect(within(rail).queryByRole("button", { name: "编辑" })).toBeNull();
		fireEvent.click(within(rail).getByRole("button", { name: "历史版本" }));
		await within(rail).findByTestId("room-board-versions");
		expect(
			within(rail).queryByRole("button", { name: "恢复这一版" }),
		).toBeNull();
	});
});

describe("侧栏「房间」组", () => {
	it("未归档的房间：头像叠不进链接名、未读点、在想的房间有忙碌标记；新建房间选成员后进入房间页", async () => {
		mount(`/assistant/rooms/${M46_IDS.empty}`);
		const group = await screen.findByTestId("assistant-rooms");
		const links = await waitFor(() => {
			const all = within(group).getAllByRole("link");
			expect(all).toHaveLength(3);
			return all;
		});
		expect(links.map((a) => a.getAttribute("href"))).toEqual([
			`/assistant/rooms/${M46_IDS.launch}`,
			`/assistant/rooms/${M46_IDS.left}`,
			`/assistant/rooms/${M46_IDS.empty}`,
		]);
		const launch = links[0] as HTMLElement;
		expect(within(launch).getByTestId("room-member-stack")).toHaveAttribute(
			"aria-hidden",
		);
		expect(within(launch).getByRole("img", { name: "未读" })).toBeTruthy();
		expect(within(launch).getByTestId("room-busy")).toBeTruthy();
		expect(
			within(links[1] as HTMLElement).queryByTestId("room-busy"),
		).toBeNull();

		fireEvent.click(within(group).getByRole("button", { name: "新建房间" }));
		const dialog = await screen.findByRole("dialog", { name: "新建房间" });
		const create = within(dialog).getByRole("button", { name: "新建" });
		expect(create).toBeDisabled();
		const boxes = await within(dialog).findAllByRole("checkbox");
		fireEvent.click(boxes[1] as HTMLElement);
		fireEvent.click(boxes[2] as HTMLElement);
		const name = within(dialog).getByLabelText("房间名");
		expect(name).toHaveValue("研究员、写手");
		fireEvent.change(name, { target: { value: "周会" } });
		await act(async () => {
			fireEvent.click(create);
		});
		await waitFor(() =>
			expect(
				requests.find((r) => r.method === "POST" && r.path === "/api/v1/rooms")
					?.body,
			).toEqual({
				name: "周会",
				botIds: [M44_IDS.researcher, M46_IDS.writer],
			}),
		);
		await waitFor(() =>
			expect(screen.getByTestId("room-title")).toHaveTextContent("周会"),
		);
	});
});
