/**
 * 在渲染好的转录行里找文字，给「在对话中查找」标亮。口径同服务端（internal/search/find.go）：整段逐字匹配，
 * 忽略大小写与变音符，空白（含换行、换段）算一个空格。
 */
import { fold } from "./palette-match";

/** 不是消息正文的文字：服务端不查它们，标出来反而和「第几个」对不上。 */
const NOT_BODY =
	'[data-ask-scope="thinking"], [data-tool-call-id], [data-turn-identity], [data-raw], button, .sr-only';
const BLOCK =
	"p, li, td, th, pre, blockquote, h1, h2, h3, h4, h5, h6, div, section";

export function findTextRanges(root: Element, query: string): Range[] {
	const words = fold(query).text.split(/\s+/).filter(Boolean);
	if (words.length === 0) return [];
	const nodes: { node: Text; start: number }[] = [];
	let text = "";
	let block: Element | null = null;
	const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
	for (let n = walker.nextNode(); n; n = walker.nextNode()) {
		const node = n as Text;
		const parent = node.parentElement;
		if (!node.data || parent?.closest(NOT_BODY)) continue;
		const own = parent?.closest(BLOCK) ?? null;
		if (text && own !== block) text += "\n";
		block = own;
		nodes.push({ node, start: text.length });
		text += node.data;
	}
	const folded = fold(text);
	// 主人的消息按原文显示，`**` 与反引号留在屏幕上：服务端匹配时去掉它们，这里允许夹在中间
	const chars = (w: string) =>
		[...w].map((c) => c.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("[*`]*");
	const pattern = new RegExp(words.map(chars).join("[*`]*\\s+[*`]*"), "g");
	const ranges: Range[] = [];
	let i = 0;
	const setEdge = (range: Range, pos: number, edge: "start" | "end") => {
		// 起点落在该节点内，终点可以正好是节点末尾；命中按位置递增，下标只往前走
		while (true) {
			const next = nodes[i + 1];
			if (!next || (edge === "start" ? next.start > pos : next.start >= pos))
				break;
			i++;
		}
		const at = nodes[i];
		if (!at) return;
		const offset = Math.min(pos - at.start, at.node.length);
		if (edge === "start") range.setStart(at.node, offset);
		else range.setEnd(at.node, offset);
	};
	for (const m of folded.text.matchAll(pattern)) {
		const range = document.createRange();
		setEdge(range, folded.starts[m.index] ?? 0, "start");
		setEdge(range, folded.ends[m.index + m[0].length - 1] ?? 0, "end");
		ranges.push(range);
	}
	return ranges;
}
