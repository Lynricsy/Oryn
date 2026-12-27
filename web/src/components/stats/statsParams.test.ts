import { describe, expect, it } from "vitest";
import {
	alignPrevious,
	coarseGrain,
	comparisonOf,
	DEFAULT_PARAMS,
	daysWindow,
	grainFor,
	parseStatsParams,
	statsSearch,
	statsWindow,
} from "./statsParams";

/** 本地时间 2026-11-15 14:30（窗口按本地零点切，与测试机时区无关）。 */
const NOW = new Date(2026, 10, 15, 14, 30).getTime();
const day = (y: number, m: number, d: number) =>
	new Date(y, m - 1, d).getTime();

describe("statsWindow", () => {
	it.each([
		["today", day(2026, 11, 15), 1, "hour"],
		["7d", day(2026, 11, 9), 7, "day"],
		["30d", day(2026, 10, 17), 30, "day"],
		["90d", day(2026, 8, 18), 90, "day"],
		["month", day(2026, 11, 1), 15, "day"],
	] as const)(
		"%s：从本地零点到明天零点，粒度按天数",
		(range, from, days, grain) => {
			const w = statsWindow({ range }, NOW, undefined, "Asia/Shanghai");
			expect(w).toEqual({
				from,
				to: day(2026, 11, 16),
				tz: "Asia/Shanghai",
				days,
				grain,
			});
		},
	);

	it("all：起点取 earliestTs 当天零点；没有时退回 30 天", () => {
		const w = statsWindow(
			{ range: "all" },
			NOW,
			day(2025, 9, 3) + 5 * 3600_000,
		);
		expect(w.from).toBe(day(2025, 9, 3));
		expect(w.grain).toBe("month");
		expect(statsWindow({ range: "all" }, NOW).from).toBe(day(2026, 10, 17));
	});

	it("custom：首尾两天都含；跨 120 天按周", () => {
		const w = statsWindow(
			{ range: "custom", from: "2026-07-01", to: "2026-10-28" },
			NOW,
		);
		expect(w.from).toBe(day(2026, 7, 1));
		expect(w.to).toBe(day(2026, 10, 29));
		expect(w.days).toBe(120);
		expect(w.grain).toBe("week");
	});

	it("粒度阈值：≤2 hour、≤92 day、≤400 week、其余 month；orb / 产出没有 hour", () => {
		expect([1, 2, 3, 92, 93, 400, 401].map(grainFor)).toEqual([
			"hour",
			"hour",
			"day",
			"day",
			"week",
			"week",
			"month",
		]);
		expect(coarseGrain("hour")).toBe("day");
		expect(coarseGrain("week")).toBe("week");
	});
});

describe("comparisonOf", () => {
	const at = (
		range: "today" | "7d" | "30d" | "month" | "all",
		now: number,
		earliest?: number,
	) => comparisonOf(range, statsWindow({ range }, now), now, earliest);
	const old = day(2020, 1, 1);

	it("今天只比昨天同一时刻", () => {
		expect(at("today", NOW, old)).toEqual({
			from: day(2026, 11, 14),
			to: new Date(2026, 10, 14, 14, 30).getTime(),
			kind: "yesterday",
		});
	});

	it("几天的范围比前几天，也只比到同一时刻", () => {
		expect(at("7d", NOW, old)).toEqual({
			from: day(2026, 11, 2),
			to: new Date(2026, 10, 8, 14, 30).getTime(),
			kind: "days",
		});
	});

	it("过完的一天比整个前一天", () => {
		const p = {
			range: "custom",
			from: "2026-11-10",
			to: "2026-11-10",
		} as const;
		expect(comparisonOf("custom", statsWindow(p, NOW), NOW, old)).toEqual({
			from: day(2026, 11, 9),
			to: day(2026, 11, 10),
			kind: "dayBefore",
		});
	});

	it("本月比上月同期；月初第一天也有得比，上月没有这一天时比到月底", () => {
		expect(at("month", new Date(2026, 10, 1, 9).getTime(), old)).toEqual({
			from: day(2026, 10, 1),
			to: new Date(2026, 9, 1, 9).getTime(),
			kind: "month",
		});
		expect(at("month", new Date(2026, 2, 31, 9).getTime(), old)).toEqual({
			from: day(2026, 2, 1),
			to: day(2026, 3, 1),
			kind: "month",
		});
	});

	it("前一段早于最早的记录时不比；「全部」没有前一段", () => {
		expect(at("30d", NOW, day(2026, 9, 20))).toBe("short");
		expect(at("30d", NOW, day(2026, 9, 17) + 3_600_000)).toMatchObject({
			from: day(2026, 9, 17),
		});
		expect(at("30d", NOW)).toBe("short");
		expect(at("all", NOW, old)).toBeNull();
	});
});

