/** 读文件的步骤拿文件名当标题，为什么读写成灰字。 */
import { type ReadPaper, readPaper } from "../tools/read";
import type { ToolResultLike } from "../types";
import { str } from "../util";
import { filesOfCmd, looksOnly } from "./info";
import { named, say } from "./say";

/** 内部地址不是文件：写它是什么。 */
export const innerName = (path: string): string | null => {
	const m = /^([a-z]+):\/\/(.*)$/.exec(path);
	const kind = m && named("inner", m[1] ?? "");
	if (!m || !kind) return null;
	return /^(?:pr|issue)$/.test(m[1] ?? "") && /^\d+$/.test(m[2] ?? "")
		? `${kind} #${m[2]}`
		: kind;
};

const ROOT = /^(?:\/home\/[^/]+|~)\/workspace\/(?:repo|linked)\//;
export const shortPath = (path: string): string => path.replace(ROOT, "");

/** 每个目录都可能有一份的名字：单看分不清是哪个 */
const COMMON =
	/^(?:index\.\w+|page\.tsx|layout\.tsx|route\.ts|mod\.rs|main\.\w+|lib\.rs|README\.md|SKILL\.md|AGENTS\.md|package\.json|Cargo\.toml|types\.ts)$/;

/** 标题里的文件名；同一处有重名的、到处都有的名字带上一级目录 */
export function fileTitle(path: string, among: readonly string[] = []): string {
	const inner = innerName(path);
	if (inner) return inner;
	const parts = shortPath(path).replace(/\/+$/, "").split("/");
	const base = parts.at(-1) ?? path;
	const twin = among.some(
		(p) => p !== path && p.replace(/\/+$/, "").split("/").at(-1) === base,
	);
	return twin || COMMON.test(base) ? parts.slice(-2).join("/") : base;
}

export const dirOf = (path: string): string => {
	if (innerName(path)) return "";
	const p = shortPath(path).replace(/\/$/, "");
	return p.slice(0, Math.max(0, p.lastIndexOf("/")));
};

/** 读了哪几行：「12–38 行」；从头到尾都读了写「共 86 行」 */
export function rangeOf(reads: readonly ReadPaper[]): string {
	// 目录、网页、转写没有「哪几行」，用它们自己的读数
	if (reads.some((r) => !r.plain)) return "";
	const spans: [number, number][] = [];
	for (const r of reads)
		for (const row of r.rows) {
			// 变淡的是读的时候顺带给的上下文
			if (row.no == null || row.kind !== "ctx" || row.dim) continue;
			const last = spans[spans.length - 1];
			if (last && row.no === last[1] + 1) last[1] = row.no;
			else spans.push([row.no, row.no]);
		}
	const total = reads.find((r) => r.totalLines !== null)?.totalLines;
	const first = spans[0];
	if (!first) return "";
	if (spans.length === 1 && first[0] === 1 && first[1] === total)
		return say("allLines", { count: total });
	return say("linesAt", {
		at: spans
			.slice(0, 3)
			.map(([a, b]) => (a === b ? a : `${a}–${b}`))
			.join(say("listSep")),
	});
}

export interface FileHead {
	/** 第一个文件的路径 */
	path: string;
	title: string;
	/** 还有几个 */
	more: number;
	folder: boolean;
	/** 为什么读；没写就是它在哪个目录 */
	why: string;
	range: string;
}

/** 读文件和看代码的命令：拿文件名当标题；认不出文件的为空，照旧拿说明当标题 */
export function fileHead(
	name: string,
	args: Record<string, unknown>,
	result: ToolResultLike | undefined,
	intent: string | undefined,
): FileHead | null {
	if (name === "read") {
		const read = readPaper(args, result);
		if (!read.path) return null;
		return {
			path: read.path,
			title: fileTitle(read.path),
			more: 0,
			folder: read.folder,
			why: intent || dirOf(read.path),
			range: result && !read.error ? rangeOf([read]) : "",
		};
	}
	if (name !== "bash" || !looksOnly(args)) return null;
	const files = filesOfCmd(str(args.command) ?? "");
	const path = files[0];
	if (!path) return null;
	return {
		path,
		title: fileTitle(path),
		more: files.length - 1,
		folder: false,
		why: intent || dirOf(path),
		range: "",
	};
}
