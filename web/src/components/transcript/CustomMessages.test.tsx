import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import type { Entry } from "../../api/client";
import { SILENT_ABORT_MARKER } from "../../lib/custom-messages";
import type * as Actions from "../../state/actions";
import { sendGeneratedPrompt } from "../../state/actions";
import type { JsonRecord } from "../../state/message-builder";
import { getThreadStore } from "../../state/stores";
import { CompactionCard } from "./CompactionLine";
import { TranscriptContext, type TranscriptContextValue } from "./context";
import { MessageView } from "./MessageView";
import { layoutTurns } from "./Transcript";

vi.mock("../../state/actions", async (importOriginal) => ({
	...(await importOriginal<typeof Actions>()),
	sendGeneratedPrompt: vi.fn(async () => undefined),
}));

function makeCtx(
	overrides: Partial<TranscriptContextValue> = {},
): TranscriptContextValue {
	return {
		threadId: "T-test",
		toolResults: new Map(),
		liveTools: {},
		subagents: {},
		openSubagent: vi.fn(),
		forkFrom: vi.fn(),
		rewindTo: vi.fn(),
		labelEntry: vi.fn(),
		readOnly: true,
		...overrides,
	};
}

function renderInTranscript(
	ui: ReactNode,
	ctx: TranscriptContextValue = makeCtx(),
) {
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<TranscriptContext.Provider value={ctx}>
					{ui}
				</TranscriptContext.Provider>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

describe("AdvisorCard 与自定义消息渲染", () => {
	it("单条 advisor 消息显示严重度卡片与正文，即使没有 details 也不会被 <advisory> XML 吞空", () => {
		const msg: JsonRecord = {
			role: "custom",
			customType: "advisor",
			display: true,
			content:
				'<advisory severity="concern" guidance="weigh, don\'t blindly obey">\n构建脚本第 42 行漏掉了错误检查 `set -e`。\n</advisory>',
		};
		renderInTranscript(<MessageView message={msg} live={false} />);
		// 合着一行，点一下看全文
		const row = screen.getByRole("button", { name: /构建脚本第 42 行/ });
		expect(row).toHaveAttribute("data-rank", "concern");
		fireEvent.click(row);
		const card = screen.getByTestId("advisor-card");
		expect(card.getAttribute("data-severity")).toBe("concern");
		expect(
			within(card).getByText(/构建脚本第 42 行漏掉了错误检查/),
		).toBeTruthy();
		expect(within(card).getByText("set -e")).toBeTruthy();
		// 不应把原始 <advisory> 标签漏到页面里
		expect(card.textContent).not.toContain("<advisory");
	});

	it("多条 advisor 消息按最重严重度着色、展示分级计数与多顾问来源，点开一次给全", () => {
		const msg: JsonRecord = {
			role: "custom",
			customType: "advisor",
			display: true,
			content: "<advisory>fallback</advisory>",
			details: {
				notes: [
					{
						note: "直接拼接 SQL 存在注入风险",
						severity: "blocker",
						advisor: "security",
						turnsAgo: 1,
					},
					{
						note: "此处缺少事务回滚处理",
						severity: "concern",
						advisor: "default",
					},
					{
						note: "变量命名可以更清晰",
						severity: "nit",
						advisor: "security",
					},
					{
						note: "第四条折叠的建议正文",
						severity: "nit",
						advisor: "perf",
					},
				],
			},
		};
		renderInTranscript(<MessageView message={msg} live={false} />);
		// 合着就看得出最重的是阻断、是谁说的
		const row = screen.getByRole("button", { name: /直接拼接 SQL/ });
		expect(row).toHaveAttribute("data-rank", "blocker");
		expect(row).toHaveTextContent(/^security、.*perf阻断/);
		fireEvent.click(row);
		const card = screen.getByTestId("advisor-card");
		expect(card.getAttribute("data-severity")).toBe("blocker");
		expect(screen.getAllByTestId("advisor-note")).toHaveLength(4);
		// 多来源时展示顾问名
		expect(screen.getAllByText("security").length).toBeGreaterThanOrEqual(1);
		expect(screen.getByText("perf")).toBeTruthy();
	});

	it("后台任务的回音：取消了的瓷片是停下的样子，不当做完", () => {
		const told = (...statuses: string[]) => {
			const { container, unmount } = renderInTranscript(
				<MessageView
					message={{
						role: "custom",
						customType: "async-result",
						display: true,
						content: "<system-notice>\ndone\n</system-notice>",
						details: {
							jobs: statuses.map((status, i) => ({
								jobId: `bg_${i}`,
								type: "bash",
								status,
								durationMs: 5000,
							})),
						},
					}}
					live={false}
				/>,
			);
			const state = container
				.querySelector("[data-testid=job-event] .tl-tile")
				?.getAttribute("data-state");
			unmount();
			return state;
		};
		expect(told("cancelled")).toBe("int");
		expect(told("completed")).toBe("ok");
		expect(told("failed")).toBe("err");
		expect(told("cancelled", "cancelled")).toBe("int");
		expect(told("completed", "cancelled")).toBe("part");
		expect(told("cancelled", "failed")).toBe("err");
	});

	it("通用 CustomMessage 包裹在 <system-notice> 等 XML 标签内时不再被 Markdown 吞空", () => {
		const msg: JsonRecord = {
			role: "custom",
			customType: "some-extension-notice",
			display: true,
			content:
				'<system-notice id="ext">\n重要扩展提示：不要跳过校验。\n</system-notice>',
		};
		renderInTranscript(<MessageView message={msg} live={false} />);
		expect(screen.getByText(/重要扩展提示：不要跳过校验/)).toBeTruthy();
	});

	it("长通用 CustomMessage 折叠摘要跳过带属性的 XML 开标签", () => {
		const lines = Array.from({ length: 10 }, (_, i) => `第 ${i + 1} 行内容`);
		const msg: JsonRecord = {
			role: "custom",
			customType: "verbose-ext",
			display: true,
			content: `<system-notice id="prelude-guide">\n${lines.join("\n")}\n</system-notice>`,
		};
		renderInTranscript(<MessageView message={msg} live={false} />);
		expect(screen.getByText("第 1 行内容")).toBeTruthy();
		expect(screen.queryByText(/<system-notice/)).toBeNull();
	});

	it("lsp-late-diagnostic 渲染成迟到诊断卡并显示预览行与展开详情", () => {
		const msg: JsonRecord = {
			role: "custom",
			customType: "lsp-late-diagnostic",
			display: true,
			content: "<system-notice>\nLate LSP diagnostics\n</system-notice>",
			details: {
				files: [
					{
						path: "src/app.ts",
						summary: "1 error",
						errored: true,
						messages: ["src/app.ts:12:5 [error] Cannot find name 'foo'"],
					},
				],
			},
		};
		renderInTranscript(<MessageView message={msg} live={false} />);
		const card = screen.getByTestId("late-diagnostics-card");
		expect(card.getAttribute("data-errored")).toBe("true");
		expect(screen.getByText(/Cannot find name 'foo'/)).toBeTruthy();
	});

	it("skill-prompt 直接突出用户指令并将完整技能提示词折叠收起", () => {
		const msg: JsonRecord = {
			role: "custom",
			customType: "skill-prompt",
			display: true,
			content: "[IMPORTANT: User invoked skill]\n\n很长的技能说明正文",
			details: {
				name: "code-review",
				prompt: "/skill:code-review 请重点检查并发安全",
				lineCount: 88,
			},
		};
		renderInTranscript(<MessageView message={msg} live={false} />);
		expect(screen.getByTestId("skill-prompt-card")).toBeTruthy();
		expect(screen.getByText("/skill:code-review")).toBeTruthy();
		expect(screen.getByText("请重点检查并发安全")).toBeTruthy();
		expect(screen.queryByText(/很长的技能说明正文/)).toBeNull();
		fireEvent.click(
			screen.getByRole("button", { name: /展开技能提示词|Show skill prompt/ }),
		);
		expect(screen.getByText(/很长的技能说明正文/)).toBeTruthy();
	});

	it("handoff 剥离 <handoff-context> 标签后可正常展开阅读", () => {
		const msg: JsonRecord = {
			role: "custom",
			customType: "handoff",
			display: true,
			content:
				"<handoff-context>\n已完成数据库迁移，接下来补回归测试。\n</handoff-context>",
		};
		renderInTranscript(<MessageView message={msg} live={false} />);
		const btn = screen.getByRole("button", { name: /会话交接|Handed off/ });
		fireEvent.click(btn);
		expect(screen.getByText(/已完成数据库迁移，接下来补回归测试/)).toBeTruthy();
	});

	it("irc:incoming 渲染发送方与正文，不被 <irc> 标签吞空", () => {
		const msg: JsonRecord = {
			role: "custom",
			customType: "irc:incoming",
			display: true,
			content: "<irc>\nraw\n</irc>",
			details: {
				from: "scout-1",
				fromLabel: "Scout",
				message: "已经定位到配置文件位置",
			},
		};
		renderInTranscript(<MessageView message={msg} live={false} />);
		expect(screen.getByTestId("irc-message-card")).toBeTruthy();
		expect(screen.getByText("Scout")).toBeTruthy();
		expect(screen.getByText("已经定位到配置文件位置")).toBeTruthy();
	});

	it("irc:relay 头部分列发送方 / 接收方名签，正文去掉重复署名", () => {
		const msg: JsonRecord = {
			role: "custom",
			customType: "irc:relay",
			display: true,
			content:
				"[IRC `M37SwapS6` → `M37ApiS7`]\n\nM37SwapS6：ErrSwapping 已加，你那条可直接删掉。",
			details: {
				from: "M37SwapS6",
				to: "M37ApiS7",
				body: "M37SwapS6：ErrSwapping 已加，你那条可直接删掉。",
			},
		};
		const { container } = renderInTranscript(
			<MessageView message={msg} live={false} />,
		);
		const card = screen.getByTestId("irc-message-card");
		expect(card.getAttribute("aria-label")).toMatch(/M37SwapS6 → M37ApiS7$/);
		const agent = (role: string) =>
			container.querySelector(`[data-irc-agent="${role}"]`)?.textContent;
		expect(agent("from")).toBe("M37SwapS6");
		expect(agent("to")).toBe("M37ApiS7");
		expect(screen.getByTestId("irc-body").textContent).toBe(
			"ErrSwapping 已加，你那条可直接删掉。",
		);
	});

	it("AssistantMessage 遇到 Core 静默中止哨兵时不显示中断提示框", () => {
		const silent: JsonRecord = {
			role: "assistant",
			stopReason: "aborted",
			errorMessage: SILENT_ABORT_MARKER,
			content: [{ type: "text", text: "切入执行阶段" }],
		};
		renderInTranscript(<MessageView message={silent} live={false} />);
		expect(screen.getByText("切入执行阶段")).toBeTruthy();
		expect(screen.queryByText(/已中断|Aborted/)).toBeNull();
	});

	it("CompactionCard 存在 warning 时在展开体展示警告", () => {
		renderInTranscript(
			<CompactionCard
				entry={{
					tokensBefore: 120000,
					tokensAfter: 18000,
					warning: "部分旧工具输出被截断",
					summary: "摘要正文 <placeholder>",
				}}
			/>,
		);
		fireEvent.click(
			screen.getByRole("button", { name: /上下文已压缩|Context compacted/ }),
		);
		expect(screen.getByText("部分旧工具输出被截断")).toBeTruthy();
		expect(screen.getByText(/<placeholder>/)).toBeTruthy();
	});

	it("压缩分隔线写明压到多少、省了多少；没有摘要时不可展开，缺读数时不画问号", () => {
		const { container, rerender } = renderInTranscript(
			<CompactionCard
				entry={{ tokensBefore: 120000, tokensAfter: 18000, method: "remote" }}
			/>,
		);
		expect(container.textContent).toMatch(/120.*→ 18.*85%/);
		expect(screen.queryByRole("button")).toBeNull();
		rerender(<CompactionCard entry={{ tokensBefore: 120000 }} />);
		expect(container.textContent).not.toMatch(/[?→%]/);
	});

	it("layoutTurns 将 skill-prompt 视作回合边界", () => {
		const u = { input: 100, output: 10, cacheRead: 0, cost: 0 };
		const items = [
			{
				kind: "message" as const,
				key: "e1",
				seq: 1,
				message: {
					role: "assistant",
					content: [{ type: "text", text: "a" }],
					usage: { ...u, cost: { total: 0 } },
				},
				live: false,
			},
			{
				kind: "custom_message" as const,
				key: "e2",
				seq: 2,
				entry: {
					customType: "skill-prompt",
					display: true,
					content: "body",
					details: { name: "review" },
				},
			},
			{
				kind: "message" as const,
				key: "e3",
				seq: 3,
				message: {
					role: "assistant",
					content: [{ type: "text", text: "b" }],
					usage: { ...u, cost: { total: 0 } },
				},
				live: false,
			},
		];
		const { starts, footers } = layoutTurns(items);
		expect([...starts]).toEqual([0, 2]);
		expect([...footers.keys()]).toEqual([0, 2]);
	});
});

describe("CoordinatorStopLine：Space 协调者中止本回合", () => {
	const stop = (details?: JsonRecord): JsonRecord => ({
		role: "custom",
		customType: "oryn-coordinator-stop",
		display: true,
		excludeFromContext: true,
		content: "x",
		...(details ? { details } : {}),
	});

	it("写明哪个 Space 与原因，原因里的标记不解释", () => {
		renderInTranscript(
			<MessageView
				message={stop({
					space: "甲",
					reason: "**跑偏** <b>x</b> [a](http://b)",
				})}
				live={false}
			/>,
		);
		const line = screen.getByTestId("coordinator-stop");
		expect(line.textContent).toContain("Space「甲」的协调者中止了本回合");
		expect(line.textContent).toContain("原因：**跑偏** <b>x</b> [a](http://b)");
		expect(line.querySelector("b, strong, a")).toBeNull();
	});

	it("公开分享里没有 Space 名与原因时仍写明是协调者中止的", () => {
		renderInTranscript(<MessageView message={stop()} live={false} />);
		const card = screen.getByTestId("coordinator-stop");
		expect(card).toHaveAccessibleName("Space 协调者中止了本回合");
		// 没有原因就没有可展开的内容
		expect(within(card).queryByRole("button")).toBeNull();
	});
});

describe("AgentCrashCard：agent 回合中途崩溃（issue #9）", () => {
	const crash: JsonRecord = {
		role: "custom",
		customType: "oryn-agent-crash",
		display: true,
		content: "The agent process exited unexpectedly…",
		details: {
			exitCode: 134,
			stderrTail: "panic: thread spawn failed\nAborted",
			interruptedTools: [{ toolCallId: "call_1", toolName: "wait" }],
		},
	};
	const entry = (
		seq: number,
		entryId: string,
		type: string,
		payload: JsonRecord,
	): Entry =>
		({ seq, file: "s.jsonl", entryId, type, payload }) as unknown as Entry;
	const crashEntry = entry(2, "crash1", "custom_message", {
		type: "custom_message",
		...crash,
	});
	const userEntry = entry(3, "u2", "message", {
		type: "message",
		message: { role: "user", content: "接着做" },
	});

	it("警示提示、被中断的工具名、可展开的 stderr 尾；分享页没有「继续」", () => {
		renderInTranscript(
			<MessageView message={crash} entryId="crash1" live={false} />,
		);
		const card = screen.getByTestId("agent-crash-card");
		expect(card.textContent).toContain(
			"agent 进程意外退出（退出码 134），本轮已中断",
		);
		expect(screen.getByTestId("agent-crash-tools").textContent).toContain(
			"wait",
		);
		expect(screen.queryByTestId("agent-crash-stderr")).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: /stderr 尾部/ }));
		expect(screen.getByTestId("agent-crash-stderr").textContent).toContain(
			"panic: thread spawn failed",
		);
		expect(screen.queryByTestId("agent-crash-continue")).toBeNull();
	});

	it("在末尾且线程不在工作时给「继续」，经发送消息的通路发续跑提示；之后有新消息就不再给", async () => {
		const threadId = "T-crash";
		const store = getThreadStore(threadId);
		store.setState({ entries: [crashEntry], running: false });
		renderInTranscript(
			<MessageView message={crash} entryId="crash1" live={false} />,
			makeCtx({ threadId, readOnly: false }),
		);
		const button = screen.getByTestId("agent-crash-continue");
		await act(async () => {
			fireEvent.click(button);
		});
		expect(sendGeneratedPrompt).toHaveBeenCalledWith(
			threadId,
			expect.stringContaining("继续上一轮被中断的工作"),
		);
		expect(screen.queryByTestId("agent-crash-continue")).toBeNull();
	});

	it("之后已有用户消息或线程在工作时不给「继续」", () => {
		const threadId = "T-crash-2";
		const store = getThreadStore(threadId);
		store.setState({ entries: [crashEntry, userEntry], running: false });
		renderInTranscript(
			<MessageView message={crash} entryId="crash1" live={false} />,
			makeCtx({ threadId, readOnly: false }),
		);
		expect(screen.queryByTestId("agent-crash-continue")).toBeNull();
		act(() => store.setState({ entries: [crashEntry], running: true }));
		expect(screen.queryByTestId("agent-crash-continue")).toBeNull();
		act(() => store.setState({ running: false }));
		expect(screen.getByTestId("agent-crash-continue")).toBeTruthy();
	});
});
