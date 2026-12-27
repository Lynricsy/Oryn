import { describe, expect, it } from "vitest";
import { formatShort, formatUptime } from "./format";

describe("formatUptime", () => {
	it("不足一分钟不写成 1 分钟", () => {
		expect(formatUptime(3_000, "zh-CN")).toBe("<1分钟");
		expect(formatUptime(60_000, "zh-CN")).toBe("1分钟");
		expect(formatUptime(3_000, "en")).toBe("<1 minute");
	});
});

describe("formatShort", () => {
	it("千与百万换单位，进位不出现 1000k", () => {
		expect(
			[999, 1000, 9949, 210_400, 999_499, 999_500, 1_007_000].map(formatShort),
		).toEqual(["999", "1k", "9.9k", "210k", "999k", "1M", "1M"]);
	});
});
