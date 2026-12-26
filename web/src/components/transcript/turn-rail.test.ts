/** 分段滚动条的纯规则：什么算一问、流式时段不动、放不下时合并、滚动位置与滚动条位置互换。 */
import { expect, it } from "vitest";
import type { BubbleRow } from "./bubble-rows";
import {
	LIVE_WEIGHT,
	layoutRail,
	offsetOf,
	posAt,
	posOf,
	railTurns,
	railY,
} from "./turn-rail";

const row = (key: string, role: string, text: string) =>
	({
		kind: "message",
		key,
		message: { role, content: [{ type: "text", text }] },
	}) as unknown as BubbleRow;
const isOwner = (r: BubbleRow) => r.key.startsWith("u");
const turnsOf = (rows: BubbleRow[], live = false) =>
	railTurns(rows, (r) => r.key, isOwner, live);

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
