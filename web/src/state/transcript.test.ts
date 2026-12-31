/** 转录项上的模型来源轨迹（M9.6 §7.3）与启动文件的跳过规则；流式批次只重算叠加层（WS1-03 / WT1-01）。 */
import { describe, expect, it } from "vitest";
import type { Entry, Thread, WsThreadSnapshot } from "../api/client";
import { toolResultLike } from "../components/transcript/MessageView";
import { EMPTY_TRAIL } from "../lib/turn-role";
import { buildViewReceipt, type ViewAnswer } from "../lib/view/answer";
import { isAbortedResult } from "../tool-render/util";
import type { JsonRecord, LiveMessage } from "./message-builder";
import {
	applyEntries,
	applySnapshot,
	initialThreadState,
	type LiveTool,
	type Notice,
	prependEntries,
	type ThreadViewState,
} from "./thread-reducer";
import {
	activeBranch,
	buildTranscript,
	buildTranscriptHistory,
	snapshotBranch,
	snapshotTrail,
	type TranscriptItem,
} from "./transcript";

let seq = 0;
function entry(
	file: string,
	type: string,
	payload: Record<string, unknown>,
	parentId?: string,
): Entry {
	seq++;
	return {
		seq,
		file,
		entryId: `e${seq}`,
		parentId,
		type,
		payload: { type, id: `e${seq}`, ...payload },
	};
}

/** 同一文件里顺次接上 parentId 的条目序列。 */
function chain(file: string, items: [string, Record<string, unknown>][]) {
	const out: Entry[] = [];
	for (const [type, payload] of items)
		out.push(entry(file, type, payload, out[out.length - 1]?.entryId));
	return out;
}

const SOL = "openai/gpt-6.1-sol";
const mare = {
	customType: "oryn-model-source",
	data: { v: 1, source: "role", role: "Mare", model: SOL },
};
const user = (text: string) => ({
	message: { role: "user", content: text, timestamp: seq + 1 },
});
const reply = (text: string) => ({
	message: {
		role: "assistant",
		provider: "openai",
		model: "gpt-6.1-sol",
		content: [{ type: "text", text }],
		timestamp: seq + 1,
	},
});

function build(entries: Entry[], liveMessage: LiveMessage | null = null) {
	return buildTranscript({
		entries,
		leafEntryId: undefined,
		liveMessage,
		liveTools: {},
		liveToolOrder: [],
		notices: [],
	}).items;
}

const messages = (items: TranscriptItem[]) =>
	items.flatMap((it) => (it.kind === "message" ? [it] : []));

it("后台 task 调用：job_result 条目里的最后一帧替换派发快照，其它工具保留转入那一刻的结果", () => {
	const details = (state: string, status: string) => ({
		progress: [{ id: "A", status }],
		async: { state, jobId: "A", type: "task" },
	});
	const result = (toolCallId: string, toolName: string) => ({
		message: {
			role: "toolResult",
			toolCallId,
			toolName,
			content: [{ type: "text", text: "spawned" }],
			details: details("running", "pending"),
			isError: false,
			timestamp: seq + 1,
		},
	});
	const settled = (toolCallId: string, toolName: string, state: string) => ({
		customType: "job_result",
		data: {
			toolCallId,
			toolName,
			result: {
				content: [{ type: "text", text: "done" }],
				details: details(state, state),
				isError: false,
			},
		},
	});
	const entries = chain("s.jsonl", [
		["message", result("t1", "task")],
		["message", result("t2", "task")],
		["message", result("b1", "bash")],
		["custom", settled("t1", "task", "completed")],
		["custom", settled("t2", "task", "failed")],
		["custom", settled("b1", "bash", "completed")],
	]);
	const { toolResults } = buildTranscriptHistory({
		entries,
		leafEntryId: undefined,
		notices: [],
	});
	expect(toolResults.get("t1")).toMatchObject({
		role: "toolResult",
		toolCallId: "t1",
		content: [{ type: "text", text: "done" }],
		details: details("completed", "completed"),
		isError: false,
	});
	expect(toolResults.get("t2")).toMatchObject({
		details: details("failed", "failed"),
		isError: true,
	});
	expect(toolResults.get("b1")).toMatchObject({
		details: details("running", "pending"),
	});
});

it("后台 eval：转入后台后才保存的音视频从 job_result 恢复，普通 eval 保留转入快照", () => {
	const result = (id: string, state: string, mediaPaths?: string[]) => ({
		content: [{ type: "text", text: state }],
		details: { async: { state, jobId: id, type: "eval" }, mediaPaths },
	});
	const message = (toolCallId: string) => ({
		message: {
			role: "toolResult",
			toolCallId,
			toolName: "eval",
			...result(toolCallId, "running"),
		},
	});
	const settled = (toolCallId: string, paths?: string[]) => ({
		customType: "job_result",
		data: {
			toolCallId,
			toolName: "eval",
			result: result(toolCallId, "completed", paths),
		},
	});
	const { toolResults } = buildTranscriptHistory({
		entries: chain("s.jsonl", [
			["message", message("video")],
			["message", message("windows")],
			["message", message("remote")],
			["message", message("plain")],
			["custom", settled("video", ["/tmp/a.mp4"])],
			["custom", settled("windows", [String.raw`C:\Temp\clip.mp4`])],
			["custom", settled("remote", [String.raw`\\server\share\clip.mp4`])],
			["custom", settled("plain")],
		]),
		leafEntryId: undefined,
		notices: [],
	});
	expect(toolResults.get("video")?.details).toMatchObject({
		mediaPaths: ["/tmp/a.mp4"],
	});
	expect(toolResults.get("windows")?.details).toMatchObject({
		mediaPaths: [String.raw`C:\Temp\clip.mp4`],
	});
	expect(toolResults.get("remote")?.content).toEqual([
		{ type: "text", text: "running" },
	]);
	expect(toolResults.get("plain")?.content).toEqual([
		{ type: "text", text: "running" },
	]);
});

