/**
 * 定时的显示与表单换算（M9）：表达式摘要 `describeSchedule`、cron 预设、`every` 时长串的拆分与拼接、
 * 定义 → 表单输入（`inputOfSchedule`）、运行前闸门的命令摘要（`gateCommandSummary`）。
 * 只做显示，校验以服务端（`internal/schedule/spec.go`）为准。
 */
import type { TFunction } from "i18next";
import type { Schemas } from "../api/client";
import { formatDateTime } from "./format";

type ScheduleLike = Pick<
	Schemas["Schedule"],
	"kind" | "cron" | "every" | "at" | "timezone"
>;

/** 对话框里的四个 cron 预设（摘要见 `describeCron`）。 */
export const CRON_PRESETS = [
	{ key: "daily9", cron: "0 9 * * *" },
	{ key: "weekdays9", cron: "0 9 * * 1-5" },
	{ key: "hourly", cron: "0 * * * *" },
	{ key: "monday9", cron: "0 9 * * 1" },
] as const;

export type CronPresetKey = (typeof CRON_PRESETS)[number]["key"];

/** 可用占位符（投递时由服务端替换）。 */
export const SCHEDULE_PLACEHOLDERS = [
	"{{now}}",
	"{{date}}",
	"{{scheduled_at}}",
	"{{run_number}}",
	"{{last_run_at}}",
] as const;

/** 运行前闸门的执行上限缺省值（秒；服务端接受 1–600）。 */
export const GATE_TIMEOUT_DEFAULT = 60;

export function cronPreset(cron: string | undefined): CronPresetKey | null {
	const norm = (cron ?? "").trim().replace(/\s+/g, " ");
	return CRON_PRESETS.find((p) => p.cron === norm)?.key ?? null;
}

/** Go 时长串（`30m0s`、`1h30m0s`、`90s`、`2h`）→ 秒；无法解析为 null。 */
export function parseGoDuration(s: string | undefined): number | null {
	if (!s) return null;
	const re = /(\d+(?:\.\d+)?)(h|m|s)/g;
	let total = 0;
	let consumed = 0;
	for (const m of s.matchAll(re)) {
		const n = Number(m[1]);
		total += n * (m[2] === "h" ? 3600 : m[2] === "m" ? 60 : 1);
		consumed += m[0].length;
	}
	return consumed === s.length && consumed > 0 ? total : null;
}

export type EveryUnit = "s" | "m" | "h" | "d";

/**
 * 秒 → 表单里的「数值 + 单位」：依次试天、小时、分钟、秒，取能整除的最大单位。服务端接受任意 ≥1 分钟的整秒间隔
 * （`internal/schedule/spec.go`），不能整除分钟时落到秒，保证读入后原样保存。
 */
export function splitEvery(seconds: number): {
	value: number;
	unit: EveryUnit;
} {
	const s = Math.max(1, Math.round(seconds));
	if (s % 86_400 === 0) return { value: s / 86_400, unit: "d" };
	if (s % 3600 === 0) return { value: s / 3600, unit: "h" };
	if (s % 60 === 0) return { value: s / 60, unit: "m" };
	return { value: s, unit: "s" };
}

/** 表单的「数值 + 单位」→ 服务端接受的时长串（天换算成小时：Go 不认 `d`）。 */
export function joinEvery(value: number, unit: EveryUnit): string {
	const n = Math.max(1, Math.floor(value));
	if (unit === "d") return `${n * 24}h`;
	return `${n}${unit}`;
}

/** 浏览器所在的 IANA 时区（取不到时 UTC）。 */
export function browserZone(): string {
	try {
		return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
	} catch {
		return "UTC";
	}
}

/** 间隔短语：每天 / 整天 / 整小时 / 小时加分钟 / 分钟 / 秒（不能整除分钟时按秒，不四舍五入）。 */
export function describeEvery(seconds: number, t: TFunction): string {
	if (seconds === 86_400) return t("schedule.describe.daily");
	if (seconds % 86_400 === 0)
		return t("schedule.describe.everyDays", { n: seconds / 86_400 });
	if (seconds % 3600 === 0)
		return t("schedule.describe.everyHours", { n: seconds / 3600 });
	if (seconds % 60 !== 0)
		return t("schedule.describe.everySeconds", { n: seconds });
	if (seconds >= 3600)
		return t("schedule.describe.everyHm", {
			h: Math.floor(seconds / 3600),
			m: (seconds % 3600) / 60,
		});
	return t("schedule.describe.everyMinutes", { n: seconds / 60 });
}

