/** 视图规格的宽容归一化（docs/plan-m33.md 的 C2 / C10）。 */
import { describe, expect, it } from "vitest";
import viewTools from "../../../../schema/view-tools.json";
import {
	findBlock,
	interactiveBlocks,
	normalizeHtmlSpec,
	normalizeUiSpec,
	stripPrototypeKeys,
	TREE_MAX_LEVELS,
	type TreeNode,
	type ViewBlock,
} from "./spec";

const paths = (blocks: readonly ViewBlock[]) => blocks.map((b) => b.path);

/** 单个 tree 块归一化后的结果；取不到时抛错。 */
function treeOf(raw: object, partial = false) {
	const block = normalizeUiSpec({ blocks: [{ type: "tree", ...raw }] }, partial)
		?.blocks[0];
	if (block?.type !== "tree") throw new Error("没有得到 tree 块");
	return block;
}
/** 树写成 `a(b(c) d)` 的形状，便于比较层级。 */
const shape = (nodes: readonly TreeNode[]): string =>
	nodes
		.map((n) =>
			n.children.length ? `${n.title}(${shape(n.children)})` : n.title,
		)
		.join(" ");

describe("normalizeUiSpec", () => {
	it("取不到任何块时为 null", () => {
		expect(normalizeUiSpec(undefined)).toBeNull();
		expect(normalizeUiSpec({ title: "x" })).toBeNull();
		expect(normalizeUiSpec({ blocks: [] })).toBeNull();
		expect(normalizeUiSpec({ blocks: [{ type: "text" }] })).toBeNull();
	});

	it("跳过不合格的块，后面的块路径不错位", () => {
		const spec = normalizeUiSpec({
			title: "T",
			width: "wide",
			blocks: [
				{ type: "heading", text: "h" },
				{ type: "text" },
				{ type: "divider" },
				{ type: "actions", buttons: [{ label: "好", prompt: "好的" }] },
			],
		});
		expect(spec?.title).toBe("T");
		expect(spec?.width).toBe("wide");
		expect(paths(spec?.blocks ?? [])).toEqual(["0", "2", "3"]);
	});

	it("流式中残缺的参数：末尾不完整的块被跳过，完整的块照常显示", () => {
		// 逐 delta 补全括号解析出的对象：最后一个表单的字段还没流到 label / kind
		const spec = normalizeUiSpec({
			blocks: [
				{ type: "stats", items: [{ label: "收入", value: 12 }] },
				{ type: "form", fields: [{ name: "a" }] },
			],
		});
		expect(spec?.blocks.map((b) => b.type)).toEqual(["stats"]);
		// 第一个块的 type 都还没到
		expect(normalizeUiSpec({ blocks: [{}] })).toBeNull();
		// type 只到了一半：不能当成不认识的块闪一下，仍算还没有能显示的内容
		expect(normalizeUiSpec({ blocks: [{ type: "hea" }] }, true)).toBeNull();
		const nested = normalizeUiSpec(
			{
				blocks: [
					{ type: "card", blocks: [{ type: "te" }] },
					{ type: "columns", columns: [{ blocks: [{ type: "te" }] }] },
					{ type: "tabs", tabs: [{ label: "t", blocks: [{ type: "te" }] }] },
				],
			},
			true,
		);
		expect(JSON.stringify(nested)).not.toContain("unknown");
	});

	it("不认识的块类型降级成 unknown：摘要取原块里的文字（含嵌套），不含 type；路径不变", () => {
		const board = {
			type: "kanban",
			title: "上线前",
			done: 3,
			items: [
				{ type: "item", label: "备份数据库", checked: true },
				{ label: "通知值班", note: "  " },
			],
		};
		const spec = normalizeUiSpec({
			blocks: [
				{ type: "divider" },
				{ type: "card", blocks: [board, { type: "spacer", size: 2 }] },
				// 已知块缺必填字段：照旧跳过，不降级
				{ type: "heading" },
				{ type: "" },
			],
		});
		expect(paths(spec?.blocks ?? [])).toEqual(["0", "1"]);
		expect(findBlock(spec?.blocks ?? [], "1.0")).toEqual({
			type: "unknown",
			path: "1.0",
			original: board,
			text: "上线前\n备份数据库\n通知值班",
		});
		expect(findBlock(spec?.blocks ?? [], "1.1")).toMatchObject({
			type: "unknown",
			text: "",
		});
	});

	it("unknown 的摘要最多 2000 字：刚好 2000 字不动，超出时截断并以省略号结尾", () => {
		const textOf = (block: Record<string, unknown>) => {
			const b = normalizeUiSpec({ blocks: [{ type: "kanban", ...block }] })
				?.blocks[0];
			return b?.type === "unknown" ? b.text : undefined;
		};
		expect(textOf({ a: "x".repeat(2000) })).toBe("x".repeat(2000));
		expect(textOf({ a: "x".repeat(2001) })).toBe(`${"x".repeat(1999)}…`);
		// 前面的字段刚好填满，后面还有内容：同样要标出被截断
		expect(textOf({ a: "x".repeat(2000), b: "y" })).toBe(
			`${"x".repeat(1999)}…`,
		);
	});

	it("code：语言可省，末尾空行去掉；没有代码的跳过", () => {
		const spec = normalizeUiSpec({
			blocks: [
				{ type: "code", language: "ts", code: "\tconst a = 1;\n\n" },
				{ type: "code", language: 3, code: "ls" },
				{ type: "code", language: "ts" },
				{ type: "code", code: "\n" },
			],
		});
		expect(spec?.blocks).toEqual([
			{ type: "code", path: "0", language: "ts", code: "\tconst a = 1;" },
			{ type: "code", path: "1", code: "ls" },
		]);
	});

	it("diff：没写 diff --git 行的补丁逐个文件补上，写了的原样保留；空补丁跳过", () => {
		const hunk = "@@ -1 +1 @@\n-a\n+b\n";
		const git = `diff --git a/x b/x\n--- a/x\n+++ b/x\n${hunk}`;
		const spec = normalizeUiSpec({
			blocks: [
				{ type: "diff", patch: git },
				{
					type: "diff",
					patch: `--- a/x\t2026\n+++ b/x\n${hunk}--- /dev/null\n+++ b/y\n${hunk}`,
				},
				{ type: "diff", patch: hunk },
				{ type: "diff", patch: " \n" },
				{ type: "diff", patch: 1 },
			],
		});
		expect(
			spec?.blocks.map((b) => (b.type === "diff" ? b.patch : b.type)),
		).toEqual([
			git,
			`diff --git a/x b/x\n--- a/x\t2026\n+++ b/x\n${hunk}diff --git /dev/null b/y\n--- /dev/null\n+++ b/y\n${hunk}`,
			hunk,
		]);
	});

	it("json：任何 JSON 值都收（含 null），字符串里的对象还原；collapsedDepth 缺省 2、夹在 0–10", () => {
		const spec = normalizeUiSpec({
			blocks: [
				{ type: "json", value: { a: [1] } },
				{ type: "json", value: null, collapsedDepth: 0 },
				{ type: "json", value: ' {"a":1}', collapsedDepth: "3" },
				{ type: "json", value: "{没写完", collapsedDepth: 99 },
				{ type: "json", value: false, collapsedDepth: -1 },
				{ type: "json", collapsedDepth: 1 },
			],
		});
		expect(
			spec?.blocks.map((b) =>
				b.type === "json" ? [b.value, b.collapsedDepth] : b.type,
			),
		).toEqual([
			[{ a: [1] }, 2],
			[null, 0],
			[{ a: 1 }, 3],
			["{没写完", 10],
			[false, 0],
		]);
	});

	it("tree：按 depth 搭成层级，跳级不留空层，回退后接到正确的父节点；没有标题的节点跳过", () => {
		const block = treeOf({
			nodes: [
				{ title: "a", depth: 0, icon: "folder", meta: "3", tone: "info" },
				{ title: "b", depth: 1 },
				{ title: "c", depth: 4, icon: "rocket", tone: "loud" },
				{ title: "d", depth: 1 },
				{ depth: 1 },
				{ title: "e", depth: 0 },
			],
		});
		expect(shape(block.nodes)).toBe("a(b(c) d) e");
		expect(block.nodes[0]).toMatchObject({
			icon: "folder",
			meta: "3",
			tone: "info",
		});
		// 枚举外的图标与语气丢掉
		expect(block.nodes[0]?.children[0]?.children[0]).toEqual({
			title: "c",
			children: [],
		});
		expect(block).toMatchObject({
			collapsedDepth: 2,
			total: 5,
			flattened: false,
		});
		expect(normalizeUiSpec({ blocks: [{ type: "tree", nodes: [] }] })).toBe(
			null,
		);
	});

	it("tree：负的 depth 按根层算（流式中的参数还没经过 schema 校验）", () => {
		const nodes = [
			{ title: "a", depth: -1 },
			{ title: "b", depth: "-3" },
			{ title: "c", depth: 1 },
		];
		expect(shape(treeOf({ nodes }).nodes)).toBe("a b(c)");
		expect(shape(treeOf({ nodes }, true).nodes)).toBe("a b(c)");
	});

	it("tree：刚好到上限不提示，超出的节点计数、超出的层并到最深一层，都留下记录", () => {
		const chain = (n: number) =>
			Array.from({ length: n }, (_, i) => ({ title: `n${i}`, depth: i }));
		const fits = treeOf({ nodes: chain(TREE_MAX_LEVELS) });
		expect(fits.flattened).toBe(false);
		const deep = treeOf({
			nodes: [
				...chain(TREE_MAX_LEVELS + 2),
				{ title: "back", depth: 1 },
				{ title: "root", depth: 0 },
			],
		});
		expect(deep.flattened).toBe(true);
		expect(shape(deep.nodes)).toBe(
			"n0(n1(n2(n3(n4(n5(n6(n7 n8 n9)))))) back) root",
		);
	});

	it("流式中 depth / state 还没到的末尾节点与条目先不显示；收完后才按缺省补", () => {
		const nodes = [{ title: "a", depth: 0 }, { title: "b" }];
		expect(shape(treeOf({ nodes }, true).nodes)).toBe("a");
		expect(shape(treeOf({ nodes }).nodes)).toBe("a b");
		const list = {
			blocks: [
				{
					type: "checklist",
					items: [
						{ title: "x", state: "done" },
						{ title: "y", state: "do" },
					],
				},
			],
		};
		expect(normalizeUiSpec(list, true)?.blocks[0]).toMatchObject({
			items: [{ title: "x" }],
		});
		// 状态不认识时按未完成，绝不当成已完成
		expect(normalizeUiSpec(list)?.blocks[0]).toMatchObject({
			items: [
				{ title: "x", state: "done" },
				{ title: "y", state: "todo" },
			],
		});
	});

	it("数据条数不设上限：契约不拒绝，归一化一条不丢", () => {
		const defs = viewTools.tools[0]?.parameters.$defs as unknown as Record<
			string,
			{ properties: Record<string, object> }
		>;
		const cases: [string, string, Record<string, unknown>][] = [
			["badges", "items", { label: "a" }],
			["stats", "items", { label: "a", value: 1 }],
			["keyValue", "items", { label: "a", value: 1 }],
			["table", "rows", { k: 1 }],
			["list", "items", { title: "a" }],
			["timeline", "items", { title: "a" }],
			["range", "items", { label: "a", low: 1, high: 2 }],
			["sources", "items", { label: "a" }],
			["tree", "nodes", { title: "a", depth: 0 }],
			["checklist", "items", { title: "a", state: "todo" }],
		];
		for (const [type, key, item] of cases) {
			expect(defs[type]?.properties[key]).not.toHaveProperty("maxItems");
			const block = normalizeUiSpec({
				blocks: [
					{
						type,
						columns: [{ key: "k", label: "列" }],
						[key]: Array.from({ length: 300 }, () => item),
					},
				],
			})?.blocks[0] as unknown as Record<string, unknown>;
			expect([type, (block[key] as unknown[]).length]).toEqual([type, 300]);
		}
	});

	it("tree 的层数上限与契约一致：契约放行的内容前端都能完整显示", () => {
		const defs = viewTools.tools[0]?.parameters.$defs;
		expect(defs?.tree.properties.nodes.items.properties.depth.maximum).toBe(
			TREE_MAX_LEVELS - 1,
		);
	});

	it("契约里的每种叶子块前端都认识", () => {
		const defs = viewTools.tools[0]?.parameters.$defs;
		const types = (defs?.leaf.anyOf ?? []).map((r) => r.$ref.split("/").at(-1));
		expect(types).toContain("json");
		// 只给 type：认识的块因缺字段被跳过（divider 除外），不认识的才会降级
		const spec = normalizeUiSpec({ blocks: types.map((type) => ({ type })) });
		expect(spec?.blocks.map((b) => b.type)).toEqual(["divider"]);
	});

	it("容器内的块路径：card 用下标，columns 写 c<i>，tabs 写 t<i>", () => {
		const leaf = { type: "text", text: "x" };
		const spec = normalizeUiSpec({
			blocks: [
				leaf,
				{
					type: "tabs",
					tabs: [
						{ label: "一", blocks: [leaf] },
						{ label: "二", blocks: [{ type: "text" }, leaf] },
					],
				},
				{
					type: "columns",
					columns: [{ blocks: [leaf] }, { blocks: [leaf, leaf] }],
				},
				{ type: "card", title: "c", blocks: [leaf, leaf] },
			],
		});
		const blocks = spec?.blocks ?? [];
		expect(findBlock(blocks, "1.t1.1")?.type).toBe("text");
		expect(findBlock(blocks, "1.t1.0")).toBeUndefined();
		expect(findBlock(blocks, "2.c1.1")?.path).toBe("2.c1.1");
		expect(findBlock(blocks, "3.1")?.path).toBe("3.1");
	});

	it("容器最多嵌套 3 层，更深的容器整个跳过", () => {
		const leaf = { type: "text", text: "x" };
		const card = (inner: unknown) => ({ type: "card", blocks: [leaf, inner] });
		const spec = normalizeUiSpec({ blocks: [card(card(card(card(leaf))))] });
		const l1 = spec?.blocks[0];
		expect(l1?.type).toBe("card");
		const l2 = l1?.type === "card" ? l1.blocks[1] : undefined;
		const l3 = l2?.type === "card" ? l2.blocks[1] : undefined;
		expect(l3?.type).toBe("card");
		// 第 4 层容器被跳过，只剩叶子
		expect(l3?.type === "card" ? paths(l3.blocks) : []).toEqual(["0.1.1.0"]);
	});

	it("交互块按深度优先列出", () => {
		const form = {
			type: "form",
			fields: [{ name: "n", label: "N", kind: "text" }],
		};
		const actions = {
			type: "actions",
			buttons: [{ label: "a", prompt: "p" }],
		};
		const spec = normalizeUiSpec({
			blocks: [actions, { type: "card", blocks: [form] }],
		});
		expect(paths(interactiveBlocks(spec?.blocks ?? []))).toEqual(["0", "1.0"]);
	});

	it("按钮：合法链接成为链接按钮，非法链接按没有处理，compose 进 prompt 按钮", () => {
		const spec = normalizeUiSpec({
			blocks: [
				{
					type: "actions",
					buttons: [
						{ label: "网", url: "https://example.com/a", prompt: "忽略" },
						{ label: "信", url: "mailto:a@example.com" },
						{ label: "电", url: "tel:+8610" },
						{ label: "脚", url: "javascript:alert(1)", prompt: "退成发送" },
						{ label: "明", url: "http://example.com" },
						{ label: "改", url: 42, prompt: "草稿", compose: true },
					],
				},
			],
		});
		const block = spec?.blocks[0];
		expect(block?.type === "actions" ? block.buttons : []).toEqual([
			{
				kind: "link",
				label: "网",
				url: "https://example.com/a",
				variant: "secondary",
			},
			{
				kind: "link",
				label: "信",
				url: "mailto:a@example.com",
				variant: "secondary",
			},
			{ kind: "link", label: "电", url: "tel:+8610", variant: "secondary" },
			{
				kind: "prompt",
				label: "脚",
				prompt: "退成发送",
				compose: false,
				variant: "secondary",
			},
			{
				kind: "prompt",
				label: "改",
				prompt: "草稿",
				compose: true,
				variant: "secondary",
			},
		]);
	});

	it("range：刻度缺省取自数据（含标记点），low > high 交换，max <= min 时加 1，缺必填的项跳过", () => {
		const spec = normalizeUiSpec({
			blocks: [
				{
					type: "range",
					items: [
						{ label: "a", low: 10, high: 2 },
						{ label: "b", low: 4, high: 6, marker: 15 },
						{ label: "c", low: 1 },
						{ low: 0, high: 1 },
					],
				},
				{
					type: "range",
					min: 5,
					max: 5,
					items: [{ label: "d", low: 5, high: 5 }],
				},
				{ type: "range", items: [{ label: "e", low: "x", high: 1 }] },
			],
		});
		const [a, b] = spec?.blocks ?? [];
		expect(spec?.blocks).toHaveLength(2);
		expect(a?.type === "range" ? [a.min, a.max, a.items] : []).toEqual([
			2,
			15,
			[
				{ label: "a", low: 2, high: 10, tone: "neutral" },
				{ label: "b", low: 4, high: 6, marker: 15, tone: "neutral" },
			],
		]);
		expect(b?.type === "range" ? [b.min, b.max] : []).toEqual([5, 6]);
	});

	it("list 的图标只认枚举、链接只认 https；sources 同理；timeline 缺标题的项跳过", () => {
		const spec = normalizeUiSpec({
			blocks: [
				{
					type: "list",
					items: [
						{
							title: "a",
							icon: "rocket",
							url: "http://example.com",
							value: 3,
						},
						{ title: "b", icon: "github", url: "https://example.com/b" },
					],
				},
				{
					type: "sources",
					items: [
						{ label: "s", url: "javascript:alert(1)" },
						{ url: "https://example.com" },
						{ label: "t", url: "https://example.com/t" },
					],
				},
				{
					type: "timeline",
					items: [{ time: "9:00" }, { title: "x", state: "later" }],
				},
			],
		});
		const [list, sources, timeline] = spec?.blocks ?? [];
		expect(list?.type === "list" ? list.items : []).toEqual([
			{ title: "a", value: 3 },
			{ title: "b", icon: "github", url: "https://example.com/b" },
		]);
		expect(sources?.type === "sources" ? sources.items : []).toEqual([
			{ label: "s" },
			{ label: "t", url: "https://example.com/t" },
		]);
		expect(timeline?.type === "timeline" ? timeline.items : []).toEqual([
			{ title: "x" },
		]);
	});

	it("视图标题图标只认枚举", () => {
		expect(
			normalizeUiSpec({
				title: "t",
				icon: "calendar",
				blocks: [{ type: "divider" }],
			})?.icon,
		).toBe("calendar");
		expect(
			normalizeUiSpec({
				title: "t",
				icon: "rocket",
				blocks: [{ type: "divider" }],
			}),
		).not.toHaveProperty("icon");
	});

	it("选择题没给选项时退成文本框，表单仍可作答", () => {
		const spec = normalizeUiSpec({
			blocks: [
				{
					type: "form",
					fields: [
						{
							name: "pick",
							label: "选",
							kind: "multiselect",
							defaultValue: ["a", "b"],
						},
					],
				},
			],
		});
		const form = spec?.blocks[0];
		expect(form?.type === "form" ? form.fields : []).toEqual([
			{
				name: "pick",
				label: "选",
				kind: "text",
				required: false,
				defaultValue: "a, b",
			},
		]);
	});
});

describe("stripPrototypeKeys", () => {
	it("深度去掉 __proto__ / constructor / prototype", () => {
		const raw = JSON.parse(
			'{"a":{"__proto__":{"x":1},"b":[{"constructor":1,"c":2}]},"prototype":3}',
		);
		expect(stripPrototypeKeys(raw)).toEqual({ a: { b: [{ c: 2 }] } });
	});
});

describe("normalizeHtmlSpec", () => {
	it("libs 兼容单个字符串与数组，去重、丢弃未知项；高度夹在 120–1600", () => {
		expect(normalizeHtmlSpec({ libs: "chartjs", height: 9000 })).toEqual({
			libs: ["chartjs"],
			height: 1600,
		});
		expect(
			normalizeHtmlSpec({ libs: ["tailwind", "x", "tailwind"], title: "T" }),
		).toEqual({ libs: ["tailwind"], title: "T" });
		expect(normalizeHtmlSpec(null)).toEqual({ libs: [] });
	});
});
