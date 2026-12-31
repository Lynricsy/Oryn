import { describe, expect, it } from "vitest";
import type { Entry, Thread } from "../api/client";
import { isThreadBusy } from "./actions";
import { mergeJobs } from "./jobs";
import { parsePartialJson } from "./message-builder";
import { reduceThread, type ThreadStore } from "./stores";
import {
	applyEntries,
	applyFrame,
	applyLiveReset,
	applySnapshot,
	btwHistoryFrames,
	effectsOf,
	initialThreadState,
	type OmpFrame,
	SESSION_EVENT_TYPES,
	snapshotEffects,
	type ThreadViewState,
} from "./thread-reducer";
import { buildTranscript } from "./transcript";

const TID = "T-test";

function frames(s: ThreadViewState, list: OmpFrame[]): ThreadViewState {
	return list.reduce(applyFrame, s);
}

let seq = 0;
function msgEntry(
	id: string,
	message: Record<string, unknown>,
	parentId?: string,
): Entry {
	seq++;
	return {
		seq,
		file: "s.jsonl",
		entryId: id,
		parentId,
		type: "message",
		ts: typeof message.timestamp === "number" ? message.timestamp : 0,
		payload: { type: "message", id, parentId: parentId ?? null, message },
	};
}

const upd = (ev: Record<string, unknown>): OmpFrame => ({
	type: "message_update",
	messageId: "m1",
	message: { role: "assistant" },
	assistantMessageEvent: ev,
});

describe("叠加层里的工具由主会话的结果落定", () => {
	it("子 agent 会话里编号相同的结果不清掉主会话在跑的工具", () => {
		const running = frames(initialThreadState(TID), [
			{ type: "agent_start" },
			{
				type: "tool_execution_start",
				toolCallId: "call_0",
				toolName: "task",
				args: {},
			},
		]);
		const landed = msgEntry("r", { role: "toolResult", toolCallId: "call_0" });
		const sub = { ...landed, file: "s/Kid.jsonl" };
		expect(
			applyEntries(running, { entries: [sub] }).liveTools.call_0,
		).toBeDefined();
		expect(
			applyEntries(running, { entries: [landed] }).liveTools.call_0,
		).toBeUndefined();
	});
});

describe("帧 reducer：流式消息", () => {
	it("delta 投影重建思考、文本与工具调用参数", () => {
		const s = frames(initialThreadState(TID), [
			{ type: "agent_start" },
			{
				type: "message_start",
				messageId: "m1",
				message: { role: "assistant", content: [], timestamp: 1000 },
			},
			upd({
				type: "thinking_start",
				contentIndex: 0,
				block: { type: "thinking", thinking: "" },
			}),
			upd({ type: "thinking_delta", contentIndex: 0, delta: "想一" }),
			upd({ type: "thinking_delta", contentIndex: 0, delta: "想" }),
			upd({
				type: "text_start",
				contentIndex: 1,
				block: { type: "text", text: "" },
			}),
			upd({ type: "text_delta", contentIndex: 1, delta: "Hel" }),
			upd({ type: "text_delta", contentIndex: 1, delta: "lo" }),
			upd({
				type: "toolcall_start",
				contentIndex: 2,
				block: { type: "toolCall", id: "tc1", name: "bash", arguments: {} },
			}),
			upd({
				type: "toolcall_delta",
				contentIndex: 2,
				delta: '{"command":"una',
			}),
		]);
		expect(s.running).toBe(true);
		const content = s.liveMessage?.message.content as Record<string, unknown>[];
		expect(content[0]).toMatchObject({ type: "thinking", thinking: "想一想" });
		expect(content[1]).toMatchObject({ type: "text", text: "Hello" });
		// 残缺 JSON 也能先显示已有参数
		expect(content[2]).toMatchObject({
			type: "toolCall",
			id: "tc1",
			arguments: { command: "una" },
		});
		expect(s.liveMessage?.ended).toBe(false);

		const ended = applyFrame(s, {
			type: "message_end",
			messageId: "m1",
			message: {
				role: "assistant",
				content: [{ type: "text", text: "Hello" }],
				timestamp: 1000,
			},
		});
		expect(ended.liveMessage?.ended).toBe(true);
		expect(ended.liveMessage?.timestamp).toBe(1000);
	});

	it("在途消息在提交帧报出的条目入库后清除", () => {
		let s = frames(initialThreadState(TID), [
			{
				type: "message_start",
				messageId: "m1",
				message: { role: "assistant", content: [], timestamp: 2000 },
			},
			upd({ type: "text_delta", contentIndex: 0, delta: "hi" }),
			{ type: "oryn_entry_committed", messageId: "m1", entryId: "e1" },
		]);
		// 不是提交帧报的那条：不覆盖
		s = applyEntries(s, {
			entries: [
				msgEntry("e0", { role: "assistant", content: [], timestamp: 2000 }),
			],
		});
		expect(s.liveMessage).not.toBeNull();
		s = applyEntries(s, {
			entries: [
				msgEntry("e1", {
					role: "assistant",
					content: [{ type: "text", text: "hi" }],
					timestamp: 2000,
				}),
			],
			leafEntryId: "e1",
		});
		expect(s.liveMessage).toBeNull();
		expect(s.leafEntryId).toBe("e1");
	});

	it("下一个 message_start 替换上一条在途消息", () => {
		const s = frames(initialThreadState(TID), [
			{
				type: "message_start",
				messageId: "a",
				message: { role: "user", content: "x", timestamp: 1 },
			},
			{
				type: "message_start",
				messageId: "b",
				message: { role: "assistant", content: [], timestamp: 2 },
			},
		]);
		expect(s.liveMessage?.messageId).toBe("b");
	});
});

