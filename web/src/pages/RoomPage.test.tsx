/**
 * 房间页（M46）：走 mock 后端。时间线（作者切换才出头行、主人气泡、系统行、只读卡与私聊链接、在想的成员）、
 * 打开即 `room.watch` 与已读、`@` 补全（键盘选中）、回复某帖带 `replyToSeq`、归档的房间禁用输入、成员不足的提示、
 * 归档走确认；侧栏「房间」组（头像叠、未读点、忙碌标记、新建房间）。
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
import { AssistantPane } from "../components/layout/AssistantPane";
import { M44_IDS, M46_IDS } from "../mock/fixtures";
import { MockServer } from "../mock/server";
import { answerConfirm } from "../test/confirm";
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
	vi.unstubAllGlobals();
});

function mount(path: string) {
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route
						path="/assistant/rooms/:roomId"
						element={
							<>
								<AssistantPane />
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

	it("设置菜单归档：先确认，确认后 POST archive", async () => {
		mount(`/assistant/rooms/${M46_IDS.empty}`);
		await screen.findByTestId("room-title");
		fireEvent.click(screen.getByRole("button", { name: "房间设置" }));
		fireEvent.click(await screen.findByRole("menuitem", { name: "归档房间" }));
		const asked = await answerConfirm(true);
		expect(asked.title).toBe("归档房间「研究员、写手」？");
		await waitFor(() =>
			expect(
				requests.some((r) => r.path.endsWith(`${M46_IDS.empty}/archive`)),
			).toBe(true),
		);
		expect(await screen.findByTestId("room-dock-notice")).toHaveTextContent(
			"房间已归档",
		);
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
