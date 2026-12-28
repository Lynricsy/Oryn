/**
 * 原位回退确认已答 Ask 的工具结果后，switch_leaf 在途：Core 先推来重答表单、等作答后才应答（WH2-01）。
 * 回退在此期间保持 busy、输入坞正文隐藏且 inert；重答表单要放在回退条旁边可见、可交互，键盘也要能落到表单里。
 * 转录、输入坞其余各节、页头与面板换成桩；表单卡换成一个按钮，只看它是否可交互。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import type { Entry, Thread } from "../api/client";
import type * as RightPanelModule from "../components/thread/RightPanel";
import type * as ThreadHeaderModule from "../components/thread/ThreadHeader";
import type { ExtensionUiRequest } from "../omp/types";
import { getThreadStore, resetThreadStores } from "../state/stores";
import type { ThreadViewState } from "../state/thread-reducer";
import { uiStore } from "../state/ui";
import { ThreadScreen } from "./ThreadPage";

const cmd = vi.hoisted(() => vi.fn());
vi.mock("../realtime/socket", () => ({
	realtime: {
		cmd,
		uiResponse: () => true,
		subscribe: () => () => {},
		focus: () => {},
		onBrowserRelayState: () => () => {},
		onBrowserRelayClients: () => () => {},
	},
	OmpCommandError: class extends Error {},
}));
vi.mock("../state/terminals", () => ({
	terminalHub: { attach: () => () => {} },
	useTerminals: () => false,
}));
vi.mock("../components/transcript/Transcript", () => ({
	Transcript: ({ questionsOpen }: { questionsOpen?: boolean }) => (
		<div data-testid="transcript" data-questions={questionsOpen} />
	),
}));
vi.mock("../components/transcript/WorkingFooter", () => ({
	WorkingFooter: () => null,
}));
vi.mock("../components/composer/Composer", () => ({ Composer: () => null }));
vi.mock("../components/composer/DockTray", () => ({
	dockArrived: () => {},
	takeArrival: () => false,
	useDockMorph: () => "idle",
}));
vi.mock("../components/thread/Dialogs", () => ({
	PlanProposalDialog: () => null,
	ThreadDialogs: () => null,
	useSubagentTree: () => ({ nodes: [] }),
}));
vi.mock("../components/thread/EnvBanner", () => ({ EnvBanner: () => null }));
vi.mock("../components/thread/ModeBar", () => ({
	AboveEditorWidgets: () => null,
	BelowEditorWidgets: () => null,
}));
vi.mock("../components/thread/QueueBar", () => ({ QueueBar: () => null }));
vi.mock("../components/thread/UiRequestCard", () => ({
	UiRequestCard: ({ req }: { req: { id: string } }) => (
		<button type="button" data-testid="ui-card">
			answer {req.id}
		</button>
	),
}));
vi.mock("../components/thread/ThreadHeader", async (orig) => ({
	...(await orig<typeof ThreadHeaderModule>()),
	ThreadHeader: () => <header data-testid="thread-header" />,
}));
vi.mock("../components/thread/RightPanel", async (orig) => ({
	...(await orig<typeof RightPanelModule>()),
	RightPanel: () => <div data-testid="right-panel" />,
}));

const TID = "T-wh201";

/** 用户提问 → assistant 调 ask → ask 的工具结果（已答）→ assistant 回复。 */
const entries: Entry[] = [
	{
		seq: 1,
		file: "s.jsonl",
		entryId: "u1",
		type: "message",
		ts: 1,
		payload: {
			type: "message",
			id: "u1",
			message: { role: "user", content: "问我" },
		},
	},
	{
		seq: 2,
		file: "s.jsonl",
		entryId: "a1",
		parentId: "u1",
		type: "message",
		ts: 2,
		payload: {
			type: "message",
			id: "a1",
			message: {
				role: "assistant",
				content: [
					{
						type: "toolCall",
						id: "tc-ask",
						name: "ask",
						arguments: { html: "<form></form>" },
					},
				],
			},
		},
	},
	{
		seq: 3,
		file: "s.jsonl",
		entryId: "tr1",
		parentId: "a1",
		type: "message",
		ts: 3,
		payload: {
			type: "message",
			id: "tr1",
			message: {
				role: "toolResult",
				toolCallId: "tc-ask",
				toolName: "ask",
				content: [{ type: "text", text: "name=甲" }],
			},
		},
	},
	{
		seq: 4,
		file: "s.jsonl",
		entryId: "a2",
		parentId: "tr1",
		type: "message",
		ts: 4,
		payload: {
			type: "message",
			id: "a2",
			message: {
				role: "assistant",
				content: [{ type: "text", text: "好的" }],
			},
		},
	},
];

