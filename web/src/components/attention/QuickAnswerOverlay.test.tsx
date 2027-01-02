/**
 * 快答浮层（T05）与等待队列的应用级接线（T10、T19）：T60「审代码时两条线程待答、手机先答一条」——另一端作答后原处
 * 说明、不自动换卡，怎么按都不提交，点「下一件」才换；数字键作答且按键、点按都不落到新卡；要点两次的不接回车；
 * 输入法组字中的回车不响应；Esc 还焦点；预览不发 focus、不标已读；标题计数。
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
import { Link, MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas, Thread } from "../../api/client";
import i18n from "../../i18n";
import { formatDateTime } from "../../lib/format";
import { installEditTracking, leaveThen } from "../../lib/leave-page";
import type { ExtensionUiRequestOf } from "../../omp/types";
import { realtime } from "../../realtime/socket";
import { clearAskDrafts } from "../../state/ask-drafts";
import { clearHeldAnswers } from "../../state/held-answers";
import { notificationsStore } from "../../state/notifications";
import { indexStore } from "../../state/stores";
import { UiRequestCard } from "../thread/UiRequestCard";
import { ConfirmHost } from "../ui/ConfirmHost";
import { ToastLayer } from "../ui/ToastLayer";
import {
	closeQuickAnswer,
	openQuickAnswer,
	QuickAnswerHost,
} from "./QuickAnswerOverlay";
import { answeredStore } from "./waiting-queue";

const NOW = Date.now();

function th(id: string, waitedMin: number): Thread {
	return {
		id,
		title: `线程 ${id}`,
		titleSource: "auto",
		state: "awaiting_input",
		stateChangedAt: NOW - waitedMin * 60_000,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: NOW - 3_600_000,
		updatedAt: NOW,
	};
}

function input(id: string, threadId: string, waitedMin: number) {
	return {
		id,
		kind: "input",
		threadId,
		title: `线程 ${threadId}`,
		body: `问题 ${threadId}`,
		url: `/t/${threadId}`,
		createdAt: NOW - waitedMin * 60_000,
		deliveries: [],
		quickAnswer: {
			question: `问题 ${threadId}`,
			ask: true,
			options: [
				{ i: 0, label: "本机" },
				{ i: 1, label: "服务器" },
			],
		},
	} satisfies Schemas["Notification"];
}

/** 答题接口的调用（按通知 id） */
let answers: string[] = [];
let reads = 0;
/** 答题接口回 409（已在别处作答） */
let resolved = false;
/** Bot 卡（`GET assistant/attention`） */
let waiting: Schemas["AttentionWaiting"][] = [];
/** 服务端能暂存：记下存着的回答，按通知 id */
let held: Map<string, Schemas["HeldAnswer"]> | null = null;
/** 设了就让答题接口等它放行（慢网络） */
let answerGate: Promise<void> | null = null;

function delayAnswer() {
	// web 的 tsconfig lib 早于 ES2024，没有 Promise.withResolvers
	let release = () => {};
	answerGate = new Promise<void>((resolve) => {
		release = resolve;
	});
	return release;
}

const DESKTOP_QUICK = {
	question: "需要你操作桌面（登录）：登录 GitHub",
	options: [
		{ i: 0, label: "完成" },
		{ i: 1, label: "跳过" },
	],
} satisfies Schemas["NotificationQuickAnswer"];

function Where() {
	return <span data-testid="where">{useLocation().pathname}</span>;
}

function mount(extra?: ReactNode) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/inbox"]}>
				<input aria-label="草稿" defaultValue="写到一半" />
				<Link to="/stats">换页</Link>
				<Routes>
					<Route path="*" element={<Where />} />
				</Routes>
				<QuickAnswerHost />
				{extra}
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

