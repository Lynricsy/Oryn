/**
 * 房间右侧栏：走 mock 后端，从房间页打开。状态行（思考中、等批准、人数、归档）、草稿点到谁、点名插入输入框、
 * 移出成员（就地确认、不足 2 个时换人）、动态跳转、手机整屏一页的进出。白板见 `pages/RoomPage.test.tsx`。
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
import type { Schemas, Thread } from "../../api/client";
import { roomKeys } from "../../api/room-queries";
import { M44_IDS, M46_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { RoomPage } from "../../pages/RoomPage";
import { clearKeptDrafts } from "../../state/kept-drafts";
import { indexStore } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { uiStore } from "../../state/ui";

vi.mock("../../realtime/socket", () => ({
	realtime: {
		watchRoom: () => () => undefined,
		onRoomsChanged: () => () => undefined,
		onRoomMessage: () => () => undefined,
	},
}));

let requests: { method: string; path: string; body?: unknown }[] = [];
/** 改房间与消息的应答 */
let patch: (path: string, body: unknown) => unknown = (_, body) => body;
/** 先于 mock 后端应答；返回 undefined 照常 */
let answer: (
	method: string,
	path: string,
) => Promise<Response | undefined> | undefined = () => undefined;
const width = window.innerWidth;

beforeEach(() => {
	const server = new MockServer();
	requests = [];
	patch = (_, body) => body;
	answer = () => undefined;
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
			const res =
				(await answer(req.method, path)) ?? (await server.handleFetch(req));
			if (!res) return new Response(null, { status: 404 });
			if (req.method !== "GET" || !path.startsWith("/api/v1/rooms/"))
				return res;
			return Response.json(patch(path, await res.json()), {
				status: res.status,
			});
		},
	);
	act(() => uiStore.getState().setBotSide(true));
});

afterEach(() => {
	window.innerWidth = width;
	act(() => {
		clearKeptDrafts();
		uiStore.getState().setBotSide(false);
	});
	vi.unstubAllGlobals();
});

function Where() {
	return <span data-testid="where">{useLocation().pathname}</span>;
}

async function mount(
	id: string,
	qc = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
) {
	const view = render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[`/assistant/rooms/${id}`]}>
				<Routes>
					<Route path="/assistant/rooms/:roomId" element={<RoomPage />} />
					<Route path="*" element={<Where />} />
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
	await waitFor(() =>
		expect(
			screen.getByTestId("room-timeline").querySelector("[data-seq]"),
		).toBeTruthy(),
	);
	return { qc, unmount: view.unmount };
}

/** 让一次写入停在路上，`settle` 之后才应答：不给应答就交给 mock 后端 */
function holdWrite(method: string, suffix: string) {
	let settle!: (res?: Response) => void;
	const gate = new Promise<Response | undefined>((r) => {
		settle = r;
	});
	answer = (m, path) =>
		m === method && path.endsWith(suffix) ? gate : undefined;
	return (res?: Response) => act(async () => settle(res));
}
const broken = () =>
	Response.json({ code: "internal", message: "库忙" }, { status: 500 });
const tab = (name: string) =>
	fireEvent.click(screen.getByRole("tab", { name }));

const composer = () =>
	screen.getByLabelText("在房间里发言", { selector: "textarea" });
const status = () => screen.getByTestId("room-rail-status");
const row = (id: string) => {
	const el = screen
		.getByTestId("room-rail-members")
		.querySelector<HTMLElement>(`[data-member-row="${id}"]`);
	if (!el) throw new Error(`没有成员 ${id}`);
	return el;
};
const openMember = async (id: string) => {
	fireEvent.click(within(row(id)).getAllByRole("button")[0] as HTMLElement);
	return screen.findByTestId("room-member");
};
const idle = (path: string, body: unknown) =>
	/\/rooms\/[^/]+$/.test(path)
		? {
				...(body as Schemas["Room"]),
				members: (body as Schemas["Room"]).members.map((m) => ({
					...m,
					working: false,
				})),
			}
		: body;

