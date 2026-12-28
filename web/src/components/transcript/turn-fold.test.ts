import { describe, expect, it } from "vitest";
import type { JsonRecord } from "../../state/message-builder";
import type { TranscriptItem } from "../../state/transcript";
import type { BubbleRow } from "./bubble-rows";
import {
	type FoldHints,
	foldTurns as foldTurnsWith,
	latestTurnOf,
} from "./turn-fold";

function row(seq: number, message: JsonRecord, live = false): TranscriptItem {
	return {
		kind: "message",
		key: `e${seq}`,
		seq,
		entryId: `E${seq}`,
		message,
		live,
	};
}

const user = (seq: number, at = seq * 1000) =>
	row(seq, {
		role: "user",
		timestamp: at,
		content: [{ type: "text", text: "做点事" }],
	});

const call = (id: string, name = "bash") => ({
	type: "toolCall",
	id,
	name,
	arguments: { command: "ls" },
});

const agent = (seq: number, content: unknown[], extra: JsonRecord = {}) =>
	row(seq, {
		role: "assistant",
		timestamp: seq * 1000,
		content,
		...extra,
	});

const keyOf = (r: BubbleRow) => r.key;

/** 默认没有任何调用拿到结果（提问都还没作答）。 */
const foldTurns = (
	rows: readonly BubbleRow[],
	starts: ReadonlySet<number>,
	liveStart?: number,
	answered: readonly string[] = [],
	hints: Partial<FoldHints> = {},
) =>
	foldTurnsWith(rows, starts, liveStart, keyOf, {
		hasResult: (id) => answered.includes(id),
		...hints,
	});

/** Core 注入会话的消息（落盘条目）。 */
const custom = (
	seq: number,
	customType: string,
	extra: JsonRecord = {},
): BubbleRow => ({
	kind: "custom_message",
	key: `e${seq}`,
	seq,
	entry: { type: "custom_message", customType, content: "正文", ...extra },
});

const meta = (seq: number, type: string): BubbleRow => ({
	kind: "meta",
	key: `e${seq}`,
	seq,
	entry: { type, title: "标题" },
});

const compaction = (seq: number): BubbleRow => ({
	kind: "compaction",
	key: `e${seq}`,
	seq,
	entry: { type: "compaction" },
});

const answer = (seq: number) => agent(seq, [{ type: "text", text: "做完了" }]);

/** 回合首行：每个用户消息之后的第一条 agent 行。 */
function startsOf(rows: readonly BubbleRow[]): Set<number> {
	const out = new Set<number>();
	let open = false;
	rows.forEach((r, i) => {
		if (r.kind === "message" && r.message.role === "user") open = false;
		else if (r.kind === "message" && r.message.role === "assistant" && !open) {
			out.add(i);
			open = true;
		}
	});
	return out;
}

