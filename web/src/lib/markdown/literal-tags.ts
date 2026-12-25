/**
 * 对话正文里的尖括号：`Vec<T>`、`<div>`、`<路径>` 是写给人看的文字，不是 HTML。这个 remark 插件关掉 CommonMark 的
 * 内嵌 HTML 语法，尖括号按字面显示，行首的 `<div>` 也不再把后面整段吃成一个 HTML 块；只认几个排版用的行内标签
 * （`<kbd>`、`<mark>`、`<sub>`、`<sup>` 成对出现，以及 `<br>`），落单的同样按字面显示。
 * 出来的树里没有 `html` 节点，之后仍照常过 rehype-sanitize。
 *
 * 文档（README、文件预览）与 GitHub 的正文本来就按 HTML 排版，不用这个插件（见 `Markdown.tsx` 的 `html`）。
 */
import type { Html, Parent, PhrasingContent } from "mdast";
import type { Code, Construct, Extension } from "micromark-util-types";
import type { Processor } from "unified";

const TAG_RE = /^<(?:\/?(?:kbd|mark|sub|sup)|br ?\/?)>$/i;
/** 最长的一个：`</mark>` */
const TAG_MAX = 7;
const BR_RE = /^<br/i;

const inlineTag: Construct = {
	name: "orynInlineTag",
	tokenize(effects, ok, nok) {
		let tag = "";
		return start;
		function start(code: Code) {
			effects.enter("htmlText");
			effects.enter("htmlTextData");
			return inside(code);
		}
		function inside(code: Code) {
			// 行尾与文末是 null 或负数
			if (code === null || code < 0 || tag.length === TAG_MAX) return nok(code);
			tag += String.fromCharCode(code);
			effects.consume(code);
			return code === 62 ? end : inside;
		}
		function end(code: Code) {
			if (!TAG_RE.test(tag)) return nok(code);
			effects.exit("htmlTextData");
			effects.exit("htmlText");
			return ok(code);
		}
	},
};

const literalTags: Extension = {
	disable: { null: ["htmlFlow", "htmlText"] },
	text: { 60: inlineTag },
};

/** 没配成对的标签（`tidy.ts` 已把成对的包成节点）还原成文字；`<br>` 换行。 */
function settle(node: Parent): void {
	for (const [i, child] of node.children.entries()) {
		if (child.type === "html")
			node.children[i] = settled(child as Html) as (typeof node.children)[0];
		else if ("children" in child) settle(child);
	}
}

function settled({ value, position }: Html): PhrasingContent {
	return BR_RE.test(value)
		? { type: "break", position }
		: { type: "text", value, position };
}

export function remarkLiteralTags(this: Processor) {
	const data = this.data();
	data.micromarkExtensions = [...(data.micromarkExtensions ?? []), literalTags];
	return settle;
}
