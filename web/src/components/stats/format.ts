/** 统计页的显示规则：分组名、时间桶标签、系列色、指标取值与格式（M10 计划 5.3）。 */
import type { TFunction } from "i18next";
import type { UsageStat } from "../../api/stats-queries";
import i18n from "../../i18n";
import { modelBrand, shortModelName } from "../../lib/model-brand";
import { providerLabel } from "../../lib/model-picker";
import type { Grain, MetricKey } from "./statsParams";

/** 服务端把排名之外的组折叠成的键。 */
export const OTHER_KEY = "__other__";

/** 按模型分组时该组的 `<provider>/<model>`（配品牌 logo）；折叠项、空键与其它维度为 undefined。 */
export function modelOf(dim: string, key: string): string | undefined {
	return dim === "model" && key !== "" && key !== OTHER_KEY ? key : undefined;
}

/** 系列色：按排名取 `--viz-1…8`，折叠项与第 9 项起用 `--viz-other`。 */
export function vizColor(rank: number, key: string): string {
	return key === OTHER_KEY || rank >= 8 ? "--viz-other" : `--viz-${rank + 1}`;
}

export type GroupDim =
	| "model"
	| "provider"
	| "project"
	| "space"
	| "thread"
	| "purpose";

/** 有名字的用途（文案键：`memory:extract` 的冒号写成 `-`） */
const PURPOSES = [
	"title",
	"title-drift",
	"title-fork",
	"auto-thinking",
	"auto-prewalk",
	"auto-parallel",
	"auto-graph",
	"memory",
	"memory-extract",
	"memory-consolidate",
	"memory-relevance",
	"cache-warm",
	"compaction",
	"compaction-handoff",
	"branch-summary",
	"discarded-turn",
	"btw",
	"recap",
	"step-summary",
	"composer-prediction",
	"commit-message",
	"job-widget",
	"job-caption",
	"task-label",
	"task-completion-probe",
	"unexpected-stop",
	"judge",
	"judge_batch",
	"tool-interceptor",
	"find",
	"web-search",
	"ttsr",
	"omfg",
	"edit-repair",
	"magic-edit",
	"image-gen",
	"image-describe",
	"image-question",
	"media-transcript",
	"character",
	"speech-rewrite",
	"skill-description",
	"extension",
	"unknown",
] as const;

/** 用途的显示名；`<用途>:<细分>` 没有单独的名字时写「用途 · 细分」，认不出的照键显示。 */
function purposeName(key: string, t: TFunction): string {
	const named = (k: string) => {
		const p = PURPOSES.find((x) => x === k.replaceAll(":", "-"));
		return p && t(`stats.purpose.${p}`);
	};
	const whole = named(key);
	if (whole) return whole;
	const cut = key.indexOf(":");
	const base = cut > 0 && named(key.slice(0, cut));
	return base ? `${base} · ${key.slice(cut + 1)}` : key;
}

/**
 * 分组的显示名与全名（`title`，悬停提示）：折叠项为「其他」，空键按维度给（无项目 / 无空间 / 已删除的线程 / 对话回合）；
 * 模型键 `<provider>/<model>` 显示完整的模型名（中转站的 `openrouter/anthropic/x` 只留最后一段），整个键进 title；
 * 图例放不下时用 {@link shortModelLabels}。
 */
export function groupName(
	dim: GroupDim,
	g: { key: string; label?: string },
	t: TFunction,
): { name: string; title: string } {
	if (g.key === OTHER_KEY) return { name: t("stats.other"), title: "" };
	if (g.key === "") {
		const name = t(`stats.emptyKey.${dim}`);
		return { name, title: name };
	}
	if (dim === "model") {
		return { name: g.key.slice(g.key.lastIndexOf("/") + 1), title: g.key };
	}
	if (dim === "provider") return { name: providerLabel(g.key), title: g.key };
	if (dim === "purpose") return { name: purposeName(g.key, t), title: g.key };
	const name = g.label || g.key;
	return { name, title: g.label ? `${g.label} (${g.key})` : g.key };
}

/**
 * 一组模型键的短名（去掉品牌系列名），给窄屏图例用；去完不以字母开头（`gpt-5` → `5`）或与别的重名时用完整的模型名。
 */
export function shortModelLabels(keys: readonly string[]): string[] {
	const names = keys.map((key) => {
		const cut = key.indexOf("/");
		const full = key.slice(key.lastIndexOf("/") + 1);
		const provider = cut > 0 ? key.slice(0, cut) : undefined;
		const short = shortModelName(full, modelBrand(full, provider));
		return { full, short: /^\p{L}/u.test(short) ? short : full };
	});
	return names.map((n) =>
		names.filter((o) => o.short === n.short).length > 1 ? n.full : n.short,
	);
}

/**
 * 用过却算不出花费的写法：有 token 的是模型没有标价；连 token 也没有的是花费未知（按张收费又没返回价格的
 * 出图、没等到结果的请求）。明确未收费的失败不算，已有金额时优先显示金额。
 */
export function unpricedKey(
	list: readonly UsageStat[],
): "noPrice" | "unknown" | undefined {
	if (list.some((s) => s.costUsd > 0)) return undefined;
	if (list.some((s) => tokensOf(s) > 0)) return "noPrice";
	return list.some((s) => s.requests > s.requestErrors || s.unknownCostErrors)
		? "unknown"
		: undefined;
}

/** 四类 token 之和。 */
export function tokensOf(s: UsageStat): number {
	return (
		s.inputTokens + s.outputTokens + s.cacheReadTokens + s.cacheWriteTokens
	);
}

