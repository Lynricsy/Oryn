/**
 * 连续审阅（`DiffStack`）的数据部分：把各文件的补丁拍平成一份显示行，整页只有一个虚拟列表。
 * 行的键按「文件 + 行号」定，展开上下文、别的文件加载完都不变，据此保持阅读位置。
 */
import type { PatchLine } from "./FileDiff";
import type { GitFileChange, GitFileDiff } from "./git";
import { displayRows, hiddenGaps } from "./patch-layout";
import type { CharRange } from "./word-diff";

/** 改动超过这么多行的文件先收着。 */
export const FOLD_LINES = 1000;

const GENERATED_RE =
	/(^|\/)(dist|build|vendor|node_modules|__snapshots__)\/|\.(gen|generated|min)\.[^/]+$|\.(snap|map|pb\.go)$|(^|\/)(bun\.lockb?|package-lock\.json|pnpm-lock\.yaml|yarn\.lock|Cargo\.lock|go\.sum|poetry\.lock|uv\.lock|composer\.lock|Gemfile\.lock)$/;

/** 默认收起：锁文件、生成的文件，和改动太多的。 */
export function foldedByDefault(f: GitFileChange): boolean {
	return (
		GENERATED_RE.test(f.path) ||
		(f.additions ?? 0) + (f.deletions ?? 0) > FOLD_LINES
	);
}

/** 同名文件要带上哪几级目录才分得清；没有重名的不在里面。 */
export function sameNameDirs(paths: readonly string[]): Map<string, string> {
	const byName = new Map<string, string[][]>();
	for (const p of paths) {
		const parts = p.split("/");
		const name = parts.pop() ?? "";
		const all = byName.get(name);
		if (all) all.push(parts);
		else byName.set(name, [parts]);
	}
	const out = new Map<string, string>();
	for (const [name, dirs] of byName) {
		if (dirs.length < 2) continue;
		for (const dir of dirs) {
			let n = 1;
			const tail = (d: string[]) => d.slice(-n).join("/");
			while (
				n < dir.length &&
				dirs.some((d) => d !== dir && tail(d) === tail(dir))
			)
				n++;
			out.set([...dir, name].join("/"), tail(dir));
		}
	}
	return out;
}

export interface PatchParts {
	raw: readonly string[];
	lines: readonly PatchLine[];
}

/** 一个文件现在是什么样；`parts` 为 null 时按 `diff.kind` 写一句说明。 */
export type StackBody =
	| { state: "folded" }
	| { state: "loading" }
	| { state: "error"; error: unknown }
	| {
			state: "ready";
			diff: GitFileDiff;
			parts: PatchParts | null;
			context: number;
	  };

export type StackNote =
	| "loading"
	| "error"
	| "binary"
	| "large"
	| "empty"
	| "truncated";

export type StackRow =
	| { kind: "head"; f: number }
	| { kind: "line"; f: number; row: number }
	| { kind: "pair"; f: number; left: number | null; right: number | null }
	/** 藏着的上下文；`hidden` 为 null 是文件末尾，不知道有多少 */
	| { kind: "gap"; f: number; id: number; hidden: number | null }
	| { kind: "note"; f: number; note: StackNote };

/** 一个文件的显示行。原始文件头与 `@@` 不显示：改名、权限写在文件头那一行，跳过的地方由「省略」行说明。 */
export function stackRows(
	f: number,
	body: StackBody,
	split: boolean,
): StackRow[] {
	const out: StackRow[] = [{ kind: "head", f }];
	const note = (n: StackNote) => out.push({ kind: "note", f, note: n });
	if (body.state === "folded") return out;
	if (body.state !== "ready") {
		note(body.state);
		return out;
	}
	const { diff, parts, context } = body;
	if (diff.kind !== "text" || !parts) {
		note(diff.kind === "text" ? "empty" : diff.kind);
		return out;
	}
	const gaps = hiddenGaps(parts.lines, context);
	const rows = displayRows(
		parts.lines,
		split,
		// 被截断的补丁末尾不是文件末尾
		diff.truncated ? { ...gaps, tail: false } : gaps,
	);
	let any = false;
	for (const r of rows) {
		if (r.kind === "expand")
			out.push({ kind: "gap", f, id: r.id, hidden: r.hidden });
		else if (r.kind === "pair") {
			out.push({ ...r, f });
			any = true;
		} else {
			const kind = parts.lines[r.row]?.kind;
			if (kind === "meta" || kind === "hunk") continue;
			out.push({ ...r, f });
			any = true;
		}
	}
	if (!any) note("empty");
	if (diff.truncated) note("truncated");
	return out;
}