describe("状态行与等主人的卡", () => {
	it("有人在想：写出名字；待批准的卡是去那个成员私聊的入口", async () => {
		await mount(M46_IDS.launch);
		await waitFor(() =>
			expect(status()).toHaveTextContent("研究员、写手正在思考"),
		);
		const card = within(screen.getByTestId("room-rail-needs")).getByRole(
			"link",
		);
		expect(card).toHaveTextContent("发布 GitHub Release");
		expect(card).toHaveAttribute("href", `/assistant/b/${M44_IDS.primary}`);
		expect(row(M44_IDS.primary)).toHaveTextContent("等你批准");
		expect(row(M46_IDS.writer)).toHaveTextContent("思考中");
	});

	it("没人在想、有卡等批准：写几件等你", async () => {
		patch = idle;
		await mount(M46_IDS.launch);
		await waitFor(() => expect(status()).toHaveTextContent("1 件等你"));
	});

	it("都闲着：人数只算在场的，离开的排在后面、没有开关", async () => {
		await mount(M46_IDS.left);
		await waitFor(() => expect(status()).toHaveTextContent("1 个成员"));
		expect(screen.queryByTestId("room-rail-needs")).toBeNull();
		expect(row(M46_IDS.ops)).toHaveTextContent("已离开");
		expect(within(row(M46_IDS.ops)).queryByRole("switch")).toBeNull();
	});

	it("归档的房间只读：没有自动回复开关、点名、移出，白板不能编辑", async () => {
		await mount(M46_IDS.archived);
		await waitFor(() => expect(status()).toHaveTextContent("已归档"));
		expect(screen.queryByRole("switch")).toBeNull();
		const layer = await openMember(M44_IDS.researcher);
		expect(within(layer).queryByText("移出房间")).toBeNull();
		expect(within(layer).queryByText("点名")).toBeNull();
		fireEvent.click(screen.getByTestId("rail-back"));
		fireEvent.click(screen.getByRole("tab", { name: "白板" }));
		await screen.findByTestId("room-board-meta");
		expect(screen.queryByRole("button", { name: "编辑" })).toBeNull();
	});
});

describe("自动回复", () => {
	it("在行上关掉：那一行写「仅 @ 时回复」，详情里同一个开关也关着；@ 它仍写会回复", async () => {
		await mount(M46_IDS.empty);
		const sw = () => within(row(M46_IDS.writer)).getByRole("switch");
		await waitFor(() => expect(sw()).toBeChecked());
		expect(sw()).toHaveAccessibleName("写手自动回复");
		const settle = holdWrite("PATCH", `/members/${M46_IDS.writer}`);
		fireEvent.click(sw());
		// 存的时候先显示要改成的样子
		await waitFor(() => expect(sw()).toHaveAttribute("aria-busy", "true"));
		expect(sw()).not.toBeChecked();
		await settle();
		await waitFor(() => expect(sw()).not.toHaveAttribute("aria-busy"));
		expect(sw()).not.toBeChecked();
		expect(row(M46_IDS.writer)).toHaveTextContent("仅 @ 时回复");
		fireEvent.change(composer(), { target: { value: "@写手 改一下" } });
		expect(row(M46_IDS.writer)).toHaveTextContent("会回复这条");
		fireEvent.change(composer(), { target: { value: "" } });
		const layer = await openMember(M46_IDS.writer);
		expect(within(layer).getByRole("switch")).not.toBeChecked();
	});

	it("还在存就切到白板：没存成照样提示，回来时开关是原来的", async () => {
		toastsStore.setState({ toasts: [] });
		await mount(M46_IDS.launch);
		const sw = () => within(row(M46_IDS.writer)).getByRole("switch");
		const settle = holdWrite("PATCH", `/members/${M46_IDS.writer}`);
		fireEvent.click(sw());
		await waitFor(() => expect(sw()).toHaveAttribute("aria-busy", "true"));
		// 详情里的同一个开关也显示正在存
		const layer = await openMember(M46_IDS.writer);
		expect(within(layer).getByRole("switch")).toHaveAttribute(
			"aria-busy",
			"true",
		);
		fireEvent.click(screen.getByTestId("rail-back"));
		tab("白板");
		await settle(broken());
		await waitFor(() =>
			expect(toastsStore.getState().toasts.at(-1)?.text).toContain(
				"没能保存自动回复",
			),
		);
		tab("现在");
		expect(sw()).toBeChecked();
	});

	it("没存成：开关退回去，并说明原因", async () => {
		toastsStore.setState({ toasts: [] });
		await mount(M46_IDS.launch);
		const sw = () => within(row(M46_IDS.writer)).getByRole("switch");
		const settle = holdWrite("PATCH", `/members/${M46_IDS.writer}`);
		fireEvent.click(sw());
		await settle(broken());
		await waitFor(() => expect(sw()).toBeChecked());
		expect(toastsStore.getState().toasts.at(-1)?.text).toContain(
			"没能保存自动回复",
		);
	});
});