afterEach(() => {
	resetThreadStores();
	uiStore.setState({ dialog: null });
	cmd.mockReset();
});

it("回退等待 switch_leaf 期间 Core 推来的重答表单可见、可交互，键盘不被回退拦下", async () => {
	cmd.mockImplementation((_t: string, frame: { type: string }) =>
		frame.type === "switch_leaf"
			? new Promise(() => {}) // Core 等表单作答后才应答
			: Promise.resolve({}),
	);
	getThreadStore(TID)
		.getState()
		.patchLocal({
			thread: { id: TID } as Thread,
			snapshotReceived: true,
			agentStatus: "ready",
			entries,
			leafEntryId: "a2",
		} as unknown as Partial<ThreadViewState>);
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
		<MemoryRouter initialEntries={[`/t/${TID}`]}>
			<ThreadScreen threadId={TID} variant="thread" />
		</MemoryRouter>,
		{
			wrapper: ({ children }: { children: ReactNode }) => (
				<QueryClientProvider client={client}>{children}</QueryClientProvider>
			),
		},
	);
	// 进入原位回退，框选 Ask 的工具结果并确认
	act(() => uiStore.getState().open({ kind: "rewind", startAt: "tr1" }));
	await act(async () => {
		fireEvent.keyDown(window, { key: "Enter" });
	});
	expect(cmd).toHaveBeenCalledWith(
		TID,
		{ type: "switch_leaf", entryId: "tr1" },
		600_000,
	);
	// Core 推来重答表单
	act(() =>
		getThreadStore(TID)
			.getState()
			.patchLocal({
				pendingUi: [
					{
						type: "extension_ui_request",
						id: "ui-reask",
						method: "form",
						title: "重答",
					} as unknown as ExtensionUiRequest,
				],
			} as unknown as Partial<ThreadViewState>),
	);
	// 回退仍在（switch_leaf 未应答），表单卡在隐藏 / inert 的正文之外
	expect(screen.getByTestId("rewind-bar")).toBeInTheDocument();
	const card = screen.getByTestId("ui-card");
	expect(card.closest("[inert]")).toBeNull();
	expect(card.closest(".hidden")).toBeNull();
	// 表单里的按键交给表单：回退的全局键盘不拦（fireEvent 返回 false 表示被 preventDefault）
	for (const key of ["Enter", "Escape", "ArrowDown", "k"])
		expect(fireEvent.keyDown(card, { key })).toBe(true);
	expect(screen.getByTestId("rewind-bar")).toBeInTheDocument();
});

it("回退时打不开「我的提问」，开着的也收起：回车归回退，不会和列表抢", async () => {
	cmd.mockResolvedValue({});
	getThreadStore(TID)
		.getState()
		.patchLocal({
			thread: { id: TID } as Thread,
			snapshotReceived: true,
			agentStatus: "ready",
			entries,
			leafEntryId: "a2",
		} as unknown as Partial<ThreadViewState>);
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
		<MemoryRouter initialEntries={[`/t/${TID}`]}>
			<ThreadScreen threadId={TID} variant="thread" />
		</MemoryRouter>,
		{
			wrapper: ({ children }: { children: ReactNode }) => (
				<QueryClientProvider client={client}>{children}</QueryClientProvider>
			),
		},
	);
	act(() => uiStore.getState().setQuestions(TID));
	const listed = () => screen.getByTestId("transcript").dataset.questions;
	expect(listed()).toBe("true");
	act(() => uiStore.getState().open({ kind: "rewind", startAt: "tr1" }));
	expect(listed()).toBe("false");
	expect(uiStore.getState().questionsFor).toBeNull();
	act(() => uiStore.getState().setQuestions(TID));
	expect(listed()).toBe("false");
});