/** 行的键：换了补丁、排版之后仍指同一处。 */
export function stackRowKey(
	r: StackRow,
	fileKey: string,
	lines: readonly PatchLine[] | undefined,
): string {
	const no = (row: number | null) => {
		const p = row === null ? undefined : lines?.[row];
		return p?.new !== undefined
			? `n${p.new}`
			: p?.old !== undefined
				? `o${p.old}`
				: `r${row}`;
	};
	switch (r.kind) {
		case "head":
			return `${fileKey}\0head`;
		case "line":
			return `${fileKey}\0${no(r.row)}${lines?.[r.row]?.kind === "note" ? `note${r.row}` : ""}`;
		case "pair":
			return `${fileKey}\0${no(r.right ?? r.left)}`;
		case "gap":
			return `${fileKey}\0gap${r.id}`;
		case "note":
			return `${fileKey}\0${r.note}`;
	}
}

/** 每一处改动的第一行（连续的增删算一处）；还没有内容的文件（没加载、收着、二进制）以文件头算一处。 */
export function changeStarts(
	rows: readonly StackRow[],
	linesOf: (f: number) => readonly PatchLine[] | undefined,
): number[] {
	const out: number[] = [];
	const changed = (r: StackRow | undefined): boolean => {
		if (!r) return false;
		const at = (row: number | null) =>
			row === null ? undefined : linesOf(r.f)?.[row]?.kind;
		if (r.kind === "line") return at(r.row) === "add" || at(r.row) === "del";
		return r.kind === "pair" && (at(r.left) === "del" || at(r.right) === "add");
	};
	rows.forEach((r, i) => {
		if (r.kind === "head") {
			const next = rows[i + 1];
			if (!next || next.kind === "head" || next.kind === "note") out.push(i);
		} else if (changed(r) && !changed(rows[i - 1])) out.push(i);
	});
	return out;
}

export interface SideTexts {
	old: string;
	new: string;
	/** 补丁行 → 在哪一侧的第几行 */
	at: ReadonlyMap<number, ["old" | "new", number]>;
}

/** 逐行着色要用的两侧原文：旧的一侧是上下文加删除，新的一侧是上下文加新增。 */
export function sideTexts(
	parts: PatchParts,
	textOf: (row: number) => string,
): SideTexts {
	const sides = { old: [] as string[], new: [] as string[] };
	const at = new Map<number, ["old" | "new", number]>();
	parts.lines.forEach((p, i) => {
		if (p.kind !== "add" && p.kind !== "del" && p.kind !== "context") return;
		const text = textOf(i);
		if (p.kind !== "add") {
			at.set(i, ["old", sides.old.length]);
			sides.old.push(text);
		}
		if (p.kind !== "del") {
			at.set(i, ["new", sides.new.length]);
			sides.new.push(text);
		}
	});
	return { old: sides.old.join("\n"), new: sides.new.join("\n"), at };
}

const TOKEN_RE = /<[^>]*>|&(?:#\d+|#x[\da-f]+|\w+);|[^<&]+|[<&]/gi;

/** 在着好色的一行里标出改动的字；`ranges` 按原文的字数算，标签不占字数，转义的实体占一个。 */
export function markHtml(
	html: string,
	ranges: readonly CharRange[] | undefined,
): string {
	if (!ranges || ranges.length === 0) return html;
	let out = "";
	let at = 0;
	let k = 0;
	const put = (raw: string, size: number) => {
		// 一段文字可能跨过几个区间；实体不可再分
		let from = 0;
		while (from < size) {
			while (k < ranges.length && (ranges[k]?.[1] ?? 0) <= at) k++;
			const r = ranges[k];
			const inside = r !== undefined && at >= r[0];
			const stop = r === undefined ? at + size : inside ? r[1] : r[0];
			const n = Math.min(size - from, stop - at);
			const piece = size === raw.length ? raw.slice(from, from + n) : raw;
			out += inside ? `<span class="tv-diff-word">${piece}</span>` : piece;
			from += n;
			at += n;
		}
	};
	for (const [tok] of html.matchAll(TOKEN_RE)) {
		if (tok.length > 1 && tok[0] === "<") out += tok;
		else if (tok.length > 1 && tok[0] === "&") put(tok, 1);
		else put(tok, tok.length);
	}
	return out;
}
