/** 报告对话框通用：每个报告加载时有文案，读取失败说清哪一步、为什么，可重试；读到后有「刷新」。 */
import { fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReportKind } from "../../../lib/slash";
import { mainState } from "../../../mock/fixtures";
import { getThreadStore, resetThreadStores } from "../../../state/stores";
import { uiStore } from "../../../state/ui";
import { type Frame, openThreadDialog, readCount } from "./test-helpers";

const { cmd } = vi.hoisted(() => ({
	cmd: vi.fn<(threadId: string, frame: Frame) => Promise<unknown>>(),
}));
vi.mock("../../../realtime/socket", () => ({
	realtime: {
		cmd: (t: string, f: Frame) => cmd(t, f),
		subscribe: () => () => undefined,
		focus: () => undefined,
	},
	OmpCommandError: class extends Error {},
}));

const T = "T-reports";

const OK: Record<ReportKind, unknown> = {
	get_context_report: { model: "claude-opus-5-5" },
	get_usage: {
		reports: [],
		session: {
			input: 0,
			output: 0,
			cacheRead: 0,
			cacheWrite: 0,
			totalTokens: 0,
			orchestrationTokens: 0,
			premiumRequests: 0,
			cost: 0,
		},
	},
	get_jobs: { jobs: [] },
	get_active_tools: { tools: [] },
	get_session_stats: {
		sessionId: "s1",
		userMessages: 0,
		assistantMessages: 0,
		toolCalls: 0,
		toolResults: 0,
		totalMessages: 0,
		tokens: {
			input: 0,
			output: 0,
			reasoning: 0,
			cacheRead: 0,
			cacheWrite: 0,
			total: 0,
		},
		premiumRequests: 0,
		cost: 0,
	},
};

const CASES: [ReportKind, string, string][] = [
	["get_context_report", "正在读取上下文报告…", "读取上下文报告失败"],
	["get_usage", "正在向供应商查询用量…", "读取用量失败"],
	["get_jobs", "正在读取后台任务…", "读取后台任务失败"],
	["get_active_tools", "正在读取工具列表…", "读取工具列表失败"],
	["get_session_stats", "正在读取会话统计…", "读取会话统计失败"],
];

beforeEach(() => {
	cmd.mockReset();
	resetThreadStores();
});

afterEach(() => uiStore.getState().close());

describe("ReportDialog", () => {
	it("新版上下文报告使用 Core 归因，压缩预留不计入剩余，关闭时撤掉刻度", async () => {
		const store = getThreadStore(T);
		const state = mainState();
		store.setState({
			state: {
				...state,
				compactionBoundaries: {
					thresholdPercent: 85.5,
					speculationPercent: 70,
				},
			},
		});
		cmd.mockImplementation(async (_, frame) =>
			frame.type === "get_context_breakdown"
				? {
						contextWindow: 1000,
						usedTokens: 400,
						autoCompactBufferTokens: 145,
						freeTokens: 455,
						categories: [
							{ id: "built-in-tools", tokens: 100 },
							{ id: "custom-tools", tokens: 80 },
							{ id: "assistant-thinking", tokens: 220 },
						],
					}
				: {},
		);
		openThreadDialog(T, { kind: "report", report: "get_context_report" });
		expect(
			await screen.findByText("70% 开始准备摘要 · 85.5% 自动压缩"),
		).toBeInTheDocument();
		expect(screen.getByRole("meter", { name: "上下文" })).toHaveAttribute(
			"aria-valuenow",
			"40",
		);
		for (const [name, count] of [
			["内置工具", "100"],
			["自定义工具", "80"],
			["思考", "220"],
			["压缩预留", "145"],
			["剩余", "455"],
		] as const) {
			expect(screen.getByText(name).closest("tr")).toHaveTextContent(count);
		}
		store.setState({ state: { ...state, compactionBoundaries: null } });
		await vi.waitFor(() =>
			expect(screen.queryByText(/85\.5% 自动压缩/)).toBeNull(),
		);
		expect(readCount(cmd, "get_context_breakdown")).toBe(1);
		expect(readCount(cmd, "get_context_report")).toBe(0);
	});

	it.each(CASES)("%s：加载中显示文案", async (report, loading) => {
		cmd.mockImplementation(() => new Promise(() => undefined));
		openThreadDialog(T, { kind: "report", report });
		expect(await screen.findByText(loading)).toBeTruthy();
	});

	it.each(CASES)(
		"%s：失败显示哪一步、原因与下一步，点「重试」重新读取",
		async (report, _loading, failed) => {
			let fail = true;
			cmd.mockImplementation(async (_t, f) => {
				if (f.type !== report) return {};
				if (fail) throw new Error("agent is not running");
				return OK[report];
			});
			openThreadDialog(T, { kind: "report", report });
			const alert = await screen.findByRole("alert");
			expect(alert.textContent).toContain(failed);
			expect(alert.textContent).toContain("agent is not running");
			expect(alert.textContent).toContain("确认线程在运行后点「重试」");
			fail = false;
			fireEvent.click(screen.getByRole("button", { name: "重试" }));
			await vi.waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
			expect(readCount(cmd, report)).toBe(2);
			// 读到之后底部有「刷新」
			const refresh = await screen.findByRole("button", { name: "刷新" });
			fireEvent.click(refresh);
			await vi.waitFor(() => expect(readCount(cmd, report)).toBe(3));
		},
	);
});
