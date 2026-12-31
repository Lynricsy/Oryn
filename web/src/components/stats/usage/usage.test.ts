import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import type { UsageStat } from "../../../api/stats-queries";
import { heatLevels } from "../../charts/Heatmap";
import {
	formatChange,
	rangeText,
	statCost,
	statCount,
	unpricedKey,
} from "../format";
import { changeSteps } from "./Changes";
import { assignColors } from "./colors";
import { cacheSavings } from "./Figures";
import { busiestBand, streaks } from "./Rhythm";

const stat = (p: Partial<UsageStat>): UsageStat => ({
	key: "",
	requests: 0,
	requestErrors: 0,
	inputTokens: 0,
	outputTokens: 0,
	cacheReadTokens: 0,
	cacheWriteTokens: 0,
	costUsd: 0,
	toolCalls: 0,
	toolErrors: 0,
	turns: 0,
	...p,
});

describe("changeSteps", () => {
	const d: Schemas["UsageChanges"] = {
		by: "thread",
		metric: "cost",
		current: 30,
		previous: 20,
		up: [
			{ key: "a", current: 12, previous: 2 },
			{ key: "b", current: 5, previous: 0 },
		],
		down: [{ key: "c", current: 0, previous: 6 }],
		otherUp: { count: 3, delta: 2 },
		otherDown: { count: 1, delta: -1 },
	};
	const text = {
		start: "前",
		end: "今",
		rest: (dir: string, n: number, whole: boolean) => `${dir}${n}${whole}`,
		name: (k: string) => ({ name: k }),
	};

	it("一步接一步走到这段时间：每步从上一步的终点开始，最后一步正好落在合计上", () => {
		const s = changeSteps(d, text);
		expect(s.map((x) => [x.name, x.from, x.to])).toEqual([
			["前", 0, 20],
			["a", 20, 30],
			["b", 30, 35],
			["up3false", 35, 37],
			["down2true", 37, 30],
			["今", 0, 30],
		]);
	});

	it("总量变少时先列变少的", () => {
		const s = changeSteps({ ...d, current: 20, previous: 30 }, text);
		expect(s[1]?.name).toBe("c");
	});
});

describe("assignColors", () => {
	it("名次变了颜色不变，新来的补空位，同屏不撞色", () => {
		const a = assignColors(new Map(), ["x", "y", "z"]);
		expect([...a]).toEqual([
			["x", 0],
			["y", 1],
			["z", 2],
		]);
		const b = assignColors(a, ["z", "w", "x"]);
		expect([b.get("z"), b.get("w"), b.get("x")]).toEqual([2, 1, 0]);
		// y 回来时原来的位置被 w 占着：换一个空的
		const c = assignColors(b, ["y", "w", "x"]);
		expect(new Set([c.get("y"), c.get("w"), c.get("x")]).size).toBe(3);
	});
});

describe("活动与按小时", () => {
	it("今天还没用量时，连续天数沿用到昨天为止", () => {
		expect(streaks([true, true, false, true, true, true])).toEqual({
			current: 3,
			longest: 3,
		});
		expect(streaks([true, true, true, false, true, true, false])).toEqual({
			current: 2,
			longest: 3,
		});
		expect(streaks([true, true, false, false])).toEqual({
			current: 0,
			longest: 2,
		});
		expect(streaks([])).toEqual({ current: 0, longest: 0 });
	});

	it("一天特别高时，其余日子仍分得出深浅", () => {
		const level = heatLevels([1, 2, 3, 4, 5, 6, 7, 8, 9, 5000, 0, null]);
		expect([1, 4, 7, 9, 5000].map(level)).toEqual([1, 1, 2, 3, 4]);
		expect([level(0), level(null)]).toEqual([0, 0]);
	});

	it("最集中的九小时", () => {
		const v = new Array(24).fill(1);
		v[13] = 50;
		v[21] = 40;
		expect(busiestBand(v)).toEqual({ from: 13, sum: 97 });
	});
});

describe("数字写法", () => {
	it("花费与数量", () => {
		expect([0, 0.004, 0.5, 99.99, 1234.5, -3].map(statCost)).toEqual([
			"$0",
			"<$0.01",
			"$0.50",
			"$99.99",
			"$1,235",
			"−$3.00",
		]);
		expect(
			[999, 1500, 45_100, 640_000, 97.5e6, 991e6, 2.5e9].map(statCount),
		).toEqual(["999", "1.5k", "45.1k", "640k", "97.5M", "991M", "2.50B"]);
	});

	it("相对变化：前一段是 0 时不写，十倍以上写倍数", () => {
		expect(formatChange(5, 0)).toBeNull();
		expect(formatChange(150, 100)).toBe("+50%");
		expect(formatChange(50, 100)).toBe("−50%");
		expect(formatChange(100.1, 100)).toBe("0%");
		expect(formatChange(2300, 100)).toBe("×23");
	});

	it("跨年的范围两头都带年份", () => {
		const d = (y: number, m: number, n: number) =>
			new Date(y, m - 1, n).getTime();
		expect(rangeText(d(2026, 11, 27), d(2026, 12, 27))).toBe("11/27 – 12/26");
		expect(rangeText(d(2025, 12, 27), d(2026, 12, 27))).toBe(
			"2025/12/27 – 2026/12/26",
		);
	});
});

describe("cacheSavings", () => {
	it("有 token 是没有标价；全都报错但可能收费时仍是花费未知", () => {
		const image = stat({ requests: 2, requestErrors: 1 });
		expect(unpricedKey([stat({ requests: 1, outputTokens: 9 })])).toBe(
			"noPrice",
		);
		expect(unpricedKey([image])).toBe("unknown");
		const failed = stat({
			requests: 2,
			requestErrors: 2,
			unknownCostErrors: 1,
		});
		expect(unpricedKey([failed])).toBe("unknown");
		expect(unpricedKey([failed, stat({ costUsd: 0.25 })])).toBeUndefined();
		expect(
			unpricedKey([stat({ requests: 1, requestErrors: 1 })]),
		).toBeUndefined();
		expect(
			unpricedKey([image, stat({ requests: 1, costUsd: 0.1 })]),
		).toBeUndefined();
	});

	it("读缓存省下的减去写缓存多付的；没有价格的模型不算", () => {
		const groups = [
			stat({ key: "p/a", cacheReadTokens: 1e6, cacheWriteTokens: 1e6 }),
			stat({ key: "p/free", cacheReadTokens: 9e6 }),
		];
		const price = (k: string) =>
			k === "p/a" ? { input: 3, cacheRead: 0.3, cacheWrite: 3.75 } : undefined;
		expect(cacheSavings(groups, price)).toBeCloseTo(2.7 - 0.75);
	});
});