describe("点名", () => {
	it("输入框里点到谁只标谁，其他人照旧；@所有人 全标；代码里的不算", async () => {
		await mount(M46_IDS.launch);
		await waitFor(() => expect(row(M46_IDS.writer)).toHaveTextContent("写手"));
		const reached = () =>
			[
				...screen
					.getByTestId("room-rail-members")
					.querySelectorAll("[data-reached]"),
			].map((n) => n.getAttribute("data-member-row"));
		const say = (value: string) =>
			fireEvent.change(composer(), { target: { value } });
		say("大家看看");
		expect(reached()).toEqual([]);
		say("@写手 改一下");
		expect(reached()).toEqual([M46_IDS.writer]);
		expect(row(M46_IDS.writer)).toHaveTextContent("会回复这条");
		expect(row(M44_IDS.researcher)).toHaveTextContent("思考中");
		say("看 `@写手` 这个写法");
		expect(reached()).toEqual([]);
		say("@所有人 收尾");
		expect(reached()).toHaveLength(3);
	});

	it("回复在场成员的帖标它；回复已离开的不标", async () => {
		patch = (path, body) =>
			/\/rooms\/[^/]+$/.test(path)
				? {
						...(body as Schemas["Room"]),
						members: (body as Schemas["Room"]).members.map((m) =>
							m.botId === M46_IDS.writer
								? {
										...m,
										active: false,
										inactiveReason: "removed",
										working: false,
									}
								: m,
						),
					}
				: body;
		await mount(M46_IDS.launch);
		await waitFor(() =>
			expect(row(M46_IDS.writer)).toHaveTextContent("已离开"),
		);
		fireEvent.change(composer(), { target: { value: "好" } });
		const reply = (name: string) =>
			fireEvent.click(
				screen.getAllByRole("button", { name })[0] as HTMLElement,
			);
		reply("回复写手");
		expect(row(M46_IDS.writer)).toHaveTextContent("已离开");
		reply("回复研究员");
		expect(row(M44_IDS.researcher)).toHaveTextContent("会回复这条");
	});

	it("点名插到光标处，前后留空格，原来写的不动", async () => {
		await mount(M46_IDS.launch);
		const input = composer() as HTMLTextAreaElement;
		fireEvent.change(input, { target: { value: "先看这个再说" } });
		input.setSelectionRange(4, 4);
		fireEvent.click(
			within(await openMember(M44_IDS.researcher)).getByRole("button", {
				name: "点名",
			}),
		);
		expect(input).toHaveValue("先看这个 @研究员 再说");
		await waitFor(() => expect(input).toHaveFocus());
	});
});

