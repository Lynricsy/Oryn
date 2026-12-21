/**
 * 子 agent 整页：只渲染该子 agent 自己会话的转录（主会话同一套构建），输入坞发引导；agent 不可查询时只读。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Entry } from "../api/client";
import i18n from "../i18n";
import { getThreadStore, resetThreadStores } from "../state/stores";
import type { ThreadViewState } from "../state/thread-reducer";
import { uiStore } from "../state/ui";
import { SubagentPage } from "./SubagentPage";

const { cmd } = vi.hoisted(() => ({ cmd: vi.fn() }));
vi.mock("../realtime/socket", () => ({
	realtime: {
		cmd: (...args: unknown[]) => cmd(...args),
		subscribe: () => () => undefined,
		focus: () => undefined,
	},
	OmpCommandError: class extends Error {},
}));

const T = "T-subagent-page";
const ART = "2026-11-15T00-00-00_abc";
const SUB = `${ART}/0-Scout.jsonl`;

function entry(
	seq: number,
	file: string,
	type: string,
	payload: Record<string, unknown>,
	parentId?: string,
): Entry {
	return {
		seq,
		file,
		entryId: `e${seq}`,
		...(parentId ? { parentId } : {}),
		type,
		payload,
	};
}

const ENTRIES: Entry[] = [
	entry(1, `${ART}.jsonl`, "message", {
		message: { role: "user", content: "主线消息" },
	}),
	entry(2, SUB, "session_init", { agent: "scout", task: "任务", tools: [] }),
	entry(
		3,
		SUB,
		"message",
		{ message: { role: "user", content: "子 agent 的任务" } },
		"e2",
	),
	entry(
		4,
		SUB,
		"message",
		{
			message: {
				role: "assistant",
				content: [{ type: "text", text: "子 agent 的回答" }],
			},
		},
		"e3",
	),
	entry(5, SUB, "title_change", { title: "核对 foo", source: "auto" }, "e4"),
];

function setup(patch: Partial<ThreadViewState>) {
	getThreadStore(T)
		.getState()
		.patchLocal({ snapshotReceived: true, ...patch });
	return render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter initialEntries={[`/t/${T}/agent/0-Scout`]}>
				<Routes>
					<Route
						path="/t/:threadId/agent/:subagentId"
						element={<SubagentPage />}
					/>
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const steerBox = () =>
	screen.getByRole("textbox", { name: i18n.t("subagent.steer") });

beforeEach(() => {
	resetThreadStores();
	uiStore.getState().close();
	cmd.mockReset();
	cmd.mockResolvedValue({});
	// 虚拟列表按视口高度决定渲染哪些行；jsdom 没有布局
	vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(4000);
});

afterEach(() => {
	vi.restoreAllMocks();
});

describe("SubagentPage", () => {
	it("只显示该子 agent 会话的转录，页头是它的标题；Enter 发引导并清空输入", async () => {
		setup({ agentStatus: "ready", entries: ENTRIES });
		expect(await screen.findByText("子 agent 的回答")).toBeInTheDocument();
		expect(screen.getByText("子 agent 的任务")).toBeInTheDocument();
		expect(screen.queryByText("主线消息")).toBeNull();
		expect(
			screen.getByRole("heading", { name: "核对 foo" }),
		).toBeInTheDocument();

		const box = steerBox();
		fireEvent.change(box, { target: { value: "  再看看 bar  " } });
		fireEvent.keyDown(box, { key: "Enter" });
		await vi.waitFor(() =>
			expect(cmd).toHaveBeenCalledWith(T, {
				type: "steer_subagent",
				subagentId: "0-Scout",
				message: "再看看 bar",
			}),
		);
		await vi.waitFor(() => expect(box).toHaveValue(""));
	});

	it("回执未到：连按 Enter 只发一次；期间改了草稿，回执成功后不清掉新草稿", async () => {
		setup({ agentStatus: "ready", entries: ENTRIES });
		// web 的 lib 目标没有 Promise.withResolvers
		let resolveAck: (v: unknown) => void = () => undefined;
		const ack = new Promise((resolve) => {
			resolveAck = resolve;
		});
		cmd.mockImplementation((_t: string, frame: { type: string }) =>
			frame.type === "steer_subagent" ? ack : Promise.resolve({}),
		);
		const steers = () =>
			cmd.mock.calls.filter(([, frame]) => frame?.type === "steer_subagent");
		const box = steerBox();
		fireEvent.change(box, { target: { value: "先看 hub.go" } });
		fireEvent.keyDown(box, { key: "Enter" });
		fireEvent.keyDown(box, { key: "Enter" });
		expect(steers()).toHaveLength(1);
		expect(
			screen.getByRole("button", { name: i18n.t("common.send") }),
		).toBeDisabled();

		fireEvent.change(box, { target: { value: "先看 hub.go，再看 socket.ts" } });
		await act(async () => {
			resolveAck({});
			await ack;
		});
		expect(box).toHaveValue("先看 hub.go，再看 socket.ts");
		expect(steers()).toHaveLength(1);
		expect(
			screen.getByRole("button", { name: i18n.t("common.send") }),
		).toBeEnabled();
	});

	it("引导失败：输入保留，错误显示在输入坞", async () => {
		setup({ agentStatus: "ready", entries: ENTRIES });
		cmd.mockImplementation((_t: string, frame: { type: string }) =>
			frame.type === "steer_subagent"
				? Promise.reject(new Error("subagent gone"))
				: Promise.resolve({}),
		);
		const box = steerBox();
		fireEvent.change(box, { target: { value: "继续" } });
		fireEvent.keyDown(box, { key: "Enter" });
		expect(await screen.findByRole("alert")).toHaveTextContent("subagent gone");
		expect(box).toHaveValue("继续");
	});

	it("agent 不可查询：只读，输入坞禁用并说明原因，不发任何命令", async () => {
		setup({ agentStatus: "none", entries: ENTRIES });
		expect(await screen.findByText("子 agent 的回答")).toBeInTheDocument();
		expect(
			within(screen.getByTestId("dock-tray")).getByRole("status"),
		).toHaveTextContent(i18n.t("subagent.offline"));
		expect(steerBox()).toBeDisabled();
		expect(
			screen.getByRole("button", { name: i18n.t("common.send") }),
		).toBeDisabled();
		expect(cmd).not.toHaveBeenCalled();
	});
});
