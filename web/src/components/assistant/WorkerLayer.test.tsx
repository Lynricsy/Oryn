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
import {
	dropThreadStore,
	getThreadStore,
	indexStore,
} from "../../state/stores";
import type { ThreadViewState } from "../../state/thread-reducer";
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
});

const input = () => screen.getByRole("textbox", { name: "追加指示" });

describe("WorkerLayer", () => {
	it("只订阅、不 focus；卸载时每个订阅都退掉", () => {
		const focus = vi.spyOn(realtime, "focus");
		seed({ state: "awaiting_input" }, { pendingUi: [select] });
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
		act(() => store.patchLocal({ pendingUi: [desktop, select] }));
		expect(screen.queryByText("一行线程")).toBeNull();
		expect(screen.getByTestId("worker-ask")).toHaveTextContent("卡头");
		expect(
			screen.getByRole("button", { name: "固定间隔" }),
		).toBeInTheDocument();
	});
});
