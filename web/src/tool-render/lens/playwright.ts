/**
 * Playwright 的 list / line 报告：逐条 `✘  16 [项目] › 文件:行:列 › 标题 (1.2s)`，末尾每条失败一块
 * `  1) [项目] › 文件:行:列 › 标题 ───`，最后是 `  2 failed`、`  5 passed (1.0m)` 这几行汇总。
 */
import { location, snippetText, splitLines, zeroCounts } from "./text";
import type { LensSnippet, TestCounts, TestsLens } from "./types";

const WHAT =
	"(?:\\[[^\\]]+\\] › )?(\\S+\\.[cm]?[jt]sx?):(\\d+)(?::(\\d+))? › (.+?)";
const CASE = new RegExp(
	`^\\s*([✓✔✘x×-])\\s+\\d+ ${WHAT}(?: \\([\\d.]+m?[smh]\\))?$`,
);
const BLOCK = new RegExp(`^ {2}\\d+\\) ${WHAT}[ ─]*$`);
const LISTED = new RegExp(`^ {4}${WHAT}[ ─]*$`);
/** 哪个浏览器项目的哪条用例：同一条在别的项目上重试过了，不等于这里也过了 */
const keyOf = (line: string, file = "", l = "", title = "") =>
	`${/\[[^\]]+\] › /.exec(line)?.[0] ?? ""}${file}:${l} ${title}`;
const TOTAL =
	/^ {2}(\d+) (passed|failed|flaky|skipped|interrupted)(?: \([\d.]+m?[smh]\))?$/;
/** 只剩汇总时（前面被筛掉了）认带用时的这一行：别的运行器不这么写 */
const TIMED = /^ {2}\d+ passed \([\d.]+m?[smh]\)$/;

export function parsePlaywright(text: string): TestsLens | null {
	const seen = zeroCounts();
	let summary: TestCounts | null = null;
	let recognized = false;
	const blocks: LensSnippet[] = [];
	const keys = new Map<LensSnippet, string>();
	const marked = new Map<string, LensSnippet>();
	/** 汇总里「N flaky」下面列的：重试后过了，不算没过 */
	const passedLater = new Set<string>();
	let inFlaky = false;
	let open: { head: LensSnippet; lines: string[] } | null = null;
	const close = () => {
		if (open) {
			open.head.text = snippetText(open.lines);
			blocks.push(open.head);
		}
		open = null;
	};
	for (const line of splitLines(text)) {
		const total = TOTAL.exec(line);
		if (total) {
			close();
			inFlaky = total[2] === "flaky";
			recognized ||= TIMED.test(line);
			summary ??= zeroCounts();
			const n = Number(total[1]);
			if (total[2] === "skipped") summary.skipped += n;
			else if (total[2] === "failed" || total[2] === "interrupted")
				summary.failed += n;
			// 重试后过了的算过
			else summary.passed += n;
			continue;
		}
		const block = BLOCK.exec(line);
		if (block) {
			close();
			recognized = true;
			open = {
				head: {
					title: block[4] ?? "",
					location: location(block[1] ?? "", block[2], block[3]),
					text: "",
				},
				lines: [],
			};
			keys.set(open.head, keyOf(line, block[1], block[2], block[4]));
			continue;
		}
		const one = CASE.exec(line);
		if (one) {
			recognized = true;
			const [, sign, file = "", l, c, title = ""] = one;
			if (sign === "✓" || sign === "✔") seen.passed++;
			else if (sign === "-") seen.skipped++;
			else {
				seen.failed++;
				const key = keyOf(line, file, l, title);
				const snippet = { title, location: location(file, l, c), text: "" };
				marked.set(key, snippet);
				keys.set(snippet, key);
			}
			continue;
		}
		const later = inFlaky ? LISTED.exec(line) : null;
		if (later) passedLater.add(keyOf(line, later[1], later[2], later[4]));
		if (open) (open as { lines: string[] }).lines.push(line);
	}
	close();
	if (!recognized) return null;
	return {
		kind: "tests",
		format: "playwright",
		summary,
		seen,
		failures:
			(summary as TestCounts | null)?.failed === 0
				? []
				: (blocks.length > 0 ? blocks : [...marked.values()]).filter(
						(f) => !passedLater.has(keys.get(f) ?? ""),
					),
	};
}
