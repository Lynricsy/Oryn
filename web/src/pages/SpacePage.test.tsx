/**
 * Space 页（M9）：expanded 聊天 + 右列（进度图 → 定时 → 线程三段）；窄屏「聊天 | 线程」标签；线程三段随索引实时变化；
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
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../api/client";
import { useIntentNavigation } from "../lib/intent";
import { threads as fixtureThreads, M9_IDS } from "../mock/fixtures";
import { MockServer } from "../mock/server";
import { indexStore } from "../state/stores";
import { answerConfirm } from "../test/confirm";
import { SpacePage } from "./SpacePage";
import type * as ThreadPageModule from "./ThreadPage";

vi.mock("./ThreadPage", async (orig) => ({
	...(await orig<typeof ThreadPageModule>()),
	ThreadScreen: ({
		threadId,
		variant,
		header,
		subheader,
	}: {
		threadId: string;
		variant: string;
		header?: (l: ThreadPageModule.ScreenHeaderLayout) => ReactNode;
		subheader?: ReactNode;
	}) => (
		<div data-testid="screen" data-thread={threadId} data-variant={variant}>
			{header?.({
				sidebarToggle: false,
				veil: 64,
				chromeLeft: false,
				chromeRight: false,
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

afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
	window.innerWidth = initialWidth;
	indexStore.getState().setAll([], 0);
});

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

const sectionIds = (title: string) => {
	const h = screen
		.getAllByRole("heading", { level: 3 })
		.find((x) => x.textContent?.startsWith(title));
	if (!h) return [];
	return Array.from(
		h.parentElement?.querySelectorAll("[data-thread-card]") ?? [],
	).map((c) => c.getAttribute("data-thread-card"));
};

describe("SpacePage", () => {
	it("expanded：协调聊天 + 右列（进度图 → 定时 → 线程三段）；页头是名称与目标", async () => {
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
		await waitFor(() =>
			expect(
				within(side)
					.getByTestId("space-schedules")
					.querySelectorAll("[data-schedule]"),
			).toHaveLength(1),
		);
		expect(sectionIds("需要你")).toEqual([M9_IDS.spaceNeedsYou]);
		expect(sectionIds("进行中")).toEqual([
			M9_IDS.spaceWorking,
			M9_IDS.spaceIdle,
		]);
		// 右列各节的顺序：进度图 → 定时 → 线程
		const order = Array.from(
			side.querySelectorAll(
				"[data-testid=space-progress],[data-testid=space-schedules],[data-testid=space-threads]",
			),
		).map((e) => e.getAttribute("data-testid"));
		expect(order).toEqual([
			"space-progress",
			"space-schedules",
			"space-threads",
		]);
	});

	it("线程三段随索引实时变化", async () => {
		mount(1280);
		await screen.findByTestId("space-threads");
		const cur = indexStore.getState().threads[M9_IDS.spaceWorking] as Thread;
		act(() =>
			indexStore.getState().upsertThread({ ...cur, state: "awaiting_input" }),
		);
		// 按最近活动排序
		expect(sectionIds("需要你")).toEqual([
			M9_IDS.spaceWorking,
			M9_IDS.spaceNeedsYou,
		]);
		act(() =>
			indexStore.getState().upsertThread({
				...cur,
				archivedAt: Date.now(),
				shippedAt: Date.now(),
			}),
		);
		expect(sectionIds("已结束")).toEqual([M9_IDS.spaceWorking]);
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

	it("窄屏：「聊天 | 线程」两项标签；切到线程时聊天保持挂载、仍在布局中（透明 + inert，不用 display:none）", async () => {
		mount(390);
		const chat = await screen.findByTestId("screen");
		const tabs = within(chat).getByTestId("space-tabs");
		expect(
			within(tabs)
				.getAllByRole("tab")
				.map((x) => x.textContent),
		).toEqual(["聊天", "线程"]);
		expect(screen.queryByTestId("space-side")).toBeNull();
		const pane = screen.getByTestId("space-chat");
		expect(pane).toBe(chat.parentElement);
		expect(pane).not.toHaveAttribute("inert");
		fireEvent.click(within(tabs).getByRole("tab", { name: "线程" }));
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

	it("同一 Space 的通知从线程标签回到原聊天", async () => {
		mount(390);
		const chat = await screen.findByTestId("screen");
		fireEvent.click(within(chat).getByRole("tab", { name: "线程" }));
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
		fireEvent.click(await screen.findByRole("button", { name: "空间操作" }));
		fireEvent.click(screen.getByRole("menuitem", { name: "删除空间" }));
		await answerConfirm(true);
		fireEvent.click(screen.getByText("助手通知"));
		await act(async () => resume());
		await waitFor(() =>
			expect(server.threads.has(M9_IDS.spaceChat)).toBe(false),
		);
		expect(screen.getByText("助手页")).toBeVisible();
	});

	it("找不到 Space：空状态", async () => {
		mount(1280, "spc_01JD0000000000000000NOPE00");
		expect(await screen.findByText("找不到这个空间")).toBeVisible();
	});
});