describe("主人按了中断", () => {
	const result = (
		toolCallId: string,
		toolName: string,
		isError: boolean,
		details?: Record<string, unknown>,
	) => ({
		message: {
			role: "toolResult",
			toolCallId,
			toolName,
			content: [{ type: "text", text: "listening on :3000" }],
			isError,
			...(details ? { details } : {}),
		},
	});
	const stopped = (last: Record<string, unknown>) => {
		const { toolResults } = buildTranscriptHistory({
			entries: chain("s.jsonl", [
				["message", result("server", "bash", true)],
				["message", result("exit1", "bash", true, { exitCode: 1 })],
				["message", result("slow", "bash", true, { timedOut: true })],
				["message", result("fine", "bash", false)],
				["message", result("edit", "edit", true)],
				[
					"message",
					result("kids", "task", false, {
						results: [{ id: "A", exitCode: 1, aborted: true }],
					}),
				],
				["message", { message: { role: "assistant", ...last } }],
			]),
			leafEntryId: undefined,
			notices: [],
		});
		return [...toolResults]
			.filter(([, r]) => isAbortedResult(toolResultLike(r)))
			.map(([id]) => id);
	};

	it("已有输出的命令、没跑完的子 agent 算中断；自己失败的仍是失败", () => {
		expect(stopped({ content: [], stopReason: "aborted" })).toEqual([
			"server",
			"kids",
		]);
	});

	it("命令失败后模型还在接着说：中断的是那段回复，不改判前面的命令", () => {
		const content = [{ type: "text", text: "我看看原因" }];
		expect(stopped({ content, stopReason: "aborted" })).toEqual([]);
		expect(stopped({ content, stopReason: "stop" })).toEqual([]);
	});
});

it("切到新会话后仍从文件提及所在会话查找视频副本", () => {
	const mention = entry("old.jsonl", "message", {
		message: { role: "fileMention", files: [{ path: "clip.mp4" }] },
	});
	const { sessionFiles } = buildTranscriptHistory({
		entries: [
			mention,
			entry("new.jsonl", "message", {
				message: { role: "user", content: "继续" },
			}),
		],
		leafEntryId: undefined,
		notices: [],
	});
	expect(sessionFiles.main).toBe("new.jsonl");
	expect(sessionFiles.byMention?.get(mention.entryId)).toBe("old.jsonl");
});

it.each(["主会话先到", "子 agent 先到"])(
	"主会话与子 agent 会话的调用编号相同（%s）：卡片只用主会话的结果",
	(order) => {
		const result = (text: string) => ({
			message: {
				role: "toolResult",
				toolCallId: "call_0",
				content: [{ type: "text", text }],
			},
		});
		const main = (): Entry => entry("s.jsonl", "message", result("主"));
		const sub = (): Entry => entry("s/Kid.jsonl", "message", result("子"));
		const { toolResults, sessionFiles } = buildTranscriptHistory({
			entries: order === "主会话先到" ? [main(), sub()] : [sub(), main()],
			leafEntryId: undefined,
			notices: [],
		});
		expect(toolResults.get("call_0")).toMatchObject({
			content: [{ type: "text", text: "主" }],
		});
		expect(sessionFiles.byTool.get("call_0")).toBe("s.jsonl");
	},
);

it("Spotlight 统计按调用关联到结果条目，不产生额外消息，找回对照文本使用结果序号", () => {
	const entries = chain("a.jsonl", [
		[
			"custom",
			{
				customType: "spotlight:shape",
				data: {
					toolCallId: "a",
					spotlight: { calls: 3, failures: 1, failureCauses: { timeout: 1 } },
				},
			},
		],
		[
			"custom",
			{
				customType: "spotlight:find",
				data: {
					toolCallId: "b",
					ranker: "judge",
					spotlightError: "unavailable",
					candidates: 14,
					read: 5,
				},
			},
		],
		[
			"message",
			{
				message: {
					role: "toolResult",
					toolCallId: "a",
					details: { spotlight: { holdout: true } },
				},
			},
		],
	]);
	const history = buildTranscriptHistory({
		entries,
		leafEntryId: undefined,
		notices: [],
	});
	expect(history.sessionFiles.spotlight?.get("a")).toMatchObject({
		seq: entries[2]?.seq,
		shape: { failures: 1, causes: ["timeout"] },
	});
	expect(history.sessionFiles.spotlight?.get("b")?.find).toEqual({
		ranked: false,
		failed: true,
		candidates: 14,
		read: 5,
	});
	expect(history.items.filter((item) => item.kind === "meta")).toEqual([]);
});

