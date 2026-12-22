/** 内容搜索一条命中的显示片段：去掉缩进，命中太靠右时从它前面一点开始，保证看得见。 */

const LEAD_MAX = 60;
const LEAD_KEEP = 30;

/** 第 `col` 个 UTF-8 字节（1 起）对应的 UTF-16 下标；超出预览范围时为串长。 */
function indexOfByte(text: string, col: number): number {
	let bytes = 1;
	let i = 0;
	for (const ch of text) {
		if (bytes >= col) break;
		const cp = ch.codePointAt(0) ?? 0;
		bytes += cp < 0x80 ? 1 : cp < 0x800 ? 2 : cp < 0x10000 ? 3 : 4;
		i += ch.length;
	}
	return i;
}

/** `length` 是命中的长度（正则不知道长度，给 0：不高亮）。 */
export function matchPreview(
	text: string,
	col: number,
	length: number,
): { before: string; hit: string; after: string } {
	const at = indexOfByte(text, col);
	const indent = Math.min(text.length - text.trimStart().length, at);
	let start = indent;
	if (at - indent > LEAD_MAX && at < text.length) {
		start = at - LEAD_KEEP;
		// 不从代理对中间切开
		if (/[\uDC00-\uDFFF]/.test(text[start] ?? "")) start += 1;
	}
	return {
		before: (start > indent ? "…" : "") + text.slice(start, at),
		hit: text.slice(at, at + length),
		after: text.slice(at + length),
	};
}
