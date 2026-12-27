/**
 * 文件树的 Git 标记（T14）：当前根所在仓库的未提交改动（`scope=uncommitted`、轻量状态、`bg`，不唤醒 orb），
 * 标出已改 / 新增 / 未跟踪 / 冲突；目录只标「里面有改动」。只看 Git，不含编辑器未保存的草稿（那是另一种标记）。
 * 根不在仓库里、orb 未就绪或请求失败时没有标记。
 */
import { useEffect, useState } from "react";
import { isWithin, joinPath, parentPath } from "../../lib/file-source";
import {
	type GitFileChange,
	type GitStatus,
	getGitStatus,
} from "../changes/git";

export type GitMark = "modified" | "added" | "untracked" | "conflicted";

export interface GitMarks {
	/** 绝对路径 → 标记 */
	files: ReadonlyMap<string, GitMark>;
	/** 含有改动的目录（绝对路径，不含仓库根） */
	dirs: ReadonlyMap<string, number>;
}

/** 文件树只分四类：重命名 / 类型变化算已改，复制算新增；已删除的文件不在树上。 */
const MARK: Partial<Record<GitFileChange["status"], GitMark>> = {
	modified: "modified",
	renamed: "modified",
	typechange: "modified",
	added: "added",
	copied: "added",
	untracked: "untracked",
	conflicted: "conflicted",
};

/** 每类标记借用的状态字母 / 色调（与改动面板一致）。 */
export const MARK_STATUS: Record<GitMark, GitFileChange["status"]> = {
	modified: "modified",
	added: "added",
	untracked: "untracked",
	conflicted: "conflicted",
};

export function gitMarksOf(status: GitStatus): GitMarks | null {
	const root = status.root;
	if (!status.repo || !root) return null;
	const files = new Map<string, GitMark>();
	const dirs = new Map<string, number>();
	for (const f of status.files) {
		const mark = MARK[f.status];
		if (!mark) continue;
		const abs = joinPath(root, f.path);
		files.set(abs, mark);
		for (
			let p = parentPath(abs);
			p !== root && p !== "" && isWithin(p, root);
			p = parentPath(p)
		)
			dirs.set(p, (dirs.get(p) ?? 0) + 1);
	}
	return { files, dirs };
}

/** 拉取 `rootPath` 所在仓库的标记；`repo` 为 null（非 orb 来源、停机预览）时不请求。`tick` 变化时重拉。 */
export function useGitMarks(
	repo: { orbId: string; threadId: string } | null,
	rootPath: string | undefined,
	tick: number,
): GitMarks | null {
	const key =
		repo && rootPath ? `${repo.orbId}|${repo.threadId}|${rootPath}` : null;
	const [got, setGot] = useState<{
		key: string;
		marks: GitMarks | null;
	} | null>(null);
	// biome-ignore lint/correctness/useExhaustiveDependencies: key 涵盖 repo 与 rootPath；tick 触发重拉
	useEffect(() => {
		if (!repo || !rootPath || !key) return;
		const ctl = new AbortController();
		getGitStatus(
			{
				orbId: repo.orbId,
				threadId: repo.threadId,
				root: rootPath,
				scope: { scope: "uncommitted" },
			},
			true,
			ctl.signal,
			true,
		).then(
			(s) => setGot({ key, marks: gitMarksOf(s) }),
			() => {
				// 标记只是辅助信息：失败时保留上一次的
			},
		);
		return () => ctl.abort();
	}, [key, tick]);
	return got?.key === key ? got.marks : null;
}