describe("foldTurns", () => {
	it("已结束回合：答复保持原样，其余过程收起；视图与图片留下，回合首行只剩折叠行", () => {
		const rows = [
			user(1),
			agent(2, [{ type: "thinking", thinking: "想想" }, call("a")]),
			agent(3, [{ type: "text", text: "先看看" }, call("b", "edit")]),
			agent(4, [call("c", "render_ui"), { type: "image", data: "x" }]),
			agent(5, [{ type: "text", text: "做完了" }], { completedAt: 9000 }),
		];
		const [fold] = foldTurns(rows, startsOf(rows));
		expect(fold).toMatchObject({
			start: 1,
			end: 4,
			key: "e2",
			live: false,
			hidden: [2],
			startedAt: 1000,
			endedAt: 9000,
		});
		expect(fold?.calls.map((c) => c.id)).toEqual(["a", "b", "c"]);
		expect(fold?.trimmed.get(1)?.content).toEqual([]);
		expect(fold?.trimmed.get(3)?.content).toEqual([
			call("c", "render_ui"),
			{ type: "image", data: "x" },
		]);
		// 答复不在折叠范围内
		expect(fold?.trimmed.has(4)).toBe(false);
		expect(fold?.hidden).not.toContain(4);
	});

	it("没有工具调用的回合不折", () => {
		const rows = [
			user(1),
			agent(2, [
				{ type: "thinking", thinking: "想想" },
				{ type: "text", text: "好" },
			]),
		];
		expect(foldTurns(rows, startsOf(rows))).toEqual([]);
	});

	it("没有正文结尾的回合（中止）整轮收起，末行留着承载中止提示与脚注", () => {
		const rows = [
			user(1),
			agent(2, [call("a")]),
			agent(3, [call("b")], { stopReason: "aborted" }),
		];
		const [fold] = foldTurns(rows, startsOf(rows));
		expect(fold?.hidden).toEqual([]);
		expect([...(fold?.trimmed.keys() ?? [])]).toEqual([1, 2]);
		expect(fold?.trimmed.get(2)?.content).toEqual([]);
	});

	it("进行中的回合只展开当前这一批，之前的过程与其间的通知都收；只有一批时不折", () => {
		const rows: BubbleRow[] = [
			user(1),
			agent(2, [call("a")]),
			custom(3, "async-notify"),
			agent(4, [call("b")]),
			agent(5, [call("c"), call("d")]),
			custom(6, "async-notify"),
			agent(7, []),
		];
		const [fold] = foldTurns(rows, startsOf(rows), 1);
		expect(fold?.live).toBe(true);
		expect(fold?.endedAt).toBeUndefined();
		// 当前这一批与它之后的通知、刚开始想的下一步保持展开
		expect([...(fold?.trimmed.keys() ?? [])]).toEqual([1]);
		expect(fold?.hidden).toEqual([2, 3]);
		const first = rows.slice(0, 3);
		expect(foldTurns(first, startsOf(first), 1)).toEqual([]);
	});

	it("过程里不写条目的压缩（Spotlight / Shake）与压缩记录一样收起，没压成的提示留着", () => {
		const note = (key: string, kind: "compaction" | "compaction_done") =>
			({
				kind: "notice",
				key,
				seq: 2.1,
				notice: { key, afterSeq: 2, kind, level: "info", text: "", ts: 0 },
			}) satisfies BubbleRow;
		const rows: BubbleRow[] = [
			user(1),
			agent(2, [call("a")]),
			note("n1", "compaction_done"),
			note("n2", "compaction"),
			agent(3, [call("b")]),
			answer(4),
		];
		const [fold] = foldTurns(rows, startsOf(rows));
		expect(fold?.hidden).toContain(2);
		expect(fold?.hidden).not.toContain(3);
	});

	it("插在过程里的后台通知、压缩记录、顾问与标题行随折叠收起，阻断的条数留给折叠行", () => {
		const rows: BubbleRow[] = [
			user(1),
			meta(2, "title_change"),
			agent(3, [call("a")]),
			custom(4, "async-notify"),
			custom(5, "async-result"),
			compaction(6),
			custom(7, "advisor", {
				details: {
					notes: [
						{ note: "先停下", severity: "blocker" },
						{ note: "小问题", severity: "nit" },
					],
				},
			}),
			row(8, { role: "custom", customType: "async-notify", content: "在途" }),
			answer(9),
			meta(10, "title_change"),
		];
		const [fold] = foldTurns(rows, startsOf(rows));
		expect(fold?.hidden).toEqual([1, 3, 4, 5, 6, 7, 9]);
		expect(fold?.blockers).toBe(1);
	});

	it("答复之后才到的通知与顾问、需要主人留意的消息不收", () => {
		const rows: BubbleRow[] = [
			user(1),
			agent(2, [call("a")]),
			custom(3, "oryn-agent-crash"),
			meta(5, "reset_boundary"),
			answer(6),
			custom(7, "async-result"),
			custom(8, "advisor", {
				details: { notes: [{ note: "停", severity: "blocker" }] },
			}),
			compaction(9),
		];
		const [fold] = foldTurns(rows, startsOf(rows));
		expect(fold?.hidden).toEqual([]);
		expect(fold?.blockers).toBe(0);
	});

	it("标题行归它所在的回合，不算到上一轮或下一轮头上", () => {
		const rows: BubbleRow[] = [
			user(1),
			agent(2, [call("a")]),
			answer(3),
			meta(4, "title_change"),
			user(5),
			meta(6, "title_change"),
			agent(7, [call("b")]),
			answer(8),
		];
		const folds = foldTurns(rows, startsOf(rows));
		expect(folds.map((f) => f.hidden)).toEqual([[3], [5]]);
	});

	it("提问没得到回答就结束的随过程收起；还没作答的、主人答过的都留着", () => {
		const rows = [
			user(1),
			agent(2, [call("a")]),
			agent(3, [call("q", "ask")]),
			answer(4),
		];
		const [open] = foldTurns(rows, startsOf(rows));
		expect(open?.hidden).toEqual([]);
		expect(open?.trimmed.get(2)?.content).toEqual([call("q", "ask")]);
		// 同一条消息对象，作答之后要重新裁
		const [done] = foldTurns(rows, startsOf(rows), undefined, ["q"]);
		expect(done?.hidden).toEqual([2]);
		const [answered] = foldTurns(rows, startsOf(rows), undefined, ["q"], {
			answered: (id) => id === "q",
		});
		expect(answered?.hidden).toEqual([]);
		expect(answered?.trimmed.get(2)?.content).toEqual([call("q", "ask")]);
	});

	it("最后一条消息带正文又带工具调用：正文留下，工具卡收起", () => {
		const text = { type: "text", text: "继续等" };
		const rows = [
			user(1),
			agent(2, [call("a")]),
			agent(3, [text, call("w", "wait"), call("v", "render_ui")]),
		];
		const [fold] = foldTurns(rows, startsOf(rows));
		expect(fold?.hidden).toEqual([]);
		expect(fold?.trimmed.get(2)?.content).toEqual([
			text,
			call("v", "render_ui"),
		]);
	});

	it("还没并入助手消息的运行中工具行也算步数；进行中时连着的几行是同一批", () => {
		const tools = Array.from(
			{ length: 3 },
			(_, i): BubbleRow => ({
				kind: "tool",
				key: `t-${i}`,
				seq: 3 + (i + 1) / 100,
				toolCallId: `t${i}`,
				toolName: "bash",
			}),
		);
		const rows: BubbleRow[] = [
			user(1),
			agent(2, [call("a")]),
			agent(3, [call("b")]),
			...tools,
		];
		const [fold] = foldTurns(rows, startsOf(rows), 1);
		expect(fold?.calls).toHaveLength(2 + 3);
		expect(fold?.hidden).toEqual([]);
		expect(fold?.trimmed.has(1)).toBe(true);
	});

	it("每个回合各自折叠，开始时间取各自前面的用户消息", () => {
		const rows = [
			user(1, 100),
			agent(2, [call("a")]),
			agent(3, [{ type: "text", text: "一" }]),
			user(4, 4000),
			agent(5, [call("b")]),
			agent(6, [{ type: "text", text: "二" }]),
		];
		const folds = foldTurns(rows, startsOf(rows));
		expect(folds.map((f) => [f.start, f.startedAt])).toEqual([
			[1, 100],
			[4, 4000],
		]);
	});
});

