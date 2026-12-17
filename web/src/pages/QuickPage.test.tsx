/**
 * 快速提问小窗：输入条发送后进入聊天段并通知壳换形态；空闲超过设定时间再唤起回到输入条（0 = 从不）；
 * 输入条 Esc 收起；小窗里的站内跳转交给主窗口、小窗回到 /quick。
 */
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type * as Queries from "../api/queries";
import type * as SpaceQueries from "../api/space-queries";
import type { QuickShowEvent } from "../lib/quick-host";
import { quickStore } from "../state/quick";
import { queryWrapper } from "../test/query";
import { QuickApp } from "./QuickPage";

const h = vi.hoisted(() => {
	const show = new Set<(e: { resetMinutes: number }) => void>();
	return {
		show,
		quickHost: {
			surface: { material: "solid", radius: 18 },
			ready: vi.fn(),
			layout: vi.fn(),
			hide: vi.fn(),
			hold: vi.fn(),
			startDrag: vi.fn(),
			openMain: vi.fn(),
			onShow: (cb: (e: { resetMinutes: number }) => void) => {
				show.add(cb);
				return () => show.delete(cb);
			},
			onHide: () => () => undefined,
		},
		create: vi.fn(),
	};
});

vi.mock("../lib/quick-host", () => ({ quickHost: h.quickHost }));
vi.mock("../realtime/socket", () => ({
	realtime: {
		connect: () => undefined,
		close: () => undefined,
		focus: () => undefined,
		subscribe: () => () => undefined,
	},
}));
vi.mock("../api/queries", async (orig) => ({
	...(await orig<typeof Queries>()),
	useMe: () => ({
		isPending: false,
		isSuccess: true,
		isError: false,
		data: { id: "u1" },
		error: null,
		refetch: vi.fn(),
	}),
}));
vi.mock("../api/language-queries", () => ({
	useLanguageSync: () => undefined,
}));
vi.mock("../api/coordinator-queries", () => ({
	useCoordinatorStatus: () => ({ data: { available: true } }),
}));
vi.mock("../api/space-queries", async (orig) => ({
	...(await orig<typeof SpaceQueries>()),
	createAssistantConversation: h.create,
}));
// 选择器与聊天段各有自己的测试：这里只看小窗怎么切换它们
vi.mock("../components/composer/RoleCapsule", () => ({
	RoleCapsule: () => null,
}));
vi.mock("./ThreadPage", () => ({
	ThreadScreen: ({ threadId }: { threadId: string }) => (
		<div data-testid="thread-screen">{threadId}</div>
	),
}));

function Where(): ReactNode {
	return <output data-testid="where">{useLocation().pathname}</output>;
}

function mount(path = "/quick") {
	const Wrapper = queryWrapper();
	return render(
		<Wrapper>
			<MemoryRouter initialEntries={[path]}>
				<QuickApp />
				<Where />
			</MemoryRouter>
		</Wrapper>,
	);
}

function showWindow(e: QuickShowEvent) {
	act(() => {
		for (const cb of h.show) cb(e);
	});
}

beforeEach(() => {
	quickStore.setState({
		threadId: null,
		draft: "",
		shown: false,
		lastActiveAt: Date.now(),
	});
});

afterEach(() => {
	vi.clearAllMocks();
});

describe("快速提问小窗", () => {
	it("就绪后告诉壳；输入后按 Enter 新建助手对话，进入聊天段并通知壳换成聊天尺寸", async () => {
		h.create.mockResolvedValue({ id: "T-new", title: "" });
		mount();
		await waitFor(() => expect(h.quickHost.ready).toHaveBeenCalled());
		const input = screen.getByPlaceholderText("问 Oryn 任何事…");
		fireEvent.change(input, { target: { value: "  明天的会几点？ " } });
		fireEvent.keyDown(input, { key: "Enter" });
		expect(await screen.findByTestId("thread-screen")).toHaveTextContent(
			"T-new",
		);
		expect(h.create).toHaveBeenCalledWith({ prompt: "明天的会几点？" });
		expect(h.quickHost.layout).toHaveBeenCalledWith("chat", 0);
		expect(quickStore.getState().draft).toBe("");
	});

	it("Shift+Enter 换行不发送；空输入不发送", () => {
		mount();
		const input = screen.getByPlaceholderText("问 Oryn 任何事…");
		fireEvent.keyDown(input, { key: "Enter" });
		fireEvent.change(input, { target: { value: "第一行" } });
		fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
		expect(h.create).not.toHaveBeenCalled();
	});

	it("闲置超过设定时间再唤起回到输入条；设成「从不」时留在对话里", () => {
		quickStore.setState({
			threadId: "T-old",
			lastActiveAt: Date.now() - 11 * 60_000,
		});
		mount();
		expect(screen.getByTestId("thread-screen")).toHaveTextContent("T-old");
		showWindow({ resetMinutes: 0 });
		expect(screen.getByTestId("thread-screen")).toBeInTheDocument();

		quickStore.setState({ lastActiveAt: Date.now() - 11 * 60_000 });
		showWindow({ resetMinutes: 30 });
		expect(screen.getByTestId("thread-screen")).toBeInTheDocument();

		quickStore.setState({ lastActiveAt: Date.now() - 11 * 60_000 });
		showWindow({ resetMinutes: 10 });
		expect(screen.queryByTestId("thread-screen")).toBeNull();
		expect(screen.getByPlaceholderText("问 Oryn 任何事…")).toBeInTheDocument();
	});

	it("输入条按 Esc 收起小窗，草稿保留", () => {
		mount();
		const input = screen.getByPlaceholderText("问 Oryn 任何事…");
		fireEvent.change(input, { target: { value: "还没写完" } });
		fireEvent.keyDown(input, { key: "Escape" });
		expect(h.quickHost.hide).toHaveBeenCalledTimes(1);
		expect(quickStore.getState().draft).toBe("还没写完");
	});

	it("站内跳转交给主窗口打开，小窗回到 /quick", async () => {
		mount("/artifacts/x?v=2");
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent("/quick"),
		);
		expect(h.quickHost.openMain).toHaveBeenCalledWith(
			"/artifacts/x?v=2",
			false,
		);
	});
});
