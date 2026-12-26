import { describe, expect, it } from "vitest";
import {
	elapsedOf,
	outlookOf,
	type QuotaWindow,
	quotaAccounts,
	spanText,
} from "./quota";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
const NOW = new Date(2026, 11, 14, 12).getTime();

/** 7 天的额度，已经过了 `elapsed` 天、用了 `used` */
const week = (elapsed: number, used?: number): QuotaWindow => ({
	key: "w",
	ms: 7 * DAY,
	label: "7d",
	scope: "",
	used,
	resetsAt: NOW + (7 - elapsed) * DAY,
});

describe("outlookOf", () => {
	it("按窗口开始到读数时的平均速度推出用完的时刻", () => {
		// 3 天用了 60%：一共能撑 5 天，还剩 2 天
		expect(outlookOf(week(3, 0.6), NOW, NOW)).toEqual({
			kind: "early",
			at: NOW + 2 * DAY,
		});
		expect(outlookOf(week(3, 0.4), NOW, NOW)).toEqual({ kind: "ok" });
		expect(outlookOf(week(3, 0), NOW, NOW)).toEqual({ kind: "ok" });
		expect(outlookOf(week(3, 1), NOW, NOW)).toEqual({ kind: "out" });
	});

	it("读数是旧的：从读数那一刻推，不把之后的时间算成没用", () => {
		const at = NOW - 6 * HOUR;
		const w = week(3, 0.6);
		// 读数时过了 2.75 天、用了 60%
		expect(outlookOf(w, at, NOW)).toEqual({
			kind: "early",
			at: Math.round((w.resetsAt ?? 0) - 7 * DAY + (2.75 * DAY) / 0.6),
		});
	});

	it("刚重置、最近没在用：不给日期", () => {
		expect(outlookOf(week(0.2, 0.1), NOW, NOW).kind).toBe("unsure");
		expect(outlookOf(week(3, 0.6), NOW, NOW, NOW - 2 * DAY).kind).toBe(
			"unsure",
		);
		expect(outlookOf(week(3, 0.6), NOW, NOW, NOW - HOUR).kind).toBe("early");
	});

	it("供应商没给重置时间、时长或读数：不推算；读数之后重置过：旧数作废", () => {
		expect(
			outlookOf({ ...week(3, 0.6), resetsAt: undefined }, NOW, NOW),
		).toEqual({ kind: "unknown" });
		expect(outlookOf({ ...week(3, 0.6), ms: undefined }, NOW, NOW)).toEqual({
			kind: "unknown",
		});
		expect(outlookOf(week(3), NOW, NOW)).toEqual({ kind: "unknown" });
		expect(outlookOf(week(7, 0.9), NOW - HOUR, NOW)).toEqual({ kind: "reset" });
		expect(elapsedOf({ ...week(3, 0.6), ms: undefined }, NOW)).toBeUndefined();
	});
});

describe("quotaAccounts", () => {
	const limit = (label: string, window: string, usedFraction: number) => ({
		label,
		window,
		usedFraction,
		resetsAt: NOW + DAY,
	});

	it("一个账号的几个额度各算各的；只算某个模型的写明；用 API key 登录的不列", () => {
		const list = quotaAccounts(
			{
				providers: [
					{
						provider: "anthropic",
						shadowed: false,
						models: [],
						accounts: [
							{
								id: 1,
								type: "oauth",
								quota: {
									fetchedAt: NOW,
									limits: [
										limit("Claude 5 Hour", "5h", 0.3),
										limit("Claude 7 Day", "7d", 0.7),
										limit("Claude 7 Day (Opus)", "7d", 0.5),
									],
								},
							},
							{ id: 2, type: "api_key" },
						],
					},
				],
			} as unknown as Parameters<typeof quotaAccounts>[0],
			undefined,
		);
		expect(list).toHaveLength(1);
		expect(list[0]?.windows.map((w) => [w.ms, w.scope, w.used])).toEqual([
			[5 * HOUR, "", 0.3],
			[7 * DAY, "", 0.7],
			[7 * DAY, "Opus", 0.5],
		]);
	});
});

it("spanText 最多两级，只要一级时写大的", () => {
	expect(spanText(DAY + 13 * HOUR + 60_000, "en")).toBe("1d 13h");
	expect(spanText(DAY + 13 * HOUR, "en", 1)).toBe("1d");
	expect(spanText(2 * HOUR, "en")).toBe("2h");
});