beforeEach(() => {
	notificationsStore.setState({ goneWhy: {} });
	answers = [];
	reads = 0;
	vi.stubGlobal("fetch", async (req: RequestInfo | URL, init?: RequestInit) => {
		const r = req instanceof Request ? req : new Request(req, init);
		const path = new URL(r.url).pathname;
		const m = /^\/api\/v1\/notifications\/([^/]+)\/answer$/.exec(path);
		if (m?.[1]) {
			answers.push(m[1]);
			if (answerGate) await answerGate;
			if (resolved)
				return Response.json(
					{ code: "input_resolved", message: "" },
					{ status: 409 },
				);
			return Response.json({ threadId: "x" });
		}
		const undone = /^\/api\/v1\/held-answers\/([^/]+)\/undo$/.exec(path);
		const kept = undone?.[1] ? held?.get(undone[1]) : undefined;
		if (kept)
			return Response.json({ ...kept, state: "undone", remainingMs: 0 });
		if (held && path === "/api/v1/held-answers" && r.method === "POST") {
			const body = (await r.json()) as Schemas["HoldAnswerRequest"];
			const id = body.notification?.id ?? "";
			const answer: Schemas["HeldAnswer"] = {
				id,
				key: body.key,
				threadId: id.replace("n-", ""),
				requestId: id,
				notificationId: id,
				state: "held",
				heldAt: NOW,
				sendAt: NOW + 3000,
				remainingMs: 3000,
			};
			held.set(id, answer);
			return Response.json(answer);
		}
		if (path === "/api/v1/assistant/attention")
			return Response.json({ waiting, running: {}, upcoming: [] });
		if (path === "/api/v1/notifications") {
			const { quickAnswer: _, ...a } = input("n-a", "a", 20);
			return Response.json({
				notifications: [
					input("n-b", "b", 5),
					{ ...a, resolvedAt: NOW, resolvedReason: "answered" },
				],
				unread: 1,
			});
		}
		if (path === "/api/v1/notifications/read") reads++;
		return Response.json({ code: "not_found", message: "" }, { status: 404 });
	});
	indexStore.getState().setAll([th("a", 20), th("b", 5)], 1);
	notificationsStore.setState({
		items: [input("n-b", "b", 5), input("n-a", "a", 20)],
		loaded: true,
	});
});

afterEach(() => {
	act(() => closeQuickAnswer());
	answeredStore.setState(new Set(), true);
	waiting = [];
	answerGate = null;
	held = null;
	clearHeldAnswers();
	clearAskDrafts();
	resolved = false;
	indexStore.getState().setAll([], 0);
	notificationsStore.setState({ items: [], unread: 0, toasts: [] });
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	document.title = "Oryn";
});

const card = () => document.querySelector("[data-quick-card]");
/** 答完要停一下给人看结果，再换下一件 */
const shows = (key: string) =>
	waitFor(() => expect(card()?.getAttribute("data-quick-card")).toBe(key), {
		timeout: 3000,
	});
const option = () => screen.getByRole("button", { name: /^本机/ });
const dialog = () => screen.getByRole("dialog");
const gone = () => document.querySelector("[data-quick-gone]");
const elsewhere = (id: string) =>
	act(() => notificationsStore.getState().onResolved([id], Date.now()));
const press = (key: string, init: KeyboardEventInit = {}) => {
	const code = /^\d$/.test(key) ? `Digit${key}` : key;
	fireEvent.keyDown(document.activeElement ?? dialog(), { key, code, ...init });
	fireEvent.keyUp(document.activeElement ?? dialog(), { key, code });
};
/** 刚出现的审批先不接点击（上一张的按钮正好换到手指下面）：把时间拨过去 */
const ripe = () =>
	vi.spyOn(performance, "now").mockReturnValue(performance.now() + 1000);
/** 提交是异步的：留出请求发出的时间再断言没有发 */
const settle = () => act(() => new Promise((r) => setTimeout(r, 30)));
/** 真的鼠标 / 触屏点按（`detail` 为连击次数；键盘与读屏的激活为 0） */
const tap = (el: Element, detail = 1) => {
	fireEvent.pointerDown(el);
	fireEvent.click(el, { detail });
};

