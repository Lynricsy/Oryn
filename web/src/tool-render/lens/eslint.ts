/**
 * ESLint 默认（stylish）格式：顶格的文件路径行，其下缩进的 `行:列  error|warning  消息  规则`，
 * 末尾 `✖ 3 problems (2 errors, 1 warning)`。
 */
import { location, splitLines } from "./text";
import type { Diagnostic, DiagnosticsLens } from "./types";

const ENTRY = /^\s+(\d+):(\d+)\s+(error|warning)\s+(.+?)(?:\s{2,}(\S+))?\s*$/;
const FILE = /^(?:[A-Za-z]:)?[\\/.~\w][^\s]*$/;
const PROBLEMS = /^✖ (\d+) problems? \((\d+) errors?, (\d+) warnings?\)/;

export function parseEslint(text: string): DiagnosticsLens | null {
	const items: Diagnostic[] = [];
	let summary: DiagnosticsLens["summary"] = null;
	let file: string | null = null;
	for (const line of splitLines(text)) {
		const p = PROBLEMS.exec(line);
		if (p) {
			summary = { errors: Number(p[2]), warnings: Number(p[3]) };
			file = null;
			continue;
		}
		const e = file ? ENTRY.exec(line) : null;
		if (e && file) {
			const message = e[4] ?? "";
			items.push({
				severity: e[3] === "warning" ? "warning" : "error",
				code: e[5],
				message,
				title: message,
				location: location(file, e[1], e[2]),
				text: `${file}\n${line.trimEnd()}`,
			});
			continue;
		}
		if (line.trim() === "") continue;
		// 顶格、像路径的一行开始一个文件分组；其他顶格文字结束分组
		file = FILE.test(line) && /[\\/.]/.test(line) ? line.trim() : null;
	}
	if (items.length === 0) return null;
	return { kind: "diagnostics", format: "eslint", items, summary };
}
