/**
 * 模型请求失败后的自动重试：Core 每失败一次就落一条出错的助手消息，成功后也不删。同一回合里：
 * - 后面又有了正常输出的失败算「已恢复」，不再用红色提示，连续几次合成一行淡色说明；
 * - 还没恢复的连续失败只留最后一条，写明失败了几次。
 * 只合并没有正文与工具调用的失败；说到一半断开的消息留着已经写出的正文。纯函数：只看显示行。
 */
import type { JsonRecord } from "../../state/message-builder";
import { isRecord } from "../../tool-render/util";
import type { BubbleRow } from "./bubble-rows";

/** 一段连续失败，挂在显示它的那条消息上。 */
export interface ModelRetry {
	/** 各次失败的原文，按先后 */
	errors: readonly string[];
	/** 同一回合里后来有了正常输出 */
	recovered: boolean;
}

export interface RetryView {
	/** 行号 → 这一行要显示的失败 */
	lines: ReadonlyMap<number, ModelRetry>;
	/** 并进别的行、自己不再显示的失败 */
	merged: ReadonlySet<number>;
	/** 已恢复且没有正文的失败：整轮折叠时算过程 */
	recovered: ReadonlySet<number>;
}

const EMPTY: RetryView = {
	lines: new Map(),
	merged: new Set(),
	recovered: new Set(),
};

/** 历史行的 memo 要求同一段失败给出同一个对象：按显示它的消息缓存。 */
const cache = new WeakMap<JsonRecord, ModelRetry>();
function retryOf(
	host: JsonRecord,
	errors: readonly string[],
	recovered: boolean,
): ModelRetry {
	const hit = cache.get(host);
	if (
		hit &&
		hit.recovered === recovered &&
		hit.errors.length === errors.length &&
		hit.errors.every((e, i) => e === errors[i])
	)
		return hit;
	const out = { errors, recovered };
	cache.set(host, out);
	return out;
}

/** 消息里有看得见的内容：正文、工具调用或图片（思考不算）。 */
function hasOutput(message: JsonRecord): boolean {
	return (
		Array.isArray(message.content) &&
		message.content.some(
			(b) =>
				isRecord(b) &&
				(b.type === "toolCall" ||
					b.type === "image" ||
					(b.type === "text" &&
						typeof b.text === "string" &&
						b.text.trim() !== "")),
		)
	);
}

export function retryErrors(
	rows: readonly BubbleRow[],
	starts: ReadonlySet<number>,
): RetryView {
	const failed: number[] = [];
	rows.forEach((row, i) => {
		if (
			row.kind === "message" &&
			row.message.role === "assistant" &&
			row.message.stopReason === "error"
		)
			failed.push(i);
	});
	if (failed.length === 0) return EMPTY;

	const lines = new Map<number, ModelRetry>();
	const merged = new Set<number>();
	const recovered = new Set<number>();
	const message = (i: number) => {
		const row = rows[i];
		return row?.kind === "message" ? row.message : undefined;
	};
	/** 正在攒的一段连续失败（没有正文的） */
	let run: number[] = [];
	const flush = (ok: boolean) => {
		// 已恢复的挂在第一次失败的位置；没恢复的挂在最后一次（回合脚注也在那一行）
		const host = ok ? run[0] : run.at(-1);
		const at = host === undefined ? undefined : message(host);
		if (host !== undefined && at) {
			lines.set(
				host,
				retryOf(
					at,
					run.map((i) => String(message(i)?.errorMessage ?? "")),
					ok,
				),
			);
			for (const i of run) {
				if (i !== host) merged.add(i);
				if (ok) recovered.add(i);
			}
		}
		run = [];
	};
	/** 这一回合里说到一半断开的消息：等看到后面的输出才知道有没有恢复 */
	let partial: number[] = [];
	const settle = () => {
		for (const i of partial) {
			const at = message(i);
			if (at) lines.set(i, retryOf(at, [String(at.errorMessage ?? "")], true));
		}
		partial = [];
	};
	for (let i = failed[0] as number; i < rows.length; i++) {
		const row = rows[i] as BubbleRow;
		if (starts.has(i)) {
			flush(false);
			partial = [];
		}
		if (row.kind === "tool") {
			flush(true);
			settle();
			continue;
		}
		if (row.kind !== "message" || row.message.role !== "assistant") continue;
		const { stopReason } = row.message;
		if (stopReason === "error") {
			if (hasOutput(row.message)) {
				flush(true);
				settle();
				partial.push(i);
			} else run.push(i);
		} else if (stopReason !== "aborted" && hasOutput(row.message)) {
			flush(true);
			settle();
		}
	}
	flush(false);
	return { lines, merged, recovered };
}

/** 失败原因的大类，用来在英文原文之外给一句说明；认不出时返回 undefined。 */
export type ModelErrorKind = "rateLimit" | "auth" | "network" | "server";

const KINDS: readonly [ModelErrorKind, RegExp][] = [
	[
		"rateLimit",
		/^\D{0,20}(?:429|529)\b|rate.?limit|too many requests|overloaded/i,
	],
	[
		"auth",
		/^\D{0,20}40[13]\b|unauthori[sz]ed|invalid.{0,10}api.?key|authentication/i,
	],
	[
		"network",
		/\bE(?:CONN|TIMEDOUT|NOTFOUND|PIPE|AI_AGAIN)|socket|network|fetch failed|timed? ?out|connection (?:closed|reset|error)/i,
	],
	[
		"server",
		/^\D{0,20}5\d\d\b|internal server error|bad gateway|service unavailable/i,
	],
];

export function modelErrorKind(message: string): ModelErrorKind | undefined {
	return KINDS.find(([, re]) => re.test(message))?.[0];
}