describe("buildTranscript 的来源轨迹", () => {
	it("助手消息带走到它之前的轨迹；来源记录不产生转录项", () => {
		const entries = chain("a.jsonl", [
			["model_change", { model: SOL }],
			["message", user("1")],
			["message", reply("一")],
			["model_change", { model: SOL, role: "Mare" }],
			["custom", mare],
			["message", user("2")],
			["message", reply("二")],
		]);
		const items = build(entries);
		expect(items.some((it) => it.kind === "custom_message")).toBe(false);
		expect(items.map((it) => it.kind)).toEqual([
			"meta",
			"message",
			"message",
			"meta",
			"message",
			"message",
		]);
		const [u1, a1, u2, a2] = messages(items);
		expect(u1?.trail).toBeUndefined();
		expect(u2?.trail).toBeUndefined();
		expect(a1?.trail).toEqual({ fallback: false, tracked: false });
		expect(a2?.trail?.record).toEqual({
			source: "role",
			role: "Mare",
			model: SOL,
		});
	});

	it("在途消息带分支末端的轨迹", () => {
		const entries = chain("a.jsonl", [
			["custom", mare],
			["message", user("go")],
		]);
		const live: LiveMessage = {
			messageId: "m1",
			role: "assistant",
			timestamp: 999,
			rowKey: "live-0",
			message: reply("…").message as JsonRecord,
			partialJson: {},
			ended: false,
		};
		const last = messages(build(entries, live)).at(-1);
		expect(last?.live).toBe(true);
		expect(last?.trail?.record?.role).toBe("Mare");
	});

	it("只有启动元数据的非末尾文件不渲染、不出分隔线，但其记录照常生效；末尾文件照常渲染", () => {
		const first = chain("a.jsonl", [
			["model_change", { model: SOL }],
			["message", user("1")],
			["message", reply("一")],
		]);
		// 进程在第一条回复前重启留下的启动文件：model_change + 思考级别 + 来源记录
		const startup = chain("b.jsonl", [
			["session", {}],
			["model_change", { model: SOL, role: "Mare" }],
			["thinking_level_change", { thinkingLevel: "high" }],
			["custom", mare],
		]);
		const third = chain("c.jsonl", [
			["message", user("2")],
			["message", reply("二")],
		]);
		const items = build([...first, ...startup, ...third]);
		expect(items.filter((it) => it.kind === "session_divider")).toHaveLength(1);
		// 启动文件的 model_change / thinking_level_change 都不出现
		expect(items.filter((it) => it.kind === "meta")).toHaveLength(1);
		expect(messages(items).at(-1)?.trail?.record?.role).toBe("Mare");

		// 负向：启动文件是最后一个文件时照常渲染（分隔线 + 元信息行）
		const tail = build([...first, ...startup]);
		expect(tail.filter((it) => it.kind === "session_divider")).toHaveLength(1);
		expect(tail.filter((it) => it.kind === "meta")).toHaveLength(3);
		// 负向：有消息的中间文件不跳过
		const withMsg = chain("d.jsonl", [["message", user("x")]]);
		expect(
			build([...first, ...withMsg, ...third]).filter(
				(it) => it.kind === "session_divider",
			),
		).toHaveLength(2);
	});

	it("没有任何来源记录的分支：轨迹是空轨迹本身", () => {
		const entries = chain("a.jsonl", [
			["message", user("1")],
			["message", reply("一")],
		]);
		expect(messages(build(entries))[1]?.trail).toBe(EMPTY_TRAIL);
	});
});

describe("尾部窗口的轨迹初值（M19 尾部订阅）", () => {
	const TID = "T-window-trail";
	/** 开头是 `head`，之后两问两答；只补发最后 4 条，窗口之前的来源轨迹条目随快照的 windowTrail 给出（同服务端）。 */
	function windowed(head: [string, Record<string, unknown>][]) {
		const all = chain("a.jsonl", [
			...head,
			["message", user("1")],
			["message", reply("一")],
			["message", user("2")],
			["message", reply("二")],
		]);
		const cut = all.length - 4;
		const before = all.slice(0, cut);
		const snap: WsThreadSnapshot = {
			type: "thread.snapshot",
			threadId: TID,
			thread: { id: TID } as Thread,
			agent: { status: "none", pendingUi: [], subagents: [], live: [] },
			lastSeq: all.at(-1)?.seq ?? 0,
			transcriptRev: 0,
			fullReplay: false,
			windowStart: before.at(-1)?.seq ?? 0,
			windowTrail: before.filter(
				(e) => e.type === "model_change" || e.type === "custom",
			),
		};
		let s = applySnapshot(initialThreadState(TID), snap);
		s = applyEntries(s, { entries: all.slice(cut) });
		return { s, before };
	}
	const replies = (s: ThreadViewState) =>
		messages(buildTranscriptHistory(s).items).filter(
			(m) => m.message.role === "assistant",
		);

	it("来源记录在窗口之前、窗口内只有普通消息：窗口内回合照样判出 role，翻到头后结果不变", () => {
		const { s, before } = windowed([["custom", mare]]);
		expect(replies(s).map((m) => m.trail?.record?.role)).toEqual([
			"Mare",
			"Mare",
		]);
		expect(buildTranscriptHistory(s).trail.record?.role).toBe("Mare");

		const full = prependEntries(s, { entries: before, hasMore: false });
		expect(full.startTrail).toBe(EMPTY_TRAIL);
		expect(replies(full).map((m) => m.trail?.record?.role)).toEqual([
			"Mare",
			"Mare",
		]);
	});

	it("窗口之前的记录已被未记录来源的 model_change 作废：仍回落", () => {
		const { s } = windowed([
			["custom", mare],
			["model_change", { provider: "openai", modelId: "gpt-6.1-sol" }],
		]);
		expect(s.startTrail.tracked).toBe(true);
		for (const m of replies(s)) expect(m.trail?.record).toBeUndefined();
	});

	it("向前翻页越过记录：初值按新起点重算，记录改由已加载的条目给出", () => {
		const { s, before } = windowed([
			["message", user("0")],
			["custom", mare],
		]);
		// 只翻回记录本身（seq 2），起点前移到 1：初值里不再有记录
		const paged = prependEntries(s, {
			entries: before.slice(1),
			hasMore: true,
		});
		expect(paged.windowStart).toBe(before[0]?.seq);
		expect(paged.startTrail.record).toBeUndefined();
		expect(replies(paged).map((m) => m.trail?.record?.role)).toEqual([
			"Mare",
			"Mare",
		]);
	});
});