describe("foldTurns：说完的答复与成果", () => {
	const text = (t: string) => [{ type: "text", text: t }];
	const report = agent(3, text("整篇报告"), { stopReason: "stop" });
	const job = custom(4, "async-result");
	const shownRows = (fold: ReturnType<typeof foldTurns>[number] | undefined) =>
		[0, 1, 2, 3, 4, 5, 6].filter(
			(i) => !fold?.hidden.includes(i) && !fold?.trimmed.has(i),
		);

	it("后台任务结束又回了一句，前面写好的报告仍保持原样", () => {
		const rows = [
			user(1),
			agent(2, [call("a")], { stopReason: "toolUse" }),
			report,
			job,
			agent(5, text("构建也完成了。"), { stopReason: "stop" }),
		];
		const [fold] = foldTurns(rows, startsOf(rows));
		expect([...(fold?.trimmed.keys() ?? [])]).toEqual([1]);
		expect(shownRows(fold)).toContain(2);
	});

	it("进行中的回合同样：任务结束后接着干活，报告不被收走", () => {
		const rows = [
			user(1),
			agent(2, [call("a")], { stopReason: "toolUse" }),
			report,
			job,
			agent(5, [call("b0")], { stopReason: "toolUse" }),
			agent(6, [call("b1")], { stopReason: "toolUse" }),
		];
		const [fold] = foldTurns(rows, startsOf(rows), 1);
		expect(fold?.hidden).toEqual([3, 4]);
		expect(shownRows(fold)).toContain(2);
	});

	describe("结论之后顾问插话", () => {
		const advisor = (seq: number) =>
			custom(seq, "advisor", {
				details: { notes: [{ note: "数字写反了", severity: "concern" }] },
			});
		const stop = { stopReason: "stop" };
		const use = { stopReason: "toolUse" };
		const conclusion = (seq: number) =>
			agent(seq, text(`完整结论 ${seq}`), stop);
		const kept = (rows: BubbleRow[], live?: number) => {
			const [fold] = foldTurns(rows, startsOf(rows), live);
			return {
				fold,
				shown: rows.flatMap((_, i) =>
					fold?.hidden.includes(i) || fold?.trimmed.has(i) ? [] : [i],
				),
			};
		};

		it("说完的答复不算进任何一段，也不当段落标题；前后各自成段", () => {
			const rows = [
				user(1),
				agent(2, [...text("**先读**重连逻辑"), call("a")], use),
				agent(3, [call("b")], use),
				conclusion(4),
				advisor(5),
				agent(6, [call("c")], use),
				agent(7, text("更正"), stop),
			];
			const [fold] = foldTurns(rows, startsOf(rows));
			expect(
				fold?.segments().map((s) => [s.note, s.rows, s.calls.map((c) => c.id)]),
			).toEqual([
				["先读重连逻辑", [1, 2], ["a", "b"]],
				[undefined, [4, 5], ["c"]],
			]);
		});

		it("只补一句更正：结论与更正都留着，更正记下它前面的顾问", () => {
			const rows = [
				user(1),
				agent(2, [call("a")], use),
				conclusion(3),
				advisor(4),
				conclusion(5),
			];
			const { fold, shown } = kept(rows);
			expect(shown).toEqual([0, 2, 4]);
			expect([...(fold?.followUps ?? [])]).toEqual([[4, [3]]]);
		});

		it("又跑工具再给新结论：中间的过程收起，两段结论都在", () => {
			const rows = [
				user(1),
				agent(2, [call("a")], use),
				conclusion(3),
				advisor(4),
				agent(5, [...text("我再核对一下"), call("b")], use),
				conclusion(6),
			];
			const { fold, shown } = kept(rows);
			expect(shown).toEqual([0, 2, 5]);
			expect([...(fold?.followUps ?? [])]).toEqual([[5, [3]]]);
		});

		it("连续几次插话：每段补充只认自己前面的那几条", () => {
			const rows = [
				user(1),
				agent(2, [call("a")], use),
				conclusion(3),
				advisor(4),
				advisor(5),
				conclusion(6),
				advisor(7),
				conclusion(8),
			];
			const { fold, shown } = kept(rows);
			expect(shown).toEqual([0, 2, 5, 7]);
			expect([...(fold?.followUps ?? [])]).toEqual([
				[5, [3, 4]],
				[7, [6]],
			]);
		});

		it("结论之前的顾问提醒、后台任务结束后的回话不算补充", () => {
			const rows = [
				user(1),
				agent(2, [call("a")], use),
				advisor(3),
				conclusion(4),
				custom(5, "async-notify"),
				conclusion(6),
			];
			const { fold, shown } = kept(rows);
			expect(shown).toEqual([0, 3, 5]);
			expect(fold?.followUps.size).toBe(0);
		});

		it("后台任务叫醒之后、干活途中才来的顾问意见：不是对结论的补充", () => {
			const rows = [
				user(1),
				agent(2, [call("a")], use),
				conclusion(3),
				custom(4, "async-notify"),
				agent(5, [call("b")], use),
				advisor(6),
				agent(7, [call("c")], use),
				conclusion(8),
			];
			const { fold, shown } = kept(rows);
			expect(shown).toEqual([0, 2, 7]);
			expect(fold?.followUps.size).toBe(0);
		});

		it("顾问让 agent 又动起来的那一刻：结论之前的过程不重新铺开，顾问与新的步骤留在结论后面", () => {
			const done = [
				user(1),
				agent(2, [call("a")], use),
				agent(3, [call("b")], use),
				conclusion(4),
			];
			expect(kept(done).shown).toEqual([0, 3]);
			const again = [...done, advisor(5)];
			expect(kept(again, 1).shown).toEqual([0, 3, 4]);
			const working = [...again, agent(6, [call("c")], use)];
			expect(kept(working, 1).shown).toEqual([0, 3, 4, 5]);
			const finished = [...working, conclusion(7)];
			expect(kept(finished).shown).toEqual([0, 3, 6]);
		});
	});

	it("正在流式的消息先带着 stop：后面还可能接工具，不当成说完的答复去收它前面的卡", () => {
		const rows = [
			user(1),
			agent(2, [call("a")], { stopReason: "toolUse" }),
			row(
				3,
				{
					role: "assistant",
					timestamp: 3000,
					stopReason: "stop",
					content: text("我再检查一下"),
				},
				true,
			),
		];
		expect(foldTurns(rows, startsOf(rows), 1)).toEqual([]);
	});

	it("主人往上翻着看时按住的那一批不收，新的批次接着往下长", () => {
		const rows = [
			user(1),
			agent(2, [call("a")]),
			agent(3, [call("b")]),
			agent(4, [call("c")]),
		];
		const held = (tail?: string) =>
			foldTurns(rows, startsOf(rows), 1, [], { tail })[0]?.hidden;
		expect(held()).toEqual([2]);
		expect(held("e3")).toEqual([]);
		// 按住的那一行已经不在这一轮里：照常跟着最近一批
		expect(held("e99")).toEqual([2]);
	});

	it("中途说明仍随过程收起", () => {
		const rows = [
			user(1),
			agent(2, [call("a")], { stopReason: "toolUse" }),
			agent(3, [...text("接着看测试"), call("b")], { stopReason: "toolUse" }),
			agent(4, text("好了"), { stopReason: "stop" }),
		];
		const [fold] = foldTurns(rows, startsOf(rows));
		expect(fold?.hidden).toEqual([2]);
	});

	it("成果卡片留着；结果到了之后才认得出的，换一份裁过的消息", () => {
		const rows = [
			user(1),
			agent(2, [call("a"), call("rec", "desktop_record")]),
			agent(3, text("录好了"), { stopReason: "stop" }),
		];
		const at = (works: string[]) =>
			foldTurns(rows, startsOf(rows), undefined, [], {
				isWork: (c) => works.includes(c.id),
			})[0]?.trimmed.get(1)?.content;
		expect(at([])).toEqual([]);
		expect(at(["rec"])).toMatchObject([{ id: "rec" }]);
	});

	it("已自动恢复的失败算过程，没恢复的留着提示", () => {
		const failed = agent(3, [], { stopReason: "error", errorMessage: "429" });
		const rows = [
			user(1),
			agent(2, [call("a")], { stopReason: "toolUse" }),
			failed,
			agent(4, text("好了"), { stopReason: "stop" }),
		];
		const fold = (recovered: number[]) =>
			foldTurns(rows, startsOf(rows), undefined, [], {
				recovered: new Set(recovered),
			})[0];
		expect(fold([])?.trimmed.get(2)?.stopReason).toBe("error");
		expect(fold([2])?.hidden).toEqual([2]);
	});
});

