/**
 * 不改语法、只整理结构的 mdast 变换（与富块同在 `remarkOrynBlocks` 里，对话、文档查看器与 Word 导出一致）：
 * - 行内 `<kbd>`、`<mark>`、`<sub>`、`<sup>`：两端的 HTML 标签节点之间的内容包成一个节点（聊天不解析 HTML，
 *   否则这几个常用标签会失效）。只认这几个标签、不带属性；没有配对的照旧是 HTML。
 * - 表格的数字列：没写对齐、表体非空格子全是数（可带千分位、百分号、常见单位）的列右对齐。
 * - 代码块的 info string 语言之后的部分（` ```diff src/foo.ts ` 的 `src/foo.ts`）写成 `<code data-meta>`：
 *   hast 的 `data.meta` 不是属性，rehype-raw 重建树时会丢掉。
 */
import type { Data, Parent, PhrasingContent, Table } from "mdast";
import { toString as mdText } from "mdast-util-to-string";
import type { Node } from "unist";

type InlineTagName = "kbd" | "mark" | "sub" | "sup";

export interface OrynInline extends Node {
	type: "orynInline";
	tag: InlineTagName;
	children: PhrasingContent[];
	data?: Data;
}

declare module "mdast" {
	interface PhrasingContentMap {
		orynInline: OrynInline;
	}
	interface RootContentMap {
		orynInline: OrynInline;
	}
}

const OPEN_RE = /^<(kbd|mark|sub|sup)>$/i;

/** 插件只碰这几个字段（mdast 节点的子集）。 */
interface MdNode {
	type: string;
	value?: string;
	children?: MdNode[];
}

function wrapInline(node: MdNode): void {
	const kids = node.children;
	if (!kids) return;
	for (const c of kids) if (c.type !== "html") wrapInline(c);
	if (!kids.some((c) => c.type === "html" && OPEN_RE.test(c.value ?? "")))
		return;
	const out: MdNode[] = [];
	for (let i = 0; i < kids.length; i++) {
		const c = kids[i] as MdNode;
		const tag =
			c.type === "html"
				? (OPEN_RE.exec(c.value ?? "")?.[1]?.toLowerCase() as
						| InlineTagName
						| undefined)
				: undefined;
		const close = tag
			? kids.findIndex(
					(k, j) =>
						j > i &&
						k.type === "html" &&
						k.value?.toLowerCase() === `</${tag}>`,
				)
			: -1;
		if (!tag || close < 0) {
			out.push(c);
			continue;
		}
		const wrapped: OrynInline = {
			type: "orynInline",
			tag,
			children: kids.slice(i + 1, close) as PhrasingContent[],
			data: { hName: tag },
		};
		out.push(wrapped);
		i = close;
	}
	node.children = out;
}

const EMPTY_CELL_RE = /^(?:|-|—|–|N\/A|n\/a|无)$/;
const NUMBER_CELL_RE =
	/^[-+−±~≈]?\s*[$¥€£]?\d[\d,]*(?:\.\d+)?\s*(?:%|‰|[kKMGTP]i?B|B|ms|µs|ns|s|min|h|d|x|×|k|K|M|万|亿|倍|个|次|行)?$/;

/** 表体全是数的列（至少一个非空格子）右对齐；作者写了对齐的列不动。 */
function alignNumbers(table: Table): void {
	const [head, ...body] = table.children;
	const cols = head?.children.length ?? 0;
	if (body.length === 0) return;
	const align = [...(table.align ?? [])];
	for (let c = 0; c < cols; c++) {
		if (align[c]) continue;
		let numbers = 0;
		let other = false;
		for (const row of body) {
			const cell = row.children[c];
			const text = cell ? mdText(cell).trim() : "";
			if (EMPTY_CELL_RE.test(text)) continue;
			if (NUMBER_CELL_RE.test(text)) numbers++;
			else {
				other = true;
				break;
			}
		}
		if (numbers > 0 && !other) align[c] = "right";
	}
	while (align.length < cols) align.push(null);
	table.align = align;
}

function walkBlocks(node: Parent): void {
	for (const c of node.children) {
		if (c.type === "table") alignNumbers(c);
		else if (c.type === "code" && c.meta)
			c.data = {
				...c.data,
				hProperties: { ...c.data?.hProperties, dataMeta: c.meta },
			};
		else if ("children" in c) walkBlocks(c);
	}
}

/**
 * GitHub 式标题锚点：小写、去掉标点（保留字母、数字、汉字等文字与 `-`、`_`）、空白换成 `-`，重名依次加 `-1`、`-2`。
 * 清洗时 id 会加上 `user-content-` 前缀（防 DOM clobbering），页内链接 `#slug` 由 Markdown 的链接组件对上。
 */
export function headingSlug(text: string, seen: Map<string, number>): string {
	const base =
		text
			.trim()
			.toLowerCase()
			.replace(/[^\p{L}\p{M}\p{N}\s_-]/gu, "")
			.replace(/\s/g, "-") || "section";
	const n = seen.get(base) ?? 0;
	seen.set(base, n + 1);
	return n === 0 ? base : `${base}-${n}`;
}

/** remark 插件：标题带上锚点 id（仓库文档与文档 artifact 用）。 */
export function remarkHeadingIds() {
	return (tree: Parent) => {
		const seen = new Map<string, number>();
		const visit = (node: Parent) => {
			for (const c of node.children) {
				if (c.type === "heading") {
					c.data = {
						...c.data,
						hProperties: {
							...c.data?.hProperties,
							id: headingSlug(mdText(c), seen),
						},
					};
				} else if ("children" in c) visit(c);
			}
		};
		visit(tree);
	};
}

/** fromMarkdown 的 transform：整棵树一次。 */
export function tidyTree(tree: Parent): void {
	wrapInline(tree);
	walkBlocks(tree);
}
