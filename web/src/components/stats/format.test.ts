import { describe, expect, it } from "vitest";
import { shortModelLabels } from "./format";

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
