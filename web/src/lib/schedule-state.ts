/**
 * 一条定时现在的状态（自动化页的卡片用）：只从接口现有的字段推出来——最近一次运行、连续失败次数、启停与停用原因。
 * 失败原因取运行记录的 `error`：固定码换成短句，其余是服务端给的原文，取第一行。
 */
import type { TFunction } from "i18next";
import type { Schemas } from "../api/client";

type Schedule = Schemas["Schedule"];
type ScheduleRun = Schemas["ScheduleRun"];

export type ScheduleState =
	| "running"
	| "queued"
	| "need"
	/** 有一次没结束，但记录里翻不到它：不知道在跑还是在等人 */
	| "open"
	| "failed"
	| "off"
	| "never"
	| "skipped"
	| "ok";

const isOpen = (r: ScheduleRun) =>
	r.status === "pending" ||
	r.status === "running" ||
	r.status === "needs_input";

/** 最近一次盖住了还没结束的那次（到点时上一次没跑完，会多记一条跳过）：这时要去运行记录里找。 */
export function hidesOpenRun(s: Schedule): boolean {
	return s.openRuns > 0 && s.lastRun !== undefined && !isOpen(s.lastRun);
}

/**
 * 卡片该说的那一次：没结束的优先，其中在等回答的又优先；没有就是最近一次。
 * 明知有没结束的却找不到（被太多次「跳过」挤出了取回的记录，或记录还没读到）时为 null，不拿最近一次冒充。
 */
export function currentRun(
	s: Schedule,
	runs: readonly ScheduleRun[] | undefined,
): ScheduleRun | null | undefined {
	if (!hidesOpenRun(s)) return s.lastRun;
	return (
		runs?.find((r) => r.status === "needs_input") ?? runs?.find(isOpen) ?? null
	);
}

/**
 * `run` 是 `currentRun`。失败的只有两种不再催：主人自己停的（他已经知道了），以及停用后又手动跑成的。
 * 一次性的、到了截止时间的，触发那一刻就停用了（`done`），那一次失败照样算失败。
 */
export function scheduleState(
	s: Schedule,
	run: ScheduleRun | null | undefined = s.lastRun,
): ScheduleState {
	if (run === null) return "open";
	const last = run?.status;
	if (last === "running") return "running";
	if (last === "pending") return "queued";
	if (last === "needs_input") return "need";
	const stillFails =
		s.enabled || s.pausedReason === "failures" || s.pausedReason === "done";
	if (last === "failed" && stillFails) return "failed";
	if (!s.enabled) return "off";
	if (last === undefined) return "never";
	return last === "skipped" ? "skipped" : "ok";
}

/** 存档损坏和连续失败都计入 failures，但前者第一次就暂停。 */
export function archivePaused(s: Schedule): boolean {
	return (
		s.pausedReason === "failures" &&
		s.lastRun?.error === "workspace_archive_corrupt"
	);
}

export function pauseLabel(s: Schedule, t: TFunction): string {
	if (archivePaused(s)) return t("schedule.archivePaused");
	return s.pausedReason
		? t(`schedule.pausedReason.${s.pausedReason}`)
		: t("schedule.paused");
}

/** 要主人动手的：失败了，或停下来等他回答（说不准时也算，免得漏掉）。 */
export function needsOwner(state: ScheduleState): boolean {
	return state === "failed" || state === "need" || state === "open";
}

/** 一次运行用了多久；还没结束的算到 `now`。 */
export function runMs(run: ScheduleRun, now: number): number {
	return Math.max(0, (run.finishedAt ?? now) - run.startedAt);
}

/** 时长短句：不到 1 分 / 4 分 / 1 小时 20 分。 */
export function formatRunTime(ms: number, t: TFunction): string {
	if (ms < 60_000) return t("automation.time.under");
	const min = Math.round(ms / 60_000);
	if (min < 60) return t("automation.time.min", { n: min });
	const h = Math.floor(min / 60);
	return min % 60 === 0
		? t("automation.time.hour", { h })
		: t("automation.time.hourMin", { h, m: min % 60 });
}

/** 两个时刻隔几个日历日（按本地零点算，换夏令时那天也不差）。 */
function calendarDays(at: number, now: number): number {
	const start = (ts: number) => new Date(ts).setHours(0, 0, 0, 0);
	return Math.round((start(at) - start(now)) / 86_400_000);
}

/** 离下次还有多久（一天之内用；再远写日子就够了，见 `formatNext`）。 */
export function formatUntil(at: number, now: number, t: TFunction): string {
	const min = Math.round((at - now) / 60_000);
	if (min < 1) return t("automation.until.now");
	if (min < 60) return t("automation.until.min", { n: min });
	const h = Math.floor(min / 60);
	return min % 60 === 0
		? t("automation.until.hour", { h })
		: t("automation.until.hourMin", { h, m: min % 60 });
}

/** 钟点，一律 24 小时制两位（大字时间与时间轴）。 */
export function clockOf(at: number): string {
	const d = new Date(at);
	return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

/** 哪一天：今天、明天，一周内写星期，再远写月日。 */
export function dayOf(
	at: number,
	now: number,
	lang: string,
	t: TFunction,
): string {
	const days = calendarDays(at, now);
	if (days === 0) return t("automation.day.today");
	if (days === 1) return t("automation.day.tomorrow");
	return new Intl.DateTimeFormat(
		lang,
		days > 1 && days < 7
			? { weekday: "short" }
			: { month: "short", day: "numeric" },
	).format(at);
}

/** 卡片上的下一次：一天之内是「明天，9 小时后」，再远只写「明天」「周三」。 */
export function formatNext(
	at: number,
	now: number,
	lang: string,
	t: TFunction,
): string {
	const day = dayOf(at, now, lang, t);
	return at - now > 86_400_000
		? day
		: `${day}${t("automation.comma")}${formatUntil(at, now, t)}`;
}

/** 有短句的运行原因。键是服务端给的任意串，用 Map 免得撞上对象原型上的名字。 */
const REASONS = new Map<string, string>(
	(
		[
			"aborted",
			"agent_crashed",
			"agent_exited",
			"deliver_timeout",
			"environment_missing",
			"gate",
			"github_agent_required",
			"interrupted",
			"outcome_unknown",
			"overlap",
			"overlap_cap",
			"project_archived",
			"stale",
			"thread_archived",
			"thread_deleted",
			"thread_error",
			"workspace_archive_corrupt",
		] as const
	).map((c) => [c, `automation.reason.${c}`]),
);

/** 固定码的短句；不认识的（创建线程失败等原文）为 undefined。 */
export function knownReason(
	error: string | undefined,
	t: TFunction,
): string | undefined {
	const key = REASONS.get(error ?? "");
	return key && t(key as "automation.reason.gate");
}

/** 一次运行没跑成（或没跑）的原因，一行。 */
export function runReason(
	run: ScheduleRun | undefined,
	t: TFunction,
): string | undefined {
	const raw = run?.error?.trim();
	return raw ? (knownReason(raw, t) ?? raw.split("\n")[0]) : undefined;
}
