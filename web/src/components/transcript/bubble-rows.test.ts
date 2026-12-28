/**
 * 主线气泡行（`bubbleRows`）：只有消息出行（主人消息、Bot 文字气泡、卡片、实况卡、时间分隔、出错行），
 * 草稿、工具卡与自动来料不出行；定位、间距与「正在输入」的判定。
 */
import { describe, expect, it } from "vitest";
import type { JsonRecord } from "../../state/message-builder";
import type { TranscriptItem } from "../../state/transcript";
import {
	type BubbleRow,
	bubbleGaps,
	bubbleRowOf,
	bubbleRows,
	bubbleRuns,
	tailStreaming,
} from "./bubble-rows";
import type { MainlineTools } from "./mainline";

const T0 = new Date(2026, 10, 14, 9, 0).getTime();
const MIN = 60_000;

function msg(
	seq: number,
	ts: number,
	message: JsonRecord,
	extra: Partial<Extract<TranscriptItem, { kind: "message" }>> = {},
): TranscriptItem {
	return {
		kind: "message",
		key: `e${seq}`,
		seq,
		entryId: `E${seq}`,
		message: { ...message, timestamp: ts },
		live: false,
		...extra,
	};
}

const user = (seq: number, ts: number, text: string) =>
	msg(seq, ts, { role: "user", content: [{ type: "text", text }] });

function reply(
	seq: number,
	ts: number,
	text: string,
	calls: JsonRecord[] = [],
	extra: Partial<Extract<TranscriptItem, { kind: "message" }>> = {},
) {
	return msg(
		seq,
		ts,
		{
			role: "assistant",
			content: [
				...(text ? [{ type: "text", text }] : []),
				...calls.map((c, i) => ({
					type: "toolCall",
					id: `c${seq}-${i}`,
					...c,
				})),
			],
			stopReason: calls.length ? "toolUse" : "stop",
		},
		extra,
	);
}

const say = (text: string) => ({ name: "tell_owner", arguments: { text } });
const AUTO = "[Oryn automation results · automatic] 1 result(s).\n{}";

function result(details: JsonRecord, isError = false): JsonRecord {
	return {
		role: "toolResult",
		content: [{ type: "text", text: JSON.stringify(details) }],
		details,
		...(isError ? { isError: true } : {}),
	};
}

function toolsOf(
	results: Record<string, JsonRecord> = {},
	interrupted: string[] = [],
): MainlineTools {
	return {
		result: (id) => results[id],
		interrupted: (id) => interrupted.includes(id),
	};
}

const SPEECH = { since: 0, anchors: new Set<string>() };
const kinds = (rows: BubbleRow[]) => rows.map((r) => r.kind);
const sayRows = (rows: BubbleRow[]) =>
	rows.filter((r) => r.kind === "say") as Extract<BubbleRow, { kind: "say" }>[];