describe("帧 reducer：工具生命周期", () => {
	it("start → update → stream → end，toolResult 条目按 toolCallId 清除", () => {
		let s = frames(initialThreadState(TID), [
			{
				type: "tool_execution_start",
				toolCallId: "tc1",
				toolName: "bash",
				args: { command: "ls" },
			},
			{
				type: "tool_execution_update",
				toolCallId: "tc1",
				toolName: "bash",
				partialResult: { content: [{ type: "text", text: "a" }] },
			},
			{
				type: "tool_stream_update",
				toolCallId: "tc1",
				toolName: "bash",
				update: { chunk: 1 },
			},
		]);
		expect(s.liveTools.tc1).toMatchObject({
			toolName: "bash",
			args: { command: "ls" },
			ended: false,
			streamUpdate: { chunk: 1 },
		});
		s = applyFrame(s, {
			type: "tool_execution_end",
			toolCallId: "tc1",
			toolName: "bash",
			result: { content: [] },
			isError: false,
		});
		expect(s.liveTools.tc1?.ended).toBe(true);
		s = applyEntries(s, {
			entries: [
				msgEntry("r1", {
					role: "toolResult",
					toolCallId: "tc1",
					toolName: "bash",
					content: [],
					isError: false,
					timestamp: 5,
				}),
			],
		});
		expect(s.liveTools.tc1).toBeUndefined();
		expect(s.liveToolOrder).toEqual([]);
	});

	it("父工具清除时一并清掉其子 agent", () => {
		let s = frames(initialThreadState(TID), [
			{ type: "tool_execution_start", toolCallId: "task1", toolName: "task" },
			{
				type: "subagent_lifecycle",
				payload: {
					id: "sa1",
					index: 0,
					agent: "explore",
					status: "started",
					parentToolCallId: "task1",
				},
			},
		]);
		expect(Object.keys(s.subagents)).toHaveLength(1);
		s = applyEntries(s, {
			entries: [
				msgEntry("r2", {
					role: "toolResult",
					toolCallId: "task1",
					toolName: "task",
					content: [],
					isError: false,
					timestamp: 6,
				}),
			],
		});
		expect(s.subagents).toEqual({});
	});

	it("没有 start、也不是后台任务进度的工具帧一律丢弃", () => {
		// 例如 live.reset 丢掉了 start 的同步调用：开出来的卡等不到结果，会一直显示运行中
		const s = frames(initialThreadState(TID), [
			{
				type: "tool_execution_update",
				toolCallId: "c1",
				toolName: "bash",
				partialResult: { content: [{ type: "text", text: "tail" }] },
			},
			{
				type: "tool_stream_update",
				toolCallId: "c1",
				toolName: "bash",
				update: {},
			},
			{ type: "tool_execution_end", toolCallId: "c1", toolName: "bash" },
		]);
		expect(s.liveTools).toEqual({});
		expect(buildTranscript(s).items).toEqual([]);
	});

	it("后台任务在结果入库之后推的进度：交给任务视图，不在转录末尾开运行中的卡", () => {
		const asyncDetails = (state: string) => ({
			async: { state, jobId: "grep", type: "bash" },
		});
		let s = frames(initialThreadState(TID), [
			{ type: "tool_execution_start", toolCallId: "job1", toolName: "bash" },
		]);
		const result = msgEntry("r1", {
			role: "toolResult",
			toolCallId: "job1",
			toolName: "bash",
			content: [{ type: "text", text: "started" }],
			details: asyncDetails("running"),
			isError: false,
			timestamp: 5,
		});
		s = applyEntries(s, { entries: [result] });
		expect(s.liveTools.job1).toBeUndefined();
		s = applyFrame(s, {
			type: "tool_execution_update",
			toolCallId: "job1",
			toolName: "bash",
			partialResult: {
				content: [{ type: "text", text: "D17 FAIL" }],
				details: asyncDetails("completed"),
			},
		});
		const job = mergeJobs(s.entries, s.liveTools, undefined, false).jobs.find(
			(j) => j.toolCallId === "job1",
		);
		expect(job?.output).toBe("D17 FAIL");
		expect(job?.status).toBe("completed");
		// 调用不在已加载的条目里（补发窗口之外）时也不会变成末尾的孤儿卡
		expect(buildTranscript({ ...s, entries: [] }).items).toEqual([]);
	});

	it("后台任务的最新帧只收调用返回之后的：返回前的进度帧不替换调用结果，也不开孤儿卡", () => {
		const frame = (state: string, status: string) => ({
			content: [],
			details: {
				progress: [{ id: "A", status }],
				async: { state, jobId: "A", type: "task" },
			},
		});
		let s = frames(initialThreadState(TID), [
			{ type: "tool_execution_start", toolCallId: "t1", toolName: "task" },
			{
				type: "tool_execution_update",
				toolCallId: "t1",
				toolName: "task",
				partialResult: frame("running", "pending"),
			},
		]);
		expect(s.liveTools.t1?.jobFrame).toBeUndefined();
		s = frames(s, [
			{
				type: "tool_execution_end",
				toolCallId: "t1",
				toolName: "task",
				result: frame("running", "pending"),
			},
			{
				type: "tool_execution_update",
				toolCallId: "t1",
				toolName: "task",
				partialResult: frame("completed", "completed"),
			},
		]);
		expect(s.liveTools.t1?.jobFrame).toEqual(frame("completed", "completed"));
		expect(s.liveToolOrder).toEqual(["t1"]);
		// 结果入库后（叠加层的卡已清掉）再来的帧照样记下，但不进叠加层顺序
		s = applyEntries(s, {
			entries: [
				msgEntry("r1", {
					role: "toolResult",
					toolCallId: "t1",
					toolName: "task",
					...frame("running", "pending"),
					isError: false,
					timestamp: 5,
				}),
			],
		});
		s = frames(s, [
			{
				type: "tool_execution_update",
				toolCallId: "t1",
				toolName: "task",
				partialResult: frame("running", "running"),
			},
			{
				type: "tool_execution_update",
				toolCallId: "t1",
				toolName: "task",
				partialResult: frame("completed", "completed"),
			},
		]);
		expect(s.liveTools.t1?.jobFrame).toEqual(frame("completed", "completed"));
		expect(s.liveToolOrder).toEqual([]);
	});

	it("嵌套派发：按 id 区分同 index 的子 agent，lifecycle 与 progress 都合并 parentSubagentId", () => {
		const s = frames(initialThreadState(TID), [
			{
				type: "subagent_lifecycle",
				payload: { id: "0-Scout", index: 0, agent: "scout", status: "started" },
			},
			// 子 agent 自己的 task 调用里同样从 0 编号
			{
				type: "subagent_lifecycle",
				payload: {
					id: "0-Scout.0-Worker",
					index: 0,
					agent: "worker",
					status: "started",
					parentSubagentId: "0-Scout",
				},
			},
			{
				type: "subagent_progress",
				payload: {
					index: 0,
					agent: "leaf",
					task: "t",
					parentSubagentId: "0-Scout.0-Worker",
					progress: { id: "0-Scout.0-Worker.0-Leaf", status: "running" },
				},
			},
			{
				type: "subagent_progress",
				payload: {
					index: 0,
					agent: "scout",
					task: "t",
					progress: { id: "0-Scout", status: "running" },
				},
			},
		]);
		expect(
			Object.values(s.subagents).map((x) => [
				x.id,
				x.agent,
				x.parentSubagentId,
			]),
		).toEqual([
			["0-Scout", "scout", undefined],
			["0-Scout.0-Worker", "worker", "0-Scout"],
			["0-Scout.0-Worker.0-Leaf", "leaf", "0-Scout.0-Worker"],
		]);
	});
});

