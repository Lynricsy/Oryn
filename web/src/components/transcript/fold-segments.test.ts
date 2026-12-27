import { describe, expect, it } from "vitest";
import {
	noteOf,
	type SegmentRow,
	segmentLines,
	segmentsOf,
} from "./fold-segments";

const say = (key: string, note: string | undefined, ...calls: string[]) => ({
	key,
	note,
	calls,
});

const split = (rows: (SegmentRow<string> | null | "break")[]) =>
	segmentsOf(0, rows.length, (i) => rows[i] ?? null);

const plain = (n: number) =>
	split(Array.from({ length: n }, (_, i) => say(`${i}`, undefined, `c${i}`)));

const drawn = (
	segments: ReturnType<typeof plain>,
	opts: Partial<Parameters<typeof segmentLines<string>>[1]> = {},
) =>
	[
		...segmentLines(segments, {
			live: false,
			gapsOpen: false,
			isOpen: () => false,
			marked: () => false,
			...opts,
		}),
	].map(([at, l]) => (l.kind === "gap" ? `${at}+${l.segments}` : `${at}`));

describe("segmentsOf", () => {
	it("说过话的一段带上后面没说话的步骤，满 8 步另起；没说话的一条消息一段", () => {
		const long = split([
			say("a", "先读代码", "1", "2"),
			say("b", undefined, "3"),
			say("c", undefined, "4", "5", "6", "7", "8", "9"),
			say("d", undefined, "10"),
			say("e", "再改", "11"),
		]);
		expect(long.map((s) => [s.note, s.calls.length])).toEqual([
			["先读代码", 3],
			[undefined, 6],
			[undefined, 1],
			["再改", 1],
		]);
	});

	it("一直显示的行把前后隔开；夹在中间的思考、通知归前一段，开头的归后一段", () => {
		const parts = split([
			null,
			say("a", undefined, "1"),
			null,
			"break",
			null,
			say("b", undefined, "2"),
		]);
		expect(parts.map((s) => [s.start, s.rows])).toEqual([
			[0, [0, 1, 2]],
			[4, [4, 5]],
		]);
	});
});

describe("segmentLines", () => {
	it("8 段以内全列；更多时留头 2 尾 3，失败的段提出来", () => {
		expect(drawn(plain(8))).toHaveLength(8);
		expect(drawn(plain(12))).toEqual(["0", "1", "2+7", "9", "10", "11"]);
		expect(drawn(plain(12), { marked: (c) => c === "c5" })).toEqual([
			"0",
			"1",
			"2+3",
			"5",
			"6+3",
			"9",
			"10",
			"11",
		]);
		expect(drawn(plain(12), { gapsOpen: true })).toHaveLength(12);
	});

	it("失败的段不受名额限制，再多也都列出", () => {
		const bad = new Set(["c3", "c4", "c5", "c6"]);
		expect(drawn(plain(12), { marked: (c) => bad.has(c) })).toEqual([
			...["0", "1", "2", "3", "4", "5", "6"],
			"7+2",
			...["9", "10", "11"],
		]);
	});

	it("中间只收得起一段时直接列出那一段", () => {
		expect(drawn(plain(12), { marked: (c) => c === "c3" })).toEqual([
			"0",
			"1",
			"2",
			"3",
			"4+5",
			"9",
			"10",
			"11",
		]);
	});

	it("进行中只留最近 3 段，点开过的一直在", () => {
		expect(drawn(plain(6), { live: true })).toEqual(["3", "4", "5"]);
		expect(
			drawn(plain(6), { live: true, isOpen: (k) => k === "seg:1" }),
		).toEqual(["1", "3", "4", "5"]);
	});
});

it("noteOf 取第一行话，去掉 Markdown 记号；没有话时没有标题", () => {
	expect(
		noteOf({
			content: [
				{ type: "text", text: "\n## 看 `socket.ts` 的**重连**\n再说别的" },
			],
		}),
	).toBe("看 socket.ts 的重连");
	expect(
		noteOf({ content: [{ type: "thinking", thinking: "想一想" }] }),
	).toBeUndefined();
});