describe("bubbleRows", () => {
	it("主人回合：草稿与工具调用不出行，每次 tell_owner 是一条气泡", () => {
		const rows = bubbleRows(
			[
				user(1, T0, "部署好了吗？"),
				reply(2, T0 + 1000, "草稿：先查一下", [
					{ name: "bash", arguments: { command: "ls" } },
					say("开始查了"),
					say("部署好了。"),
				]),
			],
			SPEECH,
			toolsOf(),
		);
		expect(kinds(rows)).toEqual(["time", "message", "say", "say"]);
		expect(sayRows(rows).map((r) => [r.text, r.snapshotOnly])).toEqual([
			["开始查了", true],
			["部署好了。", true],
		]);
	});

	it("自动消息开头：没有发言时没有行；有发言时只有气泡，没有来料行", () => {
		expect(
			bubbleRows(
				[user(1, T0, AUTO), reply(2, T0, "例行，不必说。")],
				SPEECH,
				toolsOf(),
			),
		).toEqual([]);
		expect(
			kinds(
				bubbleRows(
					[user(1, T0, AUTO), reply(2, T0, "", [say("夜间测试过了")])],
					SPEECH,
					toolsOf(),
				),
			),
		).toEqual(["time", "say"]);
	});

	it("兜底送达的条目是一条气泡，按原条目定位", () => {
		const rows = bubbleRows(
			[user(1, T0, "在吗"), reply(2, T0, "在的。")],
			{ since: 0, anchors: new Set(["E2"]) },
			toolsOf(),
		);
		const [s] = sayRows(rows);
		expect(s).toMatchObject({
			text: "在的。",
			entryId: "E2",
			snapshotOnly: false,
		});
	});

	it("主人在提问卡上的回答留一行；过期的不出行", () => {
		const card = (outcome: string) =>
			`[Oryn question oqs_01ABC · automatic] ${outcome}\nnote\n{"question":"挑哪张？","selected":["甲"]}`;
		const rows = (outcome: string) =>
			bubbleRows(
				[
					user(1, T0, card(outcome)),
					reply(2, T0 + 1000, "", [say("按甲接着做。")]),
				],
				SPEECH,
				toolsOf(),
			);
		const answered = rows("answered by the owner");
		expect(kinds(answered)).toEqual(["time", "message", "say"]);
		expect(kinds(rows("expired without an answer"))).toEqual(["time", "say"]);
	});

	it("每日回顾重试后仍没写成：控制面的告知代替出错行；没有告知的照常显示出错", () => {
		const items = [
			user(
				1,
				T0,
				"[Oryn daily recap brr_1 · automatic] 2026-12-24T09:00:00+08:00–2026-12-25T09:00:00+08:00 (Asia/Shanghai)\n素材",
			),
			{
				...(reply(2, T0, "") as Extract<TranscriptItem, { kind: "message" }>),
				message: {
					role: "assistant",
					content: [],
					timestamp: T0,
					stopReason: "error",
					errorMessage: "502",
				},
			} as TranscriptItem,
		];
		const rows = bubbleRows(
			items,
			{ ...SPEECH, recapNotes: new Map([["brr_1", "今天的回顾没写成"]]) },
			toolsOf(),
		);
		expect(kinds(rows)).toEqual(["time", "say"]);
		expect(sayRows(rows)[0]?.text).toBe("今天的回顾没写成");
		expect(
			kinds(
				bubbleRows(
					items,
					{ ...SPEECH, recapNotes: new Map([["brr_2", "x"]]) },
					toolsOf(),
				),
			),
		).toEqual(["failed"]);
	});

	it("没送达的发言、视图与回顾不出行：结果出错，或结果未到而调用已被打断", () => {
		const items = [
			user(1, T0, "汇总一下"),
			reply(2, T0, "", [
				say("这条超长被拒"),
				{ name: "render_ui", arguments: { title: "x" } },
				{ name: "post_recap", arguments: { headline: "h" } },
				say("这条被打断"),
			]),
		];
		const err = result({ error: "invalid" }, true);
		const rows = bubbleRows(
			items,
			SPEECH,
			toolsOf({ "c2-0": err, "c2-1": err, "c2-2": err }, ["c2-3"]),
		);
		expect(kinds(rows)).toEqual(["time", "message"]);
	});

	it("tell_owner 气泡带结果里的投递信息（M55）：主动与原因、触发来源、盯守、依据；约定消息 proactive 为假；结果未到时没有", () => {
		const items = [
			user(1, T0, "补货了告诉我"),
			reply(2, T0, "", [say("还没补货。"), say("好的。"), say("在路上。")]),
		];
		const rows = sayRows(
			bubbleRows(
				items,
				SPEECH,
				toolsOf({
					"c2-0": result({
						delivery: {
							class: "proactive",
							pushed: false,
							reason: "quota",
							trigger: { kind: "schedule", name: "补货" },
						},
						watch: { scheduleId: "sch_1", name: "盯库存", endsAt: T0 },
						basis: [{ kind: "item", ref: "12" }],
					}),
					"c2-1": result({ delivery: { class: "agreed", pushed: true } }),
				}),
			),
		);
		expect(rows.map((r) => r.say)).toEqual([
			{
				proactive: true,
				urgent: false,
				pushed: false,
				reason: "quota",
				trigger: { kind: "schedule", name: "补货" },
				watch: { scheduleId: "sch_1", name: "盯库存", endsAt: T0 },
				basis: [{ kind: "item", ref: "12" }],
			},
			{ proactive: false, urgent: false, pushed: true, basis: [] },
			undefined,
		]);
	});

	it("视图在 tell_owner 之前就排在前面；在途消息最后一块是未结束的视图时它在流式", () => {
		const items = [
			user(1, T0, "今天有什么安排"),
			reply(
				2,
				T0,
				"",
				[
					{ name: "render_ui", arguments: { title: "今天的安排" } },
					say("就这些"),
					{ name: "render_ui", arguments: { title: "明天" } },
				],
				{ live: true },
			),
		];
		const rows = bubbleRows(items, SPEECH, toolsOf());
		expect(kinds(rows)).toEqual(["time", "message", "card", "say", "card"]);
		const last = rows[rows.length - 1] as Extract<BubbleRow, { kind: "card" }>;
		expect(last.streaming).toBe(true);
		expect((rows[2] as Extract<BubbleRow, { kind: "card" }>).streaming).toBe(
			false,
		);
		expect(tailStreaming(rows)).toBe(true);
	});

	it("派出的线程汇成实况卡，排在其后的发言之前；结果未到计为在派；被打断时没有实况卡", () => {
		const items = [
			user(1, T0, "派线程去查"),
			reply(2, T0, "", [
				{ name: "create_thread", arguments: {} },
				say("派好了"),
			]),
		];
		const done = bubbleRows(
			items,
			SPEECH,
			toolsOf({ "c2-0": result({ threadIds: ["T-a", "T-b"] }) }),
		);
		expect(kinds(done)).toEqual(["time", "message", "live", "say"]);
		expect(done[2]).toMatchObject({ threads: ["T-a", "T-b"], spawning: 0 });

		const pending = bubbleRows(items, SPEECH, toolsOf());
		expect(pending[2]).toMatchObject({
			kind: "live",
			spawning: 1,
			threads: [],
		});

		expect(kinds(bubbleRows(items, SPEECH, toolsOf({}, ["c2-0"])))).toEqual([
			"time",
			"message",
			"say",
		]);
	});

	it("新建定时进实况卡（id 取结果、名字取参数）；暂停不进", () => {
		const items = [
			user(1, T0, "每天提醒我"),
			reply(2, T0, "", [
				{ name: "set_schedule", arguments: { action: "set", name: "晨报" } },
			]),
		];
		const rows = bubbleRows(
			items,
			SPEECH,
			toolsOf({ "c2-0": result({ schedule: { id: "sch_1", name: "晨报" } }) }),
		);
		expect(rows[rows.length - 1]).toMatchObject({
			kind: "live",
			schedules: [{ id: "sch_1", name: "晨报" }],
		});
		const paused = bubbleRows(
			[
				user(1, T0, "先停掉"),
				reply(2, T0, "", [
					{
						name: "set_schedule",
						arguments: { action: "pause", scheduleId: "sch_1" },
					},
				]),
			],
			SPEECH,
			toolsOf({ "c2-0": result({ schedule: { id: "sch_1" } }) }),
		);
		expect(kinds(paused)).toEqual(["time", "message"]);
	});

	it("切换之前的回合：最后一段助手正文是气泡；调用过 stay_silent 的自动回合没有行", () => {
		const since = { since: T0 + 60 * MIN, anchors: new Set<string>() };
		const rows = bubbleRows(
			[
				user(1, T0, "旧问题"),
				reply(2, T0, "中间的话"),
				reply(3, T0, "最后的回答"),
				user(4, T0 + MIN, AUTO),
				reply(5, T0 + MIN, "", [
					{ name: "stay_silent", arguments: { reason: "无事" } },
				]),
				reply(6, T0 + MIN, "本不该说"),
			],
			since,
			toolsOf(),
		);
		expect(kinds(rows)).toEqual(["time", "message", "say"]);
		expect(sayRows(rows)[0]?.text).toBe("最后的回答");
	});

	it("相隔 ≥ 10 分钟或跨天插时间分隔，相隔 5 分钟不插", () => {
		const t = (gap: number) =>
			kinds(
				bubbleRows(
					[
						user(1, T0, "a"),
						reply(2, T0, "", [say("b")]),
						user(3, T0 + gap, "c"),
					],
					SPEECH,
					toolsOf(),
				),
			);
		expect(t(11 * MIN)).toEqual(["time", "message", "say", "time", "message"]);
		expect(t(5 * MIN)).toEqual(["time", "message", "say", "message"]);
		const late = new Date(2026, 10, 14, 23, 58).getTime();
		expect(
			kinds(
				bubbleRows(
					[user(1, late, "a"), user(2, late + 3 * MIN, "b")],
					SPEECH,
					toolsOf(),
				),
			),
		).toEqual(["time", "message", "time", "message"]);
	});

	it("回合最后一条助手消息出错：多一行出错", () => {
		const bad = reply(2, T0, "");
		if (bad.kind === "message") {
			bad.message.stopReason = "error";
			bad.message.errorMessage = "overloaded";
		}
		const rows = bubbleRows([user(1, T0, "在吗"), bad], SPEECH, toolsOf());
		expect(rows[rows.length - 1]).toMatchObject({
			kind: "failed",
			entryId: "E2",
			text: "overloaded",
		});
	});

	it("bubbleRowOf：主人行原样对应；带发言的助手行对应第一条发言；自动消息行没有", () => {
		const rows = bubbleRows(
			[
				user(1, T0, "问"),
				reply(2, T0, "", [say("一"), say("二")]),
				user(3, T0, AUTO),
				reply(4, T0, "幕后"),
			],
			SPEECH,
			toolsOf(),
		);
		expect(bubbleRowOf(rows, "e1")).toBe(1);
		expect(bubbleRowOf(rows, "e2")).toBe(2);
		expect(bubbleRowOf(rows, "e3")).toBeNull();
	});

	it("只改最后一个回合时前缀各行复用同一对象", () => {
		const tools = toolsOf();
		const head = [user(1, T0, "问"), reply(2, T0, "", [say("答")])];
		const first = bubbleRows([...head, user(3, T0, "再问")], SPEECH, tools);
		const second = bubbleRows(
			[...head, user(3, T0, "再问"), reply(4, T0, "", [say("再答")])],
			SPEECH,
			tools,
		);
		for (let i = 0; i < 3; i++) expect(second[i]).toBe(first[i]);
	});

	it("bubbleGaps / bubbleRuns：同一方紧挨的气泡连成一串，实况卡与单媒体打断连发并在前后留出一段，换人更远，时间分隔前后另算", () => {
		const rows: BubbleRow[] = [
			{ kind: "time", key: "t", seq: 0, at: T0 },
			user(1, T0, "a"),
			{
				kind: "say",
				key: "s1",
				seq: 2,
				src: "e2",
				text: "b",
				live: false,
				streaming: false,
				entryId: undefined,
				snapshotOnly: true,
				media: null,
			},
			{
				kind: "say",
				key: "s2",
				seq: 2,
				src: "e2",
				text: "c",
				live: false,
				streaming: false,
				entryId: undefined,
				snapshotOnly: true,
				media: null,
			},
			{
				kind: "live",
				key: "l",
				seq: 2,
				src: "e2",
				threads: ["T"],
				spawning: 0,
				schedules: [],
				scheduling: 0,
			},
			{
				kind: "say",
				key: "s3",
				seq: 3,
				src: "e3",
				text: "d",
				live: false,
				streaming: false,
				entryId: undefined,
				snapshotOnly: true,
				media: null,
			},
			user(4, T0, "e"),
		];
		expect(bubbleGaps(rows)).toEqual([0, 10, 18, 3, 0, 10, 18]);
		expect(bubbleRuns(rows)).toEqual([
			undefined,
			"single",
			"first",
			"last",
			undefined,
			"single",
			"single",
		]);
	});

	it("bubbleRuns：单媒体消息自成一块，前后的文字气泡不隔着它连成一串", () => {
		const say = (key: string, media: "image" | null): BubbleRow => ({
			kind: "say",
			key,
			seq: 2,
			src: "e2",
			text: media ? "![x](a.png)" : key,
			live: false,
			streaming: false,
			entryId: undefined,
			snapshotOnly: true,
			media,
		});
		const rows = [
			say("a", null),
			say("b", null),
			say("img", "image"),
			say("c", null),
		];
		expect(bubbleRuns(rows)).toEqual(["first", "last", "single", "single"]);
		expect(bubbleGaps(rows)).toEqual([0, 3, 10, 10]);
	});
});
