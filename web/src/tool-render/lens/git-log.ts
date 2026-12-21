/**
 * `git log`：默认（medium）格式 `commit <hash> (refs)` + `Author:` / `Date:` + 缩进四格的提交说明；
 * `--oneline` 格式（`abc1234 (HEAD -> main) 标题`，可带 `--graph` 的前缀）与普通文本难以区分，
 * 只在命令第一个词是 `git` 时才认。
 */
import { splitLines } from "./text";
import type { GitCommit, GitLogLens } from "./types";

const COMMIT = /^(?:[*|\\/ ]+ )?commit ([0-9a-f]{7,64})(?: \((.+)\))?\s*$/;
const AUTHOR = /^(?:[|\\/ ]+)?Author:\s+(.+?)\s*$/;
const DATE = /^(?:[|\\/ ]+)?(?:Author|Commit)?Date:\s+(.+?)\s*$/;
const BODY = /^(?:[|\\/ ]+)? {4}(.*)$/;
const ONELINE = /^(?:[*|\\/ ]+ )?([0-9a-f]{7,40}) (?:\((.+?)\) )?(.*)$/;
const GRAPH_ONLY = /^[*|\\/ _.-]+$/;

function refsOf(raw: string | undefined): string[] {
	return raw ? raw.split(", ").map((r) => r.trim()) : [];
}

function parseMedium(lines: readonly string[]): GitLogLens | null {
	const commits: GitCommit[] = [];
	let cur: GitCommit | null = null;
	let authored = false;
	for (const line of lines) {
		const c = COMMIT.exec(line);
		if (c) {
			cur = { hash: c[1] ?? "", refs: refsOf(c[2]), subject: "" };
			commits.push(cur);
			continue;
		}
		if (!cur) continue;
		const a = AUTHOR.exec(line);
		if (a && cur.author === undefined) {
			cur.author = a[1];
			authored = true;
			continue;
		}
		const d = DATE.exec(line);
		if (d && cur.date === undefined) {
			cur.date = d[1];
			continue;
		}
		const b = BODY.exec(line);
		if (b && !cur.subject && b[1]?.trim()) cur.subject = b[1].trim();
	}
	return authored ? { kind: "git-log", commits } : null;
}

function parseOneline(
	lines: readonly string[],
	hint: string | null,
): GitLogLens | null {
	if (hint !== "git") return null;
	const commits: GitCommit[] = [];
	for (const line of lines) {
		if (!line.trim() || GRAPH_ONLY.test(line)) continue;
		const m = ONELINE.exec(line);
		if (!m) return null;
		commits.push({ hash: m[1] ?? "", refs: refsOf(m[2]), subject: m[3] ?? "" });
	}
	return commits.length > 0 ? { kind: "git-log", commits } : null;
}

export function parseGitLog(
	text: string,
	hint: string | null,
): GitLogLens | null {
	const lines = splitLines(text);
	return parseMedium(lines) ?? parseOneline(lines, hint);
}
