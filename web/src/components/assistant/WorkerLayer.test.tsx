/**
 * 右侧栏里的线程层：就地作答走作答帧、发消息成功清空失败保留、停止只在能停的时候出现、只订阅不 focus 且卸载退订。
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
import { MemoryRouter } from "react-router";
import {
	afterEach,
	beforeEach,
	describe,
	expect,
	it,
	type MockInstance,
	vi,
} from "vitest";
import type { Entry, Thread } from "../../api/client";
import { MockServer } from "../../mock/server";
import type { ExtensionUiRequest } from "../../omp/types";
import { OmpCommandError, realtime } from "../../realtime/socket";
import { clearAskSends } from "../../state/ask-send";
import { clearKeptDrafts } from "../../state/kept-drafts";
import { notificationsStore } from "../../state/notifications";
import {
	dropThreadStore,
	getThreadStore,
	indexStore,
} from "../../state/stores";
import type { ThreadViewState } from "../../state/thread-reducer";
import { toastsStore } from "../../state/toasts";
import { UiRequestCard } from "../thread/UiRequestCard";
import { WorkerAsk } from "./WorkerAsk";
import { WorkerLayer } from "./WorkerLayer";

const ID = "T-worker";

function thread(p: Partial<Thread> = {}): Thread {
	const now = Date.now();
	return {
		id: ID,
		orbId: "orb-1",
		title: "🐳 DOCKER: 修好重连",
		titleSource: "auto",
		state: "working",
		stateChangedAt: now,
		pinned: false,
		labels: [],
		unread: true,
		createdAt: now,
		updatedAt: now,
		...p,
	};
}

const select: ExtensionUiRequest = {
	type: "extension_ui_request",
	id: "ui-1",
	method: "select",
	title: "保留哪一种？",
	options: ["指数退避", "固定间隔"],
};
const desktop: ExtensionUiRequest = {
	type: "extension_ui_request",
	id: "ui-2",
	method: "select",
	title: "需要你操作桌面（登录）：登录 GitHub",
	options: ["完成", "跳过"],
};

function entry(seq: number, message: Record<string, unknown>): Entry {
	return {
		seq,
		file: "main.jsonl",
		entryId: `e${seq}`,
		...(seq > 1 ? { parentId: `e${seq - 1}` } : {}),
		type: "message",
		ts: seq,
		payload: { type: "message", id: `e${seq}`, message },
	} as unknown as Entry;
}

function seed(p: Partial<Thread>, view: Partial<ThreadViewState> = {}) {
	const th = thread(p);
	indexStore.getState().upsertThread(th);
	getThreadStore(ID)
		.getState()
		.patchLocal({ thread: th, snapshotReceived: true, ...view });
}

/** 线程这次等待的通知：`quick` = 服务端给不给就地作答。 */
function notify(...quick: boolean[]) {
	notificationsStore.setState({
		items: quick.map((q, i) => ({
			id: `ntf_${i}`,
			kind: "input",
			threadId: ID,
			title: "",
			body: "",
			url: `/t/${ID}`,
			createdAt: Date.now(),
			deliveries: [],
			...(q
				? { quickAnswer: { question: "?", options: [{ i: 0, label: "是" }] } }
				: {}),
		})),
	});
}

function show(
	ui = <WorkerLayer threadId={ID} back="对话" onBack={() => {}} />,
) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>{ui}</MemoryRouter>
		</QueryClientProvider>,
	);
}

const unsub = vi.fn();
let subscribe: MockInstance<typeof realtime.subscribe>;
let cmd: MockInstance<typeof realtime.cmd>;

beforeEach(() => {
	const server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
	subscribe = vi.spyOn(realtime, "subscribe").mockReturnValue(unsub);
	cmd = vi.spyOn(realtime, "cmd").mockResolvedValue(undefined as never);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	unsub.mockReset();
	clearKeptDrafts();
	clearAskSends();
	indexStore.getState().setAll([], 0);
	indexStore.setState({ gone: new Set() });
	dropThreadStore(ID);
	toastsStore.setState({ toasts: [] });
});

