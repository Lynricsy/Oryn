/**
 * task 工具卡片的 agent 头像（M13 R12 / R9）：参数卡用 `unknown`，结果卡按结果状态；分享页只用公开身份里的
 * 自定义头像，站内宿主缺省时只用默认字形。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";
import type { Schemas } from "../../api/client";
import {
	TranscriptContext,
	type TranscriptContextValue,
} from "../../components/transcript/context";
import { ToolCard } from "../../components/transcript/MessageView";
import { agentDefaultGlyph } from "../../lib/avatar-defaults";
import type { JsonRecord } from "../../state/message-builder";
import { ToolView } from "../ToolView";

const IMAGE = "data:image/png;base64,iVBORw0KGgo=";

function shareCtx(
	agentFaces: readonly Schemas["PublicAgentIdentity"][],
	toolResults = new Map<string, JsonRecord>(),
): TranscriptContextValue {
	return {
		threadId: "share:x",
		toolResults,
		liveTools: {},
		subagents: {},
		openSubagent: () => undefined,
		forkFrom: () => undefined,
		rewindTo: () => undefined,
		labelEntry: () => undefined,
		readOnly: true,
		agentFaces,
	};
}

function wrap(ctx: TranscriptContextValue, node: ReactNode) {
	// 与分享页一样：转录子树的查询一律不发请求
	const client = new QueryClient({
		defaultOptions: { queries: { enabled: false, retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<TranscriptContext.Provider value={ctx}>
				{node}
			</TranscriptContext.Provider>
		</QueryClientProvider>,
	);
}

describe("task 卡片的 agent 头像", () => {
	it("分享页：设了自定义头像的 agent 渲染为图片，参数卡状态为 unknown", () => {
		const { container } = wrap(
			shareCtx([{ name: "scout", avatarImage: IMAGE }]),
			<ToolCard
				toolCallId="c1"
				name="task"
				args={{ tasks: [{ name: "Alpha", agent: "scout", task: "看一眼" }] }}
			/>,
		);
		const img = container.querySelector('img[data-avatar="image"]');
		expect(img).not.toBeNull();
		expect(img).toHaveAttribute("src", IMAGE);
		expect(img?.closest("[data-state]")).toHaveAttribute(
			"data-state",
			"unknown",
		);
		expect(img?.closest("[data-state]")).toHaveAttribute("title", "scout");
	});

	it("分享页：公开身份里没有的 agent 用默认字形，不显示别的 agent 的头像", () => {
		const { container } = wrap(
			shareCtx([{ name: "scout", avatarImage: IMAGE }]),
			<ToolCard
				toolCallId="c1"
				name="task"
				args={{ tasks: [{ name: "Beta", agent: "reviewer", task: "审一下" }] }}
			/>,
		);
		expect(container.querySelector('img[data-avatar="image"]')).toBeNull();
		const face = container.querySelector('[data-avatar="default"]');
		expect(face).toHaveTextContent(agentDefaultGlyph("reviewer"));
	});

	it("结果卡按结果状态取头像状态，tooltip 是 agent 名与状态", () => {
		const results = new Map<string, JsonRecord>([
			[
				"c1",
				{
					role: "toolResult",
					toolCallId: "c1",
					content: [{ type: "text", text: "ok" }],
					details: {
						results: [
							{ id: "Alpha", agent: "scout", exitCode: 0, output: "done" },
							{ id: "Beta", agent: "scout", exitCode: 1, output: "" },
							{ id: "Gamma", agent: "scout", exitCode: 1, aborted: true },
						],
					},
				},
			],
		]);
		const { container } = wrap(
			shareCtx([{ name: "scout", avatarIcon: "S" }], results),
			<ToolCard
				toolCallId="c1"
				name="task"
				args={{
					tasks: [
						{ name: "Alpha", agent: "scout", task: "a" },
						{ name: "Beta", agent: "scout", task: "b" },
						{ name: "Gamma", agent: "scout", task: "c" },
					],
				}}
			/>,
		);
		fireEvent.click(container.querySelector(".tv-head") as HTMLElement);
		// 名册行（data-agent-id）的头像按结果状态；派工单里的头像没有运行状态
		const stateOf = (id: string) =>
			container.querySelector(`[data-agent-id="${id}"] [data-state]`);
		expect(stateOf("Alpha")).toHaveAttribute("data-state", "done");
		expect(stateOf("Alpha")).toHaveAttribute("title", "scout · 已完成");
		expect(stateOf("Beta")).toHaveAttribute("data-state", "failed");
		expect(stateOf("Gamma")).toHaveAttribute("data-state", "aborted");
		// 自定义字形头像（公开身份里的 avatarIcon）
		expect(container.querySelector('[data-avatar="icon"]')).toHaveTextContent(
			"S",
		);
	});

	it("宿主不提供头像时（导出、测试）只用默认字形，不需要查询客户端", () => {
		const { container } = render(
			<ToolView
				name="task"
				args={{ agent: "scout", task: "看一眼" }}
				defaultOpen
			/>,
		);
		const face = container.querySelector('[data-avatar="default"]');
		expect(face).toHaveTextContent(agentDefaultGlyph("scout"));
		expect(face?.closest("[data-state]")).toHaveAttribute(
			"data-state",
			"unknown",
		);
	});
});

describe("task 卡片的进度", () => {
	it("运行中：头部读数按进度帧给完成数 / 总数，名册行给阶段与完成百分比", () => {
		const { container } = render(
			<ToolView
				name="task"
				args={{
					tasks: [
						{ name: "A", agent: "scout", task: "a" },
						{ name: "B", agent: "scout", task: "b" },
					],
				}}
				running
				partialResult={{
					content: [],
					details: {
						results: [],
						progress: [
							{ id: "A", agent: "scout", status: "completed" },
							{
								id: "B",
								agent: "scout",
								status: "running",
								stage: "读取 hub.go",
								completionPercent: 62,
								currentTool: "read",
								currentToolArgs: "internal/realtime/hub.go",
							},
						],
					},
				}}
				defaultOpen
			/>,
		);
		expect(container.querySelector(".tv-meta")).toHaveTextContent("1/2");
		const row = container.querySelector('[data-agent-id="B"]');
		expect(row).toHaveTextContent("读取 hub.go");
		expect(row).toHaveTextContent("62%");
		expect(row?.querySelector('[role="progressbar"]')).toHaveAttribute(
			"aria-valuenow",
			"62",
		);
		// 没有意图：只显示工具名，不拿参数凑
		expect(row?.querySelector(".tv-subagent-now")).toHaveTextContent(/^read$/);
	});

	it("结束：名册按派工顺序，失败的读数标红，输出预览按 Markdown 渲染", () => {
		const { container } = render(
			<ToolView
				name="task"
				args={{
					tasks: [
						{ name: "A", task: "a" },
						{ name: "B", task: "b" },
					],
				}}
				result={{
					content: [{ type: "text", text: "done" }],
					details: {
						results: [
							{
								index: 1,
								id: "B",
								exitCode: 1,
								output: "",
								error: "boom",
								durationMs: 1000,
							},
							{
								index: 0,
								id: "A",
								exitCode: 0,
								output: "**ok**",
								durationMs: 5000,
							},
						],
						totalDurationMs: 5200,
					},
				}}
				defaultOpen
			/>,
		);
		const meta = container.querySelector(".tv-meta");
		expect(meta).toHaveTextContent("1 个完成1 个失败");
		const ids = [...container.querySelectorAll("[data-agent-id]")].map((el) =>
			el.getAttribute("data-agent-id"),
		);
		expect(ids).toEqual(["A", "B"]);
		expect(
			container.querySelector('[data-agent-id="A"] strong'),
		).toHaveTextContent("ok");
		expect(container.querySelector('[data-agent-id="B"]')).toHaveTextContent(
			"boom",
		);
	});

	it("混合批次：结果只有阻塞项时，后台项按进度行补上，总数是整批，后台项未结束不算完成", () => {
		const { container } = render(
			<ToolView
				name="task"
				args={{
					tasks: [
						{ name: "A", task: "a" },
						{ name: "B", task: "b" },
					],
				}}
				result={{
					content: [{ type: "text", text: "done" }],
					details: {
						results: [{ index: 0, id: "A", exitCode: 0, output: "**ok**" }],
						progress: [
							{ index: 0, id: "A", status: "completed" },
							{ index: 1, id: "B", status: "running", stage: "读取 hub.go" },
						],
						async: { state: "running", jobId: "B", type: "task" },
					},
				}}
				defaultOpen
			/>,
		);
		const meta = container.querySelector(".tv-meta");
		expect(meta).toHaveTextContent("1/2");
		expect(meta?.querySelector(".tv-meta-ok")).toBeNull();
		const ids = [...container.querySelectorAll("[data-agent-id]")].map((el) =>
			el.getAttribute("data-agent-id"),
		);
		expect(ids).toEqual(["A", "B"]);
		expect(
			container.querySelector('[data-agent-id="A"] strong'),
		).toHaveTextContent("ok");
		expect(container.querySelector('[data-agent-id="B"]')).toHaveTextContent(
			"读取 hub.go",
		);
	});
});

describe("task 卡片：没开始的与被中断的", () => {
	const args = {
		tasks: [
			{ name: "A", task: "查日志" },
			{ name: "B", task: "改配置" },
			{ name: "C", task: "写说明" },
		],
	};

	it("名册只有先开始的几个时，还没开始的仍列出名字与任务，不重复", () => {
		const { container } = render(
			<ToolView
				name="task"
				args={args}
				running
				partialResult={{
					content: [],
					details: {
						progress: [{ index: 0, id: "A", status: "running" }],
					},
				}}
				defaultOpen
			/>,
		);
		const queued = [...container.querySelectorAll(".tv-dispatch-item")].map(
			(el) => el.textContent,
		);
		expect(queued).toHaveLength(2);
		expect(queued[0]).toContain("改配置");
		expect(queued[1]).toContain("写说明");
		expect(container.querySelectorAll("[data-agent-id]")).toHaveLength(1);
	});

	it("主人中断的派工：写「已中断」，不写失败", () => {
		const { container } = render(
			<ToolView
				name="task"
				args={{ tasks: args.tasks.slice(0, 1) }}
				result={{
					content: [],
					details: {
						results: [{ index: 0, id: "A", exitCode: 1, aborted: true }],
						orynStopped: true,
					},
				}}
			/>,
		);
		expect(container.querySelector(".tv-head")).toHaveTextContent("已中断");
		expect(container.querySelector(".tv-head")).not.toHaveTextContent("失败");
		expect(container.querySelector(".tv-status--int")).not.toBeNull();
	});
});

describe("task 卡片：有成有败、全部失败、数量很多", () => {
	const batch = (codes: number[], extra?: { isError?: boolean }) => (
		<ToolView
			name="task"
			args={{
				tasks: codes.map((_, i) => ({
					name: `W${i}`,
					agent: "task",
					task: `第 ${i} 项任务`,
				})),
			}}
			result={{
				content: [{ type: "text", text: "done" }],
				details: {
					results: codes.map((exitCode, index) => ({
						index,
						id: `W${index}`,
						agent: "task",
						exitCode,
						output: `产出 ${index}`,
					})),
				},
				...extra,
			}}
			defaultOpen
		/>
	);
	const statusOf = (el: HTMLElement) =>
		[...(el.querySelector(".tv-head > .tv-status")?.classList ?? [])].filter(
			(c) => c.startsWith("tv-status--"),
		);

	it("卡头状态：全部成功、部分失败、全部失败各不相同，部分失败写明各几个", () => {
		const ok = render(batch([0, 0, 0]));
		expect(statusOf(ok.container)).toEqual(["tv-status--ok"]);
		// Core 有一个失败就把整次结果标成出错
		const part = render(batch([0, 0, 1], { isError: true }));
		expect(statusOf(part.container)).toEqual(["tv-status--part"]);
		expect(part.container.querySelector(".tv-card--error")).toBeNull();
		expect(part.container.querySelector(".tv-meta")).toHaveTextContent(
			"2 个完成1 个失败",
		);
		const bad = render(batch([1, 1, 1]));
		expect(statusOf(bad.container)).toEqual(["tv-status--err"]);
		expect(bad.container.querySelector(".tv-meta")).toHaveTextContent(
			/^3 个失败$/,
		);
	});

	it("30 个子 agent：每个只列一行，点开才显示任务与结果", () => {
		const { container } = render(batch(Array.from({ length: 30 }, () => 0)));
		expect(container.querySelectorAll("[data-agent-id]")).toHaveLength(30);
		expect(container.querySelector(".tv-dispatch-item")).toBeNull();
		const row = container.querySelector('[data-agent-id="W7"]') as HTMLElement;
		expect(row).toHaveTextContent("第 7 项任务");
		expect(row).not.toHaveTextContent("产出 7");
		fireEvent.click(row.querySelector("[aria-expanded]") as HTMLElement);
		expect(row).toHaveTextContent("产出 7");
	});
});

describe("task 卡片跟着后台任务的帧走", () => {
	// 派发那一刻的快照：子 agent 还在排队
	const spawned = {
		role: "toolResult",
		toolCallId: "tc1",
		toolName: "task",
		content: [{ type: "text", text: "Spawned agent `A`" }],
		details: {
			results: [],
			progress: [{ index: 0, id: "A", agent: "scout", status: "pending" }],
			async: { state: "running", jobId: "A", type: "task" },
		},
		isError: false,
	};
	const settled = {
		content: [{ type: "text", text: "Background task A complete." }],
		details: {
			results: [],
			progress: [
				{
					index: 0,
					id: "A",
					agent: "scout",
					status: "completed",
					durationMs: 4000,
				},
			],
			async: { state: "completed", jobId: "A", type: "task" },
		},
	};

	it("调用返回后推来的帧替换派发快照：不再显示排队中，读数为已完成", () => {
		const ctx: TranscriptContextValue = {
			...shareCtx([], new Map([["tc1", spawned]])),
			readOnly: false,
			liveTools: {
				tc1: {
					toolCallId: "tc1",
					toolName: "task",
					startedAt: 1,
					ended: false,
					partialResult: settled,
					jobFrame: settled,
				},
			},
		};
		const { container } = wrap(
			ctx,
			<ToolCard
				toolCallId="tc1"
				name="task"
				args={{ name: "A", agent: "scout", task: "a" }}
			/>,
		);
		fireEvent.click(container.querySelector(".tv-head") as Element);
		const meta = container.querySelector(".tv-meta");
		expect(meta).toHaveTextContent("1/1");
		expect(meta?.querySelector(".tv-meta-ok")).not.toBeNull();
		expect(container).not.toHaveTextContent("排队中");
	});

	it("只有派发快照（没有返回后的帧）时照实显示排队", () => {
		const ctx = shareCtx([], new Map([["tc1", spawned]]));
		const { container } = wrap(
			ctx,
			<ToolCard
				toolCallId="tc1"
				name="task"
				args={{ name: "A", agent: "scout", task: "a" }}
			/>,
		);
		fireEvent.click(container.querySelector(".tv-head") as Element);
		expect(container.querySelector(".tv-meta")).toHaveTextContent("0/1");
		expect(container).toHaveTextContent("排队中");
	});
});
