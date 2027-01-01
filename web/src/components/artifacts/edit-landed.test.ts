import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { ArtifactElementEdit } from "../../api/artifact-queries";
import { landedEdit, mergeTyped } from "./edit-landed";

const BASE =
	'<table><tr><td class="a" style="margin: 0">甲<b>乙</b></td></tr></table><p>1 &lt; 2</p>';
let versions: string[];

beforeEach(() => {
	versions = [BASE];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			const url = new URL(req.url);
			return url.pathname.endsWith("/file")
				? new Response(versions[Number(url.searchParams.get("version")) - 1])
				: Response.json({ head: versions.length });
		}),
	);
});
afterEach(() => vi.unstubAllGlobals());

const landed = (tag: string, change: Partial<ArtifactElementEdit>) =>
	landedEdit("A-1", {
		path: "index.html",
		offset: new TextEncoder().encode(BASE.slice(0, BASE.indexOf(`<${tag}`)))
			.length,
		tag,
		baseVersion: 1,
		...change,
	});
const RED = { color: "#ff0000", "font-size": "18px" };

it("只改样式：含子元素的表格单元格也认得出；中间别人改了别的文件不影响", async () => {
	// 还没有新版本：之后仍可能写进去
	expect(await landed("td", { style: RED })).toBeUndefined();
	const next = BASE.replace(
		"margin: 0",
		"margin: 0; color: #ff0000; font-size: 18px",
	);
	versions.push(BASE, next);
	expect(await landed("td", { style: RED })).toEqual({
		version: 3,
		delta: next.length - BASE.length,
	});
	expect(
		await landed("td", { style: { ...RED, "font-size": "20px" } }),
	).toBeNull();
});

it("改文字：按解码后的内容比；别处也变了就不算", async () => {
	const next = BASE.replace("1 &lt; 2", "3 &gt; 2 &amp; 1");
	versions.push(next);
	expect(await landed("p", { text: "3 > 2 & 1" })).toEqual({
		version: 2,
		delta: next.length - BASE.length,
	});
	expect(await landed("p", { text: "别的字" })).toBeNull();
	versions = [BASE, next.replace("甲", "丙")];
	expect(await landed("p", { text: "3 > 2 & 1" })).toBeNull();
	versions = [BASE, `${next}<!-- x -->`];
	expect(await landed("p", { text: "3 > 2 & 1" })).toBeNull();
});

it("对着摘录写的字并进原文：只换写过的那一段，别处的换行与缩进照旧", () => {
	const source = "\n  第一行\n  第二行 😀  \n";
	const excerpt = "第一行 第二行 😀";
	const merged = (...args: Parameters<typeof mergeTyped>) =>
		mergeTyped(...args).text;
	expect(merged(source, excerpt, excerpt)).toBe(source);
	expect(merged(source, excerpt, `${excerpt}尾`)).toBe(
		"\n  第一行\n  第二行 😀尾  \n",
	);
	expect(merged(source, excerpt, "头第一行 第二行 😀")).toBe(
		"\n  头第一行\n  第二行 😀  \n",
	);
	expect(merged(source, excerpt, "第一行 第二行")).toBe(
		"\n  第一行\n  第二行  \n",
	);
	expect(merged(source, excerpt, "")).toBe("\n    \n");
	// 重复的字：改的是哪一个分不清，结果一样
	expect(merged("aa\naa", "aa aa", "aa aaa")).toBe("aa\naaa");
	// 空的元素、与原文对不上的
	expect(merged("", "", "新")).toBe("新");
	expect(merged("别的", excerpt, "写的")).toBe("写的");
});

it("并进原文后，光标还在原来那个字旁边", () => {
	const source = "\n  第一行\n    第二行\n";
	const excerpt = "第一行 第二行";
	/** 写成 `typed`（`|` 是光标），并好后光标在哪。 */
	const caret = (typed: string, from = source) => {
		const p = typed.indexOf("|");
		const { text, at } = mergeTyped(from, excerpt, typed.replace("|", ""));
		return `${text.slice(0, at(p))}|${text.slice(at(p))}`;
	};
	expect(caret("第一|行 第二行")).toBe("\n  第一|行\n    第二行\n");
	expect(caret("第一行| 第二行")).toBe("\n  第一行|\n    第二行\n");
	expect(caret("第一行 第新|二行")).toBe("\n  第一行\n    第新|二行\n");
	expect(caret("第一行新 第二|行")).toBe("\n  第一行新\n    第二|行\n");
	expect(caret("第一行 第二行|")).toBe("\n  第一行\n    第二行|\n");
	expect(caret("第一| 第二行")).toBe("\n  第一|\n    第二行\n");
	expect(caret("写|的", "别的")).toBe("写|的");
});
