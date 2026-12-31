/**
 * 快答浮层（T05）与等待队列的应用级接线（T10、T19）：T60「审代码时两条线程待答、手机先答一条」——另一端作答后原处
 * 说明、不自动换卡，怎么按都不提交，点「下一条」才换；数字键作答且按键、点按都不落到新卡；输入法组字中的回车不响应；Esc 还焦点；预览不发 focus、不标已读；标题计数。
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
import { Link, MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas, Thread } from "../../api/client";
import i18n from "../../i18n";
import { formatDateTime } from "../../lib/format";
import { installEditTracking, leaveThen } from "../../lib/leave-page";
import type { ExtensionUiRequestOf } from "../../omp/types";
import { realtime } from "../../realtime/socket";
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
			options: [
				{ i: 0, label: "允许", role: "yes" },
				{ i: 1, label: "拒绝", role: "no" },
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
		if (path === "/api/v1/assistant/attention")
			return Response.json({ waiting, running: {}, upcoming: [] });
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
	waiting = [];
	answerGate = null;
	resolved = false;
	indexStore.getState().setAll([], 0);
	notificationsStore.setState({ items: [], unread: 0, toasts: [] });
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	document.title = "Oryn";
});

const card = () => document.querySelector("[data-quick-card]");
const dialog = () => screen.getByRole("dialog");
const gone = () => document.querySelector("[data-quick-gone]");
const elsewhere = (id: string) =>
	act(() => notificationsStore.getState().onResolved([id], Date.now()));
const press = (key: string, init: KeyboardEventInit = {}) => {
	const code = /^\d$/.test(key) ? `Digit${key}` : key;
	fireEvent.keyDown(document.activeElement ?? dialog(), { key, code, ...init });
	fireEvent.keyUp(document.activeElement ?? dialog(), { key, code });
};
/** 提交是异步的：留出请求发出的时间再断言没有发 */
const settle = () => act(() => new Promise((r) => setTimeout(r, 30)));
/** 真的鼠标 / 触屏点按（`detail` 为连击次数；键盘与读屏的激活为 0） */
const tap = (el: Element, detail = 1) => {
	fireEvent.pointerDown(el);
	fireEvent.click(el, { detail });
};

