/**
 * 本轮改动回看（T02 第一阶段）的纯数据：把一个回合里全部工具调用的事实（`tool-render/facts.ts`）按文件聚合，
 * 每个文件保留按调用顺序排列的逐次改动（调用 id、工具、操作、diff、首个改动行）。
 *
 * - 回合由调用方给出（整轮折叠插槽的 `fold.calls`，即转录活动分支上的这一轮），这里不按时间猜回合。
 * - 只看文件是否实际改动（facts 的 `changes`），不看整次调用的状态：部分操作被拒、其余已落地的编辑（Core 返回
 *   `isError: true`）里已落地的文件照常计入并带 `rejected`；整次失败、中断、仍在跑、悬挂的调用没有 `changes`，自然不算。
 * - 数据全部来自已存的转录：之后 agent 再改同一文件，这一轮的记录不变；orb 停机时也能看。
 * - 只含工具记录的编辑（edit / apply_patch / write）；bash 等命令改的文件不在其中，也不报净增删行数
 *   （同一文件多次改动的 diff 不能相加）。新建文件的 write 没有 diff，另带写入的全文（`content`）。
 *
 * `toolPatchModel` 把 Core 的带行号 diff（`+57|…`、`-57|…`、` 55|…`）映射成 `PatchView` / `patchSelection` 用的
 * 原始补丁行与新旧行号（与 `components/changes/FileDiff.tsx` 的 `patchLines` 同一套数据），供精确引用（T03）；
 * `runQuoteTarget` 按文件实际所在的仓库给出引用里的仓库名与仓库内路径（与审阅区同一套 `reviewRepoLabel`）。
 */
import {
	type PatchLine,
	patchLines,
	patchRawLines,
} from "../components/changes/FileDiff";
import { reviewRepoLabel } from "../state/review-drafts";
import type { ToolFacts } from "../tool-render/facts";
import { joinPath } from "./file-source";

/** 一个文件在本轮里的一次改动。 */
export interface RunChange {
	/** 产生这次改动的工具调用 id。 */
	callId: string;
	/** 真实工具名（`edit` / `apply_patch` / `write`）。 */
	tool: string;
	/** 见 `ToolFileChange.op`。 */
	op: string | null;
	/** 移动前的路径（只有移动时才有）。 */
	from?: string;
	/** 同一文件里被拒绝的操作说明（部分成功：diff 只含已落地的部分）。 */
	rejected?: string;
	/** 工具记录的 diff；没有时为 null（如新建文件的 write）。 */
	diff: string | null;
	/** 新建文件的 write 写入的全文（见 `ToolFileChange.content`）。 */
	content?: string;
	firstChangedLine: number | null;
}

/** 本轮改过的一个文件及其逐次改动（按调用顺序）。 */
export interface RunFile {
	/** 显示用路径：在线程工作目录下的写成相对路径。 */
	path: string;
	changes: RunChange[];
}

export interface RunChanges {
	/** 按首次改动的顺序。 */
	files: RunFile[];
	/** 改动次数：各文件逐次改动的总数（一次多文件 edit 改了 3 个文件算 3 次）。 */
	edits: number;
	/** 内容签名：调用、文件与 diff 都相同时相同（进行中的回合据此判断要不要刷新已打开的回看）。 */
	sig: string;
}

/** 路径写法统一：工作目录下的绝对路径改成相对路径（同一文件可能一次以相对、一次以绝对路径出现）。 */
export function displayPath(path: string, cwd: string | undefined): string {
	if (!cwd) return path;
	const root = cwd.endsWith("/") ? cwd : `${cwd}/`;
	return path.startsWith(root) ? path.slice(root.length) : path;
}

/** 打开文件用的绝对路径：相对路径按线程工作目录补全。 */
export function runFileAbsPath(path: string, cwd: string | undefined): string {
	return path.startsWith("/") || !cwd ? path : joinPath(cwd, path);
}

/**
 * 聚合一个回合的改动。`calls` 与 `facts` 一一对应（折叠插槽给的 `fold.calls` 与 `facts`）。
 */
export function collectRunChanges(
	calls: readonly { id: string }[],
	facts: readonly ToolFacts[],
	cwd?: string,
): RunChanges {
	const byPath = new Map<string, RunFile>();
	const files: RunFile[] = [];
	const sig: string[] = [];
	let edits = 0;
	facts.forEach((f, i) => {
		const callId = calls[i]?.id;
		if (!callId || !f.changes) return;
		for (const c of f.changes) {
			const path = displayPath(c.path, cwd);
			let file = byPath.get(path);
			if (!file) {
				file = { path, changes: [] };
				byPath.set(path, file);
				files.push(file);
			}
			file.changes.push({
				callId,
				tool: f.tool,
				op: c.op,
				...(c.from ? { from: displayPath(c.from, cwd) } : {}),
				...(c.rejected ? { rejected: c.rejected } : {}),
				diff: c.diff,
				...(c.content !== undefined ? { content: c.content } : {}),
				firstChangedLine: c.firstChangedLine,
			});
			edits++;
			sig.push(`${callId}\0${path}\0${c.op ?? ""}\0${c.diff?.length ?? -1}`);
		}
	});
	return { files, edits, sig: sig.join("\n") };
}

