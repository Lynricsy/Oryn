import { describe, expect, it } from "vitest";
import { GLYPH } from "./composer-glyphs";
import {
	addToken,
	type ComposerToken,
	collapsesPaste,
	deleteTokenAt,
	expandTokens,
	findTokens,
	mentionToken,
	mergeTokenTables,
	pasteDisplay,
	pruneTokens,
	repairTokenEdit,
	replaceValues,
	secretDisplay,
	snapToTokenEdge,
	spliceTokens,
	stepOverToken,
	stripTokens,
	type TokenTable,
} from "./composer-tokens";

const paste: ComposerToken = {
	kind: "paste",
	display: pasteDisplay(1),
	n: 1,
	text: "a\nb",
	wrapped: false,
};
const secret: ComposerToken = {
	kind: "secret",
	display: secretDisplay("e-abc123", 1),
	id: "e-abc123",
	n: 1,
};
const named: ComposerToken = {
	kind: "secret",
	display: secretDisplay("gh"),
	id: "gh",
};
const longer: ComposerToken = {
	kind: "secret",
	display: secretDisplay("gh-token"),
	id: "gh-token",
};
const image: ComposerToken = {
	kind: "image",
	display: `${GLYPH.image}\u2009#1`,
	key: "att-1",
	n: 1,
};

describe("findTokens", () => {
	it("按字形认出占位，同一字形取最长匹配", () => {
		const tokens: TokenTable = [named, longer, paste];
		const text = `看 ${longer.display} 和 ${named.display}x ${paste.display}`;
		expect(
			findTokens(text, tokens).map((s) => [
				s.token.display,
				text.slice(s.start, s.end),
			]),
		).toEqual([
			[longer.display, longer.display],
			[named.display, named.display],
			[paste.display, paste.display],
		]);
	});

	it("表里没有的字形文字不算占位", () => {
		expect(findTokens(`${GLYPH.paste}\u2009#9`, [paste])).toEqual([]);
	});

	it("认得多码元的字形（提及的厂商 logo / 机器人图标）", () => {
		const m = mentionToken({
			kind: "mention",
			glyph: GLYPH.agent,
			label: "reviewer",
			value: "agent://reviewer",
			category: "chat",
		});
		const text = `问问${m.display}看`;
		expect(findTokens(text, [m])).toEqual([
			{ start: 2, end: 2 + m.display.length, token: m },
		]);
	});
});

describe("snapToTokenEdge", () => {
	it("占位内部的位置吸附到边缘（按方向或就近），边缘与占位外不动", () => {
		const d = pasteDisplay(12);
		const tokens: TokenTable = [
			{ kind: "paste", display: d, n: 12, text: "x", wrapped: false },
		];
		const text = `a${d}b`;
		const end = 1 + d.length;
		expect(snapToTokenEdge(text, tokens, 2)).toBe(1);
		expect(snapToTokenEdge(text, tokens, end - 1)).toBe(end);
		expect(snapToTokenEdge(text, tokens, 2, "end")).toBe(end);
		expect(snapToTokenEdge(text, tokens, end - 1, "start")).toBe(1);
		expect(snapToTokenEdge(text, tokens, 1)).toBe(1);
		expect(snapToTokenEdge(text, tokens, end)).toBe(end);
		expect(snapToTokenEdge(text, tokens, 0)).toBe(0);
	});
});

describe("stepOverToken / repairTokenEdit", () => {
	const d = pasteDisplay(1);
	const tokens: TokenTable = [
		{ kind: "paste", display: d, n: 1, text: "x", wrapped: false },
	];
	const text = `a${d}b`;
	const end = 1 + d.length;

	it("挨着占位时跨过，不挨着返回 null", () => {
		expect(stepOverToken(text, tokens, 1, 1)).toBe(end);
		expect(stepOverToken(text, tokens, end, -1)).toBe(1);
		expect(stepOverToken(text, tokens, end, 1)).toBeNull();
		expect(stepOverToken(text, tokens, 1, -1)).toBeNull();
	});

	it("切到占位的删除扩到整块，插在中间的字挪到后面，没碰到占位返回 null", () => {
		expect(
			repairTokenEdit(text, text.slice(0, end - 1) + text.slice(end), tokens),
		).toEqual({ text: "ab", caret: 1 });
		expect(
			repairTokenEdit(text, `${text.slice(0, 2)}z${text.slice(2)}`, tokens),
		).toEqual({ text: `a${d}zb`, caret: end + 1 });
		expect(repairTokenEdit(text, `${text}c`, tokens)).toBeNull();
		expect(repairTokenEdit(text, `a${d}`, tokens)).toBeNull();
	});
});

describe("addToken", () => {
	it("同一目标复用，显示文本撞了加序号", () => {
		const a = addToken([], named);
		expect(addToken(a.tokens, { ...named }).tokens).toHaveLength(1);
		const other: ComposerToken = { ...named, id: "gh2" };
		const b = addToken(a.tokens, other);
		expect(b.token.display).toBe(`${named.display} (2)`);
		expect(b.tokens).toHaveLength(2);
	});
});

