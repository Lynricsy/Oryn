/** 显示格式化（随当前界面语言）。 */
import i18n from "../i18n";

export function formatCost(usd: number): string {
	if (!Number.isFinite(usd) || usd === 0) return "$0";
	if (usd < 0.01) return `$${usd.toFixed(4)}`;
	return `$${usd.toFixed(2)}`;
}

export function formatTokens(n: number): string {
	if (!Number.isFinite(n)) return "0";
	if (n < 1000) return String(Math.round(n));
	if (n < 1_000_000) return `${(n / 1000).toFixed(n < 10_000 ? 1 : 0)}k`;
	return `${(n / 1_000_000).toFixed(1)}M`;
}

export function formatDuration(ms: number): string {
	if (!Number.isFinite(ms) || ms < 0) return "";
	if (ms < 1000) return `${Math.round(ms)}ms`;
	const s = ms / 1000;
	if (s < 60) return `${s.toFixed(s < 10 ? 1 : 0)}s`;
	const m = Math.floor(s / 60);
	if (m < 60) return `${m}m ${Math.round(s % 60)}s`;
	return `${Math.floor(m / 60)}h ${m % 60}m`;
}

/** 已运行时长：只取最大单位（47 分钟 / 3 小时 / 2 天），不足一分钟写「<1 分钟」；单位文字交给 Intl 按界面语言给出。 */
export function formatUptime(
	ms: number,
	lang: string,
	unitDisplay: "long" | "short" = "long",
): string {
	const min = Math.max(1, Math.floor(ms / 60_000));
	const [n, unit] =
		min < 60
			? [min, "minute"]
			: min < 1440
				? [Math.floor(min / 60), "hour"]
				: [Math.floor(min / 1440), "day"];
	const text = new Intl.NumberFormat(lang, {
		style: "unit",
		unit,
		unitDisplay,
	}).format(n);
	return ms < 60_000 ? `<${text}` : text;
}

/** 一次用时：不足一分钟写秒，往上同 `formatUptime`，单位都用短写；不到半秒的按 1 秒写。 */
export function formatTook(ms: number, lang: string): string {
	if (ms >= 59_500) return formatUptime(Math.max(ms, 60_000), lang, "short");
	return new Intl.NumberFormat(lang, {
		style: "unit",
		unit: "second",
		unitDisplay: "short",
	}).format(Math.max(1, Math.round(ms / 1000)));
}

const UNITS: [Intl.RelativeTimeFormatUnit, number][] = [
	["year", 365 * 24 * 3600_000],
	["month", 30 * 24 * 3600_000],
	["week", 7 * 24 * 3600_000],
	["day", 24 * 3600_000],
	["hour", 3600_000],
	["minute", 60_000],
];

// 长列表同一帧会格式化许多行；只保留当前语言的实例，切换语言后按需重建。
let relative: { lang: string; formatter: Intl.RelativeTimeFormat } | undefined;

export function formatRelative(ts: number, now = Date.now()): string {
	const diff = ts - now;
	const lang = i18n.language;
	if (!relative || relative.lang !== lang) {
		relative = {
			lang,
			formatter: new Intl.RelativeTimeFormat(lang, {
				numeric: "auto",
				style: "narrow",
			}),
		};
	}
	const rtf = relative.formatter;
	for (const [unit, ms] of UNITS) {
		if (Math.abs(diff) >= ms) return rtf.format(Math.round(diff / ms), unit);
	}
	return rtf.format(0, "minute");
}

export function formatDateTime(ts: number): string {
	return new Intl.DateTimeFormat(i18n.language, {
		dateStyle: "medium",
		timeStyle: "short",
	}).format(ts);
}

/** 长列表里每行都要的时间格式：实例留着用，语言或时区变了才重建（新建一个比格式化慢几十倍）。 */
function keptFormat(
	options: Intl.DateTimeFormatOptions,
): (at: number, lang: string) => string {
	let kept: { key: string; formatter: Intl.DateTimeFormat } | undefined;
	return (at, lang) => {
		const key = `${lang} ${new Date().getTimezoneOffset()}`;
		if (kept?.key !== key)
			kept = { key, formatter: new Intl.DateTimeFormat(lang, options) };
		return kept.formatter.format(at);
	};
}

/** 时刻（时:分），按给定语言：时间线行尾、主线气泡悬停时显示。 */
export const formatClock = keptFormat({ hour: "numeric", minute: "2-digit" });

/** 紧凑的月日 + 时分（如 `12/5 08:46`），窄行里的期限用；完整时间放悬停提示（`formatDateTime`）。 */
export const formatShortDateTime = (ts: number): string =>
	shortDateTime(ts, i18n.language);
