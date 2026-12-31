import { describe, expect, it } from "vitest";
import type { QuotaAccount, QuotaWindow } from "./quota";
import { leadWindow, readoutOf } from "./readout";
import { byRisk, viewQuota } from "./useQuota";

const HOUR = 3_600_000;
const NOW = new Date(2026, 11, 14, 12).getTime();

/** 时长与剩余都按小时；默认刚过一半，按现在的速度撑得到重置 */
const win = (
	key: string,
	used: number,
	extra: Partial<QuotaWindow> & { left?: number } = {},
): QuotaWindow => ({
	key,
	ms: 10 * HOUR,
	label: "",
	scope: "",
	used,
	resetsAt: NOW + (extra.left ?? 1) * HOUR,
	...extra,
});

const account = (
	key: string,
	windows: QuotaWindow[],
	extra: Partial<QuotaAccount> = {},
) =>
	viewQuota(
		{
			key,
			provider: "p",
			name: key,
			logo: "",
			who: "",
			at: NOW,
			disabled: false,
			sole: false,
			settings: "",
			windows,
			...extra,
		},
		NOW,
	);

describe("一个账号写哪个窗口", () => {
	it("用完了的最先，几个都用完时写最晚重置的", () => {
		const a = account("a", [
			win("used-most", 0.79),
			win("out-soon", 1, { left: 1 }),
			win("out-late", 1, { left: 5 }),
		]);
		expect(leadWindow(a, "m")?.key).toBe("out-late");
	});

	it("会提前用完的排在用得更多但撑得到的前面，先写最早用完的", () => {
		const a = account("a", [
			win("high", 0.79, { left: 0.5 }),
			// 过了 5 小时用了 60%：3 小时多后用完
			win("late", 0.6, { left: 5 }),
			// 过了 2 小时用了 50%：2 小时后用完
			win("soon", 0.5, { left: 8 }),
		]);
		expect(leadWindow(a, "m")?.key).toBe("soon");
	});

	it("只算某个模型的窗口，换了模型就不看", () => {
		const a = account("a", [
			win("all", 0.2),
			win("opus", 1, { scope: "Opus", models: ["claude-opus-5-5"] }),
		]);
		expect(leadWindow(a, "claude-opus-5-5")?.key).toBe("opus");
		expect(leadWindow(a, "claude-sonnet-5")?.key).toBe("all");
	});

	it("平时差不到 10 个百分点不换；差够了、或另一个快用完时马上换", () => {
		const at = (five: number, week: number) =>
			account("a", [win("5h", five), win("7d", week)]);
		expect(leadWindow(at(0.5, 0.45), "m", "7d")?.key).toBe("7d");
		expect(leadWindow(at(0.55, 0.45), "m", "7d")?.key).toBe("5h");
		expect(leadWindow(at(0.81, 0.78), "m", "7d")?.key).toBe("5h");
	});
});

it("几个账号的先后：用完的、谁先用完谁在前、其余按用量", () => {
	const list = [
		account("撑得到", [win("w", 0.95, { left: 0.3 })]),
		account("一天半后用完", [win("w", 0.71, { ms: 168 * HOUR, left: 80 })]),
		account("一小时后用完", [win("w", 0.62, { ms: 5 * HOUR, left: 3 })]),
		account("已用完", [win("w", 1)]),
	];
	const kinds = list.map((a) => a.windows[0]?.outlook.kind);
	expect(kinds).toEqual(["ok", "early", "early", "out"]);
	const order = ["已用完", "一小时后用完", "一天半后用完", "撑得到"];
	expect(byRisk(list).map((a) => a.key)).toEqual(order);
	expect(byRisk(list, "m").map((a) => a.key)).toEqual(order);
});

it("只剩名字的账号排在最后：不能当成一点没用", () => {
	const lost = account("只剩名字", [], {
		stale: true,
		lost: { source: "sub2api", error: { code: "full_access" } },
	});
	const list = [
		lost,
		account("没用过", [win("w", 0)]),
		account("用了些", [win("w", 0.3)]),
	];
	const order = ["用了些", "没用过", "只剩名字"];
	expect(byRisk(list).map((a) => a.key)).toEqual(order);
	expect(byRisk(list, "m").map((a) => a.key)).toEqual(order);
	expect(lost.nextReset).toBe(Infinity);
	// 和读得到的在一起时不下结论，也不说成快用完
	expect(readoutOf([lost, account("用完", [win("w", 1)])], "m")).toEqual({
		kind: "accounts",
		count: 2,
		level: "ok",
	});
	expect(readoutOf([lost], "m")).toEqual({ kind: "unread", lost: lost.lost });
	expect(
		readoutOf([lost, account("失效", [], { disabled: true })], "m"),
	).toEqual({
		kind: "unread",
		lost: lost.lost,
	});
	// 还有一个只是暂时没读到：不能把原因全算在密钥上
	expect(
		readoutOf([lost, account("暂时", [win("w", 0.3)], { stale: true })], "m"),
	).toEqual({ kind: "unread" });
});

describe("底部写什么", () => {
	it("没有管得到这个模型的账号就不写", () => {
		expect(readoutOf([], "m")).toBeUndefined();
	});

	it("几个账号：知道上次用的是哪个就写它，不知道只写个数", () => {
		const list = [account("a", [win("w", 0.2)]), account("b", [win("w", 0.6)])];
		expect(readoutOf(list, "m", "b")).toMatchObject({
			kind: "window",
			account: { key: "b" },
			level: "ok",
		});
		expect(readoutOf(list, "m")).toEqual({
			kind: "accounts",
			count: 2,
			level: "ok",
		});
	});

	it("上次用的已经用完、别的还能用：不再说是它", () => {
		const list = [account("a", [win("w", 1)]), account("b", [win("w", 0.6)])];
		expect(readoutOf(list, "m", "a")).toEqual({
			kind: "accounts",
			count: 2,
			level: "ok",
		});
	});

	it("每个账号都快用完才变黄，都用完才变红；有一个读不到就不下结论", () => {
		const low = account("low", [win("w", 0.9)]);
		const out = account("out", [win("w", 1)]);
		const dead = account("dead", [win("w", 0.9)], { stale: true });
		expect(readoutOf([low, out], "m")).toMatchObject({ level: "low" });
		expect(readoutOf([out, out], "m")).toMatchObject({ level: "out" });
		expect(readoutOf([out, dead], "m")).toMatchObject({ level: "ok" });
	});

	it("读不到新数时不拿旧数当现在的；上次就用完、还没重置的照样是用完", () => {
		const stale = (used: number, left = 1) =>
			readoutOf(
				[account("a", [win("w", used, { left })], { stale: true })],
				"m",
			);
		expect(stale(0.9)).toEqual({ kind: "unread", at: NOW });
		expect(stale(1)).toMatchObject({ kind: "window", level: "out" });
		expect(stale(1, -1)).toEqual({ kind: "unread", at: NOW });
		// 没有重置时间：说不准恢复没有
		const open = win("w", 1, { resetsAt: undefined });
		expect(readoutOf([account("a", [open], { stale: true })], "m")).toEqual({
			kind: "unread",
			at: NOW,
		});
		expect(readoutOf([account("a", [open])], "m")).toMatchObject({
			level: "out",
		});
	});

	it("登录都失效了写要重新登录，还有别的账号时不写", () => {
		const dead = account("dead", [], { disabled: true });
		expect(readoutOf([dead], "m")).toEqual({ kind: "expired" });
		expect(readoutOf([dead, account("a", [win("w", 0.5)])], "m")).toMatchObject(
			{ kind: "accounts", count: 2 },
		);
	});
});