describe("buildTranscript 的条目可见性", () => {
	const kindsOf = (type: string) =>
		build(chain("a.jsonl", [[type, {}]])).map((it) => it.kind);

	it("reset_boundary 在有消息之后以元信息行显示，连续重复只保留一条，无前置内容时不显示", () => {
		expect(kindsOf("reset_boundary")).toEqual([]);
		const items = build(
			chain("a.jsonl", [
				["message", user("hi")],
				["reset_boundary", {}],
				["reset_boundary", {}],
				["message", user("again")],
				["reset_boundary", {}],
			]),
		);
		expect(
			items.map((it) =>
				it.kind === "meta" ? `meta:${String(it.entry.type)}` : it.kind,
			),
		).toEqual([
			"message",
			"meta:reset_boundary",
			"message",
			"meta:reset_boundary",
		]);
	});

	it("只有启动元数据、reset_boundary 与 model_usage 的空会话文件不渲染「新会话」也不显示「上下文已清空」", () => {
		const emptyMain = (file: string, withUsage = false) =>
			chain(file, [
				["title", { title: "" }],
				["session", {}],
				["model_change", { model: SOL }],
				["thinking_level_change", { thinkingLevel: "high" }],
				["reset_boundary", {}],
				["custom", mare],
				...(withUsage
					? ([["model_usage", { purpose: "skill-description" }]] as [
							string,
							Record<string, unknown>,
						][])
					: []),
			]);
		const allEmpty = build([
			...emptyMain("s1.jsonl"),
			...emptyMain("s2.jsonl", true),
			...emptyMain("s3.jsonl"),
		]);
		expect(allEmpty.filter((it) => it.kind === "session_divider")).toHaveLength(
			0,
		);
		expect(
			allEmpty.filter(
				(it) => it.kind === "meta" && it.entry.type === "reset_boundary",
			),
		).toHaveLength(0);

		// 中间夹着多个空重启文件时，前后真实消息之间只留一条「新会话」分隔线，不把空文件算进去
		const first = chain("a.jsonl", [
			["message", user("1")],
			["message", reply("一")],
		]);
		const next = chain("d.jsonl", [
			["message", user("2")],
			["message", reply("二")],
		]);
		const mixed = build([
			...first,
			...emptyMain("b.jsonl", true),
			...emptyMain("c.jsonl"),
			...next,
		]);
		expect(mixed.filter((it) => it.kind === "session_divider")).toHaveLength(1);
		expect(
			mixed.filter(
				(it) => it.kind === "meta" && it.entry.type === "reset_boundary",
			),
		).toHaveLength(0);
	});

	it("未归类的新条目类型以元信息行显示，不被静默丢弃", () => {
		const items = build(chain("a.jsonl", [["future_thing", { x: 1 }]]));
		expect(items).toHaveLength(1);
		expect(items[0]).toMatchObject({
			kind: "meta",
			entry: { type: "future_thing" },
		});
	});

	it("已知的隐藏类型仍不渲染", () => {
		for (const type of [
			"model_usage",
			"label",
			"credential_pin",
			"session_init",
			"custom",
			"service_tier_change",
		])
			expect(kindsOf(type), type).toEqual([]);
	});

	it("developer 控制指令不单独成行；规则提醒的正文并入相邻的「注入规则」行（两种先后都认）", () => {
		const dev = (text: string, extra: JsonRecord = {}) => ({
			message: {
				role: "developer",
				content: [{ type: "text", text }],
				...extra,
			},
		});
		const reminder = (rule: string) =>
			`<system-reminder reason="rule_violation" rule="${rule}" path="x.md">\n别用 ${rule}\n</system-reminder>`;
		const items = build(
			chain("a.jsonl", [
				["message", user("go")],
				// `.` 继续：合成的 developer 消息
				[
					"message",
					dev("<system-notice>\nContinue.\n</system-notice>", {
						synthetic: true,
					}),
				],
				["message", reply("好")],
				// 工具后的规则提醒：记账条目在前，developer 消息在后
				["ttsr_injection", { injectedRules: ["a"] }],
				["message", dev(reminder("a"))],
				// 打断：ttsr-injection 自定义消息在前，记账条目在后
				[
					"custom_message",
					{
						customType: "ttsr-injection",
						content: `<system-interrupt reason="rule_violation" rule="b">\n别用 b\n</system-interrupt>`,
						display: false,
					},
				],
				["ttsr_injection", { injectedRules: ["b"] }],
				// 引导式目标开场仍显示
				["message", dev("`/guided-goal`: goal mode", { synthetic: true })],
			]),
		);
		expect(
			items.map((it) =>
				it.kind === "meta"
					? `meta:${String(it.detail)}`
					: it.kind === "message"
						? String(it.message.role)
						: it.kind,
			),
		).toEqual(["user", "assistant", "meta:别用 a", "meta:别用 b", "developer"]);
	});

	it("同批并行工具的规则提醒拼成一条：按规则名分给各自的记账行，不混入其它工具上下文；不跨会话文件配对", () => {
		const reminder = (rule: string) =>
			`<system-reminder reason="rule_violation" rule="${rule}" path="x.md">\n别用 ${rule}\n</system-reminder>`;
		const dev = (text: string) => ({
			message: { role: "developer", content: [{ type: "text", text }] },
		});
		const metaDetails = (items: TranscriptItem[]) =>
			items.flatMap((it) => (it.kind === "meta" ? [it.detail] : []));
		const items = build(
			chain("a.jsonl", [
				["message", user("go")],
				["ttsr_injection", { injectedRules: ["a"] }],
				["ttsr_injection", { injectedRules: ["b", "c"] }],
				[
					"message",
					dev(
						`${reminder("a")}\n\n<system-notice>其它工具的上下文</system-notice>\n\n${reminder("b")}\n\n${reminder("c")}`,
					),
				],
			]),
		);
		expect(metaDetails(items)).toEqual([
			"别用 a",
			"**b**\n\n别用 b\n\n**c**\n\n别用 c",
		]);
		// 上一个会话文件末尾的记账行不认下一个文件开头的正文
		const split = build([
			...chain("a.jsonl", [
				["message", user("go")],
				["ttsr_injection", { injectedRules: ["a"] }],
			]),
			...chain("b.jsonl", [["message", dev(reminder("a"))]]),
		]);
		expect(metaDetails(split)).toEqual([undefined]);
	});

	it("在途的 display: false 注入消息（xd:// 设备挂载提示）不进转录，可显示的照常", () => {
		const entries = chain("a.jsonl", [["message", user("go")]]);
		const live = (display: boolean): LiveMessage => ({
			messageId: "n1",
			role: "custom",
			timestamp: 999,
			rowKey: "live-0",
			message: {
				role: "custom",
				customType: "xdev-mount-notice",
				content:
					"<system-notice>xd:// device inventory changed.</system-notice>",
				display,
				timestamp: 999,
			},
			partialJson: {},
			ended: true,
		});
		expect(messages(build(entries, live(false)))).toHaveLength(1);
		expect(messages(build(entries, live(true)))).toHaveLength(2);
	});
});

