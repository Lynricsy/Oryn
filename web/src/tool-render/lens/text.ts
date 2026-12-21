/** 解析器共用的小工具：分行、截取片段、读 `路径:行:列`。都是纯函数。 */
import type { LensLocation, TestCounts } from "./types";

export function splitLines(text: string): string[] {
	return text.replace(/\r\n?/g, "\n").split("\n");
}

export function zeroCounts(): TestCounts {
	return { passed: 0, failed: 0, skipped: 0 };
}

/** 去掉首尾空行后拼回片段；每行行尾空白去掉。 */
export function snippetText(lines: readonly string[]): string {
	let start = 0;
	let end = lines.length;
	while (start < end && !lines[start]?.trim()) start++;
	while (end > start && !lines[end - 1]?.trim()) end--;
	return lines
		.slice(start, end)
		.map((l) => l.trimEnd())
		.join("\n");
}

export function indentOf(line: string): number {
	return line.length - line.trimStart().length;
}

/** 一组行共同的最小缩进去掉（Go 的测试日志）。 */
export function dedent(lines: readonly string[]): string[] {
	let min = Number.POSITIVE_INFINITY;
	for (const l of lines) if (l.trim()) min = Math.min(min, indentOf(l));
	if (!Number.isFinite(min) || min === 0) return [...lines];
	return lines.map((l) => l.slice(Math.min(min, indentOf(l))));
}

export function location(
	path: string,
	line?: string | number,
	column?: string | number,
): LensLocation {
	const loc: LensLocation = { path };
	const l = Number(line);
	const c = Number(column);
	if (line !== undefined && Number.isInteger(l) && l > 0) loc.line = l;
	if (column !== undefined && Number.isInteger(c) && c > 0) loc.column = c;
	return loc;
}

/** 文本形如 `1 failed | 5 passed` / `2 failed, 3 passed`：按关键词取数（找不到为 0）。 */
export function countOf(text: string, word: RegExp): number {
	let sum = 0;
	for (const m of text.matchAll(
		new RegExp(`(\\d+) (?:${word.source})\\b`, "g"),
	))
		sum += Number(m[1]);
	return sum;
}
