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
	| "failed"
	| "off"
	| "never"
	| "skipped"
	| "ok";

/** 正在跑、在等人的排最前；连续失败被系统停掉的仍算失败，主人自己停的不算（他已经知道了）。 */
export function scheduleState(s: Schedule): ScheduleState {
	const last = s.lastRun?.status;
	if (last === "running") return "running";
	if (last === "pending") return "queued";
	if (last === "needs_input") return "need";
	if (!s.enabled) return s.pausedReason === "failures" ? "failed" : "off";
	if (last === "failed") return "failed";
	if (last === undefined) return "never";
	return last === "skipped" ? "skipped" : "ok";
}

/** 要主人动手的：失败了，或停下来等他回答。 */
export function needsOwner(s: Schedule): boolean {
	const state = scheduleState(s);
	return state === "failed" || state === "need";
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

/** 离下次还有多久。 */
export function formatUntil(ms: number, t: TFunction): string {
	const min = Math.round(ms / 60_000);
	if (min < 1) return t("automation.until.now");
	if (min < 60) return t("automation.until.min", { n: min });
	const h = Math.floor(min / 60);
	if (h >= 24) return t("automation.until.day", { count: Math.floor(h / 24) });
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
	const start = (ts: number) => new Date(ts).setHours(0, 0, 0, 0);
	const days = Math.round((start(at) - start(now)) / 86_400_000);
	if (days === 0) return t("automation.day.today");
	if (days === 1) return t("automation.day.tomorrow");
	return new Intl.DateTimeFormat(
		lang,
		days > 1 && days < 7
			? { weekday: "short" }
			: { month: "short", day: "numeric" },
	).format(at);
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
