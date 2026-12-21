/**
 * Vitest 默认报告器：`RUN  v3.2.4 /root`、逐文件 `✓` / `❯` 行、` FAIL  文件 > 套件 > 用例` 失败块与
 * `Tests  1 failed | 5 passed (6)` 汇总行。
 */
import { countOf, location, snippetText, splitLines, zeroCounts } from "./text";
import type { LensSnippet, TestCounts, TestsLens } from "./types";

const RUN_LINE = /^\s*RUN\s+v\d+\.\d+\S*\s+(\S.*?)\s*$/;
const TESTS_LINE = /^\s*Tests\s+(.*\b(?:passed|failed|skipped|todo)\b.*)$/;
const FILES_LINE = /^\s*Test Files\s+.*\b(?:passed|failed|skipped)\b/;
const FAIL_HEAD = /^ FAIL\s+(\S.*?)\s*$/;
/** 失败块之间、失败区前后的分隔线（`⎯⎯⎯⎯ Failed Tests 1 ⎯⎯⎯⎯`、`⎯⎯⎯[1/2]⎯`）。 */
const SEPARATOR = /^⎯{3,}/;
const FRAME = /^\s*❯\s+(\S+?):(\d+):(\d+)\s*$/;
/** 逐用例的结果行（`   ✓ adds 2ms`、`   × adds tax 4ms`、`   ↓ rounds`）；文件行带 `(N tests…)`，不算。 */
const CASE_LINE = /^\s+([✓×↓])\s+(?!.*\(\d+ tests?\b)/;
const FILE_LINE = /^ (?:✓|❯|×) \S+\.(?:test|spec)\.[cm]?[jt]sx?\b/;

export function parseVitest(text: string): TestsLens | null {
	const lines = splitLines(text);
	let root: string | undefined;
	let summary: TestCounts | null = null;
	let recognized = false;
	const seen = zeroCounts();
	const failures: LensSnippet[] = [];
	let block: { title: string; lines: string[] } | null = null;
	const close = () => {
		if (!block) return;
		const frame = block.lines.map((l) => FRAME.exec(l)).find((m) => m);
		failures.push({
			title: block.title,
			location: frame
				? location(frame[1] ?? "", frame[2], frame[3])
				: undefined,
			text: snippetText(block.lines),
		});
		block = null;
	};
	for (const line of lines) {
		const run = RUN_LINE.exec(line);
		if (run) {
			recognized = true;
			if (run[1]?.startsWith("/")) root = run[1];
			continue;
		}
		const head = FAIL_HEAD.exec(line);
		if (head) {
			close();
			recognized = true;
			block = { title: head[1] ?? "", lines: [line] };
			continue;
		}
		if (SEPARATOR.test(line)) {
			close();
			continue;
		}
		const tests = TESTS_LINE.exec(line);
		if (tests) {
			close();
			recognized = true;
			const s = tests[1] ?? "";
			summary = {
				passed: countOf(s, /passed/),
				failed: countOf(s, /failed/),
				skipped: countOf(s, /skipped|todo/),
			};
			continue;
		}
		if (FILES_LINE.test(line) || FILE_LINE.test(line)) recognized = true;
		if (block) {
			block.lines.push(line);
			continue;
		}
		const c = CASE_LINE.exec(line);
		if (c)
			if (c[1] === "✓") seen.passed++;
			else if (c[1] === "×") seen.failed++;
			else seen.skipped++;
	}
	close();
	if (!recognized) return null;
	// 失败块是逐个用例的：比逐用例行（默认报告器只列失败的）更全
	seen.failed = Math.max(seen.failed, failures.length);
	return { kind: "tests", format: "vitest", summary, seen, failures, root };
}