/** `2`、`1-5`、`1,3,5` → 排好序的数字；带 `*`、步长或越界为 null。 */
function cronList(field: string, min: number, max: number): number[] | null {
	const out = new Set<number>();
	for (const part of field.split(",")) {
		const m = /^(\d+)(?:-(\d+))?$/.exec(part);
		const from = Number(m?.[1]);
		const to = Number(m?.[2] ?? m?.[1]);
		if (!m || from < min || to > max || from > to) return null;
		for (let n = from; n <= to; n++) out.add(n);
	}
	return [...out].sort((a, b) => a - b);
}

/** 能把一天（一小时）整除的步长：`*` 后接 `/n`；其余的间隔不均匀，不翻。 */
function cronStep(field: string, whole: number): number | null {
	const n = Number(/^\*\/(\d+)$/.exec(field)?.[1]);
	return n > 0 && whole % n === 0 ? n : null;
}

type DayRule = "daily" | "weekdays" | "weekends" | "weekly" | "monthly";

/**
 * 常见的 cron 表达式 → 短语：每天、工作日、周末、每周几、每月几号的一个或几个钟点，每小时第几分，每隔几分钟、几小时。
 * 其余返回 null，由调用方显示原文。`time: false`：钟点另有地方显示，只说哪些天。
 */
export function describeCron(
	cron: string,
	t: TFunction,
	{ time: withTime = true }: { time?: boolean } = {},
): string | null {
	const [min, hour, dom, mon, dow, more] = cron.trim().split(/\s+/);
	if (!min || !hour || !dom || mon !== "*" || !dow || more) return null;
	const anyDay = dom === "*" && dow === "*";
	if (hour === "*") {
		if (!anyDay) return null;
		const step = cronStep(min, 60);
		if (step !== null || min === "*") return describeEvery((step ?? 1) * 60, t);
		if (min === "0") return t("schedule.preset.hourly");
		const at = cronList(min, 0, 59);
		return at?.length === 1
			? t("schedule.describe.hourlyAt", { m: at[0] })
			: null;
	}
	const minutes = cronList(min, 0, 59);
	if (minutes?.length !== 1) return null;
	const mm = String(minutes[0]).padStart(2, "0");
	const step = cronStep(hour, 24);
	if (step === 1)
		return anyDay && mm === "00" ? t("schedule.preset.hourly") : null;
	// 按当地钟点执行，不是固定间隔（换夏令时那天会差一小时）：写出钟点，太多就写从几点起
	if (step !== null && step < 6)
		return anyDay && mm === "00"
			? t("schedule.describe.dailyEveryHours", { n: step })
			: null;
	const hours =
		step === null
			? cronList(hour, 0, 23)
			: Array.from({ length: 24 / step }, (_, i) => i * step);
	if (!hours || hours.length > 4) return null;
	const sep = t("schedule.describe.sep");
	const time = withTime ? hours.map((h) => `${h}:${mm}`).join(sep) : "";
	const say = (key: DayRule, days = "") =>
		withTime
			? t(`schedule.describe.${key}At` as "schedule.describe.weeklyAt", {
					time,
					days,
				})
			: t(`schedule.describe.${key}` as "schedule.describe.weekly", { days });
	if (anyDay) return say("daily");
	if (dow === "*") {
		const days = cronList(dom, 1, 31);
		return days && days.length <= 4 ? say("monthly", days.join(sep)) : null;
	}
	if (dom !== "*") return null;
	const week = cronList(dow, 0, 6);
	if (!week) return null;
	// 周日排在最后
	const days = [...new Set(week.map((d) => d || 7))].sort((a, b) => a - b);
	const set = days.join("");
	if (set === "1234567") return say("daily");
	if (set === "12345") return say("weekdays");
	if (set === "67") return say("weekends");
	return say(
		"weekly",
		days
			.map((d) => t(`schedule.describe.day.${d as 1 | 2 | 3 | 4 | 5 | 6 | 7}`))
			.join(sep),
	);
}

