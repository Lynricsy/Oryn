import { describe, expect, it } from "vitest";
import type { JsonRecord } from "../../state/message-builder";
import type { TranscriptItem } from "../../state/transcript";
import type { BubbleRow } from "./bubble-rows";
import { foldTurns, latestTurnOf } from "./turn-fold";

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
		const [fold] = foldTurns(rows, startsOf(rows), undefined, keyOf);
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
		expect(foldTurns(rows, startsOf(rows), undefined, keyOf)).toEqual([]);
	});

	it("没有正文结尾的回合（中止）整轮收起，末行留着承载中止提示与脚注", () => {
		const rows = [
			user(1),
			agent(2, [call("a")]),
			agent(3, [call("b")], { stopReason: "aborted" }),
		];
		const [fold] = foldTurns(rows, startsOf(rows), undefined, keyOf);
		expect(fold?.hidden).toEqual([]);
		expect([...(fold?.trimmed.keys() ?? [])]).toEqual([1, 2]);
		expect(fold?.trimmed.get(2)?.content).toEqual([]);
	});

	it("进行中的回合只收起最近几行之前的过程；行数不够时不折", () => {
		const rows = [
			user(1),
			agent(2, [call("a")]),
			agent(3, [call("b")]),
			agent(4, [call("c")]),
			agent(5, [{ type: "text", text: "…" }], {}),
		];
		const [fold] = foldTurns(rows, startsOf(rows), 1, keyOf);
		expect(fold?.live).toBe(true);
		expect(fold?.endedAt).toBeUndefined();
		const folded = [...(fold?.trimmed.keys() ?? []), ...(fold?.hidden ?? [])];
		// 最近两行（第 3、4 行）保持展开
		expect(folded.sort()).toEqual([1, 2]);
		const short = rows.slice(0, 3);
		expect(foldTurns(short, startsOf(short), 1, keyOf)).toEqual([]);
	});

	it("还没并入助手消息的运行中工具行也算步数；进行中时末尾几行不收", () => {
		const rows: BubbleRow[] = [
			user(1),
			agent(2, [call("a")]),
			agent(3, [call("b")]),
			{ kind: "tool", key: "t-c", seq: 3.5, toolCallId: "c", toolName: "bash" },
			{ kind: "tool", key: "t-d", seq: 3.6, toolCallId: "d", toolName: "bash" },
		];
		const [fold] = foldTurns(rows, startsOf(rows), 1, keyOf);
		expect(fold?.calls.map((c) => c.id)).toEqual(["a", "b", "c", "d"]);
		expect(fold?.hidden).toEqual([2]);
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
		const folds = foldTurns(rows, startsOf(rows), undefined, keyOf);
		expect(folds.map((f) => [f.start, f.startedAt])).toEqual([
			[1, 100],
			[4, 4000],
		]);
	});
});

describe("foldTurns：说完的答复与成果", () => {
	const text = (t: string) => [{ type: "text", text: t }];
	const report = agent(3, text("整篇报告"), { stopReason: "stop" });
	const job: TranscriptItem = {
		kind: "custom_message",
		key: "e4",
		seq: 4,
		entryId: "E4",
		entry: { customType: "async-result" },
	} as unknown as TranscriptItem;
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
		const [fold] = foldTurns(rows, startsOf(rows), undefined, keyOf);
		expect([...(fold?.trimmed.keys() ?? [])]).toEqual([1]);
		expect(shownRows(fold)).toContain(2);
	});

	it("进行中的回合同样：任务结束后接着干活，报告不被收走", () => {
		const rows = [
			user(1),
			agent(2, [call("a")], { stopReason: "toolUse" }),
			report,
			job,
			agent(5, [call("b")], { stopReason: "toolUse" }),
			agent(6, [call("c")], { stopReason: "toolUse" }),
			agent(7, [call("d")], { stopReason: "toolUse" }),
		];
		const [fold] = foldTurns(rows, startsOf(rows), 1, keyOf);
		expect(fold?.hidden).toEqual([4]);
		expect(shownRows(fold)).toContain(2);
	});

	it("中途说明仍随过程收起", () => {
		const rows = [
			user(1),
			agent(2, [call("a")], { stopReason: "toolUse" }),
			agent(3, [...text("接着看测试"), call("b")], { stopReason: "toolUse" }),
			agent(4, text("好了"), { stopReason: "stop" }),
		];
		const [fold] = foldTurns(rows, startsOf(rows), undefined, keyOf);
		expect(fold?.hidden).toEqual([2]);
	});

	it("成果卡片留着；结果到了之后才认得出的，换一份裁过的消息", () => {
		const rows = [
			user(1),
			agent(2, [call("a"), call("rec", "desktop_record")]),
			agent(3, text("录好了"), { stopReason: "stop" }),
		];
		const at = (works: string[]) =>
			foldTurns(rows, startsOf(rows), undefined, keyOf, {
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
			foldTurns(rows, startsOf(rows), undefined, keyOf, {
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