describe("live.reset", () => {
	it("丢弃叠加层，直到下一个 message_start 之前忽略流式更新", () => {
		let s = frames(initialThreadState(TID), [
			{
				type: "message_start",
				messageId: "m1",
				message: { role: "assistant", content: [], timestamp: 1 },
			},
			upd({ type: "text_delta", contentIndex: 0, delta: "x" }),
			{ type: "tool_execution_start", toolCallId: "tc1", toolName: "read" },
		]);
		s = applyLiveReset(s, false);
		expect(s.liveMessage).toBeNull();
		expect(s.liveTools).toEqual({});
		s = applyFrame(s, upd({ type: "text_delta", contentIndex: 0, delta: "y" }));
		expect(s.liveMessage).toBeNull();
		s = applyFrame(s, {
			type: "message_start",
			messageId: "m2",
			message: { role: "assistant", content: [], timestamp: 9 },
		});
		expect(s.liveMessage?.messageId).toBe("m2");
		expect(s.liveSuppressed).toBe(false);
	});

	it("live.reset 作废工作标志、待答 UI、计划提案与子 agent（W3）", () => {
		let s = frames(initialThreadState(TID), [
			{ type: "agent_start" },
			{
				type: "extension_ui_request",
				id: "u1",
				method: "select",
				title: "approve?",
				options: ["yes", "no"],
			},
			{
				type: "plan_proposal",
				title: "p",
				plan: "x",
				suggestedFileName: "p.md",
				options: [],
			},
			{
				type: "subagent_lifecycle",
				payload: { index: 0, id: "a", status: "started" },
			},
		]);
		expect(s.running).toBe(true);
		expect(s.pendingUi).toHaveLength(1);
		s = applyLiveReset(s, false);
		s = reduceThread(s, {
			type: "thread",
			thread: { id: TID, state: "idle" } as unknown as Thread,
		});
		expect(s.running).toBe(false);
		expect(isThreadBusy(s as ThreadStore)).toBe(false);
		expect(s.pendingUi).toEqual([]);
		expect(s.planProposal).toBeNull();
		expect(s.subagents).toEqual({});
	});
});

describe("活动快照的失效点（activityRev / procEndedAt）", () => {
	it("live.reset{processEnded:true}：activityRev 加一并记下进程结束时刻", () => {
		const before = Date.now();
		const s = applyLiveReset(initialThreadState(TID), true);
		expect(s.activityRev).toBe(1);
		expect(s.procEndedAt).toBeGreaterThanOrEqual(before);
		expect(s.procEndedAt).toBeGreaterThan(0);
	});

	it("live.reset{processEnded:false}：只加 activityRev", () => {
		const s0 = { ...initialThreadState(TID), procEndedAt: 42 };
		const s = applyLiveReset(s0, false);
		expect(s.activityRev).toBe(1);
		expect(s.procEndedAt).toBe(42);
	});

	it("thread.snapshot：activityRev 加一，procEndedAt 不变", () => {
		const s0 = {
			...initialThreadState(TID),
			activityRev: 3,
			procEndedAt: 42,
		};
		const s = applySnapshot(s0, {
			type: "thread.snapshot",
			threadId: TID,
			thread: {
				id: TID,
				title: "t",
				titleSource: "auto",
				state: "idle",
				stateChangedAt: 0,
				pinned: false,
				labels: [],
				unread: false,
				createdAt: 0,
				updatedAt: 0,
			},
			agent: { status: "ready", pendingUi: [], subagents: [], live: [] },
			lastSeq: 0,
			transcriptRev: 0,
			fullReplay: false,
		});
		expect(s.activityRev).toBe(4);
		expect(s.procEndedAt).toBe(42);
	});

	it("agent.status 转为 ready 时加一，ready 到 ready 不加", () => {
		let s = reduceThread(initialThreadState(TID), {
			type: "agent.status",
			status: "starting",
		});
		expect(s.activityRev).toBe(0);
		s = reduceThread(s, { type: "agent.status", status: "ready" });
		expect(s.activityRev).toBe(1);
		s = reduceThread(s, { type: "agent.status", status: "ready" });
		expect(s.activityRev).toBe(1);
	});
});

describe("Core 进程退出后的排队项（WS1-06）", () => {
	// 旧进程忙时排进的两条（新版对象格式，id 是进程内计数器）
	const oldQueue: OmpFrame = {
		type: "queue_update",
		steering: [{ id: "s1", text: "改走 sqlite", editable: true, timestamp: 1 }],
		followUp: [{ id: "f1", text: "补文档", editable: true, timestamp: 2 }],
	};
	const busyWithQueue = (): ThreadViewState => ({
		...frames(initialThreadState(TID), [{ type: "agent_start" }, oldQueue]),
		optimisticQueue: [
			// 已应答：Core 受理了，但还没被权威帧消解——随旧进程一起消失
			{
				id: "o1",
				lane: "followUp",
				text: "已受理",
				timestamp: 3,
				settled: true,
			},
			// 未应答：由控制面的失败应答消解，这里不动
			{ id: "o2", lane: "followUp", text: "在途", timestamp: 4 },
		],
	});

	it("重启且空闲后，输入坞不再显示旧进程的排队项", () => {
		let s = busyWithQueue();
		for (const m of [
			{ type: "agent.status", status: "exited" },
			{ type: "live.reset", processEnded: true },
			{ type: "agent.status", status: "starting" },
			{ type: "agent.status", status: "ready" },
			{
				type: "state",
				state: { isStreaming: false, isSettled: true, queuedMessageCount: 0 },
			},
		] as never[])
			s = reduceThread(s, m);
		expect(s.queue?.steering ?? []).toEqual([]);
		expect(s.queue?.followUp ?? []).toEqual([]);
		expect(s.queueItems?.steering ?? []).toEqual([]);
		expect(s.queueItems?.followUp ?? []).toEqual([]);
		expect(s.optimisticQueue.map((o) => o.id)).toEqual(["o2"]);
	});

	it("未报 exited 就换了新进程（starting）时同样作废旧队列", () => {
		let s = busyWithQueue();
		s = reduceThread(s, { type: "live.reset", processEnded: true });
		s = reduceThread(s, { type: "agent.status", status: "starting" });
		expect(s.queue?.steering ?? []).toEqual([]);
		expect(s.queueItems?.followUp ?? []).toEqual([]);
	});

	it("同一进程的断档（只有 live.reset）保留队列", () => {
		const s = reduceThread(busyWithQueue(), {
			type: "live.reset",
			processEnded: false,
		});
		expect(s.queue?.steering).toEqual(["改走 sqlite"]);
		expect(s.queueItems?.followUp.map((i) => i.id)).toEqual(["f1"]);
		expect(s.optimisticQueue).toHaveLength(2);
	});
});