describe("latestTurnOf", () => {
	const footers = (...idx: number[]) => new Map(idx.map((i) => [i, null]));

	it("最新回合的脚注行、回合前的主人消息与是否出错", () => {
		const rows = [
			user(1),
			agent(2, [{ type: "text", text: "a" }]),
			user(3),
			agent(4, [call("x")]),
			agent(5, [], { stopReason: "error" }),
		];
		expect(latestTurnOf(rows, footers(1, 4))).toEqual({
			index: 4,
			userEntryId: "E3",
			failed: true,
		});
	});

	it("其后又有用户消息时（新一轮已开始）没有最新回合", () => {
		const rows = [user(1), agent(2, [{ type: "text", text: "a" }]), user(3)];
		expect(latestTurnOf(rows, footers(1))).toBeUndefined();
	});

	it("由技能开始的回合没有可重发的用户消息", () => {
		const rows: BubbleRow[] = [
			user(1),
			agent(2, [{ type: "text", text: "a" }]),
			row(3, {
				role: "custom",
				customType: "skill-prompt",
				attribution: "user",
				content: "skill",
			}),
			agent(4, [{ type: "text", text: "b" }]),
		];
		expect(latestTurnOf(rows, footers(1, 3))).toEqual({
			index: 3,
			failed: false,
		});
	});
});
