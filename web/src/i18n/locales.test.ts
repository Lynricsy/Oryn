import { describe, expect, it } from "vitest";
import { detectLocale } from "./index";
import en from "./locales/en.json";
import zhCN from "./locales/zh-CN.json";

function flattenKeys(value: unknown, prefix = ""): string[] {
	if (value === null || typeof value !== "object") return [prefix];
	return Object.entries(value).flatMap(([key, child]) =>
		flattenKeys(child, prefix ? `${prefix}.${key}` : key),
	);
}

describe("i18n 资源", () => {
	it("zh-CN 与 en 的 key 集合完全一致", () => {
		const zh = flattenKeys(zhCN).sort();
		const enKeys = flattenKeys(en).sort();
		expect(enKeys).toEqual(zh);
	});

	it("按系统语言选择界面语言并回退到 zh-CN", () => {
		expect(detectLocale(["en-US", "zh-CN"])).toBe("en");
		expect(detectLocale(["zh-TW"])).toBe("zh-CN");
		expect(detectLocale(["fr-FR", "en-GB"])).toBe("en");
		expect(detectLocale(["fr-FR"])).toBe("zh-CN");
		expect(detectLocale([])).toBe("zh-CN");
	});
});