describe("帧覆盖面", () => {
	it("33 种会话事件都被识别（不进调试面板）", () => {
		expect(SESSION_EVENT_TYPES).toHaveLength(33);
		let s = initialThreadState(TID);
		for (const type of SESSION_EVENT_TYPES)
			s = applyFrame(s, {
				type,
				toolCallId: "t",
				toolName: "x",
				message: { role: "assistant", timestamp: 1 },
			});
		expect(s.debug).toEqual([]);
	});

	it("未识别的帧进入调试面板而不是被丢弃", () => {
		const s = applyFrame(initialThreadState(TID), {
			type: "brand_new_frame",
			x: 1,
		});
		expect(s.debug).toHaveLength(1);
		expect(s.debug[0]?.frame).toEqual({ type: "brand_new_frame", x: 1 });
	});

	it("开始之前就被停下的一轮：只有 prompt_result，也收起「运行中」", () => {
		const running = { ...initialThreadState(TID), running: true };
		const aborted = (sessionSettled: boolean) =>
			applyFrame(running, {
				type: "prompt_result",
				agentInvoked: true,
				status: "aborted",
				sessionSettled,
			});
		expect(aborted(true).running).toBe(false);
		expect(aborted(false).running).toBe(true); // 还有别的在跑
	});

	it("非会话帧：UI 请求、计划提案、队列、prompt_result", () => {
		const s = frames(initialThreadState(TID), [
			{
				type: "extension_ui_request",
				id: "u1",
				method: "select",
				title: "?",
				options: ["a"],
			},
			{
				type: "extension_ui_request",
				id: "u2",
				method: "setStatus",
				statusKey: "k",
				statusText: "busy",
			},
			{
				type: "plan_proposal",
				planFilePath: "/p.md",
				title: "P",
				suggestedFileName: "p.md",
				planContent: "x",
				options: [],
			},
			{
				type: "queue_update",
				steering: ["s"],
				followUp: ["f1", "f2"],
				liveSteered: 0,
			},
			{
				type: "prompt_result",
				agentInvoked: true,
				status: "error",
				error: { message: "boom", retryable: false },
				sessionSettled: true,
			},
		]);
		expect(s.pendingUi.map((r) => r.id)).toEqual(["u1"]);
		expect(s.statuses).toEqual({ k: "busy" });
		expect(s.planProposal?.title).toBe("P");
		expect(s.queue).toEqual({
			steering: ["s"],
			followUp: ["f1", "f2"],
			liveSteered: 0,
		});
		expect(s.notices.at(-1)).toMatchObject({
			kind: "prompt_error",
			level: "error",
			text: "boom",
		});
		const cancelled = applyFrame(s, {
			type: "extension_ui_request",
			id: "c1",
			method: "cancel",
			targetId: "u1",
		});
		expect(cancelled.pendingUi).toEqual([]);
	});

	it("新版 omp 对象格式 queue_update 直接填充 queue 与 queueItems，不触发多余 get_queue", () => {
		const frame = {
			type: "queue_update",
			steering: [
				{ id: "s1", text: "改走 sqlite", editable: true, timestamp: 123 },
			],
			followUp: [
				{ id: "f1", text: "补一下文档", editable: true, timestamp: 124 },
			],
		};
		const s = applyFrame(initialThreadState(TID), frame);
		expect(s.queue).toEqual({
			steering: ["改走 sqlite"],
			followUp: ["补一下文档"],
			liveSteered: 0,
		});
		expect(s.queueItems).toEqual({
			steering: [
				{ id: "s1", text: "改走 sqlite", editable: true, timestamp: 123 },
			],
			followUp: [
				{ id: "f1", text: "补一下文档", editable: true, timestamp: 124 },
			],
		});
		expect(effectsOf(frame)).toEqual([]);
	});

	it("助手消息落地与每轮结束都刷新上下文用量，用户消息不刷新", () => {
		expect(
			effectsOf({ type: "message_end", message: { role: "assistant" } }),
		).toEqual(["refresh_context"]);
		expect(
			effectsOf({ type: "message_end", message: { role: "user" } }),
		).toEqual([]);
		expect(effectsOf({ type: "turn_end" })).toEqual(["refresh_context"]);
		// 压缩之后不等下一轮：占用立刻换成新的
		for (const type of ["manual_compaction_end", "auto_compaction_end"])
			expect(effectsOf({ type })).toEqual(["refresh_context"]);
	});

	it.each([
		{
			when: "自动压缩写了条目",
			frame: {
				type: "auto_compaction_end",
				action: "remote",
				result: { summary: "s", tokensBefore: 9 },
			},
			kinds: [],
		},
		{
			when: "手动压缩写了条目",
			frame: {
				type: "manual_compaction_end",
				result: { summary: "s", tokensBefore: 9 },
			},
			kinds: [],
		},
		{
			when: "自动 Spotlight 不写条目",
			frame: { type: "auto_compaction_end", action: "spotlight" },
			kinds: ["compaction_done"],
		},
		{
			when: "手动 Shake 的 result 没有对应条目",
			frame: {
				type: "manual_compaction_end",
				result: { summary: "s", details: { method: "shake" } },
			},
			kinds: ["compaction_done"],
		},
		{
			when: "自动压缩没有可压的内容",
			frame: { type: "auto_compaction_end", action: "shake", skipped: true },
			kinds: [],
		},
		{
			when: "压缩失败",
			frame: {
				type: "auto_compaction_end",
				action: "remote",
				errorMessage: "Auto-compaction failed: boom",
			},
			kinds: ["compaction"],
		},
	])("$when：提示为 $kinds", ({ frame, kinds }) => {
		const s = applyFrame(initialThreadState(TID), {
			aborted: false,
			...frame,
		});
		expect(s.compaction).toBeNull();
		expect(s.notices.map((n) => n.kind)).toEqual(kinds);
	});

	it.each([
		{
			when: "后台预压缩失败",
			action: "remote",
			errorMessage:
				"Speculative remote compaction failed; trying the next preferred compaction method.",
		},
		{
			when: "Shake 腾出的不够",
			action: "shake",
			errorMessage:
				"Auto-shake reclaimed ~1200 tokens but context is still above the threshold; trying the next preferred compaction method.",
		},
		{
			when: "Smolscan 没有足够的回合可压",
			action: "smolscan",
			skipped: true,
			errorMessage:
				"Auto-smolscan found fewer than 2 turns to compact; trying the next method.",
		},
		{
			when: "Smolscan 出错",
			action: "smolscan",
			skipped: true,
			errorMessage: "Auto-smolscan failed (boom); trying the next method.",
		},
	])(
		"$when、Core 会换下一种方法时只提示，不算压缩失败",
		({ when: _, ...end }) => {
			const s = frames(initialThreadState(TID), [
				{
					type: "auto_compaction_start",
					reason: "threshold",
					action: end.action,
				},
				{ type: "auto_compaction_end", aborted: false, ...end },
			]);
			expect(s.compaction).toBeNull();
			expect(s.notices).toMatchObject([
				{ kind: "notice", level: "warning", text: end.errorMessage },
			]);
		},
	);

	describe("压缩失败与通知同文", () => {
		const text = "snapcompact compaction would not reduce context.";
		const start = {
			type: "auto_compaction_start",
			reason: "threshold",
			action: "snapcompact",
		};
		const noticeFrom = (source: string) => ({
			type: "notice",
			level: "warning",
			message: text,
			source,
		});
		const end = {
			type: "auto_compaction_end",
			action: "snapcompact",
			aborted: false,
			errorMessage: text,
		};
		it.each([
			{
				when: "这次压缩期间的压缩通知：只留通知",
				list: [start, noticeFrom("compaction"), end],
				kinds: ["notice"],
			},
			{
				when: "压缩开始前的旧通知不顶替这次失败",
				list: [noticeFrom("compaction"), start, end],
				kinds: ["notice", "compaction"],
			},
			{
				when: "上一次失败留下的通知不顶替下一次",
				list: [start, noticeFrom("compaction"), end, start, end],
				kinds: ["notice", "compaction"],
			},
			{
				when: "别的来源的同文通知不顶替",
				list: [start, noticeFrom("oryn"), end],
				kinds: ["notice", "compaction"],
			},
		])("$when", ({ list, kinds }) => {
			const s = frames(initialThreadState(TID), list);
			expect(s.notices.map((n) => n.kind)).toEqual(kinds);
		});
	});

	it("工具挂载变动提示（xdev / toolCommands）不进转录，其它 notice 照常", () => {
		const s = frames(initialThreadState(TID), [
			{
				type: "notice",
				level: "info",
				message: "xd://: mounted list_threads, read_thread",
				source: "xdev",
			},
			{
				type: "notice",
				level: "info",
				message: "Tool commands: added mcp__x86sim_aot_status",
				source: "toolCommands",
			},
			{ type: "notice", level: "warning", message: "w", source: "oryn" },
		]);
		expect(s.notices.map((n) => n.text)).toEqual(["w"]);
	});
});

