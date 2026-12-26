/** 自动化卡片的状态判断、时间短句与时间轴排布。 */
import { expect, it } from "vitest";
import { layoutDay } from "../components/automations/DayTimeline";
import i18n from "../i18n";
import { schedules } from "../mock/fixtures";
import { cronClock, describeRhythm } from "./schedule";
import {
	currentRun,
	dayOf,
	formatRunTime,
	formatUntil,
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

it("主人自己停掉的失败不再催他；系统停掉的、一次性的失败仍要处理", () => {
	const off = (pausedReason: NonNullable<typeof base.pausedReason>) => ({
		enabled: false,
		pausedReason,
	});
	expect(scheduleState(with_("failed"))).toBe("failed");
	expect(scheduleState(with_("failed", off("failures")))).toBe("failed");
	// 一次性的触发那一刻就停用了，失败不能藏在「已结束」后面
	expect(scheduleState(with_("failed", off("done")))).toBe("failed");
	expect(scheduleState(with_("completed", off("done")))).toBe("off");
	expect(scheduleState(with_("failed", off("user")))).toBe("off");
	// 被停掉后手动跑成了：不再算失败
	expect(scheduleState(with_("completed", off("failures")))).toBe("off");
	expect(scheduleState(with_("running", off("user")))).toBe("running");
	expect(scheduleState(with_(undefined))).toBe("never");
});

it("在等回答的那次被后一次「跳过」盖住时，仍按在等回答算", () => {
	const s = with_("skipped", { openRuns: 1 });
	const runs = [
		{ ...run, id: "c", status: "skipped" as const },
		{ ...run, id: "b", status: "needs_input" as const },
		{ ...run, id: "a", status: "completed" as const },
	];
	expect(scheduleState(s, currentRun(s, runs))).toBe("need");
	// 取回的记录全是跳过，或记录还没读到：不能当成正常
	const skips = Array.from({ length: 24 }, (_, i) => ({
		...run,
		id: `s${i}`,
		status: "skipped" as const,
	}));
	expect(scheduleState(s, currentRun(s, skips))).toBe("open");
	expect(scheduleState(s, currentRun(s, undefined))).toBe("open");
	// 都结束了的跳过就是跳过
	const done = with_("skipped", { openRuns: 0 });
	expect(scheduleState(done, currentRun(done, runs))).toBe("skipped");
});

it("时长与还有多久：整点不带 0 分，不到一分钟不写 0", () => {
	const min = 60_000;
	expect(formatRunTime(20_000, t)).toBe("不到 1 分");
	expect(formatRunTime(60 * min, t)).toBe("1 小时");
	expect(formatRunTime(80 * min, t)).toBe("1 小时 20 分");
	expect(formatUntil(10_000, 0, t)).toBe("马上");
	expect(formatUntil(336 * min, 0, t)).toBe("5 小时 36 分后");
});

it("星期和几天后对得上：跨午夜、跨周、差一点不满 48 小时", () => {
	// 2026-12-27 是周日
	const sun = (h: number, m = 0) => new Date(2026, 11, 27, h, m).getTime();
	const day = (d: number, h: number) => new Date(2026, 11, d, h).getTime();
	const say = (at: number, now: number) =>
		`${dayOf(at, now, "zh-CN", t)}，${formatUntil(at, now, t)}`;
	// 周日凌晨看周一 9:30：是明天，不是两天后
	expect(say(new Date(2026, 11, 28, 9, 30).getTime(), sun(1))).toBe(
		"明天，32 小时后",
	);
	expect(say(sun(24), sun(23, 50))).toBe("明天，10 分钟后");
	expect(say(day(29, 9), sun(1))).toBe("周二，2 天后");
	// 还差一小时才满 48 小时，仍是隔两天
	expect(say(day(29, 9), sun(10))).toBe("周二，2 天后");
	// 同是周日但在下一周：写日期，不写成今天的星期
	expect(say(day(27 + 7, 9), sun(10))).toBe("1月3日，7 天后");
});

it("定时的时区和浏览器不同：大字和哪一天都按浏览器，节拍写明原来的时区", () => {
	const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
	const other =
		zone === "Pacific/Kiritimati" ? "Pacific/Pago_Pago" : "Pacific/Kiritimati";
	const s = {
		kind: "cron" as const,
		cron: "30 9 * * 1",
		timezone: other,
	};
	expect(describeRhythm(s, t)).toBe(`每周一 9:30 · ${other}`);
	expect(describeRhythm({ ...s, timezone: zone }, t)).toBe("每周一");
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

it("时间轴：挤在最右边的也各占一处，名字比整条轴还长时只留圆点", () => {
	const at = 23.9 * 3_600_000;
	const spots = layoutDay(
		["甲", "乙", "很长的名字".repeat(8)].map((title) => ({ at, title })),
		0,
		300,
	);
	expect(new Set(spots.map((s) => s.x)).size).toBe(3);
	for (const s of spots) expect(s.x).toBeLessThanOrEqual(300);
	expect(spots[2]?.label).toBeUndefined();
});