describe("快答浮层", () => {
	it("另一端答掉当前一条：原处说明、不换成下一张审批，按键与点击都不提交；点「下一件」后才能作答", async () => {
		const focus = vi.spyOn(realtime, "focus");
		mount();
		act(() => openQuickAnswer());
		// 等得最久的在前
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:a");
		expect(dialog()).toHaveTextContent("第 1 / 2 件");
		const oldYes = option();
		// 手机先答了 a：WS notifications.resolved 先到，线程状态还没变
		elsewhere("n-a");
		expect(card()).toBeNull();
		expect(gone()).toHaveTextContent("线程 a");
		expect(gone()).toHaveTextContent("这件不用答了");
		press("1");
		press("Enter");
		press("1", { repeat: true });
		fireEvent.click(oldYes, { detail: 1 });
		await settle();
		// 晚几秒再按也一样：不靠冷却时间
		vi.spyOn(performance, "now").mockReturnValue(performance.now() + 60_000);
		vi.spyOn(Date, "now").mockReturnValue(NOW + 60_000);
		press("1");
		await settle();
		expect(answers).toEqual([]);
		expect(gone()).not.toBeNull();
		// 预览不发 focus、不标已读，不切路由
		expect(focus).not.toHaveBeenCalled();
		expect(reads).toBe(0);
		expect(screen.getByTestId("where")).toHaveTextContent("/inbox");

		tap(screen.getByRole("button", { name: "下一件" }));
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:b");
		// 只剩这一件：不写第几件，也没有「先跳过」
		expect(dialog()).not.toHaveTextContent("第 1");
		expect(screen.queryByRole("button", { name: "先跳过" })).toBeNull();
		press("1");
		await waitFor(() => expect(answers).toEqual(["n-b"]));
	});

	it("线程离开等你状态（撤回、过期）同样不换卡；连续几张都在别处被答掉，一直停在说明上", async () => {
		indexStore.getState().setAll([th("a", 20), th("b", 9), th("c", 5)], 1);
		notificationsStore.setState({
			items: [
				input("n-c", "c", 5),
				input("n-b", "b", 9),
				input("n-a", "a", 20),
			],
			loaded: true,
		});
		mount();
		act(() => openQuickAnswer());
		act(() =>
			indexStore
				.getState()
				.patch([{ ...th("a", 20), state: "working" }], [], 2),
		);
		press("1");
		elsewhere("n-b");
		press("1");
		expect(gone()).toHaveTextContent("线程 a");
		tap(screen.getByRole("button", { name: "下一件" }));
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:c");
		elsewhere("n-c");
		press("1");
		await settle();
		expect(gone()).toHaveTextContent("线程 c");
		expect(screen.queryByRole("button", { name: "下一件" })).toBeNull();
		expect(answers).toEqual([]);
	});

	it.each([
		["nothing_left", "别处已经清完了"],
		["answered", "在别处答过了"],
		["expired", "过了时间，这件作废了"],
		[undefined, "这件不用答了"],
	] as const)("别处没了，原因 %s：写「%s」，晚到也换上", (why, text) => {
		mount();
		act(() => openQuickAnswer());
		elsewhere("n-a");
		expect(gone()).toHaveTextContent("这件不用答了");
		act(() =>
			notificationsStore.getState().onResolved(["n-a"], Date.now(), why),
		);
		expect(gone()).toHaveTextContent(text);
	});

	it("断线时别处已答，重连只补拉通知也在原卡说明原因", async () => {
		const { unmount } = mount();
		act(() => openQuickAnswer());
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:a");
		await act(() => notificationsStore.getState().load());
		await waitFor(() => expect(gone()).toHaveTextContent("线程 a"));
		expect(gone()).toHaveTextContent("在别处答过了");
		unmount();
	});

	it("作答得到 409（别处先答了）：不自动换卡，接着按也不提交", async () => {
		resolved = true;
		mount();
		act(() => openQuickAnswer());
		press("1");
		await waitFor(() => expect(gone()).toHaveTextContent("线程 a"));
		press("1");
		await settle();
		expect(answers).toEqual(["n-a"]);
	});

	it("服务端晚一步才认出是提问：原处从「打开对话」换成选项，焦点不丢；刚换上的不接点击", async () => {
		const full = { ...input("n-a", "a", 20), readAt: undefined };
		const { quickAnswer: _q, readAt: _r, ...bare } = full;
		notificationsStore.setState({ items: [bare], loaded: true, unread: 1 });
		mount();
		act(() => openQuickAnswer());
		const go = within(dialog()).getByRole("button", { name: /打开对话/ });
		go.focus();
		act(() =>
			notificationsStore.getState().onNotification({
				...bare,
				quickAnswer: full.quickAnswer,
			}),
		);
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:a");
		expect(option()).toBeVisible();
		expect(dialog()).toHaveFocus();
		// 本来要点「打开对话」的那一下、那一下回车
		tap(option());
		press("1");
		await settle();
		expect(answers).toEqual([]);
		ripe();
		press("1");
		await waitFor(() => expect(answers).toEqual(["n-a"]));
	});

	it("同一条内容没变又来一次：写到一半的字、焦点都在", () => {
		const n = input("n-a", "a", 20);
		notificationsStore.setState({ items: [n], loaded: true });
		mount();
		act(() => openQuickAnswer());
		fireEvent.click(screen.getByRole("button", { name: "说别的" }));
		const box = within(dialog()).getByRole("textbox");
		box.focus();
		fireEvent.change(box, { target: { value: "写到一半" } });
		act(() => notificationsStore.getState().onNotification({ ...n }));
		expect(within(dialog()).getByRole("textbox")).toBe(box);
		expect(box).toHaveFocus();
		expect(box).toHaveValue("写到一半");
	});

	it("连答两件：外沿那条是刚答的；撤回它就回到那件，再前一件还来得及就轮到它", async () => {
		held = new Map();
		indexStore.getState().setAll([th("a", 20), th("b", 9), th("c", 5)], 1);
		notificationsStore.setState({
			items: [
				input("n-c", "c", 5),
				input("n-b", "b", 9),
				input("n-a", "a", 20),
			],
			loaded: true,
		});
		// 时间停住：三秒不会在用例跑到一半时过完
		vi.spyOn(Date, "now").mockReturnValue(NOW);
		mount();
		act(() => openQuickAnswer());
		const prev = () => document.querySelector("[data-quick-prev]");
		const undo = () =>
			fireEvent.click(within(dialog()).getByRole("button", { name: /撤回/ }));
		press("1");
		await shows("thread:b");
		expect(prev()).toHaveTextContent("你选了：本机");
		press("2");
		await shows("thread:c");
		expect(prev()).toHaveTextContent("你选了：服务器");

		undo();
		await shows("thread:b");
		expect(prev()).toHaveTextContent("你选了：本机");
		expect(dialog()).toHaveTextContent("第 2 ");
		// 连点的第二下不会把再前一件也撤回来
		undo();
		await ripe();
		expect(dialog()).toHaveTextContent("第 2 ");
		undo();
		await shows("thread:a");
		expect(prev()).toBeNull();
		expect(dialog()).toHaveTextContent("第 1 ");
		// 没有一件走了直接作答
		expect(answers).toEqual([]);
	});

	it("同一线程来了新的审批：不顶掉正在看的那张，答的是原来那条", async () => {
		mount();
		act(() => openQuickAnswer());
		act(() =>
			notificationsStore.setState((s) => ({
				items: [
					{
						...input("n-a2", "a", 0),
						quickAnswer: {
							...input("n-a2", "a", 0).quickAnswer,
							question: "允许 rm -rf？",
						},
					},
					...s.items,
				],
			})),
		);
		expect(dialog()).not.toHaveTextContent("rm -rf");
		press("1");
		await waitFor(() => expect(answers).toEqual(["n-a"]));
	});

	it("换卡前按下、换卡后松开的点按不算点在新卡上", async () => {
		const release = delayAnswer();
		mount();
		act(() => openQuickAnswer());
		press("1");
		await waitFor(() => expect(answers).toEqual(["n-a"]));
		// 手指已按在浮层上，这时上一张的回执到了、换成 b
		fireEvent.pointerDown(dialog());
		await act(async () => release());
		await shows("thread:b");
		fireEvent.click(option(), { detail: 1 });
		await settle();
		expect(answers).toEqual(["n-a"]);
		tap(option());
		await waitFor(() => expect(answers).toEqual(["n-a", "n-b"]));
	});

	it("双击「下一件」：第二下落在新卡的选项上也不作答", async () => {
		mount();
		act(() => openQuickAnswer());
		elsewhere("n-a");
		tap(screen.getByRole("button", { name: "下一件" }), 1);
		tap(option(), 2);
		await settle();
		expect(answers).toEqual([]);
		tap(option(), 1);
		await waitFor(() => expect(answers).toEqual(["n-b"]));
	});

	it("按着时卡被别处答掉，松开落在遮罩上：浮层不关", () => {
		mount();
		act(() => openQuickAnswer());
		fireEvent.pointerDown(option());
		elsewhere("n-a");
		const scrim = dialog().parentElement?.firstElementChild as HTMLElement;
		fireEvent.click(scrim, { detail: 1 });
		expect(gone()).not.toBeNull();
		tap(scrim);
		expect(screen.queryByRole("dialog")).toBeNull();
	});

	it("浮层开着时本页来了文字提问：焦点不被抢走，数字键答的仍是浮层里的卡", async () => {
		const req: ExtensionUiRequestOf<"input"> = {
			type: "extension_ui_request",
			id: "ui-1",
			method: "input",
			title: "部署到哪",
		};
		const { unmount } = mount();
		act(() => openQuickAnswer());
		const overlay = dialog();
		const page = render(<UiRequestCard threadId="T-ui" req={req} queued={0} />);
		expect(document.activeElement).toBe(overlay);
		press("1");
		await waitFor(() => expect(answers).toEqual(["n-a"]));
		page.unmount();
		unmount();
	});

	it.each(["本地先到", "跨轮回执", "服务端先到"])(
		"客户端快一分钟，%s：旧回答不压掉下一轮等待，解决时间以服务端为准",
		async (order) => {
			vi.spyOn(Date, "now").mockReturnValue(NOW + 60_000);
			const release = delayAnswer();
			document.title = "Oryn";
			const { unmount } = mount();
			act(() => openQuickAnswer());
			fireEvent.keyDown(dialog(), { key: "1", code: "Digit1" });
			await waitFor(() => expect(answers).toEqual(["n-a"]));

			const confirm = () =>
				act(() => notificationsStore.getState().onResolved(["n-a"], NOW));
			const next = () =>
				act(() =>
					indexStore.getState().upsertThread({
						...th("a", 0),
						stateChangedAt: NOW + 1000,
						updatedAt: NOW + 1000,
					}),
				);
			if (order === "服务端先到") confirm();
			if (order === "跨轮回执") next();
			await act(async () => release());
			const note = () =>
				notificationsStore.getState().items.find((n) => n.id === "n-a");
			await waitFor(() => expect(note()?.quickAnswer).toBeUndefined());
			if (order !== "跨轮回执") {
				expect(document.title).toBe("(1) Oryn");
				next();
			}
			// 新通知还没到，仍须有进入线程处理的入口。
			expect(document.title).toBe("(2) Oryn");
			if (order !== "服务端先到") confirm();
			expect(note()?.resolvedAt).toBe(NOW);
			expect(document.title).toBe("(2) Oryn");
			unmount();
		},
	);

	it("数字键作答，答完显示下一件；上一张卡按着的键不落到新卡，松开后才接受", async () => {
		mount();
		act(() => openQuickAnswer());
		const el = dialog();
		fireEvent.keyDown(el, { key: "1", code: "Digit1" });
		await shows("thread:b");
		expect(answers).toEqual(["n-a"]);
		// 还没松开：再来一次按下（含自动重复）都不算
		fireEvent.keyDown(dialog(), { key: "1", code: "Digit1" });
		fireEvent.keyDown(dialog(), { key: "1", code: "Digit1", repeat: true });
		// 提交是异步的：留出请求发出的时间再断言
		await act(() => new Promise((r) => setTimeout(r, 30)));
		expect(answers).toEqual(["n-a"]);
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:b");
		fireEvent.keyUp(dialog(), { key: "1", code: "Digit1" });
		fireEvent.keyDown(dialog(), { key: "2", code: "Digit2" });
		await waitFor(() => expect(answers).toEqual(["n-a", "n-b"]));
	});

	/** 只有「是 / 否」的一件：审批、确认 */
	const decide = (high = false) =>
		notificationsStore.setState({
			items: [
				{
					...input("n-a", "a", 20),
					quickAnswer: {
						question: "发布这一版",
						...(high ? { high } : {}),
						options: [
							{ i: 0, label: "Yes", role: "yes" },
							{ i: 1, label: "No", role: "no" },
						],
					},
				},
				input("n-b", "b", 5),
			],
			loaded: true,
		});

	it("输入法组字中的回车不响应；普通回车就是主要的那个按钮，点一次", async () => {
		decide();
		mount();
		act(() => openQuickAnswer());
		fireEvent.keyDown(dialog(), { key: "Enter", isComposing: true });
		fireEvent.keyDown(dialog(), { key: "Enter", keyCode: 229 });
		await settle();
		expect(answers).toEqual([]);
		ripe();
		press("Enter");
		await waitFor(() => expect(answers).toEqual(["n-a"]));
		await waitFor(() => expect(dialog()).toHaveTextContent("允许了"));
		// 停着给人看结果的时候再按，不会再交一次
		press("Enter");
		await shows("thread:b");
		expect(answers).toEqual(["n-a"]);
	});

	it("自己写一句：拼音组字时按回车是上屏，不发出去；写完再按才发，只发一次", async () => {
		mount();
		act(() => openQuickAnswer());
		ripe();
		tap(screen.getByRole("button", { name: "说别的" }));
		const box = await screen.findByRole("textbox", { name: "说别的" });
		fireEvent.compositionStart(box);
		fireEvent.change(box, { target: { value: "xian fang" } });
		fireEvent.keyDown(box, { key: "Enter", isComposing: true, keyCode: 229 });
		fireEvent.compositionEnd(box);
		fireEvent.change(box, { target: { value: "先放着" } });
		// WebKit 在上屏之后还会补发一次
		fireEvent.keyDown(box, { key: "Enter", keyCode: 229 });
		await settle();
		expect(answers).toEqual([]);
		expect(box).toHaveValue("先放着");
		await waitFor(() => {
			fireEvent.keyDown(box, { key: "Enter", keyCode: 13 });
			expect(answers).toEqual(["n-a"]);
		});
		fireEvent.keyDown(box, { key: "Enter", keyCode: 13 });
		await settle();
		expect(answers).toEqual(["n-a"]);
	});

	it("高风险点两次：第一下只变字，紧接着的第二下不算，回车怎么按都不批准", async () => {
		decide(true);
		mount();
		act(() => openQuickAnswer());
		const t0 = performance.now();
		const clock = vi.spyOn(performance, "now").mockReturnValue(t0 + 1000);
		const yes = () =>
			document.querySelector('[data-approval="approve"]') as HTMLElement;
		press("Enter");
		tap(yes());
		expect(yes()).toHaveAttribute("data-twice", "amber");
		clock.mockReturnValue(t0 + 1200);
		tap(yes());
		await settle();
		expect(answers).toEqual([]);
		// 焦点在按钮上时，浏览器会把回车当点击：要拦下
		clock.mockReturnValue(t0 + 2200);
		yes().focus();
		expect(fireEvent.keyDown(yes(), { key: "Enter", code: "Enter" })).toBe(
			false,
		);
		await settle();
		expect(answers).toEqual([]);
		tap(yes());
		await waitFor(() => expect(answers).toEqual(["n-a"]));
	});

	it("工作线程的桌面请求（登录）只给「去桌面上操作」：数字键与按钮都不能替用户点「完成」", async () => {
		indexStore.getState().setAll([th("a", 20)], 1);
		notificationsStore.setState({
			items: [{ ...input("n-a", "a", 20), quickAnswer: DESKTOP_QUICK }],
			loaded: true,
		});
		mount();
		act(() => openQuickAnswer());
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:a");
		expect(document.querySelector("[data-ask-option]")).toBeNull();
		expect(screen.queryByRole("button", { name: /完成/ })).toBeNull();
		fireEvent.keyDown(dialog(), { key: "1", code: "Digit1" });
		await act(() => new Promise((r) => setTimeout(r, 30)));
		expect(answers).toEqual([]);
		fireEvent.click(screen.getByRole("button", { name: /去桌面上操作/ }));
		expect(screen.getByTestId("where")).toHaveTextContent("/t/a");
	});

	it("Bot 的桌面请求（不论卡的种类）只给去它的电脑，普通 Bot 提问照常数字键作答", async () => {
		indexStore.getState().setAll([], 1);
		notificationsStore.setState({ items: [], loaded: true });
		const ask = (
			id: string,
			min: number,
			p: Partial<Schemas["AttentionWaiting"]>,
		) =>
			({
				kind: "ask",
				botId: "bot_primary",
				threadId: `bt-${id}`,
				requestId: `req-${id}`,
				notificationId: `n-${id}`,
				title: `Bot 提问 ${id}`,
				summary: "",
				createdAt: NOW - min * 60_000,
				...p,
			}) satisfies Schemas["AttentionWaiting"];
		waiting = [
			ask("desk", 30, { kind: "desktop_ask", quickAnswer: DESKTOP_QUICK }),
			// 种类是普通提问，内容却是桌面请求的格式
			ask("desk2", 20, { quickAnswer: DESKTOP_QUICK }),
			ask("plain", 10, {
				quickAnswer: {
					question: "继续吗",
					options: [
						{ i: 0, label: "继续" },
						{ i: 1, label: "停下" },
					],
				},
			}),
		];
		mount();
		await waitFor(() => expect(document.title).toBe("(3) Oryn"));
		act(() => openQuickAnswer());
		for (const key of ["desktop_ask:req-desk", "ask:req-desk2"]) {
			expect(card()?.getAttribute("data-quick-card")).toBe(key);
			expect(document.querySelector("[data-ask-option]")).toBeNull();
			fireEvent.keyDown(dialog(), { key: "1", code: "Digit1" });
			fireEvent.keyUp(dialog(), { key: "1", code: "Digit1" });
			fireEvent.click(screen.getByRole("button", { name: "先跳过" }));
		}
		expect(card()?.getAttribute("data-quick-card")).toBe("ask:req-plain");
		fireEvent.keyDown(dialog(), { key: "1", code: "Digit1" });
		await waitFor(() => expect(answers).toEqual(["n-plain"]));
	});

	it("助手的确认卡：批准前看得到时间和提示词全文；接口请求收在「详情」；看不全的写明，认不出的照原文", async () => {
		indexStore.getState().setAll([], 1);
		notificationsStore.setState({ items: [], unread: 0 });
		const long = Array.from({ length: 60 }, (_, i) => `第 ${i} 行`).join("\n");
		const confirm = (id: string, min: number, card?: object) =>
			({
				kind: "confirm",
				botId: "bot_primary",
				threadId: `bt-${id}`,
				confirmationId: `cfm_${id}`,
				requestId: `cfm_${id}`,
				notificationId: `n-${id}`,
				title: `Do ${id}?`,
				summary: `The assistant wants to ${id}.`,
				createdAt: NOW - min * 60_000,
				quickAnswer: {
					question: `Do ${id}?\nThe assistant wants to ${id}.`,
					partial: true,
					options: [
						{ i: 0, label: "Yes", role: "yes" },
						{ i: 1, label: "No", role: "no" },
					],
				},
				request: {
					type: "extension_ui_request",
					id: `cfm_${id}`,
					method: "confirm",
					title: `Do ${id}?`,
					message: `The assistant wants to ${id}.`,
					...(card ? { oryn: { action: id, card } } : {}),
				},
			}) as unknown as Schemas["AttentionWaiting"];
		const at = Date.parse("2027-01-02T09:30:00Z");
		waiting = [
			confirm("create", 30, {
				kind: "schedule_create",
				object: "检查备份",
				at,
				params: long,
			}),
			confirm("delete", 20, {
				kind: "api_call",
				object: "删除线程 · 旧清单 (T-0193a1b2-0000)",
				facts: [
					{ key: "request", value: "DELETE /api/v1/threads/T-0193a1b2-0000" },
				],
				paramsTruncated: true,
			}),
			confirm("other", 10),
			// 卡面没有编号，只在原文里：同名的两条靠它分辨
			confirm("drop (sch_A)", 9, {
				kind: "schedule_delete",
				object: "检查备份",
				repeat: "0 9 * * *",
			}),
			// 以后新增、这版还不认识的种类
			confirm("future (id_9)", 8, { kind: "brand_new", object: "东西" }),
		];
		mount();
		await waitFor(() => expect(document.title).toBe("(5) Oryn"));
		act(() => openQuickAnswer());
		const title = () => card()?.querySelector("h3")?.textContent;
		const cut = () => document.querySelector("[data-ask-incomplete]");
		const skip = () =>
			fireEvent.click(screen.getByRole("button", { name: "先跳过" }));
		expect(title()).toBe("新建定时「检查备份」");
		const [day, time] = [formatDateTime(at), /\d{1,2}:\d{2}/];
		expect(card()).toHaveTextContent(time.exec(day)?.[0] ?? "没有时间");
		expect(card()).toHaveTextContent("第 59 行");
		expect(card()).not.toHaveTextContent(/The assistant wants|Do create/);
		expect(cut()).toBeNull();
		skip();
		expect(title()).toBe("删除线程 · 旧清单");
		expect(card()).not.toHaveTextContent("DELETE /api");
		fireEvent.click(screen.getByRole("button", { name: "详情" }));
		expect(card()).toHaveTextContent("DELETE /api/v1/threads/T-0193a1b2-0000");
		// 对话以外照样能批，只写明内容不完整
		expect(cut()).not.toBeNull();
		expect(document.querySelector('[data-approval="approve"]')).toBeEnabled();
		skip();
		expect(card()).toHaveTextContent("The assistant wants to other.");
		skip();
		expect(title()).toBe("删除定时「检查备份」");
		expect(card()).toHaveTextContent("删了找不回来");
		skip();
		expect(card()).toHaveTextContent("The assistant wants to future (id_9).");
	});

	it("同一线程两个待答请求，另一端答掉新的那个：线程不出列，点「下一件」后作答旧的那个", async () => {
		indexStore.getState().setAll([th("a", 20)], 1);
		notificationsStore.setState({
			items: [input("n-a2", "a", 5), input("n-a1", "a", 20)],
			loaded: true,
		});
		mount();
		act(() => openQuickAnswer());
		elsewhere("n-a2");
		press("1");
		expect(card()).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "下一件" }));
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:a");
		expect(document.title).toBe("(1) Oryn");
		fireEvent.keyDown(dialog(), { key: "1", code: "Digit1" });
		await waitFor(() => expect(answers).toEqual(["n-a1"]));
		await waitFor(() => expect(document.title).toBe("Oryn"));
	});

	it("慢网络下提交后跳过再切回：仍是提交中，同一条通知不会再提交一次", async () => {
		const release = delayAnswer();
		mount();
		act(() => openQuickAnswer());
		fireEvent.keyDown(dialog(), { key: "1", code: "Digit1" });
		fireEvent.keyUp(dialog(), { key: "1", code: "Digit1" });
		await waitFor(() => expect(answers).toEqual(["n-a"]));
		const skip = () => screen.getByRole("button", { name: "先跳过" });
		fireEvent.click(skip());
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:b");
		fireEvent.click(skip());
		// 都跳过了：从列出来的里面点回 a
		tap(screen.getByRole("button", { name: /问题 a/ }));
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:a");
		// 重新挂载的卡仍显示提交中：按钮禁用，数字键与点按都不再提交
		expect(option()).toBeDisabled();
		fireEvent.keyDown(dialog(), { key: "1", code: "Digit1" });
		fireEvent.click(option());
		await act(() => new Promise((r) => setTimeout(r, 30)));
		expect(answers).toEqual(["n-a"]);
		await act(async () => release());
		await shows("thread:b");
	});

	it("长按回车批准：换卡后按着的回车（含自动重复）不落到下一张，松开后才响应", async () => {
		decide();
		notificationsStore.setState((st) => ({
			items: st.items.map((n) => ({
				...n,
				quickAnswer: st.items.find((x) => x.id === "n-a")?.quickAnswer,
			})),
		}));
		mount();
		act(() => openQuickAnswer());
		ripe();
		fireEvent.keyDown(dialog(), { key: "Enter", code: "Enter" });
		await shows("thread:b");
		expect(answers).toEqual(["n-a"]);
		fireEvent.keyDown(dialog(), { key: "Enter", code: "Enter", repeat: true });
		fireEvent.keyDown(dialog(), { key: "Enter", code: "Enter" });
		await settle();
		expect(answers).toEqual(["n-a"]);
		fireEvent.keyUp(dialog(), { key: "Enter", code: "Enter" });
		ripe();
		press("Enter");
		await waitFor(() => expect(answers).toEqual(["n-a", "n-b"]));
	});

	it("Tab 在浮层内循环，不跑到页面上的草稿框", () => {
		mount();
		act(() => openQuickAnswer());
		const all = [...dialog().querySelectorAll<HTMLElement>("button, a[href]")];
		const last = all.at(-1) as HTMLElement;
		last.focus();
		fireEvent.keyDown(last, { key: "Tab", code: "Tab" });
		expect(document.activeElement).toBe(all[0]);
		fireEvent.keyDown(all[0] as HTMLElement, {
			key: "Tab",
			code: "Tab",
			shiftKey: true,
		});
		expect(document.activeElement).toBe(last);
	});

	it("走到头：跳过的列出来，点哪件就从哪件接着答；都答完写件数", async () => {
		mount();
		act(() => openQuickAnswer());
		fireEvent.click(screen.getByRole("button", { name: "先跳过" }));
		press("1");
		await waitFor(
			() => expect(dialog()).toHaveTextContent("答了 1 件，1 件留着"),
			{ timeout: 3000 },
		);
		expect(answers).toEqual(["n-b"]);
		tap(screen.getByRole("button", { name: /问题 a/ }));
		await shows("thread:a");
	});

	it("开着浮层时换了页（提示里的「打开」）：浮层关掉，不盖在新页面上", () => {
		mount();
		act(() => openQuickAnswer());
		fireEvent.click(screen.getByText("换页"));
		expect(screen.getByTestId("where")).toHaveTextContent("/stats");
		expect(screen.queryByRole("dialog")).toBeNull();
	});

	describe("点提示里的「打开」、再取消离开确认", () => {
		let off: () => void;
		/** 浮层开着，背后有没保存的内容；点提示里的「打开」弹出确认框 */
		const ask = () => {
			off = installEditTracking();
			mount(
				<>
					<ConfirmHost />
					<ToastLayer id="toast-layer-test">
						<button type="button" onClick={() => leaveThen(i18n.t, () => {})}>
							打开
						</button>
					</ToastLayer>
				</>,
			);
			fireEvent.input(screen.getByLabelText("草稿"));
			act(() => openQuickAnswer());
			// 点过浮层里的卡：之后的连击不能接着它算
			tap(card() as Element);
			const open = screen.getByRole("button", { name: "打开" });
			act(() => open.focus());
			fireEvent.click(open);
			return within(
				screen.getByRole("dialog", { name: i18n.t("uiOpen.leaveTitle") }),
			).getByRole("button", { name: "取消" });
		};
		afterEach(() => off());

		it("Esc 取消：焦点回到浮层；按住的那次 Esc 不接着关浮层，再按一次才关", async () => {
			const cancel = ask();
			fireEvent.keyDown(cancel, { key: "Escape", code: "Escape" });
			await settle();
			expect(dialog()).toHaveAttribute("data-quick-overlay");
			expect(dialog()).toContainElement(document.activeElement as HTMLElement);
			const focused = document.activeElement as Element;
			fireEvent.keyDown(focused, {
				key: "Escape",
				code: "Escape",
				repeat: true,
			});
			expect(dialog()).toBeInTheDocument();
			press("Escape");
			expect(screen.queryByRole("dialog")).toBeNull();
		});

		it("取消后数字键作答；取消按钮上按住的回车与连点的第二下都不算到卡上", async () => {
			const cancel = ask();
			fireEvent.click(cancel, { detail: 1 });
			await settle();
			const focused = document.activeElement as Element;
			expect(dialog()).toContainElement(focused as HTMLElement);
			fireEvent.keyDown(focused, { key: "Enter", code: "Enter", repeat: true });
			tap(option(), 2);
			await settle();
			expect(answers).toEqual([]);
			expect(screen.getByTestId("where")).toHaveTextContent("/inbox");
			press("1");
			await waitFor(() => expect(answers).toEqual(["n-a"]));
		});
	});

	it("Esc 关闭并把焦点还给唤出前的元素，草稿不动", () => {
		mount();
		const draft = screen.getByLabelText("草稿");
		draft.focus();
		act(() => openQuickAnswer());
		expect(document.activeElement).toBe(dialog());
		fireEvent.keyDown(dialog(), { key: "Escape" });
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(document.activeElement).toBe(draft);
		expect(draft).toHaveValue("写到一半");
	});
});

describe("标签页标题", () => {
	it("显示等你作答的数量，清零时去掉前缀", () => {
		mount();
		expect(document.title).toBe("(2) Oryn");
		act(() => notificationsStore.getState().onResolved(["n-a"], Date.now()));
		expect(document.title).toBe("(1) Oryn");
		act(() =>
			indexStore.getState().patch([{ ...th("b", 5), state: "working" }], [], 2),
		);
		expect(document.title).toBe("Oryn");
	});
});
