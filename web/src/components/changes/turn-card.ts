/**
 * 本轮改动卡的数据：把首尾快照的净改动与编辑工具的记录合成一份文件清单。
 *
 * 快照能用时文件与行数只认快照（撤回动的也是这些）；编辑记录只用来认出哪些是 agent 用工具改的、先列哪几个。
 * 快照还没拍完或拿不到时按记录列，不写行数：同一个文件多次编辑累加不等于最后的差别。
 */
import {
	newFileDiff,
	type RunChanges,
	type RunFile,
	runFileAbsPath,
} from "../../lib/run-changes";
import type { GitFileChange } from "./git";
import type { SnapshotRepo } from "./turn-snapshot";
import { fileKey } from "./turn-undo";

export interface CardFile {
	/** 见 `fileKey` */
	key: string;
	repo?: SnapshotRepo;
	/** 仓库内路径；只有记录时是显示用路径 */
	path: string;
	/** 快照里的净改动；只有编辑记录时没有 */
	change?: GitFileChange;
	/** 编辑工具的记录；命令、子 agent 改的没有 */
	run?: RunFile;
}

/** 关联仓库挂在 `~/workspace/linked/<挂载名>/` 下 */
const LINKED = /\/workspace\/linked\/([^/]+)\/(.+)$/;

/** 记录里的这个路径，是不是仓库里的 `path`。 */
function samePath(
	run: string,
	mount: string | undefined,
	path: string,
	cwd: string | undefined,
): boolean {
	const abs = runFileAbsPath(run, cwd);
	const linked = LINKED.exec(abs);
	if (mount || linked) return linked?.[1] === mount && linked?.[2] === path;
	if (!cwd || !abs.startsWith(`${cwd}/`))
		return abs === path || abs.endsWith(`/${path}`);
	// 工作目录是仓库根，或者仓库里的子目录
	const rel = abs.slice(cwd.length + 1);
	return (
		rel === path ||
		(path.endsWith(`/${rel}`) &&
			cwd.endsWith(`/${path.slice(0, -rel.length - 1)}`))
	);
}

/** 记录里改了多少行，只用来排先后。 */
function weight(f: RunFile): number {
	let n = 0;
	for (const c of f.changes) {
		const diff =
			c.diff ?? (c.content === undefined ? "" : newFileDiff(c.content));
		for (const line of diff.split("\n"))
			if (/^[+-](?![+-]{2} )/.test(line)) n++;
	}
	return n;
}

function byRecord(run: RunChanges): RunFile[] {
	return [...run.files].sort((a, b) => weight(b) - weight(a));
}

/** 只有编辑记录时的清单。 */
export function recordedFiles(run: RunChanges): CardFile[] {
	return byRecord(run).map((f) => ({
		key: fileKey(undefined, f.path),
		path: f.path,
		run: f,
	}));
}

/**
 * 快照的清单：有编辑记录的在前，顺序与只有记录时相同（快照晚到，行不跳）；其余按改动行数排，二进制最后。
 */
export function snapshotFiles(
	repos: readonly SnapshotRepo[],
	run: RunChanges,
	cwd: string | undefined,
): CardFile[] {
	const order = byRecord(run);
	const known: CardFile[] = [];
	const rest: CardFile[] = [];
	for (const repo of repos)
		for (const change of repo.files ?? []) {
			const hit = order.find((f) =>
				[change.path, change.oldPath].some(
					(p) => p !== undefined && samePath(f.path, repo.mount, p, cwd),
				),
			);
			(hit ? known : rest).push({
				key: fileKey(repo.mount, change.path),
				repo,
				path: change.path,
				change,
				...(hit ? { run: hit } : {}),
			});
		}
	const rank = (f: CardFile) => order.indexOf(f.run as RunFile);
	const lines = ({ change: c }: CardFile) =>
		c?.binary ? -1 : (c?.additions ?? 0) + (c?.deletions ?? 0);
	known.sort((a, b) => rank(a) - rank(b));
	rest.sort((a, b) => lines(b) - lines(a));
	return [...known, ...rest];
}

export function totals(files: readonly CardFile[]): {
	add: number;
	del: number;
} {
	let add = 0;
	let del = 0;
	for (const { change } of files) {
		add += change?.additions ?? 0;
		del += change?.deletions ?? 0;
	}
	return { add, del };
}

/** 先列几个：4 个以内全列，再多先列 3 个。 */
export function firstShown(count: number): number {
	return count <= 4 ? count : 3;
}

/** 卡片里最多展开几个，其余到回看里看。 */
export const CARD_MAX_ROWS = 8;