/** 主图纵轴的取值。 */
export function metricOf(metric: MetricKey, s: UsageStat): number {
	if (metric === "cost") return s.costUsd;
	if (metric === "tokens") return tokensOf(s);
	return s.requests;
}

/** 花费：$100 起不带小数（千位分隔），不足一分写「<$0.01」。 */
export function statCost(usd: number): string {
	if (!Number.isFinite(usd) || usd === 0) return "$0";
	if (usd < 0) return `−${statCost(-usd)}`;
	if (usd < 0.01) return "<$0.01";
	return usd < 100
		? `$${usd.toFixed(2)}`
		: `$${Math.round(usd).toLocaleString("en-US")}`;
}

/** 数量：约三位有效数字，k / M / B；平均下来不到一个写「<1」。 */
export function statCount(n: number): string {
	if (!Number.isFinite(n)) return "0";
	if (n > 0 && n < 1) return "<1";
	if (n < 1000) return String(Math.round(n));
	if (n < 1e6) return `${(n / 1e3).toFixed(n < 1e5 ? 1 : 0)}k`;
	if (n < 1e9) return `${(n / 1e6).toFixed(n < 1e8 ? 1 : 0)}M`;
	return `${(n / 1e9).toFixed(2)}B`;
}

/** 坐标轴上的写法：整数不带小数（`$80`、`40M`）。 */
export function axisMetric(metric: MetricKey, v: number): string {
	if (metric === "cost" && Number.isInteger(v))
		return `$${v.toLocaleString("en-US")}`;
	return formatMetric(metric, v).replace(/\.0(?=[kMB]$)/, "");
}

export function formatMetric(metric: MetricKey, v: number): string {
	return metric === "cost" ? statCost(v) : statCount(v);
}

/** 带正负号的变化量。 */
export function signedMetric(metric: MetricKey, v: number): string {
	return `${v < 0 ? "−" : "+"}${formatMetric(metric, Math.abs(v))}`;
}

/** 占比：不足 1% 写「<1%」。 */
export function formatShare(v: number, total: number): string {
	if (!(total > 0)) return "—";
	const p = (v / total) * 100;
	return p > 0 && p < 1 ? "<1%" : `${Math.round(p)}%`;
}

/** 相对变化：`+12%`、`−7%`；十倍以上写倍数。前一段为 0 时没有意义，返回 null。 */
export function formatChange(cur: number, prev: number): string | null {
	if (!(prev > 0)) return null;
	const d = cur / prev - 1;
	if (d >= 9) return `×${Math.round(cur / prev)}`;
	const pct = Math.round(Math.abs(d) * 100);
	return `${pct === 0 ? "" : d < 0 ? "−" : "+"}${pct}%`;
}

/** 日期 `12/17`；`weekday` 时带星期。 */
export function dayText(ts: number, weekday = false): string {
	const day = new Intl.DateTimeFormat(i18n.language, {
		month: "numeric",
		day: "numeric",
	}).format(ts);
	return weekday
		? `${day} ${new Intl.DateTimeFormat(i18n.language, { weekday: "short" }).format(ts)}`
		: day;
}

/** 范围的首尾日期 `11/27 – 12/26`；只有一天时写那一天。`to` 不含。 */
export function rangeText(from: number, to: number): string {
	const last = to - 1;
	const a = dayText(from);
	const b = dayText(last);
	const years = [from, last].map((t) => new Date(t).getFullYear());
	const cross = years[0] !== years[1];
	if (a === b && !cross) return dayText(from, true);
	return `${cross ? `${years[0]}/` : ""}${a} – ${cross ? `${years[1]}/` : ""}${b}`;
}

/** 比例 → 百分比文本（一位小数以内）；分母为 0 时「—」。 */
export function formatRatio(num: number, den: number): string {
	if (!(den > 0)) return "—";
	const pct = (num / den) * 100;
	return `${pct < 10 && pct > 0 ? pct.toFixed(1) : Math.round(pct)}%`;
}

/** 小时数（图表纵轴、orb 时长）：<10 一位小数。 */
export function formatHours(ms: number): string {
	const h = ms / 3_600_000;
	if (h === 0) return "0h";
	return `${h < 10 ? Number(h.toFixed(1)) : Math.round(h)}h`;
}

/**
 * 时间桶标签：小时 `13:00`、日 `11/14`、周 `W46`、月 `11月` / `Nov`；`long` 时给完整日期（浮层标题）。
 * `start` 是桶起点（毫秒），按浏览器本地时区格式化（窗口本来就按本地时区切）。
 */
export function bucketLabel(
	key: string,
	start: number | undefined,
	grain: Grain,
	long = false,
): string {
	const lng = i18n.language;
	if (grain === "week") {
		const w = /W(\d+)$/.exec(key)?.[1];
		if (!long || start === undefined) return w ? `W${Number(w)}` : key;
		const d = new Intl.DateTimeFormat(lng, { month: "short", day: "numeric" });
		return `${key} · ${d.format(start)}`;
	}
	if (start === undefined) return key;
	if (grain === "hour")
		return new Intl.DateTimeFormat(lng, {
			...(long ? { month: "short", day: "numeric" } : {}),
			hour: "2-digit",
			minute: "2-digit",
			hourCycle: "h23",
		}).format(start);
	if (grain === "month")
		return new Intl.DateTimeFormat(lng, {
			...(long ? { year: "numeric" } : {}),
			month: "short",
		}).format(start);
	return new Intl.DateTimeFormat(
		lng,
		long
			? { year: "numeric", month: "short", day: "numeric", weekday: "short" }
			: { month: "numeric", day: "numeric" },
	).format(start);
}
