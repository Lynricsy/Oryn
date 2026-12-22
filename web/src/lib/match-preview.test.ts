import { describe, expect, it } from "vitest";
import { matchPreview } from "./match-preview";

describe("matchPreview", () => {
	it("列是 UTF-8 字节：中文与表情之后的命中仍对得上，去掉缩进", () => {
		// "\t" 1 + "错误" 6 + "🦊" 4，命中从第 12 字节开始
		expect(matchPreview("\t错误🦊TODO 修", 12, 4)).toEqual({
			before: "错误🦊",
			hit: "TODO",
			after: " 修",
		});
	});

	it("命中太靠右时从前面一点开始；正则没有长度，不高亮", () => {
		const p = matchPreview(`${"a".repeat(200)}HIT!`, 201, 3);
		expect(p).toEqual({ before: `…${"a".repeat(30)}`, hit: "HIT", after: "!" });
		expect(matchPreview("abc", 2, 0)).toEqual({
			before: "a",
			hit: "",
			after: "bc",
		});
	});
});