describe("daysWindow", () => {
	it("最近 14 个本地日：本地零点到明天零点，按天粒度，当天内结果不变", () => {
		const w = daysWindow(14, NOW, "Asia/Shanghai");
		expect(w).toEqual({
			from: day(2026, 11, 2),
			to: day(2026, 11, 16),
			tz: "Asia/Shanghai",
			days: 14,
			grain: "day",
		});
		expect(daysWindow(14, day(2026, 11, 15) + 1, "Asia/Shanghai")).toEqual(w);
	});
});

describe("URL 往返", () => {
	it("缺省值不进 URL", () => {
		expect(statsSearch(DEFAULT_PARAMS)).toBe("");
		expect(parseStatsParams(new URLSearchParams())).toEqual(DEFAULT_PARAMS);
	});

	it("全部字段往返不变", () => {
		const p = {
			range: "custom" as const,
			from: "2026-11-01",
			to: "2026-11-10",
			by: "project" as const,
			metric: "tokens" as const,
			project: "prj_1",
			space: "none",
			model: "anthropic/claude-sonnet-5",
			thread: "T-1",
		};
		const s = statsSearch(p);
		expect(s).toBe(
			"range=custom&from=2026-11-01&to=2026-11-10&by=project&metric=tokens&project=prj_1&space=none&model=anthropic%2Fclaude-sonnet-5&thread=T-1",
		);
		expect(parseStatsParams(new URLSearchParams(s))).toEqual(p);
	});

	it("非法取值退回缺省；custom 日期不合法或颠倒时退回 30d", () => {
		expect(
			parseStatsParams(new URLSearchParams("range=year&by=x&metric=y")),
		).toEqual(DEFAULT_PARAMS);
		expect(
			parseStatsParams(
				new URLSearchParams("range=custom&from=2026-11-10&to=2026-11-01"),
			).range,
		).toBe("30d");
		expect(
			parseStatsParams(
				new URLSearchParams("range=custom&from=2026-02-30&to=2026-03-01"),
			).range,
		).toBe("30d");
	});
});

describe("前一段的边界", () => {
	it("零点刚过的那一分钟没有可比的前一段", () => {
		const midnight = new Date(2026, 11, 1, 0, 0, 30).getTime();
		const minute = new Date(2026, 11, 1).getTime();
		for (const range of ["today", "month"] as const)
			expect(
				comparisonOf(range, statsWindow({ range }, midnight), minute, 1),
			).toBeNull();
	});

	const value = (g: { v: number }) => g.v;

	it("小时按钟点对：本段少一小时时后面不错位，前一段没有的不给数", () => {
		const at = (d: number, h: number) => new Date(2026, 5, d, h).getTime();
		const hours = Array.from({ length: 24 }, (_, h) => h);
		const points = hours
			.filter((h) => h !== 2)
			.map((h) => ({ start: at(11, h) }));
		const prev = hours
			.filter((h) => h !== 5)
			.map((h) => ({ start: at(10, h), v: h }));
		const out = alignPrevious(
			points,
			at(11, 0),
			prev,
			at(10, 0),
			"hour",
			value,
		);
		expect(out).toEqual(
			hours.filter((h) => h !== 2).map((h) => (h === 5 ? undefined : h)),
		);
	});

	it("上个月更短：多出来的几天没有数", () => {
		const points = Array.from({ length: 31 }, (_, i) => ({
			start: new Date(2026, 2, i + 1).getTime(),
		}));
		const prev = Array.from({ length: 28 }, (_, i) => ({
			start: new Date(2026, 1, i + 1).getTime(),
			v: i,
		}));
		const out = alignPrevious(points, 0, prev, 0, "day", value);
		expect(out).toHaveLength(31);
		expect(out.slice(26)).toEqual([26, 27, undefined, undefined, undefined]);
	});
});