/** 新建文件的全文写成全是新增行的带行号 diff（同 Core 的格式）；末尾换行不另算一行。 */
export function newFileDiff(content: string): string {
	return content
		.replace(/\r?\n$/, "")
		.split(/\r?\n/)
		.map((line, i) => `+${i + 1}|${line}`)
		.join("\n");
}

/** Core 带行号 diff 的一行：前缀、行号（删除 / 上下文行为旧行号，新增行为新行号）、内容。 */
const NUMBERED_RE = /^([+\- ])\s*(\d+)\|(.*)$/s;
const HUNK_RE = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/;

/**
 * 工具 diff → 原始补丁行（去掉行号前缀，`+x` / `-x` / ` x`）与逐行的新旧行号，与 `diffRows(diff)` 的行一一对应。
 * 不是带行号格式（如 apply_patch 给的 unified diff）时按 unified 补丁解析。
 *
 * 带行号的内容行另给 `at`（这一行之前两侧的下一行行号）：Core 的编号 diff 通常没有 `@@` 头，选区只含一侧的行时
 * `patchSelection` 靠它写出另一侧的插入点（没有头时从文件开头起两侧行号之差为 0，跳过的区段两侧同步前进）。
 */
export function toolPatchModel(diff: string): {
	raw: string[];
	lines: PatchLine[];
} {
	const rows = patchRawLines(diff);
	if (!rows.some((r) => NUMBERED_RE.test(r)))
		return { raw: rows, lines: patchLines(rows) };
	const raw: string[] = [];
	const lines: PatchLine[] = [];
	// 新旧行号之差：上下文行只写旧行号，新行号 = 旧行号 + 之前的增删差
	let delta = 0;
	let hunk: number | undefined;
	rows.forEach((row, i) => {
		const h = HUNK_RE.exec(row);
		if (h) {
			hunk = i;
			delta = Number(h[2]) - Number(h[1]);
			raw.push(row);
			lines.push({ kind: "hunk", hunk });
			return;
		}
		const m = NUMBERED_RE.exec(row);
		if (!m) {
			raw.push(row);
			lines.push(
				row.startsWith("\\") ? { kind: "note", hunk } : { kind: "meta" },
			);
			return;
		}
		const [, sign = " ", num = "0", text = ""] = m;
		const n = Number(num);
		raw.push(`${sign}${text}`);
		if (sign === "+") {
			lines.push({ kind: "add", new: n, hunk, at: { old: n - delta, new: n } });
			delta++;
		} else if (sign === "-") {
			lines.push({ kind: "del", old: n, hunk, at: { old: n, new: n + delta } });
			delta--;
		} else
			lines.push({
				kind: "context",
				old: n,
				new: n + delta,
				hunk,
				at: { old: n, new: n + delta },
			});
	});
	return { raw, lines };
}

/** 引用所需的仓库信息：线程工作目录、关联仓库的挂载名、改动面板里手动选定的目录（绝对路径）。 */
export interface RunRepoContext {
	cwd?: string;
	mounts?: readonly string[];
	root?: string;
}

/** `path` 在目录 `dir` 下时返回相对路径，否则 null。 */
function under(path: string, dir: string): string | null {
	const prefix = dir.endsWith("/") ? dir : `${dir}/`;
	return path.startsWith(prefix) ? path.slice(prefix.length) : null;
}

/**
 * 回看里一个文件的引用位置：仓库显示名与仓库内路径，口径与审阅区一致（`reviewRepoLabel`）——
 * 关联仓库（`~/workspace/linked/<挂载名>/` 下）用挂载名，手动选定目录下的写「目录 <root>」，线程工作目录下的为「主仓库」；
 * 都不在时按所在目录写「目录 <dir>」。
 */
export function runQuoteTarget(
	path: string,
	{ cwd, mounts = [], root }: RunRepoContext,
): { repo: string; path: string } {
	const abs = runFileAbsPath(path, cwd);
	// 不知道工作目录时的相对路径：相对 agent 的工作目录，即主仓库
	if (!abs.startsWith("/")) return { repo: reviewRepoLabel({}), path: abs };
	for (const mount of mounts) {
		const marker = `/workspace/linked/${mount}/`;
		const at = abs.indexOf(marker);
		if (at >= 0)
			return {
				repo: reviewRepoLabel({ mount }),
				path: abs.slice(at + marker.length),
			};
	}
	const inRoot = root && root !== cwd ? under(abs, root) : null;
	if (root && inRoot !== null)
		return { repo: reviewRepoLabel({ root }), path: inRoot };
	const inCwd = cwd ? under(abs, cwd) : null;
	if (inCwd !== null) return { repo: reviewRepoLabel({}), path: inCwd };
	const slash = abs.lastIndexOf("/");
	return {
		repo: reviewRepoLabel({ root: abs.slice(0, slash) || "/" }),
		path: abs.slice(slash + 1),
	};
}

/** 工具记录里这个文件前后加减的行数；没有记录 diff 时为 null。 */
export function runFileLines(
	file: RunFile,
): { add: number; del: number } | null {
	let known = false;
	let add = 0;
	let del = 0;
	for (const c of file.changes) {
		const diff =
			c.diff ?? (c.content !== undefined ? newFileDiff(c.content) : null);
		if (diff === null) continue;
		known = true;
		for (const { kind } of toolPatchModel(diff).lines) {
			if (kind === "add") add++;
			else if (kind === "del") del++;
		}
	}
	return known ? { add, del } : null;
}