describe("成员", () => {
	it("最近发言点了滚到那一条；移出要先确认，参数是其余在场成员", async () => {
		await mount(M46_IDS.launch);
		await waitFor(() => expect(row(M46_IDS.writer)).toHaveTextContent("写手"));
		const layer = await openMember(M46_IDS.writer);
		const scrollTo = vi.fn();
		screen.getByTestId("room-timeline").scrollTo = scrollTo;
		fireEvent.click(within(layer).getByTestId("room-member-said"));
		expect(scrollTo).toHaveBeenCalledTimes(1);

		const puts = () => requests.filter((r) => r.path.endsWith("/members"));
		fireEvent.click(within(layer).getByRole("button", { name: "移出房间" }));
		expect(layer).toHaveTextContent("移出后看不到新消息。");
		expect(puts()).toHaveLength(0);
		fireEvent.click(within(layer).getByRole("button", { name: "取消" }));
		fireEvent.click(within(layer).getByRole("button", { name: "移出房间" }));
		fireEvent.click(within(layer).getByRole("button", { name: "移出" }));
		await waitFor(() => expect(puts()).toHaveLength(1));
		expect(puts()[0]).toMatchObject({
			method: "PUT",
			body: { botIds: [M44_IDS.primary, M44_IDS.researcher] },
		});
		await waitFor(() => expect(screen.queryByTestId("room-member")).toBeNull());
		expect(row(M46_IDS.writer)).toHaveTextContent("已离开");
	});

	it("前一次移出没落定时不能再移；落定后按新名单发，不把刚移出的加回来", async () => {
		const made = await fetch(
			new Request("http://localhost/api/v1/bots", {
				method: "POST",
				headers: { "content-type": "application/json" },
				body: JSON.stringify({ name: "法务" }),
			}),
		);
		const extra = ((await made.json()) as Schemas["BotCreated"]).bot.id;
		await fetch(
			new Request(`http://localhost/api/v1/rooms/${M46_IDS.launch}/members`, {
				method: "PUT",
				headers: { "content-type": "application/json" },
				body: JSON.stringify({
					botIds: [M44_IDS.primary, M44_IDS.researcher, M46_IDS.writer, extra],
				}),
			}),
		);
		requests = [];
		const puts = () => requests.filter((r) => r.method === "PUT");
		await mount(M46_IDS.launch);
		await waitFor(() => expect(row(extra)).toBeTruthy());
		const settle = holdWrite("PUT", "/members");
		const ask = (layer: HTMLElement) =>
			fireEvent.click(within(layer).getByRole("button", { name: "移出房间" }));
		let layer = await openMember(M46_IDS.writer);
		ask(layer);
		fireEvent.click(within(layer).getByRole("button", { name: "移出" }));
		await waitFor(() => expect(puts()).toHaveLength(1));
		fireEvent.click(screen.getByTestId("rail-back"));

		layer = await openMember(extra);
		ask(layer);
		const remove = within(layer).getByRole("button", { name: "移出" });
		expect(remove).toBeDisabled();
		await settle();
		await waitFor(() => expect(remove).toBeEnabled());
		// 前一次落定不关掉正在看的这个成员
		expect(screen.getByTestId("room-member")).toBe(layer);
		answer = () => undefined;
		fireEvent.click(remove);
		await waitFor(() => expect(puts()).toHaveLength(2));
		expect(puts()[1]?.body).toEqual({
			botIds: [M44_IDS.primary, M44_IDS.researcher],
		});
	});

	it("移出失败：已经返回也看得到，换页还在，能收起", async () => {
		await mount(M46_IDS.launch);
		await waitFor(() => expect(row(M46_IDS.writer)).toHaveTextContent("写手"));
		const settle = holdWrite("PUT", "/members");
		const layer = await openMember(M46_IDS.writer);
		fireEvent.click(within(layer).getByRole("button", { name: "移出房间" }));
		fireEvent.click(within(layer).getByRole("button", { name: "移出" }));
		fireEvent.click(screen.getByTestId("rail-back"));
		await settle(broken());
		expect(await screen.findByTestId("room-members-failed")).toHaveTextContent(
			/写手 · 没能移出/,
		);
		tab("动态");
		const notice = screen.getByTestId("room-members-failed");
		fireEvent.click(within(notice).getByRole("button", { name: "关闭" }));
		await waitFor(() =>
			expect(screen.queryByTestId("room-members-failed")).toBeNull(),
		);
	});

	it("只剩 2 个成员：不能移出，改给「调整成员」", async () => {
		await mount(M46_IDS.empty);
		const layer = await openMember(M46_IDS.writer);
		fireEvent.click(within(layer).getByRole("button", { name: "移出房间" }));
		expect(layer).toHaveTextContent("房间至少要有 2 个成员。");
		expect(within(layer).queryByRole("button", { name: "移出" })).toBeNull();
		fireEvent.click(within(layer).getByRole("button", { name: "调整成员" }));
		expect(await screen.findByTestId("bot-picker")).toBeVisible();
	});

	it("私聊去那个 Bot 的主线", async () => {
		await mount(M46_IDS.launch);
		const layer = await openMember(M46_IDS.writer);
		fireEvent.click(within(layer).getByRole("button", { name: "私聊" }));
		expect(screen.getByTestId("where")).toHaveTextContent(
			`/assistant/b/${M46_IDS.writer}`,
		);
	});
});

