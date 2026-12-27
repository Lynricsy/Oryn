/** 分段滚动条的纯规则：什么算一问、流式时段不动、放不下时合并、滚动位置与滚动条位置互换。 */
import { expect, it } from "vitest";
import type { BubbleRow } from "./bubble-rows";
import {
	dragOffset,
	LIVE_WEIGHT,
	layoutRail,
	offsetOf,
	posAt,
	posOf,
	railMarks,
	railTurns,
	railY,
	thumbTop,
	withOutline,
} from "./turn-rail";

const row = (key: string, role: string, text: string) =>
	({
		kind: "message",
		key,
		message: { role, content: [{ type: "text", text }] },
	}) as unknown as BubbleRow;
const isOwner = (r: BubbleRow) => r.key.startsWith("u");
const turnsOf = (rows: BubbleRow[], live = false) =>
	railTurns(rows, (r) => r.key, isOwner, live, rows as never);

it("连着发的几条算一问，自动消息不算，窗口开头没有提问的那截单独一段", () => {
	const turns = turnsOf([
		row("a0", "assistant", "前一问的尾巴"),
		row("u1", "user", "甲"),
		row("u2", "user", "补一句"),
		row("a1", "assistant", "答"),
		row("auto", "user", "别的线程发来的"),
		row("a2", "assistant", "答"),
		row("u3", "user", "乙"),
	]);
	expect(turns.map((x) => [x.key, x.row, x.message !== null])).toEqual([
		["a0", 0, false],
		["u1", 1, true],
		["u3", 6, true],
	]);
});

it("正在写的一轮长度固定：内容再长，各段都不挪；写完才按文字量定", () => {
	const at = (text: string, live: boolean) =>
		turnsOf(
			[
				row("u1", "user", "甲"),
				row("a1", "assistant", "答".repeat(500)),
				row("u2", "user", "乙"),
				row("a2", "assistant", text),
			],
			live,
		).map((x) => x.weight);
	expect(at("写", true)).toEqual(at("写".repeat(4000), true));
	expect(at("写", true)[1]).toBe(LIVE_WEIGHT);
	expect(at("写".repeat(4000), false)[1]).toBeGreaterThan(LIVE_WEIGHT);
});

it("提问太多时合并相邻的：每段至少 6px、铺满整条、每一问都还点得到", () => {
	const sizes = Array.from({ length: 900 }, (_, i) => 240 + ((i * 977) % 6000));
	const layout = layoutRail(sizes, 600);
	expect(layout.segs.length).toBeLessThan(100);
	expect(Math.min(...layout.segs.map((s) => s.height))).toBeGreaterThanOrEqual(
		6,
	);
	const last = layout.segs.at(-1);
	expect((last?.top ?? 0) + (last?.height ?? 0)).toBeCloseTo(600);
	for (const i of [0, 1, 450, 898, 899]) {
		const y = railY(layout, { turn: i, part: 0.5 });
		expect(posAt(layout, y).turn).toBe(i);
	}
});

it("滚动位置换到滚动条上再换回来是同一处", () => {
	const starts = [64, 300, 5000, 5100];
	const layout = layoutRail([300, 4000, 400, 900], 500);
	for (const offset of [64, 299, 2500, 5050, 7900]) {
		const y = railY(layout, posOf(starts, 8000, offset));
		expect(offsetOf(starts, 8000, posAt(layout, y))).toBeCloseTo(offset, 3);
	}
});

it("各段疏密悬殊时，滚得越靠下滑块越靠下；拖到哪里就是滑块在那里的滚动位置", () => {
	const layout = layoutRail([1000, 1000, 1000, 1000], 600);
	const starts = [0, 2000, 2200, 2400];
	const view = (top: number) => ({
		layout,
		starts,
		end: 2600,
		top,
		max: 2100,
		from: top,
		to: top + 500,
	});
	let last = -1;
	for (let top = 0; top <= 2100; top += 7) {
		const y = thumbTop(view(top), 60);
		expect(y).toBeGreaterThanOrEqual(last - 1e-6);
		last = y;
	}
	expect(thumbTop(view(0), 60)).toBe(0);
	expect(thumbTop(view(2100), 60)).toBeCloseTo(540);
	// 换算不看当前停在哪里：从底部往上拖，每一步都只往上走
	let from = 2100;
	for (let y = 539; y > 0; y -= 1) {
		const to = dragOffset(view(from), { y, size: 60 });
		expect(to).toBeLessThanOrEqual(from + 1e-6);
		// 段与段之间有 2px 空隙，落在空隙里时滑块贴着前一段的末尾
		expect(Math.abs(thumbTop(view(to), 60) - y)).toBeLessThan(2.1);
		from = to;
	}
});

