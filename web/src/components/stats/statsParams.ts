/**
 * 统计页的 URL ↔ 状态（M10 计划 5.3）。查询串：`range`（默认 30d）、`from` / `to`（custom 的本地日期 YYYY-MM-DD，含首尾）、
 * `by`（默认 model）、`metric`（默认 cost）、`provider`、`project`、`space`、`model`、`thread`。缺省值不写进 URL。
 * 窗口按浏览器本地时区换算：`from` = 本地零点，`to` = 本地次日零点；粒度按天数自动选。
 */
import type { Schemas } from "../../api/client";

export type StatsTab = "usage" | "quota" | "orbs" | "output";
export const STATS_TABS: readonly StatsTab[] = [
	"usage",
	"quota",
	"orbs",
	"output",
];

export type RangeKey =
	| "today"
	| "7d"
	| "30d"
	| "90d"
	| "365d"
	| "month"
	| "all"
	| "custom";
export const RANGES: readonly RangeKey[] = [
	"today",
	"7d",
	"30d",
	"90d",
	"365d",
	"month",
	"all",
	"custom",
];

export type ByKey = "model" | "provider" | "project" | "space" | "purpose";
export const BYS: readonly ByKey[] = [
	"model",
	"provider",
	"project",
	"space",
	"purpose",
];

export type MetricKey = "cost" | "tokens" | "requests";
export const METRICS: readonly MetricKey[] = ["cost", "tokens", "requests"];

export type Grain = Schemas["StatsGrain"];

export const FILTER_KEYS = [
	"provider",
	"project",
	"space",
	"model",
	"thread",
] as const;
export type FilterKey = (typeof FILTER_KEYS)[number];

export interface StatsParams {
	range: RangeKey;
	/** custom 的首日（本地日期 YYYY-MM-DD） */
	from?: string;
	/** custom 的末日（含） */
	to?: string;
	by: ByKey;
	metric: MetricKey;
	provider?: string;
	project?: string;
	space?: string;
	model?: string;
	thread?: string;
}

export const DEFAULT_PARAMS: StatsParams = {
	range: "30d",
	by: "model",
	metric: "cost",
};

const DATE_RE = /^(\d{4})-(\d{2})-(\d{2})$/;

function oneOf<T extends string>(
	v: string | null,
	all: readonly T[],
	fallback: T,
): T {
	return v !== null && (all as readonly string[]).includes(v)
		? (v as T)
		: fallback;
}

/** 本地日期串 → 当天本地零点；不合法返回 null。 */
function parseDate(s: string | undefined): Date | null {
	const m = s ? DATE_RE.exec(s) : null;
	if (!m) return null;
	const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
	return d.getFullYear() === Number(m[1]) &&
		d.getMonth() === Number(m[2]) - 1 &&
		d.getDate() === Number(m[3])
		? d
		: null;
}

