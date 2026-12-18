/**
 * Oryn 的 Markdown 语法扩展（富块 `:::name 标题`、GitHub 告示、跨行 `<details>`、行内标签 `[INFERENCE]`）。
 * 对话渲染、文档 artifact 查看器、按块编辑的分块器与 Word 导出都 `use(remarkOrynBlocks)`：语法在 micromark 层，
 * 整理在 fromMarkdown 的 transform 里，只调 `parse()` 也生效，各处对同一份源码得到同一棵树（块的源码范围一致）。
 */
import type { Data, Parent, PhrasingContent, RootContent } from "mdast";
import type { Processor } from "unified";
import type { Node } from "unist";
import { directiveFromMarkdown } from "./directive-mdast";
import { directiveSyntax } from "./directive-syntax";
import { tidyTree } from "./tidy";

export type {
	OrynDirective,
	OrynStat,
} from "./directive-mdast";
export { isTitle, splitTitle, statDelta } from "./directive-mdast";
export type { OrynInline } from "./tidy";

/** 行内标签（Core `INLINE_TAGS`）：小写名。 */
export const INLINE_TAGS = ["inference"] as const;
export type InlineTag = (typeof INLINE_TAGS)[number];

export interface OrynTag extends Node {
	type: "orynTag";
	name: InlineTag;
	children: PhrasingContent[];
	data?: Data;
}

declare module "mdast" {
	interface PhrasingContentMap {
		orynTag: OrynTag;
	}
	interface RootContentMap {
		orynTag: OrynTag;
	}
}

const TAG_RE = new RegExp(`\\[(${INLINE_TAGS.join("|")})\\]`, "gi");

/** 代码、链接与内嵌 HTML 里的不算标签；`[INFERENCE](…)` 与有同名定义的 `[INFERENCE]` 已被解析成链接，不会到这里。 */
const SKIP: Record<string, true> = {
	code: true,
	inlineCode: true,
	html: true,
	link: true,
	linkReference: true,
	definition: true,
	math: true,
	inlineMath: true,
};

function markTags(node: Parent): void {
	const kids = node.children;
	let out: RootContent[] | null = null;
	for (const [i, child] of kids.entries()) {
		if (child.type === "text" && child.value.includes("[")) {
			const parts: PhrasingContent[] = [];
			let last = 0;
			for (const m of child.value.matchAll(TAG_RE)) {
				if (m.index > last)
					parts.push({ type: "text", value: child.value.slice(last, m.index) });
				const name = (m[1] ?? "").toLowerCase() as InlineTag;
				parts.push({
					type: "orynTag",
					name,
					children: [{ type: "text", value: m[0] }],
					data: { hName: "span", hProperties: { dataTag: name } },
				});
				last = m.index + m[0].length;
			}
			if (parts.length > 0) {
				if (last < child.value.length)
					parts.push({ type: "text", value: child.value.slice(last) });
				out ??= kids.slice(0, i);
				out.push(...parts);
				continue;
			}
		} else if (!SKIP[child.type] && "children" in child) markTags(child);
		out?.push(child);
	}
	if (out) node.children = out;
}

/** unified 插件：与 remark-gfm 同样注册到 `data()`，`parse()` 即生效。 */
export function remarkOrynBlocks(this: Processor): undefined {
	const data = this.data();
	const blocks = directiveFromMarkdown();
	data.micromarkExtensions = [
		...(data.micromarkExtensions ?? []),
		directiveSyntax(),
	];
	data.fromMarkdownExtensions = [
		...(data.fromMarkdownExtensions ?? []),
		{
			...blocks,
			transforms: [
				...(blocks.transforms ?? []),
				(tree) => {
					markTags(tree);
					tidyTree(tree);
				},
			],
		},
	];
}
