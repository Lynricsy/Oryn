import { describe, expect, it } from "vitest";
import { formatUptime } from "./format";

describe("formatUptime", () => {
	it("不足一分钟不写成 1 分钟", () => {
		expect(formatUptime(3_000, "zh-CN")).toBe("<1分钟");
		expect(formatUptime(60_000, "zh-CN")).toBe("1分钟");
		expect(formatUptime(3_000, "en")).toBe("<1 minute");
	});
});
