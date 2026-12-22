/**
 * pytest：`=== test session starts ===`、`rootdir:`、进度行（`tests/x.py F.s. [ 80%]` 或 `-v` 的
 * `tests/x.py::t PASSED`）、`=== FAILURES ===` 区里 `___ 用例 ___` 分块，末尾
 * `=== 2 failed, 2 passed, 1 skipped in 0.03s ===` 汇总。
 */
import { countOf, location, snippetText, splitLines, zeroCounts } from "./text";
import type { LensSnippet, TestCounts, TestsLens } from "./types";

const SESSION = /^=+ test session starts =+$/;
const ROOTDIR = /^rootdir: ([^,]+)/;
/** `=== 标题 ===` 分区行。 */
const SECTION = /^=+ (.+?) =+$/;
const FINAL =
	/\b(?:passed|failed|errors?|skipped|xfailed|xpassed|deselected|no tests ran)\b.* in [\d.]+s/;
const BLOCK_HEAD = /^_{3,} (.+?) _{3,}$/;
const PROGRESS = /^(\S+\.py) ([.FEsxX]+)\s*(?:\[\s*\d+%\])?$/;
const VERBOSE = /^(\S+\.py::\S+) (PASSED|FAILED|ERROR|SKIPPED|XFAIL|XPASS)\b/;
const SHORT = /^(FAILED|ERROR) (\S+?\.py)(?:::(\S+))?(?: - (.*))?$/;
/** 失败块末尾的出错位置：`tests/x.py:7: AssertionError`。 */
const WHERE = /^(\S+\.py):(\d+): /;

export function parsePytest(text: string): TestsLens | null {
	const lines = splitLines(text);
	let recognized = false;
	let root: string | undefined;
	let summary: TestCounts | null = null;
	const seen = zeroCounts();
	const failures: LensSnippet[] = [];
	const short: LensSnippet[] = [];
	let section = "";
	let block: { title: string; lines: string[] } | null = null;
	const close = () => {
		if (!block) return;
		let where: RegExpExecArray | null = null;
		for (const l of block.lines) where = WHERE.exec(l) ?? where;
		failures.push({
			title: block.title,
			location: where ? location(where[1] ?? "", where[2]) : undefined,
			text: snippetText(block.lines),
		});
		block = null;
	};
	for (const line of lines) {
		if (SESSION.test(line)) {
			recognized = true;
			continue;
		}
		const sec = SECTION.exec(line);
		if (sec) {
			close();
			section = sec[1] ?? "";
			if (FINAL.test(section)) {
				recognized = true;
				summary = {
					passed: countOf(section, /passed|xpassed/),
					failed: countOf(section, /failed|errors?/),
					skipped: countOf(section, /skipped|xfailed/),
				};
			}
			continue;
		}
		const rd = ROOTDIR.exec(line);
		if (rd) {
			root = rd[1]?.trim();
			continue;
		}
		if (section === "FAILURES" || section === "ERRORS") {
			const head = BLOCK_HEAD.exec(line);
			if (head) {
				close();
				block = { title: head[1] ?? "", lines: [] };
			} else block?.lines.push(line);
			continue;
		}
		const p = PROGRESS.exec(line);
		if (p) {
			for (const ch of p[2] ?? "")
				if (ch === "." || ch === "X") seen.passed++;
				else if (ch === "F" || ch === "E") seen.failed++;
				else seen.skipped++;
			continue;
		}
		const v = VERBOSE.exec(line);
		if (v) {
			recognized = true;
			if (v[2] === "PASSED" || v[2] === "XPASS") seen.passed++;
			else if (v[2] === "FAILED" || v[2] === "ERROR") seen.failed++;
			else seen.skipped++;
			continue;
		}
		const s = SHORT.exec(line);
		if (s) {
			recognized = true;
			short.push({
				title: s[3] ? `${s[2]}::${s[3]}` : (s[2] ?? ""),
				location: location(s[2] ?? ""),
				text: line,
			});
		}
	}
	close();
	if (!recognized) return null;
	// 没有 FAILURES 区（`--tb=no`、被截掉）时，用简要汇总里的 FAILED 行作片段
	return {
		kind: "tests",
		format: "pytest",
		summary,
		seen,
		failures: failures.length > 0 ? failures : short,
		root,
	};
}