describe("快答浮层", () => {
	it("另一端答掉当前一条：原处说明、不换成下一张审批，按键与点击都不提交；点「下一条」后才能作答", async () => {
		const focus = vi.spyOn(realtime, "focus");
		mount();
		act(() => openQuickAnswer());
		// 等得最久的在前
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:a");
		expect(dialog()).toHaveTextContent("第 1 / 2 项");
		const oldYes = screen.getByRole("button", { name: "是" });
		// 手机先答了 a：WS notifications.resolved 先到，线程状态还没变
		elsewhere("n-a");
		expect(card()).toBeNull();
		expect(gone()).toHaveTextContent("线程 a");
		expect(gone()).toHaveTextContent("已在别处作答");
		press("1");
		press("Enter");
		press("1", { repeat: true });
		fireEvent.click(oldYes, { detail: 1 });
		expect(screen.queryByRole("button", { name: "是" })).toBeNull();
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

		tap(screen.getByRole("button", { name: "下一条" }));
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:b");
		expect(dialog()).toHaveTextContent("第 1 / 1 项");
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
		tap(screen.getByRole("button", { name: "下一条" }));
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:c");
		elsewhere("n-c");
		press("1");
		await settle();
		expect(gone()).toHaveTextContent("线程 c");
		expect(screen.queryByRole("button", { name: "下一条" })).toBeNull();
		expect(answers).toEqual([]);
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
		await waitFor(() =>
			expect(card()?.getAttribute("data-quick-card")).toBe("thread:b"),
		);
		fireEvent.click(screen.getByRole("button", { name: "是" }), { detail: 1 });
		await settle();
		expect(answers).toEqual(["n-a"]);
		tap(screen.getByRole("button", { name: "是" }));
		await waitFor(() => expect(answers).toEqual(["n-a", "n-b"]));
	});

	it("双击「下一条」：第二下落在新卡的选项上也不作答", async () => {
		mount();
		act(() => openQuickAnswer());
		elsewhere("n-a");
		tap(screen.getByRole("button", { name: "下一条" }), 1);
		tap(screen.getByRole("button", { name: "是" }), 2);
		await settle();
		expect(answers).toEqual([]);
		tap(screen.getByRole("button", { name: "是" }), 1);
		await waitFor(() => expect(answers).toEqual(["n-b"]));
	});

	it("按着时卡被别处答掉，松开落在遮罩上：浮层不关", () => {
		mount();
		act(() => openQuickAnswer());
		fireEvent.pointerDown(screen.getByRole("button", { name: "是" }));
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

	it("触屏没有数字键与 Esc：不写按键提示", () => {
		mount();
		act(() => openQuickAnswer());
		expect(dialog()).toHaveTextContent("Esc 关闭");
		cleanup();
		vi.stubGlobal("matchMedia", (q: string) => ({
			matches: q.includes("coarse"),
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));
		mount();
		act(() => openQuickAnswer());
		expect(dialog()).not.toHaveTextContent("Esc 关闭");
		expect(card()).not.toBeNull();
	});

	it("数字键作答，答完显示下一条；上一张卡按着的键不落到新卡，松开后才接受", async () => {
		mount();
		act(() => openQuickAnswer());
		const el = dialog();
		fireEvent.keyDown(el, { key: "1", code: "Digit1" });
		await waitFor(() =>
			expect(card()?.getAttribute("data-quick-card")).toBe("thread:b"),
		);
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

	it("输入法组字中的回车不响应；普通回车去处理（跳到该线程）", () => {
		mount();
		act(() => openQuickAnswer());
		fireEvent.keyDown(dialog(), { key: "Enter", isComposing: true });
		fireEvent.keyDown(dialog(), { key: "Enter", keyCode: 229 });
		expect(screen.getByTestId("where")).toHaveTextContent("/inbox");
		expect(screen.queryByRole("dialog")).not.toBeNull();
		fireEvent.keyDown(dialog(), { key: "Enter" });
		expect(screen.getByTestId("where")).toHaveTextContent("/t/a");
		expect(screen.queryByRole("dialog")).toBeNull();
	});

	it("工作线程的桌面请求（登录）只给「去电脑上操作」：数字键与按钮都不能替用户点「完成」", async () => {
		indexStore.getState().setAll([th("a", 20)], 1);
		notificationsStore.setState({
			items: [{ ...input("n-a", "a", 20), quickAnswer: DESKTOP_QUICK }],
			loaded: true,
		});
		mount();
		act(() => openQuickAnswer());
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:a");
		expect(screen.queryByRole("group")).toBeNull();
		expect(screen.queryByRole("button", { name: /完成/ })).toBeNull();
		fireEvent.keyDown(dialog(), { key: "1", code: "Digit1" });
		await act(() => new Promise((r) => setTimeout(r, 30)));
		expect(answers).toEqual([]);
		fireEvent.click(screen.getByRole("button", { name: /去电脑上操作/ }));
		expect(screen.getByTestId("where")).toHaveTextContent("/t/a");
	});

	it("Bot 的桌面请求（不论卡的种类）只给「去处理」，普通 Bot 提问照常数字键作答", async () => {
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
			expect(screen.queryByRole("group")).toBeNull();
			fireEvent.keyDown(dialog(), { key: "1", code: "Digit1" });
			fireEvent.keyUp(dialog(), { key: "1", code: "Digit1" });
			fireEvent.click(screen.getByRole("button", { name: "跳过" }));
		}
		expect(card()?.getAttribute("data-quick-card")).toBe("ask:req-plain");
		fireEvent.keyDown(dialog(), { key: "1", code: "Digit1" });
		await waitFor(() => expect(answers).toEqual(["n-plain"]));
	});

	it("助手的确认卡：标题和首页同一句；批准前看得到时间、请求、提示词全文；卡面没写全的附原文，认不出的照原文", async () => {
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
		const partial = () => document.querySelector("[data-quick-partial]");
		expect(screen.getByRole("heading")).toHaveTextContent(
			"新建定时「检查备份」",
		);
		// 弹窗标题已写要建哪个定时，正文只留时间
		expect(
			screen.getByText(`${formatDateTime(at)} 运行一次`),
		).toBeInTheDocument();
		expect(card()).toHaveTextContent("第 59 行");
		expect(card()).not.toHaveTextContent(/The assistant wants|Do create/);
		expect(partial()).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "跳过" }));
		expect(screen.getByRole("heading").textContent).toBe("删除线程 · 旧清单");
		expect(card()).toHaveTextContent("DELETE /api/v1/threads/T-0193a1b2-0000");
		expect(partial()).not.toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "跳过" }));
		expect(card()).toHaveTextContent("The assistant wants to other.");
		expect(partial()).not.toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "跳过" }));
		expect(screen.getByRole("heading")).toHaveTextContent(
			"删除定时「检查备份」",
		);
		expect(card()).toHaveTextContent("The assistant wants to drop (sch_A).");
		expect(card()).not.toHaveTextContent("Do drop");
		fireEvent.click(screen.getByRole("button", { name: "跳过" }));
		expect(card()).toHaveTextContent("The assistant wants to future (id_9).");
	});

	it("同一线程两个待答请求，另一端答掉新的那个：线程不出列，点「下一条」后作答旧的那个", async () => {
		indexStore.getState().setAll([th("a", 20)], 1);
		notificationsStore.setState({
			items: [input("n-a2", "a", 5), input("n-a1", "a", 20)],
			loaded: true,
		});
		mount();
		act(() => openQuickAnswer());
		expect(dialog()).toHaveTextContent("第 1 / 1 项");
		elsewhere("n-a2");
		press("1");
		expect(card()).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "下一条" }));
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
		const skip = () => screen.getByRole("button", { name: "跳过" });
		fireEvent.click(skip());
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:b");
		fireEvent.click(skip());
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:a");
		// 重新挂载的卡仍显示提交中：按钮禁用，数字键与点按都不再提交
		expect(screen.getByRole("button", { name: "是" })).toHaveAttribute(
			"aria-busy",
			"true",
		);
		fireEvent.keyDown(dialog(), { key: "1", code: "Digit1" });
		fireEvent.click(screen.getByRole("button", { name: "是" }));
		await act(() => new Promise((r) => setTimeout(r, 30)));
		expect(answers).toEqual(["n-a"]);
		await act(async () => release());
		await waitFor(() =>
			expect(card()?.getAttribute("data-quick-card")).toBe("thread:b"),
		);
	});

	it("长按回车作答：换卡后按着的回车（含自动重复）不打开下一张卡，也不激活新卡的按钮；松开后才响应", async () => {
		mount();
		act(() => openQuickAnswer());
		const yes = screen.getByRole("button", { name: "是" });
		yes.focus();
		// 回车在按钮上：浏览器的键盘激活即点击
		expect(fireEvent.keyDown(yes, { key: "Enter", code: "Enter" })).toBe(true);
		fireEvent.click(yes);
		await waitFor(() =>
			expect(card()?.getAttribute("data-quick-card")).toBe("thread:b"),
		);
		expect(answers).toEqual(["n-a"]);
		// 焦点回到浮层，回车还按着
		fireEvent.keyDown(dialog(), { key: "Enter", code: "Enter", repeat: true });
		fireEvent.keyDown(dialog(), { key: "Enter", code: "Enter" });
		expect(screen.getByTestId("where")).toHaveTextContent("/inbox");
		const yesB = screen.getByRole("button", { name: "是" });
		expect(
			fireEvent.keyDown(yesB, { key: "Enter", code: "Enter", repeat: true }),
		).toBe(false);
		fireEvent.keyUp(dialog(), { key: "Enter", code: "Enter" });
		fireEvent.keyDown(dialog(), { key: "Enter", code: "Enter" });
		expect(screen.getByTestId("where")).toHaveTextContent("/t/b");
	});

	it("长审批：问题正文在独立的可聚焦滚动区里，选项与底部操作不在其中；Tab 在浮层内循环", () => {
		const long = Array.from({ length: 80 }, (_, i) => `rm -rf /tmp/x${i}`).join(
			"\n",
		);
		notificationsStore.setState({
			items: [
				{
					...input("n-a", "a", 20),
					quickAnswer: { ...input("n-a", "a", 20).quickAnswer, question: long },
				},
				input("n-b", "b", 5),
			],
			loaded: true,
		});
		mount();
		act(() => openQuickAnswer());
		const scroller = document.querySelector<HTMLElement>("[data-quick-scroll]");
		expect(scroller?.textContent).toContain("rm -rf /tmp/x79");
		expect(scroller?.tabIndex).toBe(0);
		const group = screen.getByRole("group");
		expect(scroller?.contains(group)).toBe(false);
		const go = screen.getByRole("button", { name: /去处理/ });
		expect(scroller?.contains(go)).toBe(false);
		// 最后一个可聚焦元素上按 Tab 回到浮层里的第一个，不跑到页面上的草稿框
		go.focus();
		fireEvent.keyDown(go, { key: "Tab", code: "Tab" });
		expect(dialog().contains(document.activeElement)).toBe(true);
		expect(document.activeElement).not.toBe(go);
		fireEvent.keyDown(document.activeElement as HTMLElement, {
			key: "Tab",
			code: "Tab",
			shiftKey: true,
		});
		expect(document.activeElement).toBe(go);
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
			tap(screen.getByRole("button", { name: "是" }), 2);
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