describe("thread.snapshot", () => {
	it("连续增量跨过整条替换与消息边界；工具参数保留上个可解析的残片", () => {
		const s = applySnapshot(initialThreadState(TID), {
			type: "thread.snapshot",
			threadId: TID,
			thread: { id: TID } as Thread,
			agent: {
				status: "ready",
				pendingUi: [],
				subagents: [],
				live: [
					upd({ type: "text_delta", contentIndex: 0, delta: "旧" }),
					upd({ type: "text_delta", contentIndex: 0, delta: "文" }),
					{
						...upd({ type: "text_delta", contentIndex: 0, partial: {} }),
						message: {
							role: "assistant",
							content: [{ type: "text", text: "新" }],
						},
					},
					upd({ type: "text_delta", contentIndex: 0, delta: "内" }),
					upd({ type: "text_delta", contentIndex: 0, delta: "容" }),
					{ type: "message_end" },
					{ type: "message_start", messageId: "m2" },
					upd({ type: "thinking_delta", contentIndex: 0, delta: "思" }),
					upd({ type: "thinking_delta", contentIndex: 0, delta: "考" }),
					upd({ type: "thinking_end", contentIndex: 0 }),
					upd({ type: "toolcall_start", contentIndex: 1 }),
					upd({ type: "toolcall_delta", contentIndex: 1, delta: '{"x":1' }),
					upd({ type: "toolcall_delta", contentIndex: 1, delta: "!" }),
				],
			},
			lastSeq: 0,
			transcriptRev: 0,
			fullReplay: false,
		});
		expect(s.landing[0]?.message.content).toEqual([
			{ type: "text", text: "新内容" },
		]);
		expect(s.liveMessage).toMatchObject({
			rowKey: "live-1",
			messageId: "m2",
			endedBlocks: [0],
			message: {
				content: [
					{ type: "thinking", thinking: "思考" },
					{ type: "toolCall", arguments: { x: 1 } },
				],
			},
			partialJson: { 1: '{"x":1!' },
		});
	});

	it("从第二块恢复的连续增量沿用逐帧回放的空块与下标", () => {
		const s = applySnapshot(initialThreadState(TID), {
			type: "thread.snapshot",
			threadId: TID,
			thread: { id: TID } as Thread,
			agent: {
				status: "ready",
				pendingUi: [],
				subagents: [],
				live: [
					{ type: "message_start", messageId: "m1" },
					upd({ type: "text_delta", contentIndex: 1, delta: "a" }),
					upd({ type: "text_delta", contentIndex: 1, delta: "b" }),
				],
			},
			lastSeq: 0,
			transcriptRev: 0,
			fullReplay: false,
		});
		expect(s.liveMessage?.message.content).toStrictEqual([
			undefined,
			{ type: "text", text: "ab" },
		]);
	});

	it("迟到订阅者从 snapshot.live 拿到在途消息的已有帧", () => {
		const s = applySnapshot(initialThreadState(TID), {
			type: "thread.snapshot",
			threadId: TID,
			thread: {
				id: TID,
				title: "t",
				titleSource: "auto",
				state: "working",
				stateChangedAt: 0,
				pinned: false,
				labels: [],
				unread: false,
				createdAt: 0,
				updatedAt: 0,
			},
			agent: {
				status: "ready",
				pendingUi: [
					{
						type: "extension_ui_request",
						id: "u1",
						method: "confirm",
						title: "ok?",
						message: "?",
					},
				],
				subagents: [],
				live: [
					{
						type: "message_start",
						messageId: "m1",
						message: { role: "assistant", content: [], timestamp: 7 },
					},
					{
						type: "message_update",
						messageId: "m1",
						message: { role: "assistant" },
						assistantMessageEvent: {
							type: "text_delta",
							contentIndex: 0,
							delta: "partial",
						},
					},
				],
			},
			lastSeq: 0,
			transcriptRev: 0,
			fullReplay: false,
		});
		expect(s.snapshotReceived).toBe(true);
		expect(s.liveMessage?.message.content).toEqual([
			{ type: "text", text: "partial" },
		]);
		expect(s.pendingUi.map((r) => r.id)).toEqual(["u1"]);
	});

	// M12.1 走查问题 3：/omfg 的规则预览（setWidget）与状态行（setStatus）在重新订阅后丢失
	it("从 snapshot.displayUi 恢复扩展的 statuses / widgets；live.reset 清空", () => {
		let s = frames(initialThreadState(TID), [
			{
				type: "extension_ui_request",
				id: "old",
				method: "setStatus",
				statusKey: "stale",
				statusText: "旧连接的状态",
			},
		]);
		s = applySnapshot(s, {
			type: "thread.snapshot",
			threadId: TID,
			thread: {
				id: TID,
				title: "t",
				titleSource: "auto",
				state: "awaiting_input",
				stateChangedAt: 0,
				pinned: false,
				labels: [],
				unread: false,
				createdAt: 0,
				updatedAt: 0,
			},
			agent: {
				status: "ready",
				pendingUi: [],
				displayUi: [
					{
						type: "extension_ui_request",
						id: "w1",
						method: "setWidget",
						widgetKey: "omfg",
						widgetLines: ["rule: no sleep"],
						widgetPlacement: "belowEditor",
					},
					{
						type: "extension_ui_request",
						id: "s1",
						method: "setStatus",
						statusKey: "omfg",
						statusText: "drafting",
					},
				],
				subagents: [],
				live: [],
			},
			lastSeq: 0,
			transcriptRev: 0,
			fullReplay: false,
		});
		expect(s.widgets).toEqual({
			omfg: { lines: ["rule: no sleep"], placement: "belowEditor" },
		});
		expect(s.statuses).toEqual({ omfg: "drafting" });
		expect(s.pendingUi).toEqual([]);

		s = applyLiveReset(s, false);
		expect(s.widgets).toEqual({});
		expect(s.statuses).toEqual({});
	});

	it("agent.working 为真且缓存的 agent.state 仍为旧空闲态时，applySnapshot 保持 running 为真", () => {
		let s = applyFrame(initialThreadState(TID), { type: "agent_start" });
		expect(s.running).toBe(true);

		s = applySnapshot(s, {
			type: "thread.snapshot",
			threadId: TID,
			thread: {
				id: TID,
				title: "t",
				titleSource: "auto",
				state: "working",
				stateChangedAt: 0,
				pinned: false,
				labels: [],
				unread: false,
				createdAt: 0,
				updatedAt: 0,
			},
			agent: {
				status: "ready",
				working: true,
				state: { isStreaming: false, isSettled: true },
				pendingUi: [],
				subagents: [],
				live: [],
			},
			lastSeq: 1,
			transcriptRev: 0,
			fullReplay: false,
		});
		expect(s.running).toBe(true);
	});

	it("仅后台异步任务未静止（thread.state=working、agent.working=false、state.isSettled=false）时，不误判为 running", () => {
		const s = applySnapshot(initialThreadState(TID), {
			type: "thread.snapshot",
			threadId: TID,
			thread: {
				id: TID,
				title: "t",
				titleSource: "auto",
				state: "working",
				stateChangedAt: 0,
				pinned: false,
				labels: [],
				unread: false,
				createdAt: 0,
				updatedAt: 0,
			},
			agent: {
				status: "ready",
				working: false,
				state: {
					isStreaming: false,
					isSettled: false,
					hasPendingAsyncWork: true,
				},
				pendingUi: [],
				subagents: [],
				live: [],
			},
			lastSeq: 1,
			transcriptRev: 0,
			fullReplay: false,
		});
		expect(s.running).toBe(false);
	});
});