describe("deleteTokenAt", () => {
	const text = `ab${paste.display} cd`;
	const end = 2 + paste.display.length;

	it("Backspace 在占位后面、Delete 在占位前面：整块删", () => {
		expect(deleteTokenAt(text, [paste], end, end, "Backspace")).toEqual({
			text: "ab cd",
			caret: 2,
			removed: [paste],
		});
		expect(deleteTokenAt(text, [paste], 2, 2, "Delete")).toMatchObject({
			text: "ab cd",
			caret: 2,
		});
	});

	it("光标在占位里也整块删；没碰到占位交给默认行为", () => {
		expect(deleteTokenAt(text, [paste], 4, 4, "Backspace")?.text).toBe("ab cd");
		expect(deleteTokenAt(text, [paste], 2, 2, "Backspace")).toBeNull();
		expect(deleteTokenAt(text, [paste], end, end, "Delete")).toBeNull();
	});

	it("选区碰到占位时扩到整块", () => {
		expect(deleteTokenAt(text, [paste], 1, 4, "Backspace")).toMatchObject({
			text: "a cd",
			caret: 1,
		});
	});
});

describe("spliceTokens / stripTokens", () => {
	it("插入时与前后文字隔开一个空格", () => {
		expect(spliceTokens("ab", 2, 2, [image.display])).toEqual({
			text: `ab ${image.display} `,
			caret: 4 + image.display.length,
		});
		expect(spliceTokens("a b", 2, 2, ["X", "Y"]).text).toBe("a X Y b");
	});

	it("去掉占位连同其后的空格", () => {
		expect(stripTokens(`a ${image.display} b`, [image], () => true)).toBe(
			"a b",
		);
	});
});

describe("expandTokens", () => {
	it("折叠粘贴展开成原文，包成块的带 <ATT>", () => {
		expect(expandTokens(`看：${paste.display}`, [paste])).toBe("看：a\nb");
		const wrapped = { ...paste, wrapped: true };
		expect(expandTokens(wrapped.display, [wrapped])).toBe(
			'<ATT id="1">\na\nb\n</ATT>',
		);
	});

	it("密钥与提及紧贴文字时补空格；粘贴里的密钥一并展开", () => {
		const m = mentionToken({
			kind: "mention",
			glyph: GLYPH.mentionFile,
			label: "src/app.ts",
			value: "@src/app.ts",
			category: "files",
		});
		expect(expandTokens(`用${secret.display}登录`, [secret])).toBe(
			"用 @s:e-abc123 登录",
		);
		expect(expandTokens(`${m.display} 看看`, [m])).toBe("@src/app.ts 看看");
		const p = { ...paste, text: `TOKEN=${secret.display}` };
		expect(expandTokens(p.display, [p, secret])).toBe("TOKEN= @s:e-abc123");
	});

	it("附件按调用方给的编号展开", () => {
		expect(
			expandTokens(`看 ${image.display}`, [image], (t) =>
				t.key === "att-1" ? "[Image #1]" : "",
			),
		).toBe("看 [Image #1]");
	});
});

describe("pruneTokens / collapsesPaste", () => {
	it("只留文本与粘贴原文里还用得着的占位", () => {
		const p = { ...paste, text: `x ${secret.display}` };
		expect(pruneTokens(p.display, [p, secret, named])).toEqual([p, secret]);
	});

	it("超过 10 行或 1000 字才折叠", () => {
		expect(collapsesPaste(`${"x\n".repeat(9)}x`)).toBe(false);
		expect(collapsesPaste(`${"x\n".repeat(10)}x`)).toBe(true);
		expect(collapsesPaste("x".repeat(1000))).toBe(false);
		expect(collapsesPaste("x".repeat(1001))).toBe(true);
	});
});

describe("replaceValues", () => {
	it("每一处出现都替换；长值优先，短值不拆开长值", () => {
		const values = new Map([
			["Xy9pass", "<S1>"],
			["Xy9pass-long", "<S2>"],
		]);
		expect(replaceValues("A=Xy9pass\nB=Xy9pass-long\nC=Xy9pass", values)).toBe(
			"A=<S1>\nB=<S2>\nC=<S1>",
		);
	});
});

describe("mergeTokenTables", () => {
	it("两份草稿各有 #1：不同目标重新编号并改写正文与粘贴原文，同一目标沿用", () => {
		const oldSecret = { ...secret };
		const newSecret: ComposerToken = {
			kind: "secret",
			display: secretDisplay("e-zzz999", 1),
			id: "e-zzz999",
			n: 1,
		};
		const newPaste: ComposerToken = {
			...paste,
			text: `key ${newSecret.display}`,
		};
		const sameNamed: ComposerToken = { ...named };
		const r = mergeTokenTables(
			[oldSecret, paste, named],
			[newSecret, newPaste, sameNamed],
			`${newPaste.display} ${newSecret.display} ${sameNamed.display}`,
		);
		const s2 = secretDisplay("e-zzz999", 2);
		const p2 = pasteDisplay(2);
		expect(r.text).toBe(`${p2} ${s2} ${named.display}`);
		expect(r.tokens).toHaveLength(5);
		expect(r.tokens).toContainEqual({ ...newSecret, n: 2, display: s2 });
		expect(r.tokens).toContainEqual({
			...newPaste,
			n: 2,
			display: p2,
			text: `key ${s2}`,
		});
		expect(expandTokens(r.text, r.tokens)).toBe(
			"key @s:e-zzz999 @s:e-zzz999 @s:gh",
		);
	});
});
