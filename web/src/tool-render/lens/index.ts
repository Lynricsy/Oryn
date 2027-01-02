/**
 * 命令透镜入口：截出可解析的输出窗口（去掉 Core 的截断提示、记下截断范围），按内容特征依次试各解析器。
 * 命令只取第一个词作提示：把对应解析器排到前面，并放行没有自我标识的 `git status -s` / `git log --oneline`。
 */
import { isTrace } from "../spotlight";
import { isRecord, stripAnsi } from "../util";
import { parseBun } from "./bun";
import { parseEslint } from "./eslint";
import { parseGitLog } from "./git-log";
import { parseGitStatus } from "./git-status";
import { parseGoTest } from "./go";
import { parsePlaywright } from "./playwright";
import { parsePytest } from "./pytest";
import { parseRust } from "./rust";
import { splitLines } from "./text";
import { parseTsc } from "./tsc";
import type { Lens, LensParser, TestCounts, TestsLens } from "./types";
import { parseVitest } from "./vitest";

export * from "./types";

const PARSERS: { hints: readonly string[]; parse: LensParser }[] = [
	{ hints: ["vitest"], parse: parseVitest },
	{ hints: ["playwright"], parse: parsePlaywright },
	{ hints: ["bun"], parse: parseBun },
	{ hints: ["pytest", "py.test"], parse: parsePytest },
	{ hints: ["go"], parse: parseGoTest },
	{ hints: ["tsc"], parse: parseTsc },
	{ hints: ["cargo", "rustc"], parse: parseRust },
	{ hints: ["eslint"], parse: parseEslint },
	{ hints: ["git"], parse: parseGitStatus },
	{ hints: ["git"], parse: parseGitLog },
];

/** 按内容识别格式并解析；认不出时 null。`hint` 见 `commandHint`。 */
export function parseLens(text: string, hint: string | null): Lens | null {
	const ordered = hint
		? [
				...PARSERS.filter((p) => p.hints.includes(hint)),
				...PARSERS.filter((p) => !p.hints.includes(hint)),
			]
		: PARSERS;
	for (const p of ordered) {
		const lens = p.parse(text, hint);
		if (lens) return lens;
	}
	return null;
}

/** 命令的第一个词（去掉路径、转小写）：`./node_modules/.bin/vitest run` → `vitest`。 */
export function commandHint(command: string | null): string | null {
	const first = command?.trim().split(/\s+/, 1)[0];
	if (!first) return null;
	return first.slice(first.lastIndexOf("/") + 1).toLowerCase() || null;
}

/** 解析只覆盖了输出的一部分。`ranges` / `total` 来自 Core 的截断元数据或提示行；`head` / `tail` 是命令参数。 */
export interface LensTruncation {
	ranges: { start: number; end: number }[];
	total: number | null;
	head: number | null;
	tail: number | null;
}

/** 可解析的输出窗口：去掉 ANSI 与 Core 追加的截断 / 落盘提示后的文本，以及截断情况。 */
export interface LensWindow {
	text: string;
	truncated: LensTruncation | null;
}