describe("mode_change 带上前一条模式", () => {
	const goal = (fields: JsonRecord = {}, mode = "goal") => ({
		mode,
		data: {
			goal: { id: "g1", objective: "修好登录", status: "active", ...fields },
		},
	});

	it("跨消息隐藏目标用量和重复快照，下一次真实变化仍对照最新快照", () => {
		const usage = { tokensUsed: 1622, timeUsedSeconds: 22, updatedAt: 100 };
		const entries = chain("a.jsonl", [
			["mode_change", goal()],
			["message", reply("检查登录流程")],
			["mode_change", goal(usage)],
			["mode_change", goal(usage)],
			["mode_change", goal({ ...usage, updatedAt: 101 })],
			["mode_change", goal({ ...usage, status: "complete" })],
		]);
		expect(build(entries)).toMatchObject([
			{ kind: "meta", entry: goal() },
			{ kind: "message" },
			{
				kind: "meta",
				entry: goal({ status: "complete" }),
				prevMode: goal({ ...usage, updatedAt: 101 }),
			},
		]);
	});

	it("保留目标替换、正文、预算和模式变化，暂停期间也不显示用量刷新", () => {
		const paused = { status: "paused", tokenBudget: 5000 };
		const entries = chain("a.jsonl", [
			["mode_change", goal({ id: "old" })],
			["mode_change", goal()],
			["mode_change", goal({ objective: "验证登录" })],
			["mode_change", goal({ objective: "验证登录", tokenBudget: 5000 })],
			["mode_change", goal(paused, "goal_paused")],
			["mode_change", goal({ ...paused, tokensUsed: 9 }, "goal_paused")],
			["mode_change", goal({ status: "paused" }, "goal_paused")],
			["mode_change", goal()],
			["mode_change", { mode: "none" }],
		]);
		expect(build(entries).map((item) => item.seq)).toEqual(
			entries.filter((_, index) => index !== 5).map((e) => e.seq),
		);
	});

	it("同一轨迹上每条 mode_change 拿到前一条（跨会话文件延续），第一条没有", () => {
		const a = chain("a.jsonl", [
			["mode_change", { mode: "goal", data: { goal: { objective: "x" } } }],
			["message", user("hi")],
		]);
		const b = chain("b.jsonl", [
			["mode_change", { mode: "goal_paused" }],
			["mode_change", { mode: "none" }],
		]);
		const metas = build([...a, ...b]).filter((i) => i.kind === "meta");
		expect(
			metas.map((i) =>
				i.kind === "meta" ? [i.entry.mode, i.prevMode?.mode] : [],
			),
		).toEqual([
			["goal", undefined],
			["goal_paused", "goal"],
			["none", "goal_paused"],
		]);
	});
});

describe("activeBranch 的叶子", () => {
	const ids = (files: Entry[][]) => files.map((f) => f.map((e) => e.entryId));

	it("同一数组原位改写分叉、断链或叶子指针后，重新取实际路径", () => {
		const root = entry("a", "message", user("原问题"));
		const fork = entry("a", "message", user("新问题"));
		const leaf = entry("a", "message", reply("答"), root.entryId);
		const entries = [root, fork, leaf];
		expect(activeBranch(entries, leaf.entryId)).toEqual([[root, leaf]]);
		entries[1] = { ...fork, parentId: "missing" };
		leaf.parentId = fork.entryId;
		expect(activeBranch(entries, leaf.entryId)).toEqual([[entries[1], leaf]]);
		const usage = entry("a", "model_usage", { activeLeafId: root.entryId });
		entries.push(usage, { ...root, entryId: "__title__" });
		expect(activeBranch(entries, undefined)).toEqual([[root]]);
		usage.payload.activeLeafId = "missing";
		expect(activeBranch(entries, undefined)).toEqual([[]]);
	});

	it("按文件独立回溯，重复 id 取末条，环只走一圈，合成条目不参与", () => {
		const old = entry("a", "message", user("旧"));
		const b = { ...old, file: "b" };
		const child = entry("a", "message", reply("答"), old.entryId);
		const latest = { ...old, parentId: child.entryId };
		const entries = [
			old,
			b,
			child,
			latest,
			{ ...b, file: "sub/c" },
			{ ...child, entryId: "__session__" },
		];
		expect(activeBranch(entries, old.entryId)).toEqual([[child, latest], [b]]);
	});

	it("空串 = 明确的空分支：当前会话文件为空，更早的文件照常；之后从根分叉的新消息成为新分支，旧分支不再显示", () => {
		const older = chain("a.jsonl", [["message", user("旧文件")]]);
		const current = chain("b.jsonl", [
			["message", user("根上的第一条")],
			["message", reply("答")],
		]);
		const entries = [...older, ...current];
		const last = current[1]?.entryId;
		expect(ids(activeBranch(entries, undefined))).toEqual([
			[older[0]?.entryId],
			[current[0]?.entryId, last],
		]);
		expect(ids(activeBranch(entries, ""))).toEqual([[older[0]?.entryId], []]);

		const fork = entry("b.jsonl", "message", user("重写的第一条"));
		expect(ids(activeBranch([...entries, fork], fork.entryId))).toEqual([
			[older[0]?.entryId],
			[fork.entryId],
		]);
	});
});

