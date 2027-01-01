/**
 * 正文里的名字提及（后台任务 id、子 agent 名等）：remark 插件把文本节点里整词出现的名字切成
 * `<span data-mention="名字">`，由 Markdown 的 `span` 组件换成调用方给的芯片。
 * 链接、代码、公式与内嵌 HTML 里不切（反引号包住的名字按代码显示，与 omp 的 md marks 一致）。
 * 整词：前后都不是 `[\w-]`（中文紧挨着也算整词）。
 */
import { NotAfter } from "../../lib/not-after";

/** 插件只碰这几个字段（mdast 节点的子集）。 */
interface MdNode {
	type: string;
	value?: string;
	children?: MdNode[];
	data?: Record<string, unknown>;
}

const SKIP: Record<string, true> = {
	link: true,
	linkReference: true,
	inlineCode: true,
	code: true,
	inlineMath: true,
	math: true,
	html: true,
	definition: true,
	image: true,
	imageReference: true,
	// `$$IMG1$$` 等回指令牌（`embeds.ts`）
	orynAtom: true,
	// 位置、进程引用与行内标签（`refs.ts`、`lib/markdown/syntax.ts`）
	orynRef: true,
	orynTag: true,
};

/** 名字的整词匹配（长名优先）；没有名字时为 null。 */
function mentionPattern(names: readonly string[]): NotAfter | null {
	if (names.length === 0) return null;
	const alt = [...names]
		.sort((a, b) => b.length - a.length)
		.map((n) => n.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"))
		.join("|");
	return new NotAfter(/[\w-]/, new RegExp(alt), /(?![\w-])/);
}

function splitText(value: string, pattern: NotAfter): MdNode[] | null {
	let out: MdNode[] | null = null;
	let last = 0;
	for (const m of pattern.matchAll(value)) {
		out ??= [];
		if (m.index > last)
			out.push({ type: "text", value: value.slice(last, m.index) });
		out.push({
			type: "mention",
			data: { hName: "span", hProperties: { dataMention: m[0] } },
			children: [{ type: "text", value: m[0] }],
		});
		last = m.index + m[0].length;
	}
	if (out && last < value.length)
		out.push({ type: "text", value: value.slice(last) });
	return out;
}

function walk(node: MdNode, pattern: NotAfter): void {
	const kids = node.children;
	if (!kids) return;
	let out: MdNode[] | null = null;
	for (const [i, child] of kids.entries()) {
		const parts =
			child.type === "text" && typeof child.value === "string"
				? splitText(child.value, pattern)
				: null;
		if (parts) {
			out ??= kids.slice(0, i);
			out.push(...parts);
			continue;
		}
		if (!SKIP[child.type]) walk(child, pattern);
		out?.push(child);
	}
	if (out) node.children = out;
}

/** remark 插件：`[remarkMentions, { names }]`。 */
export function remarkMentions(options: { names: readonly string[] }) {
	const pattern = mentionPattern(options.names);
	return (tree: MdNode) => {
		if (pattern) walk(tree, pattern);
	};
}