describe("转录推导", () => {
	it("只渲染活动分支，叠加层里已被条目覆盖的部分不重复", () => {
		seq = 0;
		const e1 = msgEntry("u1", { role: "user", content: "hi", timestamp: 1 });
		const e2 = msgEntry(
			"a1",
			{
				role: "assistant",
				content: [{ type: "text", text: "branch A" }],
				timestamp: 2,
			},
			"u1",
		);
		const e3 = msgEntry(
			"a2",
			{
				role: "assistant",
				content: [{ type: "text", text: "branch B" }],
				timestamp: 3,
			},
			"u1",
		);
		let s = applyEntries(initialThreadState(TID), {
			entries: [e1, e2, e3],
			leafEntryId: "a1",
		});
		s = frames(s, [
			{
				type: "message_start",
				messageId: "x",
				message: { role: "assistant", content: [], timestamp: 2 },
			},
			{ type: "oryn_entry_committed", messageId: "x", entryId: "a1" },
		]);
		const items = buildTranscript(s).items;
		const texts = items.flatMap((i) =>
			i.kind === "message" ? [JSON.stringify(i.message.content)] : [],
		);
		expect(texts).toHaveLength(2);
		expect(texts[1]).toContain("branch A");
		expect(texts.join()).not.toContain("branch B");
	});

	it("无叶子指针时，带 activeLeafId 的分支外条目（迟到的 model_usage）不改变活动分支", () => {
		const u1 = msgEntry("u1", { role: "user", content: "q1", timestamp: 1 });
		const a1 = msgEntry(
			"a1",
			{
				role: "assistant",
				content: [{ type: "text", text: "A1" }],
				timestamp: 2,
			},
			"u1",
		);
		const u2 = msgEntry(
			"u2",
			{ role: "user", content: "q2", timestamp: 3 },
			"a1",
		);
		const a2 = msgEntry(
			"a2",
			{
				role: "assistant",
				content: [{ type: "text", text: "A2" }],
				timestamp: 4,
			},
			"u2",
		);
		seq++;
		const late: Entry = {
			seq,
			file: "s.jsonl",
			entryId: "mu",
			parentId: "a1",
			type: "model_usage",
			payload: {
				type: "model_usage",
				id: "mu",
				parentId: "a1",
				activeLeafId: "a2",
			},
		};
		const s = applyEntries(initialThreadState(TID), {
			entries: [u1, a1, u2, a2, late],
		});
		const texts = buildTranscript(s).items.flatMap((i) =>
			i.kind === "message" ? [JSON.stringify(i.message.content)] : [],
		);
		expect(texts).toHaveLength(4);
		expect(texts[3]).toContain("A2");
	});
});

describe("线程摘要推送", () => {
	it("index.patch 带来的 leafEntryId 更新活动分支（switch_leaf 后多端同步）", () => {
		const base = applyEntries(initialThreadState(TID), {
			entries: [],
			leafEntryId: "old",
		});
		const thread = { id: TID, leafEntryId: "new" } as unknown as Thread;
		expect(reduceThread(base, { type: "thread", thread }).leafEntryId).toBe(
			"new",
		);
		const noLeaf = { id: TID } as unknown as Thread;
		expect(
			reduceThread(base, { type: "thread", thread: noLeaf }).leafEntryId,
		).toBe("old");
	});
});

describe("parsePartialJson", () => {
	it("补齐未闭合的字符串与括号", () => {
		expect(parsePartialJson('{"a":"b')).toEqual({ a: "b" });
		expect(parsePartialJson('{"a":[1,2')).toEqual({ a: [1, 2] });
		expect(parsePartialJson('{"a":')).toEqual({});
		expect(parsePartialJson("")).toBeUndefined();
	});
});