describe("流式批次只重算叠加层（WS1-03 / WT1-01）", () => {
	/** n 条活动条目：问 → 带工具调用的助手消息 → 工具结果（带视图作答）→ 回答，循环。 */
	function longThread(n: number): Entry[] {
		const out: Entry[] = [];
		const push = (message: JsonRecord) => {
			const s = out.length + 1;
			out.push({
				seq: s,
				file: "main.jsonl",
				entryId: `h${s}`,
				parentId: s > 1 ? `h${s - 1}` : undefined,
				type: "message",
				payload: { type: "message", id: `h${s}`, message },
			});
		};
		for (let k = 1; out.length < n; k++) {
			push({ role: "user", content: `问题 ${k}`, timestamp: out.length });
			push({
				role: "assistant",
				content: [
					{ type: "text", text: `思路 ${k}` },
					{ type: "toolCall", id: `tc${k}`, name: "render_ui", arguments: {} },
				],
				timestamp: out.length,
			});
			push({
				role: "toolResult",
				toolCallId: `tc${k}`,
				toolName: "render_ui",
				content: [{ type: "text", text: "ok" }],
				details: { view: { outcome: "answered", answer: pick } },
				timestamp: out.length,
			});
			push({
				role: "assistant",
				content: [{ type: "text", text: `回答 ${k}` }],
				timestamp: out.length,
			});
		}
		return out.slice(0, n);
	}

	const pick: ViewAnswer = { block: "0", kind: "action", choice: 0 };
	const pick2: ViewAnswer = { block: "1", kind: "action", choice: 1 };

	/** 统计对条目数组的下标读取（for..of、some、forEach、下标访问都经过 get）。 */
	function counted(arr: Entry[]) {
		const c = { n: 0 };
		const p = new Proxy(arr, {
			get(t, k, r) {
				if (typeof k === "string" && /^\d+$/.test(k)) c.n++;
				return Reflect.get(t, k, r);
			},
		});
		return { p, c };
	}

	it("角色和上下文复用历史分支；切叶子或窗口初值后不沿用旧轨迹", () => {
		const { p: entries, c } = counted(longThread(600));
		const start = { fallback: true, tracked: true };
		const history = buildTranscriptHistory({
			entries,
			leafEntryId: "h600",
			startTrail: start,
			notices: [],
		});
		c.n = 0;
		expect(snapshotBranch(entries, "h600")[0]?.length).toBe(600);
		expect(snapshotTrail(entries, "h600", start)).toBe(history.trail);
		expect(c.n).toBe(0);
		expect(snapshotTrail(entries, "h600", EMPTY_TRAIL)).toBe(EMPTY_TRAIL);
		expect(snapshotBranch(entries, "h2")[0]?.map((e) => e.entryId)).toEqual([
			"h1",
			"h2",
		]);
		expect(snapshotBranch(entries, "")).toEqual([[]]);
	});

	it("内联提示插入后，在途回应仍指向原用户消息", () => {
		const entries = longThread(5);
		const history = buildTranscriptHistory({
			entries,
			notices: [notice("before", 0), notice("tail", 5)],
		});
		expect(history.items[history.reactAt ?? -1]?.key).toBe("e5");
	});

	it("长历史只读取一次用户正文，同时供回执与回应配对使用", () => {
		let reads = 0;
		const entries = longThread(600);
		const first = entries[0];
		if (!first) throw new Error("缺少用户消息");
		first.payload.message = {
			role: "user",
			content: [
				{
					type: "text",
					get text() {
						reads++;
						return buildViewReceipt("tc1", pick2, "B");
					},
				},
			],
		};
		const history = buildTranscriptHistory({ entries, notices: [] });
		expect(history.viewAnswers.get("tc1")?.get("1")).toEqual(pick2);
		expect(messages(history.items)[1]?.reacts).toBe(true);
		expect(reads).toBe(1);
	});

	const live = (i: number, extra: Partial<LiveMessage> = {}): LiveMessage => ({
		rowKey: "live-0",
		role: "assistant",
		timestamp: 1e12,
		message: {
			role: "assistant",
			content: [{ type: "text", text: `x${i}` }],
			timestamp: 1e12,
		},
		partialJson: {},
		ended: false,
		...extra,
	});

	const notice = (key: string, afterSeq: number): Notice => ({
		key,
		afterSeq,
		kind: "notify",
		level: "info",
		text: key,
		ts: 0,
	});

	/** 与线程页相同：历史段按条目缓存一次，随后两个只换在途消息的流式批次。返回第二批对历史条目的读取次数。 */
	function streamingBatch(n: number) {
		const { p, c } = counted(longThread(n));
		const s = {
			entries: p,
			leafEntryId: undefined,
			liveTools: {},
			liveToolOrder: [],
			notices: [notice("n0", 0), notice("n1", n), notice("n2", n)],
		};
		const history = buildTranscriptHistory(s);
		const prev = buildTranscript({ ...s, liveMessage: live(0) }, history);
		c.n = 0;
		const next = buildTranscript({ ...s, liveMessage: live(1) }, history);
		return { accesses: c.n, prev, next };
	}

	it("只换在途消息的批次不再读历史条目，代价与历史长度无关", () => {
		const small = streamingBatch(2000);
		const large = streamingBatch(8000);
		expect(small.accesses).toBe(0);
		expect(large.accesses).toBe(0);
	});

	it("只换在途消息时历史行、工具结果与视图作答的引用保持，只有在途行重建", () => {
		const { prev, next } = streamingBatch(2000);
		expect(next.toolResults).toBe(prev.toolResults);
		expect(next.viewAnswers).toBe(prev.viewAnswers);
		expect(next.items.length).toBe(prev.items.length);
		const rebuilt = next.items.filter((it, i) => it !== prev.items[i]);
		expect(rebuilt.map((it) => it.key)).toEqual(["live-0"]);
		// 提示：afterSeq=0 的排在最前，到达时已在末尾之后的排在在途行之后
		expect(next.items[0]?.key).toBe("n0");
		expect(next.items.slice(-3).map((it) => it.key)).toEqual([
			"live-0",
			"n1",
			"n2",
		]);
	});

	it("叠加层带来的作答并入历史作答，不改动缓存的历史段", () => {
		const entries = longThread(8);
		const s = {
			entries,
			leafEntryId: undefined,
			liveToolOrder: ["tc9"],
			notices: [],
		};
		const history = buildTranscriptHistory(s);
		const before = history.viewAnswers;
		const ended: LiveTool = {
			toolCallId: "tc9",
			toolName: "render_ui",
			result: { details: { view: { answer: pick } } },
			ended: true,
			startedAt: 0,
		};
		const receipt = live(0, {
			rowKey: "live-1",
			role: "user",
			message: {
				role: "user",
				content: buildViewReceipt("tc1", pick2, "B"),
				timestamp: 1e12,
			},
		});
		// 已被条目接替的在途消息（提交帧报的条目 h8 已入库）不再出行
		const covered = live(0, {
			rowKey: "live-2",
			timestamp: 7,
			entryId: "h8",
			message: { role: "assistant", content: [], timestamp: 7 },
			ended: true,
		});
		const model = buildTranscript(
			{
				...s,
				liveTools: { tc9: ended },
				landing: [covered],
				liveMessage: receipt,
			},
			history,
		);
		expect(model.viewAnswers.get("tc1")?.get("0")).toEqual(pick);
		expect(model.viewAnswers.get("tc1")?.get("1")).toEqual(pick2);
		expect(model.viewAnswers.get("tc9")?.get("0")).toEqual(pick);
		expect(history.viewAnswers).toBe(before);
		expect(before.get("tc1")?.has("1")).toBe(false);
		expect(before.has("tc9")).toBe(false);
		expect(model.items.map((it) => it.key).slice(-2)).toEqual([
			"live-1",
			"lt-tc9",
		]);
		expect(model.items.some((it) => it.key === "live-2")).toBe(false);
		expect(model).toEqual(
			buildTranscript({
				...s,
				liveTools: { tc9: ended },
				landing: [covered],
				liveMessage: receipt,
			}),
		);
	});
});

