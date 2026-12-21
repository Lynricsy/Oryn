/**
 * 快答浮层（T05）与等待队列的应用级接线（T10、T19）：T60「审代码时两条线程待答、手机先答一条」——另一端作答即时撤卡、
 * 浮层不替它调答题接口；数字键作答且按键不落到新卡；输入法组字中的回车不响应；Esc 还焦点；预览不发 focus、不标已读；标题计数。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas, Thread } from "../../api/client";
import { realtime } from "../../realtime/socket";
import { notificationsStore } from "../../state/notifications";
import { indexStore } from "../../state/stores";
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

function Where() {
	return <span data-testid="where">{useLocation().pathname}</span>;
}

function mount() {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/inbox"]}>
				<input aria-label="草稿" defaultValue="写到一半" />
				<Routes>
					<Route path="*" element={<Where />} />
				</Routes>
				<QuickAnswerHost />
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
			return Response.json({ threadId: "x" });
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
	indexStore.getState().setAll([], 0);
	notificationsStore.setState({ items: [], unread: 0, toasts: [] });
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	document.title = "Oryn";
});

const card = () => document.querySelector("[data-quick-card]");
const dialog = () => screen.getByRole("dialog");

describe("快答浮层", () => {
	it("另一端答掉当前一条：即时撤卡、显示下一条，浮层不调答题接口；预览不发 focus、不标已读", async () => {
		const focus = vi.spyOn(realtime, "focus");
		mount();
		act(() => openQuickAnswer());
		// 等得最久的在前
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:a");
		expect(dialog()).toHaveTextContent("第 1 / 2 项");
		// 手机先答了 a：WS notifications.resolved 先到，线程状态还没变
		act(() => notificationsStore.getState().onResolved(["n-a"], Date.now()));
		expect(card()?.getAttribute("data-quick-card")).toBe("thread:b");
		expect(dialog()).toHaveTextContent("第 1 / 1 项");
		expect(answers).toEqual([]);
		expect(focus).not.toHaveBeenCalled();
		expect(reads).toBe(0);
		// 不切路由
		expect(screen.getByTestId("where")).toHaveTextContent("/inbox");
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