it("链接：消息里的工作线程、PR 与文件库文件各一条；私聊、协调对话和没有的线程不列", async () => {
	const file = "~/library/shared/afl_01JZZZZZZZZZZZZZZZZZZZZZZZ/周报.pdf";
	patch = (path, body) =>
		path.endsWith("/messages")
			? {
					items: [
						{
							seq: 1,
							authorKind: "bot",
							botId: M44_IDS.researcher,
							kind: "text",
							text: `[登录](oryn://thread/T-9)、[没了](oryn://thread/T-0)、[私聊](oryn://thread/T-1)、[协调](oryn://thread/T-2)、https://github.com/a/b/pull/7 和 [周报](<${file}>)`,
							depth: 1,
							createdAt: 1,
						},
					],
				}
			: body;
	const thread = { id: "T-9", title: "修登录", state: "idle", updatedAt: 1 };
	const threads = [
		thread,
		{ ...thread, id: "T-1", kind: "assistant", botId: M44_IDS.researcher },
		{ ...thread, id: "T-2", kind: "space" },
	];
	act(() => indexStore.getState().setAll(threads as unknown as Thread[], 1));
	await mount(M46_IDS.launch);
	const links = within(await screen.findByTestId("room-rail-links"));
	expect(links.getAllByRole("link").map((a) => a.getAttribute("href"))).toEqual(
		[
			"/t/T-9",
			"/api/v1/assistant/files/afl_01JZZZZZZZZZZZZZZZZZZZZZZZ/content",
			"https://github.com/a/b/pull/7",
		],
	);
});

it("动态：最近的在前，点一条左边滚到那里", async () => {
	await mount(M46_IDS.launch);
	fireEvent.click(await screen.findByRole("tab", { name: "动态" }));
	const rows = screen
		.getByTestId("room-rail-activity")
		.querySelectorAll<HTMLElement>("[data-activity-seq]");
	expect([...rows].map((r) => r.dataset.activitySeq)).toEqual([
		"8",
		"7",
		"6",
		"5",
		"4",
		"3",
		"2",
		"1",
	]);
	const scrollTo = vi.fn();
	screen.getByTestId("room-timeline").scrollTo = scrollTo;
	fireEvent.click(rows[4] as HTMLElement);
	expect(scrollTo).toHaveBeenCalledTimes(1);
});

it("话题：电脑上页头已经有，侧栏不重复；手机的侧栏盖住页头，在「现在」页写全", async () => {
	const wide = await mount(M46_IDS.launch);
	expect(screen.getByTestId("room-rail-members")).toBeInTheDocument();
	expect(screen.queryByTestId("room-rail-topic")).toBeNull();
	wide.unmount();
	window.innerWidth = 390;
	const { unmount } = await mount(M46_IDS.launch);
	fireEvent.click(screen.getByTestId("rail-toggle"));
	expect(await screen.findByTestId("room-rail-topic")).toHaveTextContent(
		"发布说明、评测数据与 Release 的分工",
	);
	unmount();
	await mount(M46_IDS.empty);
	expect(screen.queryByTestId("room-rail-topic")).toBeNull();
});

it("归档失败：在哪一页都有提示", async () => {
	toastsStore.setState({ toasts: [] });
	await mount(M46_IDS.launch);
	tab("动态");
	await holdWrite("POST", "/archive")(broken());
	fireEvent.click(
		within(screen.getByTestId("room-rail")).getByRole("button", {
			name: "房间设置",
		}),
	);
	fireEvent.click(await screen.findByRole("menuitem", { name: "归档房间" }));
	await waitFor(() =>
		expect(toastsStore.getState().toasts).toMatchObject([{ tone: "err" }]),
	);
});

