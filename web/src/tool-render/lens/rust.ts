/**
 * rustc / cargo：`error[E0308]: 消息` / `warning: 消息` 头行，紧跟 ` --> src/main.rs:3:18` 位置与代码帧，
 * 空行结束一条诊断；汇总 `could not compile … due to 2 previous errors; 1 warning emitted`、
 * `generated 1 warning`、`aborting due to 2 previous errors`。
 */
import { location, snippetText, splitLines } from "./text";
import type { Diagnostic, DiagnosticsLens, LensLocation } from "./types";

const HEAD = /^(error|warning)(?:\[(E\d+)\])?: (.+)$/;
const ARROW = /^\s*--> (.+?):(\d+):(\d+)\s*$/;
/** 汇总性质的头行：不是一条诊断。 */
const AGGREGATE =
	/^(?:could not compile|aborting due to|build failed|`[^`]+` \([^)]*\) generated \d+ warnings?|\d+ warnings? emitted)/;
const COULD_NOT = /due to (\d+) previous errors?(?:; (\d+) warnings? emitted)?/;
const GENERATED = /generated (\d+) warnings?/;

export function parseRust(text: string): DiagnosticsLens | null {
	const items: Diagnostic[] = [];
	let errors: number | null = null;
	let warnings: number | null = null;
	let withArrow = false;
	let open: {
		severity: Diagnostic["severity"];
		code?: string;
		message: string;
		location?: LensLocation;
		lines: string[];
	} | null = null;
	const close = () => {
		if (open)
			items.push({
				severity: open.severity,
				code: open.code,
				message: open.message,
				title: open.message,
				location: open.location,
				text: snippetText(open.lines),
			});
		open = null;
	};
	for (const line of splitLines(text)) {
		const h = HEAD.exec(line);
		if (h) {
			close();
			const message = h[3] ?? "";
			if (AGGREGATE.test(message)) {
				const c = COULD_NOT.exec(message);
				if (c) {
					errors = Number(c[1]);
					if (c[2]) warnings = Number(c[2]);
				}
				const g = GENERATED.exec(message);
				if (g) warnings = (warnings ?? 0) + Number(g[1]);
				continue;
			}
			open = {
				severity: h[1] === "warning" ? "warning" : "error",
				code: h[2],
				message,
				lines: [line],
			};
			continue;
		}
		if (!open) continue;
		if (line.trim() === "") {
			close();
			continue;
		}
		const a = open.location ? null : ARROW.exec(line);
		if (a) {
			withArrow = true;
			open.location = location(a[1] ?? "", a[2], a[3]);
		}
		open.lines.push(line);
	}
	close();
	// 只有带 `-->` 位置的诊断才确认是 rustc 输出（`error: …` 头行本身太常见）
	if (!withArrow) return null;
	const summary =
		errors === null && warnings === null
			? null
			: { errors: errors ?? 0, warnings: warnings ?? 0 };
	return { kind: "diagnostics", format: "rust", items, summary };
}
