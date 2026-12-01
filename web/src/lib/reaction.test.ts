import { describe, expect, it } from "vitest";
import { splitReaction } from "./reaction";

describe("splitReaction", () => {
	it("开头的 Emoji 拆成回应，拿掉紧随的空白", () => {
		expect(splitReaction("🦊 好的主人")).toEqual({
			emoji: "🦊",
			body: "好的主人",
			pending: false,
		});
		expect(splitReaction("  🎉\n完成了")).toEqual({
			emoji: "🎉",
			body: "完成了",
			pending: false,
		});
		expect(splitReaction("✨收到").emoji).toBe("✨");
	});

	it("组合 Emoji 整个拆下：ZWJ 家庭、肤色、国旗、键帽", () => {
		expect(splitReaction("👨‍👩‍👧 一家").emoji).toBe("👨‍👩‍👧");
		expect(splitReaction("👍🏽 行").emoji).toBe("👍🏽");
		expect(splitReaction("🇨🇳 你好").emoji).toBe("🇨🇳");
		expect(splitReaction("1️⃣ 第一步").emoji).toBe("1️⃣");
	});

	it("普通开头不算回应：文字、列表编号、标题、反引号", () => {
		for (const text of ["好的", "1. 第一步", "# 标题", "`bg_1` 完成"])
			expect(splitReaction(text)).toEqual({ body: text, pending: false });
	});

	it("流式中可能还没收完的 Emoji 标为 pending", () => {
		expect(splitReaction("").pending).toBe(true);
		// ZWJ 序列只收到前半段
		expect(splitReaction("👨‍").pending).toBe(true);
		expect(splitReaction("👨‍").emoji).toBeUndefined();
	});
});