describe("表情回应配对", () => {
	it("用户消息之后的第一条回复开头的 Emoji 记到用户消息上；之后的回复不算", () => {
		const entries = chain("a.jsonl", [
			["message", user("帮我跑一下")],
			["message", reply("🦊 好的")],
			["message", reply("🎉 第二条")],
			["message", user("再来")],
			["message", reply("没有表情")],
		]);
		const [u1, a1, a2, u2, a3] = messages(build(entries));
		expect(u1?.reaction).toBe("🦊");
		expect(a1?.reacts).toBe(true);
		expect(a2?.reacts).toBeUndefined();
		expect(u2?.reaction).toBeUndefined();
		expect(a3?.reacts).toBe(true);
	});

	it("在途回复回应历史里的用户消息：换掉那一行的副本，缓存的历史行不变", () => {
		const entries = chain("a.jsonl", [["message", user("go")]]);
		const history = buildTranscriptHistory({
			entries,
			leafEntryId: undefined,
			notices: [],
		});
		const live: LiveMessage = {
			messageId: "m1",
			role: "assistant",
			timestamp: 999,
			rowKey: "live-0",
			message: reply("👍 开始").message as JsonRecord,
			partialJson: {},
			ended: false,
		};
		const s = {
			entries,
			leafEntryId: undefined,
			liveMessage: live,
			liveTools: {},
			liveToolOrder: [],
			notices: [],
		};
		const [u, a] = messages(buildTranscript(s, history).items);
		expect(u?.reaction).toBe("👍");
		expect(a?.reacts).toBe(true);
		const cached = messages(history.items)[0];
		expect(cached?.reaction).toBeUndefined();
	});
});