describe("btw 帧", () => {
	const topic = {
		id: "b1",
		leafId: null,
		question: "首轮",
		answer: "首轮回答",
		status: "complete" as const,
		createdAt: 100,
		updatedAt: 100,
	};

	it("无追问时 btw_delta 追加到首轮回答", () => {
		const s = frames(initialThreadState(TID), [
			{
				type: "btw_record",
				record: { ...topic, answer: "", status: "running" },
			},
			{ type: "btw_delta", recordId: "b1", delta: "你" },
			{ type: "btw_delta", recordId: "b1", delta: "好" },
		]);
		expect(s.btw.b1?.answer).toBe("你好");
	});

	it("追问运行中 btw_delta 只追加到 followUps 末轮，顶层与更早的追问不变", () => {
		const s = frames(initialThreadState(TID), [
			{
				type: "btw_record",
				record: {
					...topic,
					followUps: [
						{ ...topic, question: "追问一", answer: "答一" },
						{
							...topic,
							question: "追问二",
							answer: "部分",
							status: "running",
						},
					],
				},
			},
			{ type: "btw_delta", recordId: "b1", delta: "回答" },
		]);
		const r = s.btw.b1;
		expect(r?.answer).toBe("首轮回答");
		expect(r?.followUps?.map((f) => f.answer)).toEqual(["答一", "部分回答"]);
	});

	it("未知 topic 的 btw_delta 忽略", () => {
		const s0 = initialThreadState(TID);
		expect(
			applyFrame(s0, { type: "btw_delta", recordId: "nope", delta: "x" }),
		).toBe(s0);
	});

	it("btwOrder 按 createdAt 新的在前，与到达顺序无关；同一 topic 更新不改变位置", () => {
		const s = frames(initialThreadState(TID), [
			{ type: "btw_record", record: { ...topic, id: "new", createdAt: 3 } },
			{ type: "btw_record", record: { ...topic, id: "old", createdAt: 1 } },
			{ type: "btw_record", record: { ...topic, id: "mid", createdAt: 2 } },
			{
				type: "btw_record",
				record: { ...topic, id: "new", createdAt: 3, answer: "更新" },
			},
		]);
		expect(s.btwOrder).toEqual(["new", "mid", "old"]);
		expect(s.btw.new?.answer).toBe("更新");
	});

	describe("重连对账（WS1-02）", () => {
		const snap = (status: string): Parameters<typeof snapshotEffects>[0] =>
			({
				type: "thread.snapshot",
				threadId: TID,
				agent: {
					status,
					pendingUi: [],
					subagents: [],
					live: [],
					state: { isStreaming: false },
				},
				lastSeq: 0,
				transcriptRev: 1,
				fullReplay: false,
			}) as unknown as Parameters<typeof snapshotEffects>[0];
		const running = frames(initialThreadState(TID), [
			{
				type: "btw_record",
				record: { ...topic, answer: "", status: "running" },
			},
		]);
		const followUpRunning = frames(initialThreadState(TID), [
			{
				type: "btw_record",
				record: {
					...topic,
					followUps: [{ ...topic, answer: "", status: "running" }],
				},
			},
		]);

		it("快照保留的 btw 里有未终结的一轮（首轮或追问）且 agent 就绪：排 refresh_btw", () => {
			expect(snapshotEffects(snap("ready"), running)).toContain("refresh_btw");
			expect(snapshotEffects(snap("ready"), followUpRunning)).toContain(
				"refresh_btw",
			);
		});

		it("回合进行中的快照带着控制面缓存的旧 state：排 refresh_context 补拉上下文用量", () => {
			const done = frames(initialThreadState(TID), [
				{ type: "btw_record", record: topic },
			]);
			const working = snap("ready");
			working.agent.working = true;
			expect(snapshotEffects(working, done)).toContain("refresh_context");
			expect(snapshotEffects(snap("ready"), done)).not.toContain(
				"refresh_context",
			);
		});

		it("没有未终结的 btw 或 agent 未就绪：不多发查询", () => {
			const done = frames(initialThreadState(TID), [
				{ type: "btw_record", record: topic },
			]);
			expect(snapshotEffects(snap("ready"), done)).not.toContain("refresh_btw");
			expect(snapshotEffects(snap("starting"), running)).toEqual([]);
		});

		it("历史并入只取请求发出后本地没变过的记录：在途期间更新过的不回退", () => {
			const before = running.btw;
			// 请求在途：b1 收到增量（本地已变），b2 是新到的记录
			const now = frames(running, [
				{ type: "btw_delta", recordId: "b1", delta: "新" },
				{ type: "btw_record", record: { ...topic, id: "b2", createdAt: 200 } },
			]).btw;
			const history = [
				{ ...topic, answer: "旧", status: "complete" as const },
				{ ...topic, id: "b2", answer: "旧", createdAt: 200 },
				{ ...topic, id: "b0", createdAt: 50 },
			];
			const out = frames(
				{ ...running, btw: now },
				btwHistoryFrames(before, now, history),
			);
			expect(out.btw.b1?.answer).toBe("新");
			expect(out.btw.b2?.answer).toBe("首轮回答");
			expect(out.btw.b0?.answer).toBe("首轮回答");
			// 请求期间没变过的记录取权威值
			const settled = frames(
				running,
				btwHistoryFrames(before, before, history),
			);
			expect(settled.btw.b1?.status).toBe("complete");
		});
	});
});

describe("注入消息落盘为 custom_message：实时副本不重影", () => {
	const TS = 1_763_881_804_123;
	const delivery = {
		role: "custom",
		customType: "async-result",
		content:
			"<system-notice>\nBackground job bg_3 has completed.\n</system-notice>",
		display: true,
		details: { jobs: [{ jobId: "bg_3", status: "completed" }] },
		timestamp: TS,
	};
	const live: OmpFrame[] = [
		{ type: "message_start", messageId: "d1", message: delivery },
		{ type: "message_end", messageId: "d1", message: delivery },
	];
	const commit = (messageId: string, entryId: string): OmpFrame => ({
		type: "oryn_entry_committed",
		messageId,
		entryId,
	});
	function customEntry(customType: string, ts: number, id?: string): Entry {
		seq++;
		const entryId = id ?? `c${seq}`;
		const { role: _role, timestamp: _ts, ...rest } = delivery;
		return {
			seq,
			file: "s.jsonl",
			entryId,
			type: "custom_message",
			ts,
			payload: {
				type: "custom_message",
				id: entryId,
				timestamp: new Date(ts).toISOString(),
				...rest,
				customType,
			},
		};
	}
	/** 转录里渲染成注入消息的项：落盘的条目与在途消息都算。 */
	const customRows = (s: ThreadViewState) =>
		buildTranscript(s).items.filter(
			(i) =>
				i.kind === "custom_message" ||
				(i.kind === "message" && i.message.role === "custom"),
		).length;

	it("实时帧与提交帧先到、条目后到：条目清掉在途副本", () => {
		let s = frames(initialThreadState(TID), [...live, commit("d1", "c-r")]);
		expect(customRows(s)).toBe(1);
		s = applyEntries(s, { entries: [customEntry("async-result", TS, "c-r")] });
		expect(s.liveMessage).toBeNull();
		expect(customRows(s)).toBe(1);
	});

	it("条目先到、实时帧与提交帧后到（快照重放在途帧）：只渲染条目", () => {
		let s = applyEntries(initialThreadState(TID), {
			entries: [customEntry("async-result", TS, "c-r")],
		});
		s = frames(s, [...live, commit("d1", "c-r")]);
		expect(customRows(s)).toBe(1);
	});

	it("不是提交帧报的条目不算覆盖，customType 与时间戳相同也一样", () => {
		let s = frames(initialThreadState(TID), [...live, commit("d1", "c-r")]);
		s = applyEntries(s, {
			entries: [customEntry("async-result", TS, "c-other")],
		});
		expect(s.liveMessage).not.toBeNull();
		expect(
			buildTranscript(s).items.some(
				(i) => i.kind === "message" && i.key.startsWith("live-"),
			),
		).toBe(true);
	});

	/** [条目键, 虚拟列表行键] */
	const keys = (st: ThreadViewState) =>
		buildTranscript(st).items.map((i) => [
			i.key,
			("rowKey" in i && i.rowKey) || i.key,
		]);

	it("助手消息说完同一毫秒紧跟注入消息、条目还没到：两行各有行键，助手消息不消失，条目到了沿用在途行键原地接替", () => {
		const reply = {
			role: "assistant",
			content: [{ type: "text", text: "最终回答" }],
			timestamp: TS,
		};
		const advisor = { ...delivery, customType: "advisor" };
		let s = frames(initialThreadState(TID), [
			{ type: "message_start", messageId: "m-r", message: reply },
			{ type: "message_end", messageId: "m-r", message: reply },
			{ type: "message_start", messageId: "m-a", message: advisor },
			commit("m-r", "a1"),
		]);
		const replyKey = s.landing[0]?.rowKey;
		const advisorKey = s.liveMessage?.rowKey;
		expect(replyKey).toBeDefined();
		expect(advisorKey).not.toBe(replyKey);
		expect(keys(s)).toEqual([
			[replyKey, replyKey],
			[advisorKey, advisorKey],
		]);

		s = frames(s, [
			{ type: "message_end", messageId: "m-a", message: advisor },
			commit("m-a", "c-a"),
		]);
		const replyEntry = msgEntry("a1", reply);
		s = applyEntries(s, { entries: [replyEntry] });
		expect(s.landing).toEqual([]);
		expect(keys(s)).toEqual([
			[`e${replyEntry.seq}`, replyKey],
			[advisorKey, advisorKey],
		]);

		const advisorEntry = {
			...customEntry("advisor", TS, "c-a"),
			parentId: "a1",
		};
		s = applyEntries(s, { entries: [advisorEntry] });
		expect(s.liveMessage).toBeNull();
		expect(keys(s)).toEqual([
			[`e${replyEntry.seq}`, replyKey],
			[`e${advisorEntry.seq}`, advisorKey],
		]);
	});

	it("同一毫秒相继的两条注入消息（customType 不同）落盘后仍是两个行键", () => {
		const advisor = { ...delivery, customType: "advisor" };
		const late = { ...delivery, customType: "lsp-late-diagnostics" };
		let s = frames(initialThreadState(TID), [
			{ type: "message_start", messageId: "m-a", message: advisor },
			{ type: "message_end", messageId: "m-a", message: advisor },
			{ type: "message_start", messageId: "m-l", message: late },
			{ type: "message_end", messageId: "m-l", message: late },
			commit("m-a", "c-a"),
			commit("m-l", "c-l"),
		]);
		const first = customEntry("advisor", TS, "c-a");
		const second = {
			...customEntry("lsp-late-diagnostics", TS, "c-l"),
			parentId: first.entryId,
		};
		s = applyEntries(s, { entries: [first, second] });
		const rows = keys(s);
		expect(rows.map(([k]) => k)).toEqual([`e${first.seq}`, `e${second.seq}`]);
		expect(new Set(rows.map(([, rowKey]) => rowKey)).size).toBe(2);
	});
});