it("保存白板后离开房间：在途时回来不能重发，失败原因和草稿都还在", async () => {
	const { qc, unmount } = await mount(M46_IDS.launch);
	tab("白板");
	fireEvent.click(await screen.findByRole("button", { name: "编辑" }));
	fireEvent.change(screen.getByLabelText("白板正文"), {
		target: { value: "新的一版" },
	});
	const settle = holdWrite("PUT", "/board");
	fireEvent.click(screen.getByRole("button", { name: "保存" }));
	const puts = () => requests.filter((r) => r.method === "PUT");
	await waitFor(() => expect(puts()).toHaveLength(1));
	unmount();
	await mount(M46_IDS.launch, qc);
	tab("白板");
	fireEvent.keyDown(await screen.findByLabelText("白板正文"), {
		key: "Enter",
		ctrlKey: true,
	});
	expect(puts()).toHaveLength(1);
	await settle(broken());
	expect(await screen.findByRole("alert")).toHaveTextContent("保存失败");
	expect(screen.getByLabelText("白板正文")).toHaveValue("新的一版");
});

it("收起后侧栏不可操作", async () => {
	await mount(M46_IDS.launch);
	expect(screen.getByTestId("room-side")).not.toHaveAttribute("inert");
	fireEvent.click(screen.getByTestId("rail-collapse"));
	expect(screen.getByTestId("room-side")).toHaveAttribute("inert");
});

describe("手机", () => {
	beforeEach(() => {
		window.innerWidth = 390;
	});

	it("侧栏是整屏的一页：进出时对话一直挂着、草稿还在；点名后回到对话", async () => {
		await mount(M46_IDS.launch);
		// 桌面上开着也不影响：先看到对话
		expect(screen.queryByTestId("room-rail")).toBeNull();
		const input = composer();
		fireEvent.change(input, { target: { value: "写到一半" } });
		fireEvent.click(screen.getByTestId("rail-toggle"));
		expect(screen.getByTestId("room-side")).toBeVisible();
		expect(screen.getByTestId("room-chat")).toHaveAttribute("inert");
		fireEvent.click(screen.getByTestId("rail-to-chat"));
		expect(screen.getByTestId("room-side")).not.toBeVisible();
		expect(screen.getByTestId("room-chat")).not.toHaveAttribute("inert");
		expect(composer()).toBe(input);
		expect(input).toHaveValue("写到一半");

		fireEvent.click(screen.getByTestId("rail-toggle"));
		fireEvent.click(
			within(await openMember(M46_IDS.writer)).getByRole("button", {
				name: "点名",
			}),
		);
		expect(screen.getByTestId("room-side")).not.toBeVisible();
		expect(input).toHaveValue("写到一半 @写手 ");
	});

	it("看侧栏时来的新消息不算读过；回到对话才标已读", async () => {
		const { qc } = await mount(M46_IDS.launch);
		const reads = () =>
			requests
				.filter((r) => r.path.endsWith("/read"))
				.map((r) => (r.body as { seq: number }).seq);
		await waitFor(() => expect(reads()).toEqual([8]));
		fireEvent.click(screen.getByTestId("rail-toggle"));
		patch = (path, body) =>
			path.endsWith("/messages")
				? {
						items: [
							{
								seq: 9,
								authorKind: "bot",
								botId: M46_IDS.writer,
								kind: "text",
								text: "改好了",
								depth: 1,
								createdAt: 9,
							},
							...(body as Schemas["RoomMessagePage"]).items,
						],
					}
				: body;
		await act(() =>
			qc.invalidateQueries({ queryKey: roomKeys.messages(M46_IDS.launch) }),
		);
		await waitFor(() =>
			expect(
				screen.getByTestId("room-timeline").querySelector('[data-seq="9"]'),
			).toBeTruthy(),
		);
		expect(reads()).toEqual([8]);
		fireEvent.click(screen.getByTestId("rail-to-chat"));
		await waitFor(() => expect(reads()).toEqual([8, 9]));
	});

	it("返回手势先退成员层，再退回对话", async () => {
		await mount(M46_IDS.launch);
		fireEvent.click(screen.getByTestId("rail-toggle"));
		await openMember(M46_IDS.writer);
		const back = () =>
			act(async () => {
				window.history.back();
				await new Promise((r) => setTimeout(r, 30));
			});
		await back();
		expect(screen.queryByTestId("room-member")).toBeNull();
		expect(screen.getByTestId("room-side")).toBeVisible();
		await back();
		expect(screen.getByTestId("room-side")).not.toBeVisible();
	});
});
