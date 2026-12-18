import { isRecord } from "./util";

// 与 Core tools/details/spotlight.ts 一致。所有行级计算只看前缀，绝不按远端的总行数分配。
export const VIEW_LINES = 5_000;

export interface Rank {
	parts: string[];
	values: string[];
	max: number;
	cutoff: number;
	budget?: number;
	used?: number;
	last?: { line: number; chars: number };
}

export interface TraceWindow {
	at: number;
	lines: number;
	start: number;
	path?: string;
	rank?: Rank;
}

export interface Original extends Omit<TraceWindow, "at"> {
	url: string;
	shapedUrl?: string;
	windows?: TraceWindow[];
	heat: string;
	why?: string;
	kept: [number, number][];
	// 只消费 null（剪裁备注），不把其余条目当成可索引的行号。
	map?: unknown[];
}

export interface Trace {
	tool: string;
	steps: string[];
	inChars: number;
	inTokens: number;
	plainChars?: number;
	plainTokens?: number;
	outChars: number;
	outTokens: number;
	cappedChars?: number;
	cappedTokens?: number;
	savedTokens: number;
	scoreFree?: boolean;
	holdout?: boolean;
	gated?: boolean;
	original?: Original;
	request?: Record<string, unknown>;
}

function count(n: unknown): n is number {
	return typeof n === "number" && Number.isSafeInteger(n) && n >= 0;
}

function labels(v: unknown, max: number): v is string[] {
	return (
		Array.isArray(v) &&
		v.length > 0 &&
		v.length <= max &&
		v.every((s) => typeof s === "string" && s.length > 0 && s.length <= 128)
	);
}

function validRank(r: unknown, lines: number): boolean {
	return (
		isRecord(r) &&
		labels(r.parts, 8) &&
		Array.isArray(r.values) &&
		r.values.length === r.parts.length &&
		r.values.every(
			(s) =>
				typeof s === "string" &&
				s.length <= VIEW_LINES * 2 &&
				s.length % 2 === 0 &&
				/^[\da-z]*$/.test(s),
		) &&
		typeof r.max === "number" &&
		Number.isFinite(r.max) &&
		r.max >= 0 &&
		r.max <= r.parts.length &&
		typeof r.cutoff === "number" &&
		Number.isFinite(r.cutoff) &&
		(r.budget === undefined || count(r.budget)) &&
		(r.used === undefined || count(r.used)) &&
		(r.last === undefined ||
			(isRecord(r.last) &&
				count(r.last.line) &&
				r.last.line > 0 &&
				r.last.line <= lines &&
				count(r.last.chars)))
	);
}

function validWindow(
	w: Record<string, unknown>,
): w is Record<string, unknown> & Omit<TraceWindow, "at"> {
	return (
		count(w.lines) &&
		count(w.start) &&
		w.start > 0 &&
		Number.isSafeInteger(w.start + w.lines) &&
		(w.path === undefined ||
			(typeof w.path === "string" && w.path.length <= 4096)) &&
		(w.rank === undefined || validRank(w.rank, w.lines))
	);
}

function spill(url: unknown): boolean {
	return typeof url === "string" && /^local:\/\/\d{1,20}\.log$/.test(url);
}

function validOriginal(o: unknown): o is Original {
	if (
		!isRecord(o) ||
		!validWindow(o) ||
		!spill(o.url) ||
		(o.shapedUrl !== undefined && !spill(o.shapedUrl)) ||
		typeof o.heat !== "string" ||
		o.heat.length > Math.min(o.lines, VIEW_LINES) ||
		!/^[\d-]*$/.test(o.heat) ||
		(o.why !== undefined &&
			(typeof o.why !== "string" ||
				o.why.length > Math.min(o.lines, VIEW_LINES) ||
				!/^[asncbrf-]*$/.test(o.why))) ||
		(o.map !== undefined && !Array.isArray(o.map)) ||
		!Array.isArray(o.kept)
	)
		return false;
	let last = 0;
	for (const pair of o.kept) {
		if (!Array.isArray(pair) || pair.length !== 2) return false;
		const [from, to] = pair;
		if (!count(from) || !count(to) || from <= last || to < from || to > o.lines)
			return false;
		last = to;
	}
	if (o.windows !== undefined) {
		if (!Array.isArray(o.windows) || o.windows.length > VIEW_LINES)
			return false;
		let at = 0;
		for (const w of o.windows) {
			if (!isRecord(w) || w.at !== at || !validWindow(w)) return false;
			at += w.lines;
		}
		if (o.windows.length && at !== o.lines) return false;
	}
	return true;
}

// 功能开启后，未发生剪裁的普通调用也有记录。仅凭这条记录不能宣称节省了 token。
export function isTrace(s: unknown): s is Trace {
	if (
		!isRecord(s) ||
		typeof s.tool !== "string" ||
		!s.tool.trim() ||
		s.tool.length > 128 ||
		!labels(s.steps, 64) ||
		!count(s.inChars) ||
		!count(s.outChars) ||
		!count(s.inTokens) ||
		!count(s.outTokens) ||
		!Number.isSafeInteger(s.savedTokens) ||
		![s.plainChars, s.plainTokens, s.cappedChars, s.cappedTokens].every(
			(n) => n === undefined || count(n),
		) ||
		![s.scoreFree, s.holdout, s.gated].every(
			(v) => v === undefined || typeof v === "boolean",
		) ||
		(s.request !== undefined && !isRecord(s.request)) ||
		(s.original !== undefined && !validOriginal(s.original))
	)
		return false;
	return Boolean(
		s.original ||
			s.holdout ||
			s.gated ||
			s.cappedTokens !== undefined ||
			s.steps.includes("plain-cap") ||
			(s.savedTokens !== 0 && !s.steps.includes("none")),
	);
}

export function saving(s: Trace): number {
	return s.plainTokens === undefined
		? s.savedTokens
		: s.plainTokens - s.outTokens;
}

export const tones = {
	hot: "var(--bad)",
	a: "var(--accent-ink)",
	n: "var(--cat-web)",
	c: "var(--cat-read)",
	s: "var(--text-muted)",
	cut: "var(--text-ghost)",
} as const;

export type Tone = keyof typeof tones;

export function toneAt(o: Original, i: number): Tone | undefined {
	const why = o.why?.[i];
	if (!why || why === "-") return undefined;
	if (why === "a" || why === "s" || why === "n" || why === "c") return why;
	return o.heat[i] === "9" ? "hot" : "cut";
}

export function heatAt(o: Original, i: number): number | undefined {
	const digit = o.heat.charCodeAt(i) - 48;
	return digit >= 0 && digit <= 9 ? digit / 9 : undefined;
}

export function visibility(o: Original, lines: number): Uint8Array {
	const shown = new Uint8Array(lines);
	for (const [from, to] of o.kept) {
		if (from > lines) break;
		shown.fill(1, from - 1, to);
	}
	// 有原因时以原因优先，旧记录和未标注行按 kept 还原。
	for (let i = 0; i < lines; i++) {
		const tone = toneAt(o, i);
		if (tone) shown[i] = tone === "hot" || tone === "cut" ? 0 : 1;
	}
	return shown;
}

// 每个分项按窗口内相对位置取两个 36 进制数字，zz 表示该项达到 max。
export function partsAt(rank: Rank, index: number): number[] {
	const pos = index * 2;
	return rank.values.map((v) =>
		pos >= v.length
			? 0
			: (Number.parseInt(v.slice(pos, pos + 2), 36) / 1295) * rank.max,
	);
}
