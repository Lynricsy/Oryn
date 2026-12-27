import { describe, expect, it } from "vitest";
import i18n from "../../i18n";
import { groupName, shortModelLabels } from "./format";

describe("shortModelLabels", () => {
	it("去完品牌名只剩数字时用完整的模型名，两家的「5」分得清", () => {
		expect(
			shortModelLabels([
				"openai/gpt-5",
				"zai/glm-5",
				"anthropic/claude-opus-5",
			]),
		).toEqual(["gpt-5", "glm-5", "opus-5"]);
	});

	it("短名重名时都用完整的模型名", () => {
		expect(shortModelLabels(["a/gpt-5-mini", "b/glm-5-mini"])).toEqual([
			"gpt-5-mini",
			"glm-5-mini",
		]);
	});
});

describe("groupName", () => {
	it("用途写产品里的叫法；没单独取名的细分带上原名，认不出的照键显示", () => {
		const name = (key: string) => groupName("purpose", { key }, i18n.t).name;
		expect(name("memory:extract")).toBe("提取记忆");
		expect(name("compaction:remote")).toBe("压缩上下文 · remote");
		expect(name("precise-stop")).toBe("precise-stop");
	});
});
