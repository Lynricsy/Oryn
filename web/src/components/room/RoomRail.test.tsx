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
import { M44_IDS, M46_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { RoomPage } from "../../pages/RoomPage";
import { clearKeptDrafts } from "../../state/kept-drafts";
import { indexStore } from "../../state/stores";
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
const width = window.innerWidth;

beforeEach(() => {
	const server = new MockServer();
	requests = [];
	patch = (_, body) => body;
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
			const res = await server.handleFetch(req);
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

async function mount(id: string) {
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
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
}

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

	it("都闲着：人数只算在场的，离开的排在后面、不能点名", async () => {
		await mount(M46_IDS.left);
		await waitFor(() => expect(status()).toHaveTextContent("1 个成员"));
		expect(screen.queryByTestId("room-rail-needs")).toBeNull();
		expect(row(M46_IDS.ops)).toHaveTextContent("已离开");
		expect(
			within(row(M46_IDS.ops)).queryByRole("button", { name: /^点名/ }),
		).toBeNull();
	});

	it("归档的房间只读：没有点名、移出，白板不能编辑", async () => {
		await mount(M46_IDS.archived);
		await waitFor(() => expect(status()).toHaveTextContent("已归档"));
		expect(screen.queryByRole("button", { name: /^点名/ })).toBeNull();
		const layer = await openMember(M44_IDS.researcher);
		expect(within(layer).queryByText("移出房间")).toBeNull();
		expect(within(layer).queryByText("点名")).toBeNull();
		fireEvent.click(screen.getByTestId("rail-back"));
		fireEvent.click(screen.getByRole("tab", { name: "白板" }));
		await screen.findByTestId("room-board-meta");
		expect(screen.queryByRole("button", { name: "编辑" })).toBeNull();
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

	it("点名插到光标处，前后留空格，原来写的不动", async () => {
		await mount(M46_IDS.launch);
		const input = composer() as HTMLTextAreaElement;
		fireEvent.change(input, { target: { value: "先看这个再说" } });
		input.setSelectionRange(4, 4);
		fireEvent.click(await screen.findByRole("button", { name: "点名研究员" }));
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

it("链接：消息里的线程、PR 与文件库文件各一条；没有的线程不列", async () => {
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
							text: `[登录](oryn://thread/T-9)、[没了](oryn://thread/T-0)、https://github.com/a/b/pull/7 和 [周报](<${file}>)`,
							depth: 1,
							createdAt: 1,
						},
					],
				}
			: body;
	const thread = { id: "T-9", title: "修登录", state: "idle", updatedAt: 1 };
	act(() => indexStore.getState().setAll([thread as unknown as Thread], 1));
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
		fireEvent.click(screen.getByRole("button", { name: "点名写手" }));
		expect(screen.getByTestId("room-side")).not.toBeVisible();
		expect(input).toHaveValue("写到一半 @写手 ");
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
