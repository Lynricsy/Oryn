/**
 * 每日回顾（M54）的显示层解析：主线 `post_recap` 调用的参数（流式中残缺）与结果 `details`，以及条目里的引用。
 * 纯函数，不做网络请求；回顾卡与右栏时间线共用。
 *
 * 引用写法（控制面只放行出自素材的引用）：`#12` 事项、`T-<uuid>` 线程、`owner/repo#34` PR；认不出的原样保留。
 */
import type { Schemas } from "../api/client";
import { isRecord } from "../tool-render/util";

/** 主线写回顾的宿主工具名（`internal/coord` 的 `ToolPostRecap`）。 */
export const POST_RECAP_TOOL = "post_recap";

export type RecapOpenState = Schemas["RecapOpenLine"]["state"];

/** 主 Bot 回顾里「其他 Bot 的线程」的状态：多一个 `done`。 */
export type RecapThreadState = Schemas["RecapThreadLine"]["state"];

export interface RecapLineView {
	text: string;
	refs: string[];
}

export interface RecapOpenView extends RecapLineView {
	state: RecapOpenState;
}

export interface RecapThreadView extends RecapLineView {
	state: RecapThreadState;
}

/** 主 Bot 的回顾：主人自己开的线程按项目写的一段总体进展。 */
export interface RecapProjectView extends RecapLineView {
	project: string;
}

export interface RecapNextView {
	title: string;
	why: string;
	/** 模型写了 `ask`：会写成建议卡（结果到之前还没有 `suggestionId`） */
	asks: boolean;
	suggestionId?: string;
	refs: string[];
}

export interface RecapView {
	headline: string;
	/** 主 Bot 的回顾：主人自己开的线程，按项目（回顾的主体，紧跟导语） */
	projects: RecapProjectView[];
	done: RecapLineView[];
	open: RecapOpenView[];
	/** 主 Bot 的回顾：别的 Bot 派出的线程 */
	otherBots: RecapThreadView[];
	next: RecapNextView[];
}

/** 回顾覆盖的时间窗（结果 `details.window`）。 */
export interface RecapWindow {
	start: number;
	end: number;
	tz: string;
}

const OPEN_STATES: Record<RecapOpenState, true> = {
	running: true,
	waiting_owner: true,
	blocked: true,
	error: true,
};

const THREAD_STATES: Record<RecapThreadState, true> = {
	...OPEN_STATES,
	done: true,
};

const text = (v: unknown) => (typeof v === "string" ? v.trim() : "");

/** 带状态的条目：没有正文的跳过，状态认不出的「还在路上」按 `running`。 */
function stateLines<S extends string>(
	v: unknown,
	states: Record<S, true>,
): (RecapLineView & { state: S })[] {
	return items(v)
		.map((it) => ({
			text: text(it.text),
			state:
				typeof it.state === "string" && Object.hasOwn(states, it.state)
					? (it.state as S)
					: ("running" as S),
			refs: refsOf(it.refs),
		}))
		.filter((it) => it.text !== "");
}

function refsOf(v: unknown): string[] {
	if (!Array.isArray(v)) return [];
	const out: string[] = [];
	for (const r of v) {
		const s = text(r);
		if (s && !out.includes(s)) out.push(s);
	}
	return out;
}

const items = (v: unknown): Record<string, unknown>[] =>
	Array.isArray(v) ? v.filter(isRecord) : [];

/**
 * 参数（或结果里的 `content`）→ 回顾。流式中字段可能不全：没有正文（标题）的条目跳过，状态认不出的「还在路上」按 `running`。
 */
export function normalizeRecap(raw: unknown): RecapView {
	const r = isRecord(raw) ? raw : {};
	return {
		headline: text(r.headline),
		projects: items(r.projects)
			.map((it) => ({
				project: text(it.project),
				text: text(it.text),
				refs: refsOf(it.refs),
			}))
			.filter((it) => it.text !== ""),
		done: items(r.done)
			.map((it) => ({ text: text(it.text), refs: refsOf(it.refs) }))
			.filter((it) => it.text !== ""),
		open: stateLines(r.open, OPEN_STATES),
		otherBots: stateLines(r.otherBots, THREAD_STATES),
		next: items(r.next)
			.map((it) => {
				const sid = text(it.suggestionId);
				return {
					title: text(it.title),
					why: text(it.why),
					asks: text(it.ask) !== "",
					...(sid ? { suggestionId: sid } : {}),
					refs: refsOf(it.refs),
				};
			})
			.filter((it) => it.title !== ""),
	};
}