describe("IRC 提示去重", () => {
	const record = {
		role: "custom",
		customType: "irc:incoming",
		display: true,
		content: "<irc>\nhi\n</irc>",
		details: { id: "m-1", from: "scout", message: "hi" },
		timestamp: 42,
	};
	const ircNotice = (key: string, id: string): Notice => ({
		key,
		afterSeq: 0,
		kind: "irc_message",
		level: "info",
		text: "",
		detail: {
			type: "irc_message",
			message: { ...record, details: { ...record.details, id } },
		},
		ts: 0,
	});

	it("同一条 IRC 记录落盘后不再显示实时提示，别的 IRC 提示照常", () => {
		const entries = chain("s.jsonl", [
			["message", user("go")],
			["message", { message: record }],
		]);
		const items = buildTranscript({
			entries,
			leafEntryId: undefined,
			liveMessage: null,
			liveTools: {},
			liveToolOrder: [],
			notices: [ircNotice("n1", "m-1"), ircNotice("n2", "m-2")],
		}).items;
		expect(
			items.flatMap((it) => (it.kind === "notice" ? [it.key] : [])),
		).toEqual(["n2"]);
	});
});

describe("被 agent 崩溃打断的工具调用（issue #9）", () => {
	const call = (id: string) => ({
		message: {
			role: "assistant",
			content: [{ type: "toolCall", id, name: "wait", arguments: {} }],
			timestamp: seq + 1,
		},
	});
	const input = (entries: Entry[]) => ({
		entries,
		leafEntryId: undefined,
		liveMessage: null,
		liveTools: {},
		liveToolOrder: [],
		notices: [],
	});

	it("崩溃提示之前发起的调用与提示里列出的调用算被打断，之后的不算", () => {
		const entries = chain("a.jsonl", [
			["message", user("hi")],
			["message", call("call_1")],
			[
				"custom_message",
				{
					customType: "oryn-agent-crash",
					display: true,
					content: "crashed",
					details: {
						exitCode: 134,
						interruptedTools: [{ toolCallId: "call_x", toolName: "bash" }],
					},
				},
			],
			["message", user("继续")],
			["message", call("call_2")],
		]);
		expect(
			[...buildTranscript(input(entries)).interruptedTools].sort(),
		).toEqual(["call_1", "call_x"]);
	});

	it("没有崩溃提示时为空，流式批次沿用历史段的同一个集合", () => {
		const entries = chain("a.jsonl", [
			["message", user("hi")],
			["message", call("call_1")],
		]);
		const history = buildTranscriptHistory(input(entries));
		expect(history.interruptedTools.size).toBe(0);
		expect(buildTranscript(input(entries), history).interruptedTools).toBe(
			history.interruptedTools,
		);
	});
});

describe("被消息结束的提问", () => {
	const ended = (text: string) => {
		const entries = [
			entry("s1.jsonl", "message", {
				message: {
					role: "assistant",
					content: [{ type: "toolCall", id: "a1", name: "ask", arguments: {} }],
					stopReason: "toolUse",
				},
			}),
			entry("s1.jsonl", "message", {
				message: {
					role: "toolResult",
					toolCallId: "a1",
					toolName: "ask",
					content: [{ type: "text", text: "Ask interrupted by message" }],
					isError: true,
				},
			}),
			entry("s1.jsonl", "message", {
				message: { role: "user", content: text },
			}),
		];
		const model = buildTranscript({
			entries,
			leafEntryId: undefined,
			liveMessage: null,
			liveTools: {},
			liveToolOrder: [],
			notices: [],
		});
		return model.toolResults.get("a1")?.details;
	};

	it("按紧跟着的消息分清是主人回答的，还是别的线程发来的", () => {
		expect(ended("用甲方案")).toEqual({ orynAskEnded: "owner" });
		expect(ended("[Oryn] 环境配置已更换。")).toEqual({
			orynAskEnded: "message",
		});
		expect(
			ended(
				'[Oryn message from thread "接口" (T-1) — sent by an agent, not typed by the owner]\n改名了',
			),
		).toEqual({ orynAskEnded: "message" });
	});
});

it("旁问排在发出时的位置；所在的那段被回退掉就不显示", () => {
	const kept = chain("main.jsonl", [
		["message", user("第一条")],
		["message", reply("好")],
	]);
	const gone = entry("main.jsonl", "message", user("第二条"), kept[1]?.entryId);
	const next = entry("main.jsonl", "message", user("改写"), kept[1]?.entryId);
	const view = (leaf: Entry, entries: Entry[]) =>
		buildTranscriptHistory({
			entries,
			leafEntryId: leaf.entryId,
			notices: [],
			asideRows: [
				{ id: "asd_1", afterSeq: kept[0]?.seq ?? 0 },
				{ id: "asd_2", afterSeq: gone.seq },
			],
		}).items.map((it) => (it.kind === "aside" ? it.asideId : it.kind));
	expect(view(gone, [...kept, gone])).toEqual([
		"message",
		"asd_1",
		"message",
		"message",
		"asd_2",
	]);
	expect(view(next, [...kept, gone, next])).toEqual([
		"message",
		"asd_1",
		"message",
		"message",
	]);
	// 发出之前刚好写进一条分支外的记账条目：不影响
	const usage = entry(
		"main.jsonl",
		"model_usage",
		{ activeLeafId: gone.entryId },
		kept[0]?.entryId,
	);
	const late = (asideRows: { id: string; afterSeq: number }[], leaf: string) =>
		buildTranscriptHistory({
			entries: [...kept, gone, usage],
			leafEntryId: leaf,
			notices: [],
			asideRows,
		}).items.filter((it) => it.kind === "aside").length;
	expect(late([{ id: "asd_3", afterSeq: usage.seq }], gone.entryId)).toBe(1);
	// 回退到第一条消息之前：锚在第一条上的一起收起
	expect(late([{ id: "asd_1", afterSeq: kept[0]?.seq ?? 0 }], "")).toBe(0);
});
