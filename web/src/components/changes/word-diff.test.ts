import { describe, expect, it } from "vitest";
import { type CharRange, WORD_DIFF_MAX_CHARS, wordDiff } from "./word-diff";

const pick = (s: string, ranges: CharRange[] | undefined) =>
	ranges?.map(([a, b]) => s.slice(a, b));

describe("wordDiff", () => {
	it("只标真正改动的 token，中间没变的词不标", () => {
		const a = 'const retry = { limit: 3, delay: 500, label: "重试" };';
		const b = 'const retry = { limit: 5, delay: 800, label: "自动重试" };';
		const w = wordDiff(a, b);
		expect(pick(a, w?.del)).toEqual(["3", "500"]);
		expect(pick(b, w?.add)).toEqual(["5", "800", "自动"]);
	});

	it("纯插入：删除侧没有标记；相邻的改动 token 合成一段", () => {
		const w = wordDiff("call(a);", "call(a, b);");
		expect(w?.del).toEqual([]);
		expect(pick("call(a, b);", w?.add)).toEqual([", b"]);
	});

	it("按 LCS 对齐而不是按位置：前面插入一个词不会把后面全标上", () => {
		const a = "x alpha beta gamma y1";
		const b = "z new alpha beta gamma y2";
		const w = wordDiff(a, b);
		expect(pick(a, w?.del)).toEqual(["x", "y1"]);
		expect(pick(b, w?.add)).toEqual(["z", "new ", "y2"]);
	});

	it("整行重写与相同的行不标", () => {
		expect(wordDiff("return foo;", "throw new Error(bar)")).toBeNull();
		expect(wordDiff("same", "same")).toBeNull();
	});

	it("任一行超过 2000 字符时跳过，正好 2000 仍对比", () => {
		const long = "a ".repeat(WORD_DIFF_MAX_CHARS / 2 - 1);
		const at = `${long}b `;
		expect(at).toHaveLength(WORD_DIFF_MAX_CHARS);
		expect(pick(at, wordDiff(`${long}c`, at)?.add)).toEqual(["b "]);
		expect(wordDiff(`${long}c`, `${at}x`)).toBeNull();
		expect(wordDiff(`${at}x`, `${long}c`)).toBeNull();
	});
});
