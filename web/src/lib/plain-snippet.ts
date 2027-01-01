import { NotAfter } from "./not-after";
import type { TextRange } from "./palette-match";

const CODE = /(`+)([^`\n]+)\1/g;
/** 链接与图片：地址可能在片段结尾被截断 */
const LINK = /(!?\[)([^\]\n]*)(\]\([^)\s]*(?:\)|$))/g;
const STRONG = /\*\*|~~/g;
const EMPHASIS = new NotAfter(
	/[\w*]/,
	/\*(?=[\p{L}\p{N}])/u,
	/[^*\n]*[^\s*]\*(?![\w*.])/u,
);
const LINE_HEAD = /^[ \t]*(?:#{1,6}[ \t]+|>[ \t]?|\*[ \t]+)/gm;

/**
 * 搜索片段是从 Markdown 原文里截出来的一段：去掉加粗、斜体、行内代码、标题、引用与链接的记号，
 * 高亮区间随之移位。片段可能截在记号中间，所以加粗与删除线的单边记号也去掉。
 */
export function plainSnippet(
	text: string,
	ranges: readonly TextRange[] = [],
): { text: string; ranges: TextRange[] } {
	const keep = new Uint8Array(text.length).fill(1);
	const drop = (from: number, to: number) => keep.fill(0, from, to);
	const code: TextRange[] = [];
	for (const m of text.matchAll(CODE)) {
		const end = m.index + m[0].length;
		const tick = m[1]?.length ?? 0;
		code.push({ start: m.index, end });
		drop(m.index, m.index + tick);
		drop(end - tick, end);
	}
	// 行内代码里的星号、方括号是内容
	const outside = (matches: Iterable<RegExpExecArray>) =>
		[...matches].filter(
			(m) => !code.some((c) => m.index >= c.start && m.index < c.end),
		);
	for (const m of outside(text.matchAll(LINK))) {
		const end = m.index + m[0].length;
		const target = end - (m[3]?.length ?? 0);
		// 命中的就是链接地址：整个链接照原样，看得出为什么搜到
		if (ranges.some((r) => r.start < end && r.end > target + 2)) continue;
		drop(m.index, m.index + (m[1]?.length ?? 0));
		drop(target, end);
	}
	for (const m of outside(EMPHASIS.matchAll(text))) {
		const end = m.index + m[0].length;
		drop(m.index, m.index + 1);
		drop(end - 1, end);
	}
	for (const m of outside(text.matchAll(STRONG))) {
		const end = m.index + 2;
		// 两边都空着的不是记号
		if (/\S/.test(text.charAt(m.index - 1) + text.charAt(end)))
			drop(m.index, end);
	}
	for (const m of outside(text.matchAll(LINE_HEAD)))
		drop(m.index, m.index + m[0].length);
	let out = "";
	const pos = new Uint32Array(text.length + 1);
	for (let i = 0; i < text.length; i++) {
		pos[i] = out.length;
		if (keep[i]) out += text[i];
	}
	pos[text.length] = out.length;
	return {
		text: out,
		ranges: ranges
			.map((r) => ({ start: pos[r.start] ?? 0, end: pos[r.end] ?? out.length }))
			.filter((r) => r.end > r.start),
	};
}
