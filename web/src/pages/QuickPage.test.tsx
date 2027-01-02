/**
 * 快速提问小窗：输入条发送后进入聊天段并通知壳换形态；空闲超过设定时间再唤起回到输入条（0 = 从不）；
 * 输入条 Esc 收起；聊天段单击 Esc 收起但让出双击 Esc（中断 / 回退）、Ctrl/⌘+N 开新对话；
 * 小窗里的站内跳转交给主窗口、小窗回到 /quick。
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
import type * as IdentityQueries from "../api/identity-queries";
import type * as Queries from "../api/queries";
import type * as SpaceQueries from "../api/space-queries";
import { DOUBLE_ESC_MS, setSendKey } from "../lib/composer";
import { pushModal } from "../lib/modal";
import type { QuickShowEvent } from "../lib/quick-host";
import {
	getComposerDraft,
	resetComposerDrafts,
	takeComposerFiles,
} from "../state/composer-drafts";
import { quickStore } from "../state/quick";
import { connectionStore } from "../state/stores";
import { toastsStore } from "../state/toasts";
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
		connect: vi.fn(),
		refetch: vi.fn(),
	};
});

vi.mock("../lib/quick-host", () => ({ quickHost: h.quickHost }));
vi.mock("../realtime/socket", () => ({
	realtime: {
		connect: h.connect,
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
		refetch: h.refetch,
	}),
}));
vi.mock("../api/identity-queries", async (orig) => ({
	...(await orig<typeof IdentityQueries>()),
	useAssistantIdentity: () => ({ name: "Cyrene", avatar: {} }),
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

/** 输入条的输入框（可访问名即占位的文字版）。 */
function quickInput(): HTMLElement {
	return screen.getByRole("textbox", { name: "问 Cyrene 任何事…" });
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
	connectionStore.setState({ status: "idle" });
});

