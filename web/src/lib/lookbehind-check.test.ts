import { expect, it } from "vitest";
import { findLookbehind } from "../../vite.lookbehind";

it.each([
	["const a = /(?<=x)y/;", "literal"],
	["const a = new RegExp('(?<!x)y'); const b = /(?<!x)y/u;", "literal"],
	["const a = new RegExp(`(?<!x)y`, 'g');", "string"],
	["const a = /(?<year>\\d+)/; // (?<=x)", null],
])("构建检查认得出 %j", (code, want) => {
	expect(findLookbehind(code)).toBe(want);
});
