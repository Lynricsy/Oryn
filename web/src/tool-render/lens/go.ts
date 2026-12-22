/**
 * `go test`：`=== RUN` / `--- PASS|FAIL|SKIP: 名字 (0.00s)` 逐用例行（`-v` 才有通过的）、测试日志
 * （`-v` 时在 `=== RUN` 之后，否则缩进在 `--- FAIL` 之下）、包级 `ok  pkg 0.1s` / `FAIL pkg [build failed]`
 * 与 `# pkg` 之后的编译错误（`./x.go:3:2: undefined: y`）。Go 没有总数汇总行。
 */
import {
	dedent,
	indentOf,
	location,
	snippetText,
	splitLines,
	zeroCounts,
} from "./text";
import type { GoPackageResult, LensSnippet, TestsLens } from "./types";

const CASE = /^(\s*)--- (PASS|FAIL|SKIP): (\S+) \(([\d.]+s)\)\s*$/;
const RUN = /^=== (?:RUN|CONT|NAME)\s+(\S+)\s*$/;
const PAUSE = /^=== PAUSE\s/;
const PKG =
	/^(ok|FAIL)\s+(\S+)\s+(\(cached\)|[\d.]+s|\[.+\]|\[no test files\])(.*)$/;
const NO_TESTS = /^\?\s+(\S+)\s+\[no test files\]\s*$/;
const BUILD_HEAD = /^# (\S+)/;
const COMPILE = /^(\S+\.go):(\d+):(\d+): (.+)$/;
/** 测试日志里的位置：`    calc_test.go:16: 信息`。 */
const LOG_WHERE = /^\s*(\S+\.go):(\d+): /;

export function parseGoTest(text: string): TestsLens | null {
	const lines = splitLines(text);
	let recognized = false;
	const seen = zeroCounts();
	const packages: GoPackageResult[] = [];
	const output = new Map<string, string[]>();
	const failed: { name: string; line: string }[] = [];
	const compile: LensSnippet[] = [];
	let current: string | null = null;
	let after: { name: string; indent: number } | null = null;
	let building = false;
	const push = (name: string, line: string) => {
		const list = output.get(name);
		if (list) list.push(line);
		else output.set(name, [line]);
	};
	for (const line of lines) {
		const c = CASE.exec(line);
		if (c) {
			recognized = true;
			building = false;
			const name = c[3] ?? "";
			if (c[2] === "PASS") seen.passed++;
			else if (c[2] === "SKIP") seen.skipped++;
			else {
				seen.failed++;
				failed.push({ name, line: line.trim() });
			}
			after = { name, indent: indentOf(line) };
			continue;
		}
		const run = RUN.exec(line);
		if (run) {
			recognized = true;
			building = false;
			current = run[1] ?? null;
			after = null;
			continue;
		}
		if (PAUSE.test(line)) continue;
		const pkg = PKG.exec(line);
		if (pkg) {
			recognized = true;
			building = false;
			packages.push({
				name: pkg[2] ?? "",
				ok: pkg[1] === "ok",
				note: `${pkg[3] ?? ""}${pkg[4] ?? ""}`.trim(),
			});
			current = null;
			after = null;
			continue;
		}
		if (NO_TESTS.test(line)) continue;
		if (line === "PASS" || line === "FAIL") {
			current = null;
			after = null;
			continue;
		}
		if (BUILD_HEAD.test(line)) {
			building = true;
			continue;
		}
		const ce = building ? COMPILE.exec(line) : null;
		if (ce) {
			compile.push({
				title: ce[4] ?? "",
				location: location(ce[1] ?? "", ce[2], ce[3]),
				text: line,
			});
			continue;
		}
		if (after && line.trim() && indentOf(line) > after.indent) {
			push(after.name, line);
			continue;
		}
		after = null;
		if (current && line.trim()) push(current, line);
	}
	if (!recognized) return null;
	const failures: LensSnippet[] = [...compile];
	for (const f of failed) {
		const own = output.get(f.name) ?? [];
		// 父用例只是因为子用例失败才失败（自己没有日志）：失败片段在子用例里，不重复列
		if (own.length === 0 && failed.some((o) => o.name.startsWith(`${f.name}/`)))
			continue;
		const where = own.map((l) => LOG_WHERE.exec(l)).find((m) => m);
		failures.push({
			title: f.name,
			// 日志里只有文件名、不知道包目录：位置只作显示，不可点
			location: where
				? { ...location(where[1] ?? "", where[2]), unresolved: true }
				: undefined,
			text: snippetText([f.line, ...dedent(own)]),
		});
	}
	return {
		kind: "tests",
		format: "go",
		summary: null,
		seen,
		failures,
		packages,
	};
}
