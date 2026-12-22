/**
 * 单词级高亮（T45）：一对删除行 / 新增行按 token 求最长公共子序列（LCS），给出两侧各自改动的字符区间。
 * token：连续的字母数字下划线、连续空白、单个中日韩字符、其余单个符号。先去掉公共首尾再求 LCS。
 */

/** 任一行超过这个长度就不做单词级对比。 */
export const WORD_DIFF_MAX_CHARS = 2000;

/**
 * 一对行去掉公共首尾后，两侧 token 数之积（LCS 要填的格子数）的上限：超过就整行着色。
 * 字符数限制拦不住满是符号的密集行（2000 字符近 2000 个 token，一对要填 400 万格）。
 */
export const WORD_DIFF_MAX_CELLS = 250_000;

/** 一次渲染最多填的格子数（各对累计）；剩下的留给下一批。不小于单对上限，每批至少能算完一对。 */
export const WORD_DIFF_BATCH_CELLS = 1_000_000;

/** 一批计算的余量；`wordDiff` 从中扣掉实际填的格子数。 */
export interface WordDiffBatch {
	left: number;
}

/** 字符区间 `[from, to)`。 */
export type CharRange = [number, number];

export interface WordDiff {
	del: CharRange[];
	add: CharRange[];
}

const CJK =
	"\\p{Script=Han}\\p{Script=Hiragana}\\p{Script=Katakana}\\p{Script=Hangul}";
const TOKEN_RE = new RegExp(
	`[${CJK}]|(?:(?![${CJK}])[\\p{L}\\p{N}\\p{M}_])+|\\s+|[^\\p{L}\\p{N}\\p{M}_\\s]`,
	"gu",
);

const visibleLength = (s: string) => s.replace(/\s+/g, "").length;

/** 未匹配的 token → 合并相邻后的字符区间。 */
function changedRanges(
	tokens: readonly string[],
	kept: Uint8Array,
): CharRange[] {
	const out: CharRange[] = [];
	let at = 0;
	tokens.forEach((tok, i) => {
		const end = at + tok.length;
		if (!kept[i]) {
			const last = out.at(-1);
			if (last?.[1] === at) last[1] = end;
			else out.push([at, end]);
		}
		at = end;
	});
	return out;
}

/**
 * 两行的单词级差异。返回 null 表示不标：两行相同、有一行过长或过于密集（`WORD_DIFF_MAX_CELLS`），或相同的内容太少
 * （不到较长一行的四分之一，等于整行重写，逐词标只是噪音）。返回 undefined 表示这一批的余量不够，没有算，换一批再来。
 */
export function wordDiff(
	del: string,
	add: string,
	batch: WordDiffBatch,
): WordDiff | null | undefined {
	if (
		del === add ||
		del.length > WORD_DIFF_MAX_CHARS ||
		add.length > WORD_DIFF_MAX_CHARS
	)
		return null;
	const a = del.match(TOKEN_RE) ?? [];
	const b = add.match(TOKEN_RE) ?? [];
	const keptA = new Uint8Array(a.length);
	const keptB = new Uint8Array(b.length);
	let head = 0;
	while (head < a.length && head < b.length && a[head] === b[head]) {
		keptA[head] = 1;
		keptB[head] = 1;
		head++;
	}
	let endA = a.length;
	let endB = b.length;
	while (endA > head && endB > head && a[endA - 1] === b[endB - 1]) {
		keptA[--endA] = 1;
		keptB[--endB] = 1;
	}
	const n = endA - head;
	const m = endB - head;
	const cells = n * m;
	if (cells > WORD_DIFF_MAX_CELLS) return null;
	if (cells > batch.left) return undefined;
	batch.left -= cells;
	if (cells > 0) {
		// len[i][j] = a[head+i..] 与 b[head+j..] 的 LCS 长度；行宽 m + 1；token 数不超过 2000，16 位够用
		const w = m + 1;
		const len = new Uint16Array((n + 1) * w);
		for (let i = n - 1; i >= 0; i--)
			for (let j = m - 1; j >= 0; j--)
				len[i * w + j] =
					a[head + i] === b[head + j]
						? (len[(i + 1) * w + j + 1] as number) + 1
						: Math.max(
								len[(i + 1) * w + j] as number,
								len[i * w + j + 1] as number,
							);
		for (let i = 0, j = 0; i < n && j < m; ) {
			if (a[head + i] === b[head + j]) {
				keptA[head + i++] = 1;
				keptB[head + j++] = 1;
			} else if (
				(len[(i + 1) * w + j] as number) >= (len[i * w + j + 1] as number)
			)
				i++;
			else j++;
		}
	}
	let same = 0;
	a.forEach((tok, i) => {
		if (keptA[i]) same += visibleLength(tok);
	});
	if (same * 4 < Math.max(visibleLength(del), visibleLength(add))) return null;
	return { del: changedRanges(a, keptA), add: changedRanges(b, keptB) };
}