/** 结果 `details` 里的时间窗；没有或不完整时为 null。 */
export function recapWindow(details: unknown): RecapWindow | null {
	const w =
		isRecord(details) && isRecord(details.window) ? details.window : null;
	if (!w) return null;
	const start =
		typeof w.start === "number" ? w.start : Date.parse(String(w.start));
	const end = typeof w.end === "number" ? w.end : Date.parse(String(w.end));
	if (!Number.isFinite(start) || !Number.isFinite(end)) return null;
	return { start, end, tz: typeof w.tz === "string" ? w.tz : "" };
}

/** 一个引用：事项、线程、PR，认不出时是 `raw`。 */
export type RecapRef =
	| { kind: "item"; number: number }
	| { kind: "thread"; threadId: string }
	| { kind: "pr"; repo: string; number: number; url: string }
	| { kind: "raw"; text: string };

const ITEM_REF = /^#(\d+)$/;
const THREAD_REF = /^T-[0-9A-Za-z-]+$/;
const PR_REF = /^([\w.-]+)\/([\w.-]+)#(\d+)$/;

export function parseRecapRef(ref: string): RecapRef {
	const it = ITEM_REF.exec(ref);
	if (it) {
		const n = Number(it[1]);
		if (Number.isSafeInteger(n) && n > 0) return { kind: "item", number: n };
	}
	if (THREAD_REF.test(ref)) return { kind: "thread", threadId: ref };
	const pr = PR_REF.exec(ref);
	if (pr) {
		const n = Number(pr[3]);
		if (Number.isSafeInteger(n) && n > 0)
			return {
				kind: "pr",
				repo: `${pr[1]}/${pr[2]}`,
				number: n,
				url: `https://github.com/${pr[1]}/${pr[2]}/pull/${n}`,
			};
	}
	return { kind: "raw", text: ref };
}

/** 按回顾设置的时区格式化（日期按那个时区落在哪天）；时区为空或认不出时退回本地时区。 */
export function formatInZone(
	at: number,
	lang: string,
	tz: string,
	opts: Intl.DateTimeFormatOptions,
): string {
	try {
		return new Intl.DateTimeFormat(lang, {
			...opts,
			...(tz ? { timeZone: tz } : {}),
		}).format(at);
	} catch {
		return new Intl.DateTimeFormat(lang, opts).format(at);
	}
}

/** 刊头的日历块：日（数字）、月（短）、星期（短），按回顾设置的时区；时区认不出时退回本地时区。 */
export function dateParts(
	at: number,
	lang: string,
	tz: string,
): { day: string; month: string; weekday: string } {
	// 月份单独格式化：拆成 parts 时中文的「月」是字面量，单独取 month 只剩数字
	return {
		day: formatInZone(at, lang, tz, { day: "numeric" }).replace(/\D/g, ""),
		month: formatInZone(at, lang, tz, { month: "short" }),
		weekday: formatInZone(at, lang, tz, { weekday: "long" }),
	};
}

/** 本地分钟数（540）→ `09:00`。 */
export function minuteToClock(minute: number): string {
	const m = Math.max(0, Math.min(1439, Math.round(minute)));
	return `${String(Math.floor(m / 60)).padStart(2, "0")}:${String(m % 60).padStart(2, "0")}`;
}

/** `09:00` → 540；写法不对时为 null。 */
export function clockToMinute(clock: string): number | null {
	const m = /^(\d{1,2}):(\d{2})$/.exec(clock.trim());
	if (!m) return null;
	const h = Number(m[1]);
	const min = Number(m[2]);
	return h < 24 && min < 60 ? h * 60 + min : null;
}

/** Bot 设置里回顾卡的锚点（右栏「预定任务」里的每日回顾一行跳过来）。 */
export const RECAP_ANCHOR = "recap";

/** 位图：周一 = 1 … 周日 = 64。 */
export const RECAP_WEEKDAYS = 31;
export const RECAP_EVERY_DAY = 127;
