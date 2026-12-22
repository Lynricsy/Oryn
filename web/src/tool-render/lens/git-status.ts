/**
 * `git status`：长格式（`On branch main`、`Changes to be committed:` 等分区与制表符缩进的条目）与
 * 短格式（`## main...origin/main [ahead 1]` 头行与 `XY 路径` 条目）。没有 `##` 头行的短格式与普通文本难以
 * 区分，只在命令第一个词是 `git` 时才认。只认英文输出。
 */
import { splitLines } from "./text";
import type {
	GitArea,
	GitChange,
	GitStatusEntry,
	GitStatusLens,
} from "./types";

const ON_BRANCH = /^On branch (\S+)/;
const DETACHED = /^HEAD detached (?:at|from) (\S+)/;
const TRACKING =
	/^Your branch is (ahead of|behind|up to date with) '([^']+)'(?: by (\d+) commits?)?/;
const DIVERGED = /^Your branch and '([^']+)' have diverged/;
const DIVERGED_COUNTS = /^and have (\d+) and (\d+) different commits? each/;
const SECTIONS: Record<string, GitArea> = {
	"Changes to be committed:": "staged",
	"Changes not staged for commit:": "unstaged",
	"Untracked files:": "untracked",
	"Unmerged paths:": "unmerged",
};
const LONG_ENTRY =
	/^\t(?:(modified|new file|deleted|renamed|copied|typechange|both modified|both added|both deleted|added by us|added by them|deleted by us|deleted by them):\s+)?(.+?)\s*$/;
const LONG_CHANGE: Record<string, GitChange> = {
	modified: "modified",
	"new file": "added",
	deleted: "deleted",
	renamed: "renamed",
	copied: "copied",
	typechange: "typechange",
};
const SHORT_HEAD = /^## (.+)$/;
const SHORT_ENTRY = /^([ MADRCUT?!])([ MADRCUT?!]) (.+)$/;
const SHORT_CHANGE: Record<string, GitChange> = {
	M: "modified",
	A: "added",
	D: "deleted",
	R: "renamed",
	C: "copied",
	T: "typechange",
};

function splitRename(path: string): { path: string; from?: string } {
	const i = path.indexOf(" -> ");
	return i < 0 ? { path } : { from: path.slice(0, i), path: path.slice(i + 4) };
}

function parseLong(lines: readonly string[]): GitStatusLens | null {
	const lens: GitStatusLens = {
		kind: "git-status",
		branch: null,
		upstream: null,
		ahead: 0,
		behind: 0,
		entries: [],
	};
	let headSeen = false;
	let bodySeen = false;
	let area: GitArea | null = null;
	for (const line of lines) {
		const b = ON_BRANCH.exec(line) ?? DETACHED.exec(line);
		if (b) {
			headSeen = true;
			lens.branch = b[1] ?? null;
			continue;
		}
		const t = TRACKING.exec(line);
		if (t) {
			lens.upstream = t[2] ?? null;
			const n = Number(t[3] ?? 0);
			if (t[1] === "ahead of") lens.ahead = n;
			else if (t[1] === "behind") lens.behind = n;
			continue;
		}
		const d = DIVERGED.exec(line);
		if (d) {
			lens.upstream = d[1] ?? null;
			continue;
		}
		const dc = DIVERGED_COUNTS.exec(line);
		if (dc) {
			lens.ahead = Number(dc[1]);
			lens.behind = Number(dc[2]);
			continue;
		}
		const sec = SECTIONS[line.trim()];
		if (sec) {
			bodySeen = true;
			area = sec;
			continue;
		}
		if (/^nothing (?:to commit|added to commit)/.test(line)) {
			bodySeen = true;
			continue;
		}
		const e = area ? LONG_ENTRY.exec(line) : null;
		if (e && area) {
			const label = e[1];
			const change: GitChange =
				area === "untracked"
					? "untracked"
					: area === "unmerged"
						? "unmerged"
						: (LONG_CHANGE[label ?? ""] ?? "modified");
			lens.entries.push({ area, change, ...splitRename(e[2] ?? "") });
			continue;
		}
		// 分区之间的空行与 `  (use "git …")` 提示不结束分区；顶格文字结束
		if (line.trim() && !line.startsWith(" ")) area = null;
	}
	return headSeen && bodySeen ? lens : null;
}

function shortEntries(x: string, y: string, raw: string): GitStatusEntry[] {
	if (x === "!" && y === "!") return [];
	const p = splitRename(raw);
	if (x === "?" && y === "?")
		return [{ area: "untracked", change: "untracked", ...p }];
	if (x === "U" || y === "U" || (x === y && (x === "A" || x === "D")))
		return [{ area: "unmerged", change: "unmerged", ...p }];
	const out: GitStatusEntry[] = [];
	const staged = SHORT_CHANGE[x];
	if (staged) out.push({ area: "staged", change: staged, ...p });
	const unstaged = SHORT_CHANGE[y];
	// 改名后又在工作区修改（`RM`）：未暂存的那份就是新路径
	if (unstaged) out.push({ area: "unstaged", change: unstaged, path: p.path });
	return out;
}

function parseShort(
	lines: readonly string[],
	hint: string | null,
): GitStatusLens | null {
	const body = lines.filter((l) => l.trim());
	const head = SHORT_HEAD.exec(body[0] ?? "");
	// 单独的「## Summary」也可能只是 Markdown 标题。
	if (hint !== "git" && (!head || body.length === 1)) return null;
	const lens: GitStatusLens = {
		kind: "git-status",
		branch: null,
		upstream: null,
		ahead: 0,
		behind: 0,
		entries: [],
	};
	if (head) {
		const info = head[1] ?? "";
		const m =
			/^(?:No commits yet on )?(\S+?)(?:\.\.\.(\S+))?(?: \[(.+)\])?$/.exec(
				info,
			);
		lens.branch = m?.[1] ?? info;
		lens.upstream = m?.[2] ?? null;
		lens.ahead = Number(/ahead (\d+)/.exec(m?.[3] ?? "")?.[1] ?? 0);
		lens.behind = Number(/behind (\d+)/.exec(m?.[3] ?? "")?.[1] ?? 0);
	}
	const entries = head ? body.slice(1) : body;
	if (!head && entries.length === 0) return null;
	for (const line of entries) {
		const e = SHORT_ENTRY.exec(line);
		if (!e) return null;
		lens.entries.push(...shortEntries(e[1] ?? " ", e[2] ?? " ", e[3] ?? ""));
	}
	return lens;
}

export function parseGitStatus(
	text: string,
	hint: string | null,
): GitStatusLens | null {
	const lines = splitLines(text);
	return parseLong(lines) ?? parseShort(lines, hint);
}