describe("快速提问小窗", () => {
	it("空输入框叠出「问 ◉ 助手名 任何事…」占位，有内容时收起", () => {
		mount();
		const hint = screen.getByTestId("quick-placeholder");
		expect(hint).toHaveTextContent("问Cyrene任何事…");
		fireEvent.change(quickInput(), { target: { value: " " } });
		expect(screen.queryByTestId("quick-placeholder")).toBeNull();
	});

	it("就绪后告诉壳；输入后按 Enter 新建助手对话，进入聊天段并通知壳换成聊天尺寸", async () => {
		h.create.mockResolvedValue({ id: "T-new", title: "" });
		mount();
		await waitFor(() => expect(h.quickHost.ready).toHaveBeenCalled());
		const input = quickInput();
		fireEvent.change(input, { target: { value: "  明天的会几点？ " } });
		fireEvent.keyDown(input, { key: "Enter" });
		expect(await screen.findByTestId("thread-screen")).toHaveTextContent(
			"T-new",
		);
		expect(h.create).toHaveBeenCalledWith({ prompt: "明天的会几点？" });
		expect(h.quickHost.layout).toHaveBeenCalledWith("chat", 0);
		expect(quickStore.getState().draft).toBe("");
	});

	it("发送键设成 Ctrl/⌘+回车：回车只换行，Ctrl+回车才发；选词的回车不发", async () => {
		h.create.mockResolvedValue({ id: "T-new", title: "" });
		act(() => setSendKey("mod"));
		mount();
		const input = quickInput();
		fireEvent.change(input, { target: { value: "会几点？" } });
		expect(fireEvent.keyDown(input, { key: "Enter" })).toBe(true);
		fireEvent.keyDown(input, {
			key: "Enter",
			ctrlKey: true,
			isComposing: true,
		});
		expect(h.create).not.toHaveBeenCalled();
		expect(screen.getByRole("button", { name: "发送" })).toHaveAttribute(
			"title",
			"发送 · Ctrl+Enter",
		);
		fireEvent.keyDown(input, { key: "Enter", ctrlKey: true });
		await screen.findByTestId("thread-screen");
		act(() => setSendKey("enter"));
	});

	it.each([
		["在末尾接着打", ["会几点？还有地点"], "还有地点", 0],
		["重打一模一样的", ["会", "", "会几点？"], "会几点？", 0],
		["改了中间", ["会议几点？"], "会议几点？", 1],
	])(
		"新建对话途中%s：带进新对话的输入框",
		async (_name, edits, left, hints) => {
			toastsStore.setState({ toasts: [] });
			let created: (v: unknown) => void = () => undefined;
			h.create.mockReturnValue(
				new Promise((r) => {
					created = r;
				}),
			);
			mount();
			fireEvent.change(quickInput(), { target: { value: "会几点？" } });
			fireEvent.keyDown(quickInput(), { key: "Enter" });
			for (const value of edits)
				fireEvent.change(quickInput(), { target: { value } });
			await act(async () => created({ id: "T-new", title: "" }));
			await screen.findByTestId("thread-screen");
			expect(h.create.mock.calls).toEqual([[{ prompt: "会几点？" }]]);
			expect(getComposerDraft("T-new").text).toBe(left);
			expect(quickStore.getState().draft).toBe("");
			expect(toastsStore.getState().toasts).toHaveLength(hints);
			resetComposerDrafts();
		},
	);

	it("新建对话途中加的附件：原消息不带它，进新对话的附件条", async () => {
		let created: (v: unknown) => void = () => undefined;
		h.create.mockReturnValue(
			new Promise((r) => {
				created = r;
			}),
		);
		mount();
		fireEvent.change(quickInput(), { target: { value: "会几点？" } });
		fireEvent.keyDown(quickInput(), { key: "Enter" });
		fireEvent.change(screen.getByTestId("attach-file-input"), {
			target: { files: [new File(["x"], "b.txt")] },
		});
		await screen.findByText("b.txt");
		await act(async () => created({ id: "T-new", title: "" }));
		await screen.findByTestId("thread-screen");
		expect(h.create.mock.calls).toEqual([[{ prompt: "会几点？" }]]);
		expect(takeComposerFiles("T-new").map((f) => f.name)).toEqual(["b.txt"]);
		resetComposerDrafts();
	});

	it("系统选文件时只锁定一次，取消后即使没有窗口焦点事件也恢复失焦收起", () => {
		mount();
		const input = screen.getByTestId("attach-file-input");
		fireEvent.click(input.closest("label") as HTMLLabelElement);
		expect(h.quickHost.hold.mock.calls).toEqual([[true]]);
		fireEvent(input, new Event("cancel"));
		fireEvent.focus(window);
		expect(h.quickHost.hold.mock.calls).toEqual([[true], [false]]);
	});

	it("发送失败保留草稿，不提前展开聊天窗", async () => {
		h.create.mockRejectedValueOnce(new Error("发送失败"));
		mount();
		const input = quickInput();
		fireEvent.change(input, { target: { value: "保留的问题" } });
		fireEvent.keyDown(input, { key: "Enter" });
		expect(await screen.findByRole("alert")).toHaveTextContent("发送失败");
		expect(input).toHaveValue("保留的问题");
		expect(screen.queryByTestId("thread-screen")).toBeNull();
	});

	it("中文输入法回车确认英文不发送：组字中或 compositionend 后补发的 229 都忽略，再按 Enter 才发送", async () => {
		h.create.mockResolvedValue({ id: "T-new", title: "" });
		mount();
		const input = quickInput();
		fireEvent.compositionStart(input);
		fireEvent.change(input, { target: { value: "hello" } });
		fireEvent.keyDown(input, { key: "Enter", keyCode: 13, isComposing: false });
		fireEvent.compositionEnd(input, { data: "hello" });
		fireEvent.keyDown(input, {
			key: "Enter",
			keyCode: 229,
			isComposing: false,
		});
		expect(h.create).not.toHaveBeenCalled();
		expect(input).toHaveValue("hello");

		fireEvent.keyDown(input, { key: "Enter", keyCode: 13 });
		await waitFor(() =>
			expect(h.create).toHaveBeenCalledWith({ prompt: "hello" }),
		);
	});

	it("Shift+Enter 换行不发送；空输入不发送", () => {
		mount();
		const input = quickInput();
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
		expect(quickInput()).toBeInTheDocument();
	});

	it("实时连接因登录失效停下后，唤起时重新确认身份，成功就重连并回到输入条", async () => {
		h.refetch.mockResolvedValue({ isSuccess: true });
		mount();
		act(() => connectionStore.setState({ status: "unauthorized" }));
		expect(
			screen.getByText("登录已失效，请在主窗口重新连接"),
		).toBeInTheDocument();
		expect(h.connect).toHaveBeenCalledTimes(1);

		showWindow({ resetMinutes: 0 });
		await waitFor(() => expect(h.connect).toHaveBeenCalledTimes(2));
		expect(h.refetch).toHaveBeenCalledTimes(1);
		// 重连成功后连接状态离开 unauthorized，输入条回来
		act(() => connectionStore.setState({ status: "open" }));
		expect(quickInput()).toBeInTheDocument();
	});

	it("身份仍未确认时唤起不重连", async () => {
		h.refetch.mockResolvedValue({ isSuccess: false });
		mount();
		act(() => connectionStore.setState({ status: "unauthorized" }));
		showWindow({ resetMinutes: 0 });
		await waitFor(() => expect(h.refetch).toHaveBeenCalledTimes(1));
		await Promise.resolve();
		expect(h.connect).toHaveBeenCalledTimes(1);
	});

	it("输入条按 Esc 收起小窗，草稿保留", () => {
		mount();
		const input = quickInput();
		fireEvent.change(input, { target: { value: "还没写完" } });
		fireEvent.keyDown(input, { key: "Escape" });
		expect(h.quickHost.hide).toHaveBeenCalledTimes(1);
		expect(quickStore.getState().draft).toBe("还没写完");
	});

	describe("聊天段 Esc", () => {
		const esc = () => fireEvent.keyDown(window, { key: "Escape" });
		beforeEach(() => {
			quickStore.setState({ threadId: "T-1" });
			mount();
			vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		});
		afterEach(() => {
			vi.useRealTimers();
		});

		it("单击等过双击间隔才收起；中间继续打字就不收起", () => {
			esc();
			vi.advanceTimersByTime(DOUBLE_ESC_MS - 1);
			expect(h.quickHost.hide).not.toHaveBeenCalled();
			vi.advanceTimersByTime(1);
			expect(h.quickHost.hide).toHaveBeenCalledTimes(1);

			esc();
			fireEvent.keyDown(window, { key: "a" });
			vi.advanceTimersByTime(DOUBLE_ESC_MS * 2);
			expect(h.quickHost.hide).toHaveBeenCalledTimes(1);
		});

		it("不认识 popover 的旧系统：查浮层不抛错，照常收起", () => {
			const find = document.querySelector.bind(document);
			const spy = vi
				.spyOn(document, "querySelector")
				.mockImplementation((s: string) => {
					if (s.includes(":popover-open")) throw new SyntaxError(s);
					return find(s);
				});
			esc();
			vi.advanceTimersByTime(DOUBLE_ESC_MS);
			expect(h.quickHost.hide).toHaveBeenCalledTimes(1);
			spy.mockRestore();
		});

		it("第二下被中断 / 回退认领时不收起；没人认领就当场收起", () => {
			// 模拟输入框的双击 Esc：第二下 preventDefault（注册在小窗之后，验证不依赖监听器顺序）
			let presses = 0;
			const claim = (e: KeyboardEvent) => {
				if (e.key === "Escape" && ++presses === 2) e.preventDefault();
			};
			window.addEventListener("keydown", claim);
			esc();
			esc();
			vi.advanceTimersByTime(DOUBLE_ESC_MS * 2);
			window.removeEventListener("keydown", claim);
			expect(h.quickHost.hide).not.toHaveBeenCalled();

			// 回退模式那样在元素上 stopPropagation 认领第二下：同样不收起
			const box = screen.getByTestId("thread-screen");
			presses = 0;
			const stop = (e: KeyboardEvent) => {
				if (++presses === 2) e.stopPropagation();
			};
			box.addEventListener("keydown", stop);
			fireEvent.keyDown(box, { key: "Escape" });
			fireEvent.keyDown(box, { key: "Escape" });
			vi.advanceTimersByTime(DOUBLE_ESC_MS * 2);
			box.removeEventListener("keydown", stop);
			expect(h.quickHost.hide).not.toHaveBeenCalled();

			esc();
			esc();
			vi.advanceTimersByTime(0);
			expect(h.quickHost.hide).toHaveBeenCalledTimes(1);
		});

		it("对话框开着或 Esc 已被别处处理时不收起", () => {
			const blocked = new KeyboardEvent("keydown", {
				key: "Escape",
				cancelable: true,
			});
			blocked.preventDefault();
			window.dispatchEvent(blocked);
			const dialog = document.createElement("div");
			document.body.append(dialog);
			const release = pushModal(dialog);
			esc();
			release();
			dialog.remove();
			vi.advanceTimersByTime(DOUBLE_ESC_MS * 2);
			expect(h.quickHost.hide).not.toHaveBeenCalled();
		});
	});

	it("聊天段按 Ctrl/⌘+N 回到输入条开新对话；带 Shift 不触发", () => {
		quickStore.setState({ threadId: "T-1" });
		mount();
		fireEvent.keyDown(window, { key: "N", metaKey: true, shiftKey: true });
		expect(screen.getByTestId("thread-screen")).toBeInTheDocument();
		fireEvent.keyDown(window, { key: "n", metaKey: true });
		expect(screen.queryByTestId("thread-screen")).toBeNull();
		expect(quickStore.getState().threadId).toBeNull();
		quickStore.setState({ threadId: "T-2" });
		fireEvent.keyDown(window, { key: "n", ctrlKey: true });
		expect(quickInput()).toBeInTheDocument();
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
