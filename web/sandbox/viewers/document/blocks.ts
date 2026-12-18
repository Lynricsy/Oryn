// 文档按 Markdown 顶层块拆开，供按块编辑：每块是一段源码，拼回去与原文逐字节相同。
// 链接引用定义与脚注定义并入前一块（它们不单独显示，单独成块点不到）。偏移取自 mdast 的 position（JS 字符串下标）。
// 与渲染用同一套语法扩展（`remarkOrynBlocks`）：一个 `:::` 富块（含体内空行）、相邻成员结成的组都是一整块。
// 开头的 YAML frontmatter（渲染成字段表的那种）单独成第一块，不按 Markdown 拆成分隔线与 setext 标题。

import type { Parent } from "mdast";
import remarkGfm from "remark-gfm";
import remarkParse from "remark-parse";
import { unified } from "unified";
import { splitFrontmatter } from "../../../src/lib/frontmatter";
import { remarkOrynBlocks } from "../../../src/lib/markdown/syntax";

export interface Block {
	/** 第一块之前的空白（只有第一块可能非空）。 */
	lead: string;
	/** 这一块的源码。 */
	body: string;
	/** 到下一块之前的分隔（空行等）；最后一块是文末的剩余部分。 */
	tail: string;
}

const parser = unified().use(remarkParse).use(remarkGfm).use(remarkOrynBlocks);

/** 不单独显示的定义（链接引用、脚注）。 */
const DEFINITION = new Set(["definition", "footnoteDefinition"]);

const FRONTMATTER_RE =
	/^\uFEFF?---[ \t]*\r?\n(?:[^\n]*\n)*?(?:---|\.\.\.)[ \t]*(?=\r?\n|$)/;

/** 开头 frontmatter 的长度（`splitFrontmatter` 认得的才算，否则 0）。 */
function frontmatterEnd(markdown: string): number {
	const m = FRONTMATTER_RE.exec(markdown);
	return m && splitFrontmatter(markdown) ? m[0].length : 0;
}

/** 拆成顶层块；空文档是一个空块（仍能点开来写）。 */
export function splitBlocks(markdown: string): Block[] {
	const front = frontmatterEnd(markdown);
	const spans: { start: number; end: number }[] =
		front > 0 ? [{ start: 0, end: front }] : [];
	for (const node of parser.parse(markdown.slice(front)).children) {
		const start = node.position?.start.offset;
		const end = node.position?.end.offset;
		if (start === undefined || end === undefined) continue;
		const prev = spans.at(-1);
		if (DEFINITION.has(node.type) && prev && prev.end > front) {
			prev.end = front + end;
			continue;
		}
		spans.push({ start: front + start, end: front + end });
	}
	if (spans.length === 0) return [{ lead: "", body: markdown, tail: "" }];
	return spans.map((s, i) => ({
		lead: i === 0 ? markdown.slice(0, s.start) : "",
		body: markdown.slice(s.start, s.end),
		tail: markdown.slice(s.end, spans[i + 1]?.start ?? markdown.length),
	}));
}

/** 按块渲染要的全篇信息。 */
export interface BlockContext {
	/**
	 * 全篇的链接引用定义与脚注定义（源码，空行分隔）：接在每块后面，块里的 `[文字][id]`、`[^1]` 才能解析
	 * （micromark 只认同一次解析里有定义的脚注引用）。块里的脚注定义在渲染时去掉（`remarkBlockNotes`）。
	 */
	defs: string;
	/**
	 * 有定义的脚注标识符（mdast 的 `identifier`）→ 全篇编号（按首次引用的先后，同整篇渲染）。块里的脚注引用显示成
	 * 这个编号，脚注区在文末渲染一次。
	 */
	notes: Map<string, number>;
}

export function blockContext(markdown: string): BlockContext {
	const body = markdown.slice(frontmatterEnd(markdown));
	const defs: string[] = [];
	const defined = new Set<string>();
	const refs: string[] = [];
	const visit = (node: Parent) => {
		for (const n of node.children) {
			const { start, end } = n.position ?? {};
			if (n.type === "footnoteReference") refs.push(n.identifier);
			if (n.type === "footnoteDefinition") defined.add(n.identifier);
			if (DEFINITION.has(n.type) && start && end)
				defs.push(body.slice(start.offset, end.offset));
			else if ("children" in n) visit(n);
		}
	};
	visit(parser.parse(body));
	const notes = new Map<string, number>();
	for (const id of refs)
		if (defined.has(id) && !notes.has(id)) notes.set(id, notes.size + 1);
	return { defs: defs.join("\n\n"), notes };
}

export function joinBlocks(blocks: readonly Block[]): string {
	return blocks.map((b) => b.lead + b.body + b.tail).join("");
}

/**
 * 把第 `index` 块的源码换成 `body`，返回整篇新文本。新源码只剩空白时删掉这一块连同它后面的分隔；
 * 只剩这一块时保留空文档。
 */
export function replaceBlock(
	blocks: readonly Block[],
	index: number,
	body: string,
): string {
	const next = blocks.flatMap((b, i) => {
		if (i !== index) return [b];
		if (body.trim() === "" && blocks.length > 1)
			return b.lead === "" ? [] : [{ lead: b.lead, body: "", tail: "" }];
		return [{ ...b, body }];
	});
	return joinBlocks(next);
}

/**
 * 评论锚点的块序号在当前文本里落到哪一块：`texts` 是各块源码折叠空白后的前 120 码点（与锚点的 `text` 同法）。
 * 原序号处的文字与锚点相同就用它；否则找文字相同、离原序号最近的块（一样近取靠前的）；都没有回 `null`。
 */
export function relocateBlock(
	texts: readonly string[],
	block: number,
	text: string,
): number | null {
	if (texts[block] === text) return block;
	let best: number | null = null;
	for (let i = 0; i < texts.length; i++) {
		if (texts[i] !== text) continue;
		if (best === null || Math.abs(i - block) < Math.abs(best - block)) best = i;
	}
	return best;
}
