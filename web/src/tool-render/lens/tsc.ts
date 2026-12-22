/**
 * TypeScript 编译器：普通格式 `src/a.ts(2,7): error TS2322: …`（续行缩进两格），`--pretty` 格式
 * `src/a.ts:2:7 - error TS2322: …` 后跟代码帧；全局错误 `error TS5058: …`；汇总 `Found 2 errors …`。
 */
import { location, snippetText, splitLines } from "./text";
import type { Diagnostic, DiagnosticsLens } from "./types";

const PLAIN = /^(.+?)\((\d+),(\d+)\): (error|warning) (TS\d+): (.*)$/;
const PRETTY = /^(.+?):(\d+):(\d+) - (error|warning) (TS\d+): (.*)$/;
const GLOBAL = /^(error|warning) (TS\d+): (.*)$/;
const FOUND = /^Found (\d+) errors?\b/;

export function parseTsc(text: string): DiagnosticsLens | null {
	const items: Diagnostic[] = [];
	let summary: DiagnosticsLens["summary"] = null;
	let open: { item: Omit<Diagnostic, "text">; lines: string[] } | null = null;
	const close = () => {
		if (open) items.push({ ...open.item, text: snippetText(open.lines) });
		open = null;
	};
	for (const line of splitLines(text)) {
		const m = PLAIN.exec(line) ?? PRETTY.exec(line);
		if (m) {
			close();
			open = {
				item: {
					severity: m[4] === "warning" ? "warning" : "error",
					code: m[5],
					message: m[6] ?? "",
					title: m[6] ?? "",
					location: location(m[1] ?? "", m[2], m[3]),
				},
				lines: [line],
			};
			continue;
		}
		const g = GLOBAL.exec(line);
		if (g) {
			close();
			open = {
				item: {
					severity: g[1] === "warning" ? "warning" : "error",
					code: g[2],
					message: g[3] ?? "",
					title: g[3] ?? "",
				},
				lines: [line],
			};
			continue;
		}
		const f = FOUND.exec(line);
		if (f) {
			close();
			summary = { errors: Number(f[1]), warnings: 0 };
			continue;
		}
		// 续行（消息链、代码帧）归到当前诊断；顶格的其他文字结束它
		if (open && (line === "" || /^\s/.test(line) || /^\d+ /.test(line)))
			open.lines.push(line);
		else close();
	}
	close();
	if (items.length === 0) return null;
	return { kind: "diagnostics", format: "tsc", items, summary };
}
