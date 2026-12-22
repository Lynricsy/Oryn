/**
 * 终端滚动位置的记录与找回。离开终端标签再回来时，画面会用 `terminal_snapshot` 整个重写，xterm 的行标记随之失效，
 * 期间也可能有新输出把日志往上推；所以按内容记：视口顶端起几条逻辑行（软换行拼回一行，列宽变了也对得上）的文字，
 * 找回时取连续相符最多的位置，相同时取离原来行号最近的。
 */

/** xterm `IBuffer` 里用到的部分。 */
export interface ViewBuffer {
	readonly length: number;
	getLine(
		y: number,
	):
		| { isWrapped: boolean; translateToString(trimRight?: boolean): string }
		| undefined;
}

export interface TermView {
	/** 视口顶端起的逻辑行文字 */
	lines: string[];
	/** 第一条在全部逻辑行里的序号 */
	index: number;
	/** 视口顶端是第一条的第几个折行 */
	offset: number;
}

const ANCHOR_LINES = 8;

function logicalLines(buf: ViewBuffer): { row: number; text: string }[] {
	const out: { row: number; text: string }[] = [];
	for (let y = 0; y < buf.length; y++) {
		const line = buf.getLine(y);
		if (!line) continue;
		// 折行的前半截不能去尾部空格：空格可能是原文的一部分
		const text = line.translateToString(!buf.getLine(y + 1)?.isWrapped);
		const last = out[out.length - 1];
		if (line.isWrapped && last) last.text += text;
		else out.push({ row: y, text });
	}
	return out;
}

/** 记下以缓冲区第 `top` 行为顶端的视图。 */
export function takeView(buf: ViewBuffer, top: number): TermView {
	const all = logicalLines(buf);
	let index = 0;
	while (index + 1 < all.length && (all[index + 1]?.row ?? 0) <= top) index++;
	return {
		lines: all.slice(index, index + ANCHOR_LINES).map((l) => l.text),
		index,
		offset: Math.max(0, top - (all[index]?.row ?? 0)),
	};
}

/** 在（可能已重写的）缓冲区里找回视图的顶端行。 */
export function findView(buf: ViewBuffer, view: TermView): number {
	const all = logicalLines(buf);
	let best = Math.min(view.index, all.length - 1);
	let score = 0;
	for (let i = 0; i < all.length; i++) {
		let n = 0;
		while (n < view.lines.length && all[i + n]?.text === view.lines[n]) n++;
		if (
			n > score ||
			(n === score &&
				n > 0 &&
				Math.abs(i - view.index) < Math.abs(best - view.index))
		) {
			best = i;
			score = n;
		}
	}
	const row = all[best]?.row ?? 0;
	const next = all[best + 1]?.row ?? buf.length;
	return Math.min(row + view.offset, next - 1);
}