/**
 * 表达式摘要：`every` →「每 30 分钟」；`once` → 本地化时间；`manual` →「手动 / Webhook 触发」；`cron` 能翻成短语时给短语
 * （时区与浏览器不同时补上时区），否则原样显示表达式 + 时区。
 */
export function describeSchedule(s: ScheduleLike, t: TFunction): string {
	if (s.kind === "manual") return t("schedule.describe.manual");
	if (s.kind === "every") {
		const sec = parseGoDuration(s.every);
		return sec === null ? (s.every ?? "") : describeEvery(sec, t);
	}
	if (s.kind === "once")
		return s.at === undefined
			? t("schedule.describe.onceUnset")
			: t("schedule.describe.once", { time: formatDateTime(s.at) });
	const zone = s.timezone || "UTC";
	const phrase = describeCron(s.cron ?? "", t);
	if (phrase) return zone === browserZone() ? phrase : `${phrase} · ${zone}`;
	return `${(s.cron ?? "").trim()} · ${zone}`;
}

/** 每次都在同一个钟点跑的 cron → `09:00`；一天几次、按步长或翻不了的为 null。 */
export function cronClock(cron: string | undefined): string | null {
	const [min = "", hour = "", ...rest] = (cron ?? "").trim().split(/\s+/);
	const m = cronList(min, 0, 59);
	const h = cronList(hour, 0, 23);
	return rest.length === 3 && m?.length === 1 && h?.length === 1
		? `${String(h[0]).padStart(2, "0")}:${String(m[0]).padStart(2, "0")}`
		: null;
}

/** 多久跑一次，不带钟点（钟点在旁边用大字显示）：「每天」「每周五」「每 6 小时」；带不同时区的仍写全。 */
export function describeRhythm(s: ScheduleLike, t: TFunction): string {
	if (s.kind === "once") return t("schedule.describe.onceOnly");
	const days =
		s.kind === "cron" &&
		cronClock(s.cron) &&
		(s.timezone || "UTC") === browserZone() &&
		describeCron(s.cron ?? "", t, { time: false });
	return days || describeSchedule(s, t);
}

/** 确认卡上的重复规则（cron 或时长串）→ 短语；翻不了的原样。 */
export function describeRepeat(rule: string, t: TFunction): string {
	const sec = parseGoDuration(rule);
	return sec === null ? (describeCron(rule, t) ?? rule) : describeEvery(sec, t);
}

/** 已有定义 → 表单输入（去掉只读字段）。 */
export function inputOfSchedule(
	s: Schemas["Schedule"],
): Schemas["ScheduleInput"] {
	return {
		mode: s.mode,
		...(s.threadId ? { threadId: s.threadId } : {}),
		name: s.name,
		kind: s.kind,
		...(s.cron !== undefined ? { cron: s.cron } : {}),
		...(s.every !== undefined ? { every: s.every } : {}),
		...(s.at !== undefined ? { at: s.at } : {}),
		timezone: s.timezone,
		...(s.endsAt !== undefined ? { endsAt: s.endsAt } : {}),
		prompt: s.prompt,
		enabled: s.enabled,
		...(s.projectId ? { projectId: s.projectId } : {}),
		...(s.spaceId ? { spaceId: s.spaceId } : {}),
		...(s.model ? { model: s.model } : {}),
		...(s.thinkingLevel ? { thinkingLevel: s.thinkingLevel } : {}),
		...(s.provider ? { provider: s.provider } : {}),
		...(s.orbType ? { orbType: s.orbType } : {}),
		overlap: s.overlap,
		keepLast: s.keepLast,
		// PUT 整份替换：漏带闸门就会把它清掉
		...(s.gate ? { gate: s.gate } : {}),
	};
}

/** 闸门命令的一行摘要：取第一个非空行，超过 `max` 个字符截断；还有后续行时补省略号。 */
export function gateCommandSummary(command: string, max = 40): string {
	const lines = command
		.split("\n")
		.map((l) => l.trim())
		.filter(Boolean);
	const first = lines[0] ?? "";
	if (first.length > max) return `${first.slice(0, max)}…`;
	return lines.length > 1 ? `${first} …` : first;
}

/** 侧栏 / 列表里给定时的显示名：有名字用名字，线程内定时无名时取兜底文案。 */
export function scheduleLabel(
	s: Pick<Schemas["Schedule"], "name"> | undefined,
	fallback: string,
): string {
	return s?.name.trim() || fallback;
}
