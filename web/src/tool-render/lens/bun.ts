/**
 * `bun test`：`bun test v1.x`、`文件.test.ts:` 分组头、错误与调用栈在前、`(fail) 套件 > 用例 [0.1ms]` 在后，
 * 末尾 ` 5 pass` / ` 1 fail` / ` 1 skip` 与 `Ran 6 tests across 2 files.` 汇总。
 */
import { location, snippetText, splitLines, zeroCounts } from "./text";
import type { LensLocation, LensSnippet, TestCounts, TestsLens } from "./types";

const HEADER = /^bun test v\d/;
const RESULT = /^\((pass|fail|skip|todo)\) (.*?)(?: \[[\d.]+m?s\])?\s*$/;
const FILE_HEAD = /^\S.*\.(?:test|spec)\.[cm]?[jt]sx?:$/;
const TOTAL = /^\s*(\d+) (pass|fail|skip|todo)$/;
const RAN = /^Ran \d+ tests? across \d+ files?\./;
/** 调用栈帧：`at fn (/abs/x.test.ts:3:35)` 或 `at /abs/x.test.ts:3:35`。 */
const STACK = /^\s*at (?:.*?\()?([^\s()]+?):(\d+):(\d+)\)?\s*$/;

function frameOf(lines: readonly string[]): LensLocation | undefined {
	for (const l of lines) {
		const m = STACK.exec(l);
		if (m?.[1] && !m[1].includes("node_modules"))
			return location(m[1], m[2], m[3]);
	}
	return undefined;
}

export function parseBun(text: string): TestsLens | null {
	const lines = splitLines(text);
	let recognized = false;
	const seen = zeroCounts();
	const totals: Partial<Record<"pass" | "fail" | "skip" | "todo", number>> = {};
	const failures: LensSnippet[] = [];
	/** 上一个结果行 / 分组头之后的行：属于下一个结果行（bun 先打印错误再打印 `(fail)`）。 */
	let pending: string[] = [];
	for (const line of lines) {
		if (HEADER.test(line) || RAN.test(line)) {
			recognized = true;
			pending = [];
			continue;
		}
		if (FILE_HEAD.test(line)) {
			pending = [];
			continue;
		}
		const r = RESULT.exec(line);
		if (r) {
			recognized = true;
			if (r[1] === "pass") seen.passed++;
			else if (r[1] === "fail") {
				seen.failed++;
				failures.push({
					title: r[2] ?? "",
					location: frameOf(pending),
					text: snippetText([...pending, line]),
				});
			} else seen.skipped++;
			pending = [];
			continue;
		}
		const t = TOTAL.exec(line);
		if (t) {
			totals[t[2] as keyof typeof totals] = Number(t[1]);
			continue;
		}
		pending.push(line);
	}
	if (totals.pass !== undefined || totals.fail !== undefined) recognized = true;
	if (!recognized) return null;
	const summary: TestCounts | null =
		totals.pass !== undefined || totals.fail !== undefined
			? {
					passed: totals.pass ?? 0,
					failed: totals.fail ?? 0,
					skipped: (totals.skip ?? 0) + (totals.todo ?? 0),
				}
			: null;
	return { kind: "tests", format: "bun", summary, seen, failures };
}
