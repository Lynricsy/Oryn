/** 自动化卡片的状态判断、时间短句与时间轴排布。 */
import { expect, it } from "vitest";
import { layoutDay } from "../components/automations/DayTimeline";
import i18n from "../i18n";
import { schedules } from "../mock/fixtures";
import { cronClock, describeRhythm } from "./schedule";
import {
	formatRunTime,
	formatUntil,
	needsOwner,
	runReason,
	scheduleState,
} from "./schedule-state";

const t = i18n.getFixedT("zh-CN");
const base = schedules[0] as (typeof schedules)[number];
const run = base.lastRun as NonNullable<typeof base.lastRun>;
const with_ = (
	status: typeof run.status | undefined,
	p: Partial<typeof base> = {},
) => ({
	...base,
	lastRun: status && { ...run, status },
	...p,
});

it("主人自己停掉的失败不再催他，系统停掉的仍要处理", () => {
	expect(needsOwner(with_("failed"))).toBe(true);
	const auto = with_("failed", { enabled: false, pausedReason: "failures" });
	expect(scheduleState(auto)).toBe("failed");
	const own = with_("failed", { enabled: false, pausedReason: "user" });
	expect(scheduleState(own)).toBe("off");
	expect(needsOwner(own)).toBe(false);
	// 停着时手动触发的那次照样显示在跑、在等人
	expect(scheduleState(with_("running", { enabled: false }))).toBe("running");
	expect(needsOwner(with_("needs_input", { enabled: false }))).toBe(true);
	expect(scheduleState(with_(undefined))).toBe("never");
});

it("时长与还有多久：整点不带 0 分，不到一分钟不写 0", () => {
	const min = 60_000;
	expect(formatRunTime(20_000, t)).toBe("不到 1 分");
	expect(formatRunTime(60 * min, t)).toBe("1 小时");
	expect(formatRunTime(80 * min, t)).toBe("1 小时 20 分");
	expect(formatUntil(10_000, t)).toBe("马上");
	expect(formatUntil(336 * min, t)).toBe("5 小时 36 分后");
	expect(formatUntil(50 * 60 * min, t)).toBe("2 天后");
});

it("失败原因：固定码换成短句，原文只取第一行，对象原型上的名字不会误中", () => {
	expect(runReason({ ...run, error: "agent_exited" }, t)).toBe(
		"agent 中途退出",
	);
	expect(runReason({ ...run, error: "429 Too Many\nretry later" }, t)).toBe(
		"429 Too Many",
	);
	expect(runReason({ ...run, error: "constructor" }, t)).toBe("constructor");
	expect(runReason({ ...run, error: undefined }, t)).toBeUndefined();
});

it("钟点单独用大字显示时，节拍不再重复它；一天几次的仍写全", () => {
	const cron = (c: string) => ({
		kind: "cron" as const,
		cron: c,
		timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
	});
	expect(cronClock("30 18 * * 5")).toBe("18:30");
	expect(describeRhythm(cron("30 18 * * 5"), t)).toBe("每周五");
	expect(describeRhythm(cron("0 9 * * 1-5"), t)).toBe("工作日");
	expect(cronClock("0 9,18 * * *")).toBeNull();
	expect(describeRhythm(cron("0 9,18 * * *"), t)).toBe("每天 9:00、18:00");
	expect(cronClock("0 * * * *")).toBeNull();
});

it("时间轴：同一时刻的圆点错开，同一行的名字不重叠、不出边", () => {
	const now = 0;
	const at = [2, 2, 2.1, 9, 23.9].map((h) => h * 3_600_000);
	const W = 640;
	const spots = layoutDay(
		at.map((x) => ({ at: x, title: "夜间全量测试" })),
		now,
		W,
	);
	const xs = spots.map((s) => s.x);
	for (let i = 1; i < xs.length; i++)
		expect((xs[i] as number) - (xs[i - 1] as number)).toBeGreaterThanOrEqual(
			10,
		);
	const w = 48 + 6 * 12;
	const labels = spots.flatMap((s) => (s.label ? [s.label] : []));
	// 第三个挤在一起的只留圆点
	expect(labels).toHaveLength(4);
	for (const l of labels) expect(l.x + w).toBeLessThanOrEqual(W);
	for (const lane of [0, 1]) {
		const row = labels.filter((l) => l.lane === lane);
		for (let i = 1; i < row.length; i++)
			expect(row[i]?.x).toBeGreaterThanOrEqual((row[i - 1]?.x as number) + w);
	}
});