const input = () => screen.getByRole("textbox", { name: "追加指示" });

describe("WorkerLayer", () => {
	it("只订阅、不 focus；卸载时每个订阅都退掉", () => {
		const focus = vi.spyOn(realtime, "focus");
		seed({ state: "awaiting_input" }, { pendingUi: [select] });
		notify(true);
		const { unmount } = show();
		const n = subscribe.mock.calls.length;
		expect(n).toBeGreaterThan(0);
		expect(subscribe.mock.calls.every(([id]) => id === ID)).toBe(true);
		expect(unsub).not.toHaveBeenCalled();
		unmount();
		expect(unsub).toHaveBeenCalledTimes(n);
		expect(focus).not.toHaveBeenCalled();
	});

	it("等你时就地作答，送达后卡片收起", async () => {
		const answer = vi.spyOn(realtime, "answerUi").mockResolvedValue(undefined);
		seed({ state: "awaiting_input" }, { pendingUi: [select] });
		notify(true);
		show();
		expect(screen.queryByTestId("worker-state")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "指数退避" }));
		expect(answer.mock.calls[0]?.slice(0, 2)).toEqual([
			ID,
			{ type: "extension_ui_response", id: "ui-1", value: "指数退避" },
		]);
		await waitFor(() => expect(screen.queryByTestId("worker-ask")).toBeNull());
	});

	it("运行中发消息是插话，成功后清空；失败时留着草稿并说明原因，返回再进来还在", async () => {
		seed({ state: "working" });
		const first = show();
		fireEvent.change(input(), { target: { value: "先别动迁移" } });
		fireEvent.keyDown(input(), { key: "Enter" });
		expect(cmd).toHaveBeenCalledWith(
			ID,
			{ type: "steer", message: "先别动迁移" },
			expect.anything(),
		);
		await waitFor(() => expect(input()).toHaveValue(""));
		expect(screen.getByText("先别动迁移")).toBeInTheDocument();

		cmd.mockRejectedValueOnce(
			new OmpCommandError("steer", "command_failed", "队列满了"),
		);
		fireEvent.change(input(), { target: { value: "再补一条" } });
		await act(async () => fireEvent.keyDown(input(), { key: "Enter" }));
		expect(screen.getByRole("alert")).toHaveTextContent("队列满了");
		expect(input()).toHaveValue("再补一条");
		first.unmount();
		show();
		expect(input()).toHaveValue("再补一条");
	});

	it("等结果时返回了：失败时按线程名提示，再进来原因与草稿都在；没离开时不另外提示", async () => {
		seed({ state: "working" });
		let fail = (_: Error) => {};
		const hang = () =>
			cmd.mockReturnValueOnce(
				new Promise((_, reject) => {
					fail = reject;
				}) as never,
			);
		const unsure = () => new OmpCommandError("steer", "send_unconfirmed", "x");
		const texts = () => toastsStore.getState().toasts.map((x) => x.text);
		hang();
		const first = show();
		fireEvent.change(input(), { target: { value: "部署一下" } });
		fireEvent.keyDown(input(), { key: "Enter" });
		first.unmount();
		// 还没结果时再进来：仍在发送，不能重发
		const second = show();
		expect(screen.getByRole("button", { name: "发送" })).toBeDisabled();
		fireEvent.keyDown(input(), { key: "Enter" });
		expect(cmd).toHaveBeenCalledTimes(1);
		second.unmount();
		await act(async () => fail(unsure()));
		expect(texts()).toEqual([
			expect.stringMatching(/^修好重连 · .*可能会执行两遍/),
		]);
		show();
		expect(screen.getByRole("alert")).toHaveTextContent("可能会执行两遍");
		expect(input()).toHaveValue("部署一下");

		hang();
		fireEvent.keyDown(input(), { key: "Enter" });
		expect(screen.queryByRole("alert")).toBeNull();
		await act(async () => fail(unsure()));
		expect(screen.getByRole("alert")).toHaveTextContent("可能会执行两遍");
		expect(texts()).toHaveLength(1);
	});

	it("等结果时会话结束：不给下一个会话留下原因，也不提示", async () => {
		seed({ state: "working" });
		let fail = (_: Error) => {};
		cmd.mockReturnValueOnce(
			new Promise((_, reject) => {
				fail = reject;
			}) as never,
		);
		const first = show();
		fireEvent.change(input(), { target: { value: "部署一下" } });
		fireEvent.keyDown(input(), { key: "Enter" });
		first.unmount();
		clearKeptDrafts();
		await act(async () =>
			fail(new OmpCommandError("steer", "disconnected", "x")),
		);
		show();
		expect(screen.queryByRole("alert")).toBeNull();
		expect(toastsStore.getState().toasts).toEqual([]);
	});

	it("停下的线程发消息开始新的一轮；Shift+回车与组字中的回车不发", async () => {
		seed({ state: "error" });
		show();
		fireEvent.change(input(), { target: { value: "继续" } });
		fireEvent.keyDown(input(), { key: "Enter", shiftKey: true });
		fireEvent.keyDown(input(), { key: "Enter", isComposing: true });
		expect(cmd).not.toHaveBeenCalled();
		await act(async () => fireEvent.keyDown(input(), { key: "Enter" }));
		expect(cmd.mock.calls[0]?.[1]).toEqual({ type: "prompt", message: "继续" });
	});

	it.each([
		["working", true],
		["awaiting_input", true],
		["idle", false],
		["error", false],
	] as const)("%s 时停止按钮：%s", (state, on) => {
		seed({ state });
		show();
		expect(screen.queryByTestId("worker-stop") !== null).toBe(on);
	});

	it("最近回复、改过的文件与步骤来自转录；点文件直接看它的改动", async () => {
		const edit = (id: string, path: string) => ({
			type: "toolCall",
			id,
			name: "edit",
			arguments: { i: `改 ${path}`, path },
		});
		const done = (id: string, path: string, diff: string) => ({
			role: "toolResult",
			toolCallId: id,
			toolName: "edit",
			content: [{ type: "text", text: "ok" }],
			details: { path, diff, op: "update" },
			isError: false,
		});
		seed(
			{ state: "idle" },
			{
				entries: [
					entry(1, { role: "user", content: "修好它" }),
					entry(2, {
						role: "assistant",
						content: [edit("c1", "src/a.ts"), edit("c2", "src/b.ts")],
						stopReason: "toolUse",
					}),
					entry(3, done("c1", "src/a.ts", "-1|old\n+1|new\n+2|more")),
					entry(4, done("c2", "src/b.ts", "+9|only-in-b")),
					entry(5, {
						role: "assistant",
						content: [{ type: "text", text: "两处都改好了。" }],
						stopReason: "stop",
					}),
				],
				leafEntryId: "e5",
			},
		);
		show();
		expect(screen.getByTestId("worker-reply")).toHaveTextContent(
			"两处都改好了。",
		);
		const steps = screen.getByTestId("worker-steps");
		expect(
			within(steps)
				.getAllByRole("listitem")
				.map((x) => x.textContent),
		).toEqual(["改 src/a.ts", "改 src/b.ts"]);
		const files = screen.getByTestId("worker-files");
		expect(files).toHaveTextContent("改了 2 个文件");
		expect(within(files).getByTitle("src/a.ts")).toHaveTextContent("+2 −1");
		fireEvent.click(within(files).getByTitle("src/b.ts"));
		const dialog = await screen.findByRole("dialog");
		await waitFor(() =>
			expect(dialog.querySelector('[data-run-change="c2"]')).not.toBeNull(),
		);
		expect(dialog.querySelector('[data-run-change="c1"]')).toBeNull();
	});

	it("提问是表单时不再另写「请填写」：上面已经是这条线程的标题", () => {
		seed(
			{ state: "awaiting_input" },
			{
				pendingUi: [
					{
						type: "extension_ui_request",
						id: "ui-form",
						method: "form",
						html: '<form><p>退避上限用多少？</p><label><input type="radio" name="cap" value="10"> 10 秒</label></form>',
					} as unknown as ExtensionUiRequest,
				],
			},
		);
		show(<WorkerLayer threadId={ID} back="返回" onBack={() => {}} />);
		expect(screen.getByTestId("worker-ask")).toHaveTextContent(
			"退避上限用多少？",
		);
		expect(screen.queryByText("请填写")).toBeNull();
	});

	it("还没读到时标题和在做什么先在，正文用占位；读到后换成内容", async () => {
		seed({ state: "working", activity: "写预览防抖" });
		getThreadStore(ID).setState({ snapshotReceived: false, entries: [] });
		show();
		expect(screen.getByRole("heading", { level: 2 })).toHaveTextContent(
			"修好重连",
		);
		expect(screen.getByTestId("worker-state")).toHaveTextContent("写预览防抖");
		expect(screen.getByTestId("worker-placeholder")).toBeInTheDocument();
		// 快照先到、条目还在补发：占位不撤
		act(() =>
			getThreadStore(ID).setState({
				snapshotReceived: true,
				awaitingReplay: true,
			}),
		);
		expect(screen.getByTestId("worker-placeholder")).toBeInTheDocument();
		act(() =>
			getThreadStore(ID).setState({
				awaitingReplay: false,
				entries: [
					entry(1, {
						role: "assistant",
						content: [{ type: "text", text: "两种模式已经拆开" }],
						stopReason: "stop",
					}),
				],
				leafEntryId: "e1",
			}),
		);
		expect(await screen.findByText("两种模式已经拆开")).toBeInTheDocument();
		expect(screen.queryByTestId("worker-placeholder")).toBeNull();
	});

	it("写明由哪段对话派出，点了过去；整页打开是到线程自己的页面", () => {
		const PARENT = "T-0193a1b2-0000-7000-8000-0000000000dd";
		seed({ state: "working", parentThreadId: PARENT });
		indexStore
			.getState()
			.upsertThread({ ...thread(), id: PARENT, title: "发布 M9" } as Thread);
		show();
		expect(screen.getByTestId("worker-from")).toHaveTextContent(
			"由 发布 M9 派出",
		);
		expect(screen.getByRole("link", { name: "发布 M9" })).toHaveAttribute(
			"href",
			`/t/${PARENT}`,
		);
		expect(screen.getByRole("link", { name: "整页打开" })).toHaveAttribute(
			"href",
			`/t/${ID}`,
		);
	});

	it("线程没了：说明原因并能返回", () => {
		indexStore.getState().markGone(ID);
		const onBack = vi.fn();
		show(<WorkerLayer threadId={ID} back="对话" onBack={onBack} />);
		const gone = screen.getByTestId("worker-gone");
		expect(gone).toHaveTextContent("找不到这个线程");
		fireEvent.click(within(gone).getByRole("button", { name: "返回" }));
		expect(onBack).toHaveBeenCalled();
	});
});

