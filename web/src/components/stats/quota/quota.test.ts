import { describe, expect, it } from "vitest";
import {
	barTitle,
	covers,
	elapsedOf,
	levelOf,
	outlookOf,
	type QuotaWindow,
	quotaAccounts,
	spanText,
	windowTitle,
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

	it("以供应商的判断为准：到了 100% 仍可用不算用完，没到 100% 已拒绝算用完", () => {
		expect(outlookOf({ ...week(3, 1), status: "warning" }, NOW, NOW).kind).toBe(
			"ok",
		);
		expect(
			outlookOf({ ...week(3, 0.9), status: "exhausted" }, NOW, NOW).kind,
		).toBe("out");
	});

	it("推算的时刻过了还没有新读数、不知道读数时刻：不给日期", () => {
		// 读数时过了 1 天、用了 80%，照这样再过 6 小时用完；读数是 10 小时前的
		const w = { ...week(1, 0.8), resetsAt: NOW + 6 * DAY - 10 * HOUR };
		expect(outlookOf(w, NOW - 10 * HOUR, NOW).kind).toBe("unsure");
		expect(outlookOf(week(3, 0.6), undefined, NOW).kind).toBe("unknown");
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

it("covers 认得出范围管哪些模型", () => {
	expect(covers("Opus", "anthropic/claude-opus-5")).toBe(true);
	expect(covers("Opus", "anthropic/claude-sonnet-5")).toBe(false);
	expect(covers("Claude and GPT", "antigravity/gpt-oss-120b")).toBe(true);
	expect(covers("Gemini models", "antigravity/claude-sonnet-5")).toBe(false);
	expect(covers("", "openai-codex/gpt-6")).toBe(true);
});

describe("levelOf", () => {
	const level = (w: QuotaWindow) =>
		levelOf({ used: w.used, outlook: outlookOf(w, NOW, NOW) });

	it("用到 80% 或重置前会用完就变黄，用完变红，已经重置的不算", () => {
		expect(level(week(5, 0.6))).toBe("ok");
		expect(level(week(3, 0.6))).toBe("low");
		// 撑得到重置，但剩得不多了
		expect(level(week(6.9, 0.8))).toBe("low");
		expect(level(week(3, 1))).toBe("out");
		expect(level(week(7.1, 0.95))).toBe("ok");
	});
});

describe("barTitle", () => {
	const tokens = { ...week(1), label: "Tokens", named: true };

	it("对方起的名字说的是单位，知道时长就写时长；读屏两样都念", () => {
		expect(barTitle(tokens, [tokens], "zh-CN")).toBe("7天");
		expect(barTitle(tokens, [tokens], "zh-CN", true)).toBe("7天 Tokens");
	});

	it("两个窗口一样长，或不知道多长，写对方的名字", () => {
		const credits = { ...tokens, key: "c", label: "Credits" };
		expect(barTitle(credits, [tokens, credits], "zh-CN")).toBe("Credits");
		const open = { ...tokens, ms: undefined };
		expect(barTitle(open, [open], "zh-CN")).toBe("Tokens");
	});
});

describe("windowTitle", () => {
	it("模型写在前面；对方起了名字的用对方的名字", () => {
		expect(windowTitle({ ...week(1), scope: "Opus" }, "zh-CN")).toBe(
			"Opus 7天",
		);
		expect(
			windowTitle({ ...week(1), label: "Tokens", named: true }, "zh-CN"),
		).toBe("Tokens");
	});
});
