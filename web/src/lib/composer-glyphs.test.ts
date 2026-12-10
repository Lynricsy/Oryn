import { describe, expect, it } from "vitest";
import { fileGlyph, GLYPH } from "./composer-glyphs";

describe("fileGlyph", () => {
	it("按扩展名或整名取类型图标，大小写与目录不影响", () => {
		expect(fileGlyph("src/App.TSX")).toBe(fileGlyph("a.ts"));
		expect(fileGlyph("a.ts")).not.toBe(GLYPH.mentionFile);
		expect(fileGlyph("deploy/Dockerfile")).toBe(fileGlyph("dockerfile"));
		expect(fileGlyph("dockerfile")).not.toBe(GLYPH.mentionFile);
	});

	it("认不出的、与对象原型同名的扩展名回退到通用文件图标", () => {
		for (const name of [
			"notes.xyz",
			"README",
			"file.__proto__",
			"x.constructor",
			"x.toString",
			"hasOwnProperty",
		])
			expect(fileGlyph(name), name).toBe(GLYPH.mentionFile);
	});
});