const shortDateTime = keptFormat({
	month: "numeric",
	day: "numeric",
	hour: "2-digit",
	minute: "2-digit",
});

/** 字节数：<1KiB 为 B，<1MiB 为 KB，<1GiB 为 MB（一位小数），否则 GB。 */
export function formatBytes(n: number): string {
	if (n < 1024) return `${n} B`;
	if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`;
	if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`;
	return `${(n / 1024 / 1024 / 1024).toFixed(1)} GB`;
}

/** 百分比取整；非有限数显示「—」。 */
export function formatPercent(n: number): string {
	return Number.isFinite(n) ? `${Math.round(n)}%` : "—";
}

/** 内存（MB 输入）：<1024 显示 MB，否则 GB 至多一位小数并去掉 `.0`。 */
export function formatMemoryMB(mb: number): string {
	if (mb < 1024) return `${Math.round(mb)} MB`;
	return `${Number((mb / 1024).toFixed(1))} GB`;
}

/** 核数（可为小数）：整数原样，否则至多一位小数。 */
export function formatCpus(n: number): string {
	return Number.isInteger(n) ? String(n) : Number(n.toFixed(1)).toString();
}

/** orb CPU 读数（`OrbMetricSample` 或 `ProviderLiveMetrics`）：cpuPct 以单核为 100，cpuLimitCores 是可用核数。 */
type CpuReading = { cpuPct: number; cpuLimitCores?: number };

/**
 * 占可用 CPU 的比例（0–100，与宿主机 CPU% 同义）：带核数时为 cpuPct / cpuLimitCores 并夹到 0..100；
 * 旧 orbd 不报核数时原样返回 cpuPct（保持原读数）。
 */
export function cpuShare(s: CpuReading): number {
	const cores = s.cpuLimitCores ?? 0;
	return cores > 0 ? Math.min(Math.max(s.cpuPct / cores, 0), 100) : s.cpuPct;
}

/** 「3.4 / 16 核」：实际占用核数 / 可用核数；不知道可用核数时为 undefined。 */
export function formatCoresUsed(s: CpuReading): string | undefined {
	const cores = s.cpuLimitCores ?? 0;
	if (cores <= 0) return undefined;
	return i18n.t("panel.coresUsed", {
		used: formatCpus(Math.max(s.cpuPct, 0) / 100),
		n: formatCpus(cores),
	});
}

/** orb 规格的核数：0 表示不限（不限资源的 docker 类型，或 runner / 协调 orb）。 */
export function formatOrbCpus(cpus: number): string {
	return cpus > 0
		? i18n.t("panel.cores", { n: formatCpus(cpus) })
		: i18n.t("panel.cpuUnlimited");
}

/** orb 规格的内存（MiB）：0 表示不限。 */
export function formatOrbMemory(mb: number): string {
	return mb > 0 ? formatMemoryMB(mb) : i18n.t("panel.memoryUnlimited");
}

/** orb 规格的紧凑写法 `4C / 8 GB`：为 0 的一项写「不限」，两项都为 0 时合成一句。 */
export function formatOrbSpec(cpus: number, memoryMB: number): string {
	if (cpus <= 0 && memoryMB <= 0) return i18n.t("panel.resourcesUnlimited");
	const cpu = cpus > 0 ? `${formatCpus(cpus)}C` : i18n.t("panel.cpuUnlimited");
	return `${cpu} / ${formatOrbMemory(memoryMB)}`;
}

/** 配额读数后补「· N 台不限」：不限资源的 orb 没有配额可加，单独点明台数。 */
export function withUnlimitedCount(text: string, n: number): string {
	return n > 0
		? i18n.t("providers.overview.node.withUnlimited", { text, n })
		: text;
}

let count: { lang: string; formatter: Intl.NumberFormat } | undefined;

/** 计数按界面语言分组（如 48,200）。 */
export function formatCount(n: number): string {
	const lang = i18n.language;
	if (!count || count.lang !== lang)
		count = { lang, formatter: new Intl.NumberFormat(lang) };
	return count.formatter.format(n);
}

/** 改动行数这类只看大小的数：`950`、`2.7k`、`69k`。 */
export function formatShort(n: number): string {
	if (n < 1000) return String(n);
	const [v, unit] = n < 999_500 ? [n / 1000, "k"] : [n / 1_000_000, "M"];
	return `${v < 9.95 ? v.toFixed(1).replace(/\.0$/, "") : Math.round(v)}${unit}`;
}

/** 本地日期 `YYYY-MM-DD`，用来按天分组。 */
export function dayKey(ts: number): string {
	const d = new Date(ts);
	const pad = (n: number) => String(n).padStart(2, "0");
	return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}