/** 本地日期（YYYY-MM-DD）。 */
export function localDate(ts: number): string {
	const d = new Date(ts);
	const p = (n: number) => String(n).padStart(2, "0");
	return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

export function parseStatsParams(sp: URLSearchParams): StatsParams {
	const p: StatsParams = {
		range: oneOf(sp.get("range"), RANGES, DEFAULT_PARAMS.range),
		by: oneOf(sp.get("by"), BYS, DEFAULT_PARAMS.by),
		metric: oneOf(sp.get("metric"), METRICS, DEFAULT_PARAMS.metric),
	};
	if (p.range === "custom") {
		const from = sp.get("from") ?? undefined;
		const to = sp.get("to") ?? undefined;
		const a = parseDate(from);
		const b = parseDate(to);
		// 日期不合法或首日晚于末日：退回缺省范围
		if (!a || !b || a > b) p.range = DEFAULT_PARAMS.range;
		else {
			p.from = from;
			p.to = to;
		}
	}
	for (const k of FILTER_KEYS) {
		const v = sp.get(k);
		if (v) p[k] = v;
	}
	return p;
}

/** 状态 → 查询串（不带 `?`，缺省值省略，键序固定）。 */
export function statsSearch(p: StatsParams): string {
	const sp = new URLSearchParams();
	if (p.range !== DEFAULT_PARAMS.range) sp.set("range", p.range);
	if (p.range === "custom" && p.from && p.to) {
		sp.set("from", p.from);
		sp.set("to", p.to);
	}
	if (p.by !== DEFAULT_PARAMS.by) sp.set("by", p.by);
	if (p.metric !== DEFAULT_PARAMS.metric) sp.set("metric", p.metric);
	for (const k of FILTER_KEYS) {
		const v = p[k];
		if (v) sp.set(k, v);
	}
	return sp.toString();
}

export interface StatsWindow {
	from: number;
	to: number;
	/** 浏览器的 IANA 时区 */
	tz: string;
	/** 本地日数 */
	days: number;
	grain: Grain;
}

/** 天数 → 粒度：≤2 → hour，≤92 → day，≤400 → week，其余 month。 */
export function grainFor(days: number): Grain {
	if (days <= 2) return "hour";
	if (days <= 92) return "day";
	if (days <= 400) return "week";
	return "month";
}

/** orb 与产出统计没有小时粒度：`hour` 退到 `day`。 */
export function coarseGrain(g: Grain): Exclude<Grain, "hour"> {
	return g === "hour" ? "day" : g;
}

export function browserTimeZone(): string {
	return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
}

/** 本地某天零点再加 n 天（按日历加，跨夏令时也落在零点）。 */
function addDays(d: Date, n: number): Date {
	return new Date(d.getFullYear(), d.getMonth(), d.getDate() + n);
}

/**
 * 范围 → 窗口。`earliestTs` 是 `StatsMeta.earliestTs`（`all` 的起点；没有则退回 30 天）。
 */
export function statsWindow(
	p: Pick<StatsParams, "range" | "from" | "to">,
	now: number,
	earliestTs?: number,
	tz = browserTimeZone(),
): StatsWindow {
	const today = addDays(new Date(now), 0);
	const tomorrow = addDays(today, 1);
	let from: Date;
	let to = tomorrow;
	switch (p.range) {
		case "today":
			from = today;
			break;
		case "7d":
			from = addDays(today, -6);
			break;
		case "90d":
			from = addDays(today, -89);
			break;
		case "365d":
			from = addDays(today, -364);
			break;
		case "month":
			from = new Date(today.getFullYear(), today.getMonth(), 1);
			break;
		case "all":
			from =
				earliestTs !== undefined && earliestTs > 0 && earliestTs < now
					? addDays(new Date(earliestTs), 0)
					: addDays(today, -29);
			break;
		case "custom": {
			const a = parseDate(p.from);
			const b = parseDate(p.to);
			if (a && b && a <= b) {
				from = a;
				to = addDays(b, 1);
			} else from = addDays(today, -29);
			break;
		}
		default:
			from = addDays(today, -29);
	}
	const days = Math.max(
		1,
		Math.round((to.getTime() - from.getTime()) / 86_400_000),
	);
	return {
		from: from.getTime(),
		to: to.getTime(),
		tz,
		days,
		grain: grainFor(days),
	};
}

/** 截至今天（含）的最近 `days` 个本地日：起点、终点都取本地零点，当天内查询键不变（项目总览的活动曲线用）。 */
export function daysWindow(
	days: number,
	now: number,
	tz = browserTimeZone(),
): StatsWindow {
	const today = addDays(new Date(now), 0);
	return {
		from: addDays(today, -(days - 1)).getTime(),
		to: addDays(today, 1).getTime(),
		tz,
		days,
		grain: grainFor(days),
	};
}

/** 拿来比的前一段。`kind` 决定界面怎么称呼它。 */
export interface Comparison {
	from: number;
	to: number;
	kind: "yesterday" | "dayBefore" | "days" | "month";
}

/**
 * 与所选范围相比的前一段。范围含今天时只比到同一时刻（今天没过完，不能拿去比完整的一天）；「本月」比上个月同期，
 * 上个月没有这一天时比到月底。前一段的开头早于最早的记录时返回 `"short"`（比出来会偏大）；「全部」没有前一段，返回 null。
 * 日期按日历移动，跨夏令时仍落在本地同一时刻。
 */
export function comparisonOf(
	range: RangeKey,
	w: Pick<StatsWindow, "from" | "to" | "days">,
	now: number,
	earliestTs: number | undefined,
): Comparison | "short" | null {
	if (range === "all") return null;
	const start = new Date(w.from);
	const open = w.to > now;
	const end = new Date(open ? now : w.to);
	let from: Date;
	let to: Date;
	if (range === "month") {
		from = new Date(start.getFullYear(), start.getMonth() - 1, 1);
		to = new Date(end);
		to.setMonth(end.getMonth() - 1);
		if (to > start) to = start;
	} else {
		from = addDays(start, -w.days);
		to = new Date(end);
		to.setDate(end.getDate() - w.days);
	}
	if (
		earliestTs === undefined ||
		from.getTime() < addDays(new Date(earliestTs), 0).getTime()
	)
		return "short";
	// 零点刚过的那一分钟里前一段还是空的
	if (to <= from) return null;
	return {
		from: from.getTime(),
		to: to.getTime(),
		kind:
			range === "month"
				? "month"
				: w.days > 1
					? "days"
					: open
						? "yesterday"
						: "dayBefore",
	};
}

/**
 * 把前一段（到 `from` 为止的整段）的各桶对到本段的桶上，对不上的给 `undefined`：上个月比本月长时多出的几天不要；
 * 小时按第几天的几点对，夏令时少了或多了一小时也不错位。
 */
export function alignPrevious<T extends { start?: number }>(
	points: readonly { start: number }[],
	from: number,
	prev: readonly T[],
	prevFrom: number,
	grain: Grain,
	value: (g: T) => number,
): (number | undefined)[] {
	if (grain !== "hour")
		return points.map((_, i) => {
			const g = prev[i];
			return g && value(g);
		});
	const slot = (ts: number, base: number) => {
		const d = new Date(ts);
		const day = Math.round((addDays(d, 0).getTime() - base) / 86_400_000);
		return `${day}:${d.getHours()}`;
	};
	const sums = new Map<string, number>();
	for (const g of prev) {
		const k = slot(g.start ?? 0, prevFrom);
		sums.set(k, (sums.get(k) ?? 0) + value(g));
	}
	return points.map((p) => {
		const k = slot(p.start, from);
		const v = sums.get(k);
		sums.delete(k);
		return v;
	});
}

/** 活动图的窗口：到今天为止的 `weeks` 个整周（周一起），最后一周到今天。 */
export function weeksWindow(
	weeks: number,
	now: number,
): { from: number; to: number } {
	const today = addDays(new Date(now), 0);
	return {
		from: addDays(
			today,
			-((today.getDay() + 6) % 7) - (weeks - 1) * 7,
		).getTime(),
		to: addDays(today, 1).getTime(),
	};
}

/** 本地某时刻所在的那一天（YYYY-MM-DD 的首尾相同），给「看这天」用。 */
export function dayRange(
	ts: number,
): Pick<StatsParams, "range" | "from" | "to"> {
	const day = localDate(ts);
	return { range: "custom", from: day, to: day };
}

/** 统计接口的筛选参数（未设的省略）。 */
export function filterQuery(
	p: Pick<StatsParams, FilterKey>,
): Partial<Record<FilterKey, string>> {
	const q: Partial<Record<FilterKey, string>> = {};
	for (const k of FILTER_KEYS) if (p[k]) q[k] = p[k];
	return q;
}