describe("oryn_entry_committed", () => {
	const commit = (messageId: string, entryId: string): OmpFrame => ({
		type: "oryn_entry_committed",
		messageId,
		entryId,
	});
	const say = (messageId: string, timestamp: number): OmpFrame[] => {
		const message = {
			role: "assistant",
			content: [{ type: "text", text: messageId }],
			timestamp,
		};
		return [
			{ type: "message_start", messageId, message },
			{ type: "message_end", messageId, message },
		];
	};
	const entryFor = (
		id: string,
		timestamp: number,
		file = "s.jsonl",
	): Entry => ({
		...msgEntry(id, {
			role: "assistant",
			content: [{ type: "text", text: id }],
			timestamp,
		}),
		file,
	});

	it("乱序批次按 seq 展示，已结束消息仍按条目到达顺序交接行键", () => {
		const s = frames(initialThreadState(TID), [
			...say("A", 100),
			commit("A", "a"),
			...say("B", 200),
			commit("B", "b"),
		]);
		const a = entryFor("a", 100);
		const b = entryFor("b", 200);
		const entries = [b, a];
		const next = applyEntries(s, { entries });
		expect(next.entries).toEqual([a, b]);
		expect(entries).toEqual([b, a]);
		expect(next.rowKeys).toEqual({ [b.seq]: s.liveMessage?.rowKey });
		expect(next.landing).toEqual([]);
		expect(next.liveMessage).toBeNull();
	});

	it("先提交帧后条目：时间戳不同也接替，行键沿用", () => {
		let s = frames(initialThreadState(TID), [
			...say("A", 100),
			commit("A", "e1"),
		]);
		const rowKey = s.liveMessage?.rowKey;
		expect(s.liveMessage?.entryId).toBe("e1");
		const e = entryFor("e1", 999);
		s = applyEntries(s, { entries: [e] });
		expect(s.liveMessage).toBeNull();
		expect(s.rowKeys[e.seq]).toBe(rowKey);
	});

	it("先条目后提交帧：提交帧到达时接替，行键沿用", () => {
		let s = frames(initialThreadState(TID), say("A", 100));
		const rowKey = s.liveMessage?.rowKey;
		const e = entryFor("e1", 100);
		s = applyEntries(s, { entries: [e] });
		expect(s.liveMessage).not.toBeNull();
		s = applyFrame(s, commit("A", "e1"));
		expect(s.liveMessage).toBeNull();
		expect(s.rowKeys[e.seq]).toBe(rowKey);
	});

	it("没有提交帧：role 与时间戳相同的条目也不接替", () => {
		let s = frames(initialThreadState(TID), say("A", 100));
		s = applyEntries(s, { entries: [entryFor("e1", 100)] });
		expect(s.liveMessage).not.toBeNull();
	});

	it("子 agent 文件里 entryId 相同的条目不接替", () => {
		let s = frames(initialThreadState(TID), [
			...say("A", 100),
			commit("A", "e1"),
		]);
		s = applyEntries(s, { entries: [entryFor("e1", 100, "s/sub.jsonl")] });
		expect(s.liveMessage).not.toBeNull();
	});

	it("被挤进 landing 的消息：提交帧记上 entryId，条目到达后离开 landing，新消息仍在途", () => {
		let s = frames(initialThreadState(TID), [
			...say("A", 100),
			{
				type: "message_start",
				messageId: "B",
				message: { role: "assistant", content: [], timestamp: 200 },
			},
			commit("A", "e1"),
		]);
		expect(s.landing.map((m) => m.entryId)).toEqual(["e1"]);
		s = applyEntries(s, { entries: [entryFor("e1", 100)] });
		expect(s.landing).toEqual([]);
		expect(s.liveMessage?.messageId).toBe("B");
	});
});

describe("thinking_level_changed 兼容 auto 动态解析与切回具体档位", () => {
	it("auto 解析出 resolved 更新生效档位，切回具体档位时清除旧 auto 配置", () => {
		let s = initialThreadState(TID);
		s = {
			...s,
			state: {
				thinkingLevel: "medium",
				thinkingConfigured: "auto",
				configuredThinkingLevel: "auto",
			} as unknown as ThreadViewState["state"],
		};
		// auto 本轮分类器解析为 high：configured 维持 auto，生效值更新为 high
		s = frames(s, [
			{
				type: "thinking_level_changed",
				configured: "auto",
				resolved: "high",
			},
		]);
		expect(s.state?.thinkingLevel).toBe("high");
		expect(s.state?.thinkingConfigured).toBe("auto");
		expect(s.state?.configuredThinkingLevel).toBe("auto");
		// 切回具体档位 low：上游省略 configured，两个配置字段都随之变为 low
		s = frames(s, [
			{
				type: "thinking_level_changed",
				thinkingLevel: "low",
			},
		]);
		expect(s.state?.thinkingLevel).toBe("low");
		expect(s.state?.thinkingConfigured).toBe("low");
		expect(s.state?.configuredThinkingLevel).toBe("low");
	});
});
