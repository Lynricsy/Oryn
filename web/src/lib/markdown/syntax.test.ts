import type { RootContent } from "mdast";
import { toString as mdText } from "mdast-util-to-string";
import remarkGfm from "remark-gfm";
import remarkParse from "remark-parse";
import { unified } from "unified";
import { describe, expect, it } from "vitest";
import { type OrynDirective, remarkOrynBlocks, splitTitle } from "./syntax";

const parser = unified().use(remarkParse).use(remarkGfm).use(remarkOrynBlocks);

/** 块结构：富块写成 `{ "名字 标题": 体 }`（未闭合的名字后加 `?`），其它块写成 `类型: 源码`。 */
function shape(nodes: readonly RootContent[], src: string): unknown[] {
	return nodes.map((n) => {
		if (n.type !== "orynDirective") {
			const at = n.position;
			return `${n.type}: ${at ? src.slice(at.start.offset, at.end.offset) : ""}`;
		}
		const { title, body } = splitTitle(n);
		const label = title?.map((c) => ("value" in c ? c.value : "")).join("");
		return {
			[`${n.name}${n.closed ? "" : "?"}${label ? ` ${label}` : ""}`]: shape(
				body,
				src,
			),
		};
	});
}

const tree = (src: string) => shape(parser.parse(src).children, src);

describe("富块语法（与 Core directives.ts 一致）", () => {
	it("平铺与 Pandoc 两种关块写法得到同一个标签组；`::::` 关掉还开着的内层标签", () => {
		const expected = [
			{
				tabs: [
					{ "tab A": ["paragraph: alpha"] },
					{ "tab B": ["paragraph: beta"] },
				],
			},
			"paragraph: after",
		];
		expect(
			tree(":::tabs\n:::tab A\nalpha\n:::\n:::tab B\nbeta\n:::\n:::\nafter"),
		).toEqual(expected);
		expect(
			tree("::::tabs\n:::tab A\nalpha\n:::\n:::tab B\nbeta\n::::\nafter"),
		).toMatchObject([
			{ tabs: [{ "tab A": ["paragraph: alpha"] }, {}] },
			"paragraph: after",
		]);
	});

	it("围栏代码与缩进代码里的冒号行是代码；块体里的空行不结束块", () => {
		expect(tree(":::note\n```md\n:::\n```\n:::\nafter")).toEqual([
			{ note: ["code: ```md\n:::\n```"] },
			"paragraph: after",
		]);
		expect(tree(":::note 标题\n第一段\n\n第二段\n:::\n\n后文")).toEqual([
			{ "note 标题": ["paragraph: 第一段", "paragraph: 第二段"] },
			"paragraph: 后文",
		]);
	});

	it("词汇外的名字是普通文字，块体里它的关块行仍归它自己", () => {
		expect(tree(":::foo Bar\ntext\n:::")).toEqual([
			"paragraph: :::foo Bar\ntext\n:::",
		]);
		expect(tree(":::note\n:::foo\nx\n:::\nstill note\n:::")).toEqual([
			{ note: ["paragraph: :::foo\nx\n:::\nstill note"] },
		]);
	});

	it("开块行能打断段落；没有关块行的块延伸到末尾并标为未闭合", () => {
		expect(tree("Some text\n:::tip\nDo this.\n:::")).toEqual([
			"paragraph: Some text",
			{ tip: ["paragraph: Do this."] },
		]);
		expect(tree("Intro.\n\n:::warning Careful\nFirst line")).toEqual([
			"paragraph: Intro.",
			{ "warning? Careful": ["paragraph: First line"] },
		]);
	});

	it("别名、方括号标题、GitHub 告示与跨行 <details> 都是同一种块", () => {
		expect(tree(":::danger\nStop.\n:::")).toEqual([
			{ caution: ["paragraph: Stop."] },
		]);
		expect(tree(":::hint[Use this]\nok\n:::")).toEqual([
			{ "tip Use this": ["paragraph: ok"] },
		]);
		expect(
			tree("> [!warning] Breaking change\n> Old API is gone."),
		).toMatchObject([
			{ "warning? Breaking change": [expect.stringMatching(/^paragraph: /)] },
		]);
		// 不是告示类的名字照旧是引用
		expect(tree("> [!details]\n> x")[0]).toMatch(/^blockquote: /);
		expect(
			tree(
				"<details><summary>More info</summary>\n\nHidden **text**.\n\n- item\n\n</details>\n\nAfter",
			),
		).toEqual([
			{ "details More info": ["paragraph: Hidden **text**.", "list: - item"] },
			"paragraph: After",
		]);
	});

	it("组外相邻的成员结成隐式组；组体里第一个成员之前的块并入它", () => {
		expect(
			tree(":::tab macOS\nbrew\n:::\n\n:::tab Linux\napt\n:::\n\nAfter"),
		).toEqual([
			{
				tabs: [
					{ "tab macOS": ["paragraph: brew"] },
					{ "tab Linux": ["paragraph: apt"] },
				],
			},
			"paragraph: After",
		]);
		expect(tree(":::tabs\nIntro\n:::tab A\nx\n:::\n:::")).toEqual([
			{ tabs: [{ "tab A": ["paragraph: Intro", "paragraph: x"] }] },
		]);
	});

	it("步骤读出状态标记（GFM 任务框也算）并整块连续编号；数字卡片拆出前后值与变化", () => {
		const [steps, stats] = parser.parse(
			":::steps\n- ✓ 读代码\n- ✗ 跑测试\n- [x] 改\n- 写文档\n:::\n\n:::stats\n- 120ms → 90ms · p99\n- 42 · 文件\n:::",
		).children as OrynDirective[];
		const items =
			steps?.children[0]?.type === "list" ? steps.children[0].children : [];
		expect(
			items.map((i) => [
				i.data?.hProperties?.dataStatus,
				i.data?.hProperties?.dataN,
				mdText(i),
			]),
		).toEqual([
			["done", "1", "读代码"],
			["failed", "2", "跑测试"],
			["done", "3", "改"],
			["pending", "4", "写文档"],
		]);
		const tiles =
			stats?.children[0]?.type === "list" ? stats.children[0].children : [];
		const roles = tiles.map((t) =>
			t.children[0]?.type === "paragraph"
				? t.children[0].children.flatMap((c) =>
						c.type === "orynStat"
							? [`${c.data?.hProperties?.dataStat}=${mdText(c)}`]
							: [],
					)
				: [],
		);
		expect(roles).toEqual([
			["before=120ms", "arrow=→", "after=90ms", "delta=−25%", "label=p99"],
			["value=42", "label=文件"],
		]);
	});

	it("[INFERENCE] 是行内标签；行内代码、链接文字与有同名定义的不是", () => {
		const tags = (src: string) =>
			JSON.stringify(parser.runSync(parser.parse(src))).match(/"orynTag"/g)
				?.length ?? 0;
		expect(tags("a [INFERENCE] b [inference]")).toBe(2);
		expect(tags("`[INFERENCE]` [INFERENCE](https://x.y)")).toBe(0);
		expect(tags("See [INFERENCE].\n\n[inference]: https://x.y")).toBe(0);
	});
});