/** Core 截断提示（`[Showing lines 81-200 of 200. Read local://3.log for full output]`）与落盘脚注。 */
const NOTICE = /^\[(?:Showing |raw output: )/;
const SHOWING =
	/^\[Showing lines (\d+)-(\d+)(?: and (\d+)-(\d+))? of (\d+)|^\[Showing (\d+) of (\d+) lines/;
/** 中间省略标记（`[…120ln elided…]`）。 */
const ELIDED = /^\[…\d+(?:ln|B|ch) elided…\]$/;
const CUT = /^\[cut: local:\/\/\d+\.log\]$/;

function rangeOf(v: unknown): { start: number; end: number } | null {
	if (!isRecord(v)) return null;
	const { start, end } = v;
	return typeof start === "number" && typeof end === "number"
		? { start, end }
		: null;
}

/** Core `details.meta.truncation`（`OutputMeta`）里的显示范围。 */
function metaTruncation(
	details: Record<string, unknown> | null,
): LensTruncation | null {
	const meta = details?.meta;
	const r = isRecord(meta) ? meta.truncation : undefined;
	if (!isRecord(r)) return null;
	const ranges = [
		rangeOf(r.shownRange),
		rangeOf(r.headRange),
		rangeOf(r.tailRange),
	].filter((x) => x !== null);
	return {
		ranges,
		total: typeof r.totalLines === "number" ? r.totalLines : null,
		head: null,
		tail: null,
	};
}

export function lensWindow(
	raw: string,
	opts: {
		details: Record<string, unknown> | null;
		head: number | null;
		tail: number | null;
	},
): LensWindow {
	const lines = splitLines(stripAnsi(raw));
	let truncated = metaTruncation(opts.details);
	const mark = (): LensTruncation =>
		(truncated ??= { ranges: [], total: null, head: null, tail: null });
	const details = opts.details;
	if (
		details?.outputIncomplete === true ||
		details?.timedOut === true ||
		details?.cancelled === true
	)
		mark();
	// 对照组与为编辑保留的输出未实际采用剪裁，不能仅凭存在轨迹判定截断。
	const trace = details?.spotlight;
	if (isTrace(trace) && trace.original && !trace.holdout && !trace.gated) {
		const { kept, lines: total } = trace.original;
		if (
			trace.outChars < trace.inChars ||
			kept.reduce((n, [start, end]) => n + end - start + 1, 0) < total
		)
			mark();
	}
	// 末尾的提示块（可能夹着空行）
	let end = lines.length;
	while (end > 0) {
		const l = (lines[end - 1] ?? "").trim();
		if (l === "") {
			end--;
			continue;
		}
		if (CUT.test(l)) {
			mark();
			end--;
			continue;
		}
		if (!NOTICE.test(l)) break;
		const s = SHOWING.exec(l);
		if (s) {
			const t = mark();
			if (t.ranges.length === 0) {
				if (s[1]) t.ranges.push({ start: Number(s[1]), end: Number(s[2]) });
				if (s[3]) t.ranges.push({ start: Number(s[3]), end: Number(s[4]) });
			}
			t.total ??= s[5] ? Number(s[5]) : s[7] ? Number(s[7]) : null;
		}
		end--;
	}
	const kept: string[] = [];
	for (const l of lines.slice(0, end)) {
		const line = l.trim();
		if (ELIDED.test(line) || CUT.test(line)) mark();
		else kept.push(l);
	}
	if (opts.head !== null) mark().head = opts.head;
	if (opts.tail !== null) mark().tail = opts.tail;
	return { text: kept.join("\n"), truncated };
}

/**
 * 测试读数：运行器的汇总行优先；没有汇总行时，只有输出完整才拿逐条数出来的数（截断时数不全，宁可不给）。
 */
export function testReadout(
	lens: TestsLens,
	truncated: LensTruncation | null,
): TestCounts | null {
	if (lens.summary) return lens.summary;
	if (truncated) return null;
	const s = lens.seen;
	return s.passed + s.failed + s.skipped > 0 ? s : null;
}

/**
 * 测试结论：看到失败就是失败；「全部通过」要求命令成功退出、输出完整且有汇总行（Go：有包级结果且都是 ok）；
 * 其余都是 unknown。
 */
export function testVerdict(
	lens: TestsLens,
	truncated: LensTruncation | null,
	succeeded: boolean,
): "passed" | "failed" | "unknown" {
	const counts = testReadout(lens, truncated);
	if (
		lens.failures.length > 0 ||
		(counts?.failed ?? 0) > 0 ||
		lens.packages?.some((p) => !p.ok)
	)
		return "failed";
	if (truncated || !succeeded) return "unknown";
	if (lens.summary) return lens.summary.passed > 0 ? "passed" : "unknown";
	if (lens.packages && lens.packages.length > 0) return "passed";
	return "unknown";
}
