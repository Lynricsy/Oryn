import { describe, expect, it } from "vitest";
import { plainSnippet } from "./plain-snippet";

const at = (s: string, w: string) => ({
	start: s.indexOf(w),
	end: s.indexOf(w) + w.length,
});

describe("plainSnippet", () => {
	it.each([
		["改了 `afterSeq` 与 **补拉**", "改了 afterSeq 与 补拉"],
		["见 [PR #12](https://x.dev/12) 与 *说明*", "见 PR #12 与 说明"],
		["…拉** 之后 `a*b*c` 不变", "…拉 之后 a*b*c 不变"],
		["## 结论\n> 引用\n* 第一条", "结论\n引用\n第一条"],
		["2 * 3 * 4，*.ts 与 src/*.go", "2 * 3 * 4，*.ts 与 src/*.go"],
		["[**重连**](https://x.dev", "重连"],
	])("%s", (md, want) => {
		expect(plainSnippet(md).text).toBe(want);
	});

	it("命中的是链接地址时保留地址", () => {
		const md = "见 [说明](https://x.dev/v123) 与 [别的](https://x.dev/a)";
		const r = plainSnippet(md, [at(md, "v123")]);
		expect(r.text).toBe("见 [说明](https://x.dev/v123) 与 别的");
		expect(r.ranges.map((x) => r.text.slice(x.start, x.end))).toEqual(["v123"]);
	});

	it("高亮仍落在同一个词上", () => {
		const md = "先看 [断线重连](https://x.dev/重连)，再改 `重连` 的 **退避**";
		const r = plainSnippet(md, [at(md, "断线重连"), at(md, "退避")]);
		expect(r.ranges.map((x) => r.text.slice(x.start, x.end))).toEqual([
			"断线重连",
			"退避",
		]);
	});
});