const ask = (seq: number, chars: number, stopped?: "error") => ({
	entryId: `E${seq}`,
	seq,
	text: `第 ${seq} 条`,
	chars,
	edited: false,
	...(stopped ? { stopped } : {}),
});
const seqRow = (seq: number, role: string, extra = {}) =>
	({
		kind: "message",
		key: `${role === "user" ? "u" : "a"}${seq}`,
		seq,
		message: { role, content: [{ type: "text", text: "字" }], ...extra },
	}) as unknown as BubbleRow;

it("没加载的提问接在前面，窗口开头那半截归它所属的那一问；加载进来之后段长不变", () => {
	const outline = [ask(1, 900), ask(5, 300, "error"), ask(9, 700), ask(13, 40)];
	const before = withOutline(
		turnsOf(
			[7, 9, 10, 13, 14].map((n) =>
				seqRow(n, n % 4 === 1 ? "user" : "assistant"),
			),
		),
		outline,
		6,
	);
	expect(before.map((x) => [x.seq, x.row, x.stopped])).toEqual([
		[1, -1, false],
		[5, -1, true],
		[9, 1, false],
		[13, 3, false],
	]);
	const after = withOutline(
		turnsOf(
			[1, 2, 5, 7, 9, 10, 13, 14].map((n) =>
				seqRow(n, n % 4 === 1 ? "user" : "assistant"),
			),
		),
		outline,
		0,
	);
	expect(after.map((x) => x.row)).toEqual([0, 2, 4, 6]);
	expect(after.map((x) => x.weight).slice(0, 3)).toEqual(
		before.map((x) => x.weight).slice(0, 3),
	);
});

it("连着发的两条跨过窗口开头：后一条不另算一问", () => {
	const turns = withOutline(
		turnsOf([seqRow(6, "user"), seqRow(7, "assistant"), seqRow(9, "user")]),
		[ask(5, 100), ask(9, 40)],
		5,
	);
	expect(turns.map((x) => [x.seq, x.row])).toEqual([
		[5, -1],
		[9, 2],
	]);
});

it("主线气泡：开头有时间行时续发的一条也并进去；被停下的一轮没有气泡也标得出", () => {
	const time = { kind: "time", key: "time:9" } as unknown as BubbleRow;
	const rows = [
		time,
		seqRow(9, "user"),
		seqRow(10, "assistant"),
		seqRow(12, "user"),
	];
	const turns = withOutline(
		railTurns(rows, (r) => r.key, isOwner, false, [
			...rows,
			seqRow(13, "assistant", { stopReason: "aborted" }),
		] as never),
		[ask(5, 100), ask(12, 40)],
		8,
	);
	expect(turns.map((x) => [x.seq, x.row, x.stopped])).toEqual([
		[5, -1, false],
		[12, 3, true],
	]);
});

it("标记：最后一条回复没做完才标；查找时只标命中，挨着的并成一个", () => {
	const turns = turnsOf([
		seqRow(1, "user"),
		seqRow(2, "assistant", { stopReason: "error" }),
		seqRow(3, "assistant", { stopReason: "stop" }),
		seqRow(4, "user"),
		seqRow(5, "assistant", { stopReason: "aborted" }),
		seqRow(6, "user"),
	]);
	const layout = layoutRail([1, 1, 1], 302);
	const marks = (hits: number[] | null) =>
		railMarks(turns, layout, { waiting: true, seen: 5, hits, lastSeq: 6 }).map(
			(m) => m.kind,
		);
	expect(marks(null)).toEqual(["stopped", "seen", "waiting"]);
	expect(
		railMarks(turns, layout, {
			waiting: false,
			seen: null,
			hits: null,
			lastSeq: 6,
		})[0]?.y,
	).toBeCloseTo(151, 0);
	expect(marks([1, 1, 5])).toEqual(["hit", "hit"]);
	expect(marks([])).toEqual([]);
});
