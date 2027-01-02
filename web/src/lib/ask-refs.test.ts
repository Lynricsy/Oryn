import { describe, expect, it } from "vitest";
import {
	allPictured,
	askHref,
	askPlainText,
	askTokens,
	optionName,
	optionParts,
	soleRef,
} from "./ask-refs";

const kinds = (text: string) => askTokens(text).map((t) => t.kind);

describe("提问文字里的引用", () => {
	it("每项各一张图才并排：文件与主人发过的图都算，视频不算", () => {
		const all = (...labels: string[]) =>
			allPictured(labels.map((text) => optionParts([{ kind: "text", text }])));
		expect(all("甲 ![甲](a.png)", "乙 $$IMG2$$")).toBe(true);
		expect(all("甲 ![甲](a.png)", "都不要")).toBe(false);
		expect(all("甲 $$VID1$$", "乙 $$VID2$$")).toBe(false);
	});

	it("认出链接、图片、附件记号与裸地址，其余原样", () => {
		expect(
			askTokens("看 [线程](oryn://thread/T-1)，pr://o/r/12。再看 $$IMG1$$"),
		).toEqual([
			{ kind: "text", text: "看 " },
			{
				kind: "link",
				href: "oryn://thread/T-1",
				children: [{ kind: "text", text: "线程" }],
			},
			{ kind: "text", text: "，" },
			{ kind: "link", href: "pr://o/r/12", children: [] },
			{ kind: "text", text: "。再看 " },
			{ kind: "atom", name: "IMG1" },
		]);
		expect(askTokens("![图](docs/a.png)")).toEqual([
			{ kind: "image", src: "docs/a.png", alt: "图" },
		]);
		expect(askTokens("见 https://e.com/a_(b). 完")[1]).toMatchObject({
			href: "https://e.com/a_(b",
		});
		expect(kinds("1. 新写 - a*b*c [x] $5")).toEqual(["text"]);
	});

	it("不放行脚本与页内地址；这样的写法按原文显示", () => {
		expect(askHref("javascript:alert(1)")).toBeNull();
		expect(askHref("#top")).toBeNull();
		expect(askTokens("[a](javascript:alert(1))")).toEqual([
			{ kind: "text", text: "[a](javascript:alert(1))" },
		]);
	});

	it("只有一个引用的段落才算独占；反引号里的不是引用", () => {
		expect(soleRef([{ kind: "text", text: "$$IMG1$$" }])?.kind).toBe("atom");
		expect(soleRef([{ kind: "text", text: "看 $$IMG1$$" }])).toBeNull();
		expect(soleRef([{ kind: "text", text: "`$$IMG1$$`" }])).toBeNull();
	});

	it("只要文字时留下引用的文字", () => {
		expect(askPlainText("按 [方案 A](oryn://artifact/art_1) 做 `x`")).toBe(
			"按 方案 A 做 x",
		);
	});

	it("选项的图片另排，文字留着；附件记号两处都在", () => {
		expect(
			optionParts([{ kind: "text", text: "左栏 ![图](a.png)，见 $$IMG2$$" }]),
		).toEqual({
			text: [
				{ kind: "text", text: "左栏 " },
				{ kind: "text", text: "，见 $$IMG2$$" },
			],
			media: [
				{ kind: "image", src: "a.png", alt: "图", option: "左栏 ，见 IMG2" },
				{ kind: "atom", name: "IMG2", option: "左栏 ，见 IMG2" },
			],
		});
		expect(
			optionParts([{ kind: "image", src: "a.png", alt: "顶栏" }]).text,
		).toEqual([{ kind: "text", text: "顶栏" }]);
	});

	it.each([
		["收成一行 ![一行](~/library/a.png)", "收成一行"],
		["![顶栏](a.png)", "顶栏"],
		["看 [说明](https://a.b/c)，见 $$IMG2$$", "看 说明，见 IMG2"],
	])("写进「你选了」的名字不带图的地址：%s", (label, name) => {
		expect(optionName(label)).toBe(name);
	});

	it("选项说明里的图片也排出来，标题用选项的名字", () => {
		expect(
			optionParts(
				[{ kind: "text", text: "甲 — 收成一行" }],
				"和现在一样 ![展开](b.png)",
			).media,
		).toEqual([{ kind: "image", src: "b.png", alt: "展开", option: "甲" }]);
	});
});
