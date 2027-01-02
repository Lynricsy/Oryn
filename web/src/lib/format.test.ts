import { describe, expect, it } from "vitest";
import { formatShort, formatTook, formatUptime } from "./format";

describe("formatUptime", () => {
	it("不足一分钟不写成 1 分钟", () => {
		expect(formatUptime(3_000, "zh-CN")).toBe("<1分钟");
		expect(formatUptime(60_000, "zh-CN")).toBe("1分钟");
		expect(formatUptime(3_000, "en")).toBe("<1 minute");
	});
});

it("formatTook：不足一分钟写秒，59.5 秒起写分钟", () => {
	expect(formatTook(200, "zh-CN")).toBe("1秒钟");
	expect(formatTook(59_400, "zh-CN")).toBe("59秒钟");
	expect(formatTook(59_600, "zh-CN")).toBe("1分钟");
	expect(formatTook(22 * 60_000, "en")).toBe("22 minutes");
});

describe("formatShort", () => {
	it("千与百万换单位，进位不出现 1000k", () => {
		expect(
			[999, 1000, 9949, 210_400, 999_499, 999_500, 1_007_000].map(formatShort),
		).toEqual(["999", "1k", "9.9k", "210k", "999k", "1M", "1M"]);
	});
});
