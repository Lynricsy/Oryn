/**
 * diff 的显示布局（T45）：把补丁行（`patchLines` 的结果，下标即 `data-row`）排成单栏或并排的显示行，
 * 并在藏着未改动内容的地方插入「展开上下文」行。只排版，不改行号：并排时每个格子仍带原来的行下标，
 * 引用（T03）与评论（T04）从同一份 `PatchLine` 取行号，与单栏一致。
 */
import type { PatchLine } from "./FileDiff";

/** 一行显示内容；`row` / `left` / `right` 都是补丁行下标。 */
export type DisplayRow =
	| { kind: "line"; row: number }
	/** 并排的一行：上下文两侧是同一个下标，改动块里缺的一侧为 null */
	| { kind: "pair"; left: number | null; right: number | null }
	/** 「展开上下文」；`hidden` 为这里藏着的行数，文件末尾那处不知道有多少（null） */
	| { kind: "expand"; id: number; hidden: number | null };

/** 逐块走一遍补丁：连续的删除行 + 紧跟的新增行为一块（`\ No newline` 说明跟着它前面那一侧），其余逐行给出。 */
function walkBlocks(
	lines: readonly PatchLine[],
	onLine: (row: number) => void,
	onBlock: (dels: number[], adds: number[]) => void,
): void {
	let dels: number[] = [];
	let adds: number[] = [];
	const flush = () => {
		if (dels.length === 0 && adds.length === 0) return;
		onBlock(dels, adds);
		dels = [];
		adds = [];
	};
	lines.forEach((p, i) => {
		if (p.kind === "del") {
			if (adds.length > 0) flush();
			dels.push(i);
		} else if (p.kind === "add") adds.push(i);
		else if (p.kind === "note" && adds.length > 0) adds.push(i);
		else if (p.kind === "note" && dels.length > 0) dels.push(i);
		else {
			flush();
			onLine(i);
		}
	});
	flush();
}

/** 成对的删除行与新增行（同一块里第 k 条对第 k 条），两个方向都能查。 */
export function changePairs(lines: readonly PatchLine[]): Map<number, number> {
	const pairs = new Map<number, number>();
	walkBlocks(
		lines,
		() => {},
		(dels, adds) => {
			for (let k = 0; k < dels.length && k < adds.length; k++) {
				const d = dels[k] as number;
				const a = adds[k] as number;
				if (lines[d]?.kind !== "del" || lines[a]?.kind !== "add") continue;
				pairs.set(d, a);
				pairs.set(a, d);
			}
		},
	);
	return pairs;
}

/** 每条上下文行离最近一条改动有几行（同一 hunk 内；改动行为 0，其余行不在表里）。 */
function changeDistances(lines: readonly PatchLine[]): Map<number, number> {
	const out = new Map<number, number>();
	const pass = (from: number, to: number, step: 1 | -1) => {
		let d = Number.POSITIVE_INFINITY;
		for (let i = from; i !== to; i += step) {
			const kind = lines[i]?.kind;
			if (kind === "add" || kind === "del") d = 0;
			else if (kind === "context") d++;
			else if (kind !== "note") {
				d = Number.POSITIVE_INFINITY;
				continue;
			}
			if (kind !== "note") out.set(i, Math.min(d, out.get(i) ?? d));
		}
	};
	pass(0, lines.length, 1);
	pass(lines.length - 1, -1, -1);
	return out;
}

/** 上下文为 `context` 行时补丁会包含哪些行：从更宽的补丁里筛出来，与直接按该行数请求得到的内容行相同。 */
export function rowsWithinContext(
	lines: readonly PatchLine[],
	context: number,
): (row: number) => boolean {
	const far = changeDistances(lines);
	return (row) => (far.get(row) ?? Number.POSITIVE_INFINITY) <= context;
}

/** 藏着未改动内容的位置：hunk 头的行下标 → 它前面藏着的行数；`tail` 为真时最后一个 hunk 之后可能还有。 */
export function hiddenGaps(
	lines: readonly PatchLine[],
	context: number,
): { before: Map<number, number>; tail: boolean } {
	const before = new Map<number, number>();
	let lastOld = 0;
	let hunk: number | null = null;
	let trailing = 0;
	lines.forEach((p, i) => {
		if (p.kind === "hunk") {
			hunk = i;
			trailing = 0;
			return;
		}
		// hunk 以改动行开头说明前面没有可展开的上下文（已到文件开头）
		if (hunk !== null && p.kind !== "note") {
			const hidden =
				p.kind === "context" && p.old !== undefined ? p.old - lastOld - 1 : 0;
			if (hidden > 0) before.set(hunk, hidden);
			hunk = null;
		}
		if (p.old !== undefined) lastOld = p.old;
		if (p.kind === "context") trailing++;
		else if (p.kind !== "note") trailing = 0;
	});
	return { before, tail: trailing > 0 && trailing >= context };
}

/** 排版：`split` 为并排；`gaps` 给出时插入「展开上下文」行。 */
export function displayRows(
	lines: readonly PatchLine[],
	split: boolean,
	gaps?: { before: ReadonlyMap<number, number>; tail: boolean },
): DisplayRow[] {
	const out: DisplayRow[] = [];
	let id = 0;
	const push = (row: number) => {
		const hidden = gaps?.before.get(row);
		if (hidden !== undefined) out.push({ kind: "expand", id: id++, hidden });
		out.push(
			split && lines[row]?.kind === "context"
				? { kind: "pair", left: row, right: row }
				: { kind: "line", row },
		);
	};
	if (split)
		walkBlocks(lines, push, (dels, adds) => {
			for (let k = 0; k < dels.length || k < adds.length; k++)
				out.push({
					kind: "pair",
					left: dels[k] ?? null,
					right: adds[k] ?? null,
				});
		});
	else for (let i = 0; i < lines.length; i++) push(i);
	if (gaps?.tail) out.push({ kind: "expand", id, hidden: null });
	return out;
}

/** 补丁行下标 → 显示行下标。 */
export function displayIndex(
	rows: readonly DisplayRow[],
	count: number,
): Int32Array {
	const at = new Int32Array(count);
	rows.forEach((r, i) => {
		if (r.kind === "line") at[r.row] = i;
		else if (r.kind === "pair") {
			if (r.left !== null) at[r.left] = i;
			if (r.right !== null) at[r.right] = i;
		}
	});
	return at;
}

/** 换了补丁或排版后，`from` 里的某一行在 `to` 里的下标（按行号找）；没有行号的行、找不到的行为 null。 */
export function samePatchRow(
	from: readonly PatchLine[],
	row: number,
	to: readonly PatchLine[],
): number | null {
	const p = from[row];
	if (!p || (p.old === undefined && p.new === undefined)) return null;
	const i = to.findIndex((q) =>
		p.new !== undefined
			? q.new === p.new
			: q.old === p.old && q.new === undefined,
	);
	return i < 0 ? null : i;
}
