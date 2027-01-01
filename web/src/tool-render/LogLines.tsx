/**
 * 没成的命令输出怎么上色：命令自带颜色（ANSI）就用它的；没带时只有报错的行是红的，过了的是绿的，其余是正常字色。
 */
import { Fragment, type ReactNode } from "react";
import { isErrorLine } from "./glance";
import { stripAnsi } from "./util";

const SGR = /\x1b\[([\d;:]*)m/g;
/** 基础八色：黑白灰不算颜色，用正常字色 */
const BASIC = [
	null,
	"err",
	"ok",
	"warn",
	"info",
	"note",
	"info",
	null,
] as const;

/** 扩展色按色相归到这几种，深浅两套主题都看得清；偏灰的用正常字色 */
function toneOf(r: number, g: number, b: number): string | null {
	const max = Math.max(r, g, b);
	const d = max - Math.min(r, g, b);
	if (d < 48) return null;
	const h =
		60 *
		(max === r
			? ((g - b) / d + 6) % 6
			: max === g
				? (b - r) / d + 2
				: (r - g) / d + 4);
	if (h < 20 || h >= 335) return "err";
	if (h < 70) return "warn";
	if (h < 165) return "ok";
	return h < 260 ? "info" : "note";
}

/** 256 色：0–15 同基础色，16–231 是 6×6×6 的色块，其余是灰阶 */
function indexed(n: number): string | null {
	if (n < 16) return n === 8 ? "dim" : (BASIC[n % 8] ?? null);
	if (n > 231) return null;
	const at = (v: number) => (v === 0 ? 0 : 55 + v * 40);
	const k = n - 16;
	return toneOf(at(Math.floor(k / 36)), at(Math.floor(k / 6) % 6), at(k % 6));
}

/** 一条 SGR 之后的前景色。`38;5;n`、`38;2;r;g;b` 是一组；背景色（48）连同它的参数跳过 */
function foreground(params: string, from: string | null): string | null {
	const codes = params.split(/[;:]/).map(Number);
	let hue = from;
	for (let i = 0; i < codes.length; i++) {
		const code = codes[i] ?? 0;
		if (code === 38 || code === 48 || code === 58) {
			const rgb = codes[i + 1] === 2;
			if (code === 38)
				hue = rgb
					? toneOf(codes[i + 2] ?? 0, codes[i + 3] ?? 0, codes[i + 4] ?? 0)
					: indexed(codes[i + 2] ?? 0);
			i += rgb ? 4 : 2;
		} else if (code === 0 || code === 39) hue = null;
		else if (code >= 30 && code < 38) hue = BASIC[code - 30] ?? null;
		else if (code >= 90 && code < 98)
			hue = code === 90 ? "dim" : (BASIC[code - 90] ?? null);
	}
	return hue;
}

/** 真给文字上过色才算自带颜色；只有粗体、重置的仍按行判断 */
const ownColor = (text: string): boolean =>
	[...text.matchAll(SGR)].some((m) => foreground(m[1] ?? "", null) !== null);

const GOOD = /^\s*(?:[✓✔√]|ok\s|PASS\b|--- PASS|\(pass\))/;
const COUNTS = /(\b[1-9]\d* (?:passed|failed|skipped)\b)/;

/** 自带颜色的：按它给的分段 */
function painted(
	line: string,
	from: string | null,
): [ReactNode, string | null] {
	const out: ReactNode[] = [];
	let hue = from;
	let at = 0;
	const push = (to: number) => {
		const text = stripAnsi(line.slice(at, to));
		if (text)
			out.push(
				<span key={at} data-log={hue ?? undefined}>
					{text}
				</span>,
			);
	};
	for (const m of line.matchAll(SGR)) {
		push(m.index);
		at = m.index + m[0].length;
		hue = foreground(m[1] ?? "", hue);
	}
	push(line.length);
	return [out, hue];
}

/** 没带颜色的：整行报错红、整行通过绿；「1 failed 2 passed」按数字各上各的 */
function plain(line: string): ReactNode {
	if (GOOD.test(line)) return <span data-log="ok">{line}</span>;
	const parts = line.split(COUNTS);
	if (parts.length > 1)
		return parts.map((x, i) => (
			<span
				key={i}
				data-log={
					i % 2 === 0
						? undefined
						: x.endsWith("passed")
							? "ok"
							: x.endsWith("failed")
								? "err"
								: "warn"
				}
			>
				{x}
			</span>
		));
	return isErrorLine(line) ? <span data-log="err">{line}</span> : line;
}

export function LogLines({ text }: { text: string }): ReactNode {
	const own = ownColor(text);
	const lines = (own ? text : stripAnsi(text)).split("\n");
	let hue: string | null = null;
	return lines.map((line, i) => {
		let body: ReactNode;
		if (own) [body, hue] = painted(line, hue);
		else body = plain(line);
		return (
			<Fragment key={i}>
				{body}
				{i < lines.length - 1 && "\n"}
			</Fragment>
		);
	});
}
