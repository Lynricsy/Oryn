import { describe, expect, it } from "vitest";
import { NotAfter } from "./not-after";

describe("NotAfter", () => {
	// 与向后断言逐条对照：记号密集拼接，覆盖首尾相接、被挡下之后从中间再起、BMP 以外的字符
	it.each([
		[new NotAfter(/[\w-]/, /ab|a/, /b*(?!-)/), /(?<![\w-])(?:ab|a)b*(?!-)/g],
		[new NotAfter(/[a.]/, /(?=[ab.])/, /([ab.]+)中/), /(?<![a.])([ab.]+)中/g],
		[
			new NotAfter(/[\w*]/, /\*(?=\p{L})/u, /[^*]*\*/u),
			/(?<![\w*])\*(?=\p{L})[^*]*\*/gu,
		],
		[new NotAfter(/[b-]/, /A/i, /(b)?/), /(?<![b-])A(b)?/gi],
	])("%#：结果与向后断言相同", (pattern, lookbehind) => {
		const atoms = ["a", "b", "-", ".", "*", " ", "中", "😀", "ab", "B"];
		let compared = 0;
		for (let seed = 0; seed < 10 ** 5; seed += 7) {
			const text = [...String(seed)].map((d) => atoms[Number(d)]).join("");
			const plain = (m: RegExpExecArray) => [m.index, ...m];
			const want = [...text.matchAll(lookbehind)].map(plain);
			expect([...pattern.matchAll(text)].map(plain), text).toEqual(want);
			compared += want.length;
		}
		expect(compared).toBeGreaterThan(100);
	});

	it("一长串被挡下的字符只扫一遍", () => {
		const email = new NotAfter(/[\w.]/, /(?=[\w.])/, /[\w.]+@/);
		const at = performance.now();
		expect([...email.matchAll("a.".repeat(200_000))]).toEqual([]);
		expect(performance.now() - at).toBeLessThan(1000);
	});
});