describe("WorkerAsk", () => {
	it("还在读、没有请求或要去桌面上操作时用备用内容；能答时带上卡头", () => {
		seed({ state: "awaiting_input" }, { snapshotReceived: false });
		show(<WorkerAsk threadId={ID} head="卡头" fallback="一行线程" />);
		const store = getThreadStore(ID).getState();
		expect(screen.getByText("一行线程")).toBeInTheDocument();
		act(() =>
			store.patchLocal({ snapshotReceived: true, pendingUi: [desktop] }),
		);
		expect(screen.getByText("一行线程")).toBeInTheDocument();
		notify(true);
		act(() => store.patchLocal({ pendingUi: [select] }));
		expect(screen.queryByText("一行线程")).toBeNull();
		expect(screen.getByTestId("worker-ask")).toHaveTextContent("卡头");
		expect(
			screen.getByRole("button", { name: "固定间隔" }),
		).toBeInTheDocument();
	});

	it("批准类请求与收件箱同一个结论：不给就地答的、分不清是哪一个的、通知还没到的都要打开对话", () => {
		notificationsStore.setState({ items: [] });
		seed({ state: "awaiting_input" }, { pendingUi: [select] });
		show(<WorkerAsk threadId={ID} fallback="一行线程" />);
		const inline = () => screen.queryByTestId("worker-ask") !== null;
		expect(inline()).toBe(false);
		act(() => notify(false));
		expect(inline()).toBe(false);
		act(() => notify(true));
		expect(inline()).toBe(true);
		// 同时挂着两个，其中一个不给：不能拿另一个的结论放行
		act(() => notify(true, false));
		expect(inline()).toBe(false);
		act(() => {
			notify(true);
			getThreadStore(ID)
				.getState()
				.patchLocal({ pendingUi: [select, { ...select, id: "ui-3" }] });
		});
		expect(inline()).toBe(false);
	});

	it("不能就地批的，线程层给打开对话的入口", () => {
		notify(false);
		seed({ state: "awaiting_input" }, { pendingUi: [select] });
		show();
		expect(screen.queryByRole("button", { name: "固定间隔" })).toBeNull();
		expect(
			within(screen.getByTestId("worker-elsewhere")).getByRole("link"),
		).toHaveAttribute("href", expect.stringContaining(ID));
	});

	describe("数字键与回车", () => {
		const question = (id: string): ExtensionUiRequest => ({
			type: "extension_ui_request",
			id,
			method: "ask",
			questions: [
				{
					id: "q",
					question: "选哪个？",
					options: [{ label: "甲" }, { label: "乙" }],
				},
			],
		});
		const key = (el: Element, k: string) => fireEvent.keyDown(el, { key: k });
		const second = (el: HTMLElement) =>
			within(el).getByRole("radio", { name: /乙/ });
		const side = () => screen.getByTestId("worker-ask");
		let answer: MockInstance<typeof realtime.answerUi>;
		let skip = 0;

		beforeEach(() => {
			answer = vi.spyOn(realtime, "answerUi").mockResolvedValue(undefined);
			// 卡片刚出现的片刻内不接按键：把时钟拨过去
			const now = performance.now.bind(performance);
			skip = 0;
			vi.spyOn(performance, "now").mockImplementation(() => now() + skip);
			seed({ state: "awaiting_input" }, { pendingUi: [question("side")] });
			show(<WorkerAsk threadId={ID} />);
			skip = 1000;
		});

		it("侧栏的卡没有焦点时不接，焦点进去才接", () => {
			key(document.body, "2");
			key(document.body, "Enter");
			expect(second(side())).not.toBeChecked();
			expect(answer).not.toHaveBeenCalled();

			const first = within(side()).getByRole("radio", { name: /甲/ });
			first.focus();
			key(first, "2");
			expect(second(side())).toBeChecked();
			key(second(side()), "Enter");
			expect(answer.mock.calls.map(([id]) => id)).toEqual([ID]);
		});

		it("侧栏挂着提问卡时，主对话那张仍接数字键", () => {
			const main = show(
				<UiRequestCard threadId="A-main" req={question("main")} queued={0} />,
			);
			skip = 2000;
			key(document.body, "2");
			expect(second(main.container)).toBeChecked();
			expect(second(side())).not.toBeChecked();
			key(document.body, "Enter");
			expect(answer.mock.calls.map(([id]) => id)).toEqual(["A-main"]);
		});
	});
});
