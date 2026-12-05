/**
 * 输入框候选合并层（M47）：归一化键与助手口吻判定与控制面同口径（用例取自 `internal/composer` 的表驱动测试）；
 * 灰字按「Core 优先 → 空草稿习惯补位 → 本地前缀补全」；小条常用语置顶、最多 2 个习惯、总数 ≤ 4、跟 Core 与灰字去重。
 */
import { describe, expect, it } from "vitest";
import {
	type ComposerGhostInput,
	composerGhost,
	composerKey,
	coreChoices,
	isAssistantOffer,
	shownSet,
	shownSignature,
	stripItems,
} from "./composer-suggestions";

describe("composerKey（同控制面 composer.Key）", () => {
	it.each([
		["  「跑一下测试」。 ", "跑一下测试"],
		["Run   the\tTESTS!", "run the tests"],
		["ＡＢＣ　１２３", "abc 123"],
		['"deploy it?"', "deploy it"],
		["...", ""],
		["…继续～", "继续"],
	])("%j → %j", (input, want) => {
		expect(composerKey(input)).toBe(want);
	});
});

describe("isAssistantOffer（同控制面 IsAssistantOffer）", () => {
	it.each([
		["要不要我一起查一下这个问题", true],
		["需要我帮你部署吗", true],
		["我可以帮你看看", true],
		["Would you like me to rerun?", true],
		["Shall I continue", true],
		["let me check the logs", true],
		["  “Let me check”", true],
		["I’ll help you with that", true],
		["Let me know when it's done", false],
		["let men in", false],
		["letme", false],
		["帮我跑一下测试", false],
		["我帮你看过了吗", true],
		["shallow copy please", false],
	])("%j → %s", (text, want) => {
		expect(isAssistantOffer(text)).toBe(want);
	});

	it("Core 候选去掉助手口吻与空白候选，顺序不变", () => {
		expect(
			coreChoices(["跑测试", "要不要我提交？", " ", "Let me know the result"]),
		).toEqual(["跑测试", "Let me know the result"]);
	});
});

function ghost(over: Partial<ComposerGhostInput>) {
	return composerGhost({
		core: [],
		phrases: [],
		habits: [],
		draft: "",
		caret: over.draft?.length ?? 0,
		enabled: true,
		coreEnabled: true,
		inserted: null,
		...over,
	});
}

describe("composerGhost", () => {
	it("Core 候选优先且原样（不被常用语或习惯抢走）", () => {
		const v = ghost({
			core: ["Run the tests"],
			phrases: ["Run lint"],
			habits: ["Run the build"],
			draft: "Run",
		});
		expect(v.source).toBe("core");
		expect(v.ghost).toEqual({ choice: "Run the tests", suffix: " the tests" });
	});

	it("助手口吻的 Core 候选不显示；空草稿没有 Core 候选时用最高分习惯补位", () => {
		const v = ghost({ core: ["要不要我继续？"], habits: ["继续", "看日志"] });
		expect(v.source).toBe("habit");
		expect(v.ghost?.choice).toBe("继续");
	});

	it("有 Core 候选时空草稿不用习惯补位；agent 工作中（coreEnabled 假）两者都不显示", () => {
		expect(ghost({ core: ["A"], habits: ["B"] }).ghost?.choice).toBe("A");
		expect(ghost({ habits: ["B"], coreEnabled: false }).ghost).toBeNull();
	});

	it("草稿非空、Core 不匹配时从常用语与习惯里做前缀补全（常用语在前，不区分大小写）", () => {
		const v = ghost({
			core: ["部署到生产"],
			phrases: ["先跑一下测试"],
			habits: ["先看一下日志", "先跑一下测试吧"],
			draft: "先跑",
		});
		expect(v.source).toBe("local");
		expect(v.ghost).toEqual({ choice: "先跑一下测试", suffix: "一下测试" });
		expect(ghost({ habits: ["Run the tests"], draft: "run t" }).ghost).toEqual({
			choice: "Run the tests",
			suffix: "he tests",
		});
	});

	it("本地补全：回合进行中照样补；草稿太短、多行、光标不在末尾、刚插入未改动时不补", () => {
		const base = { habits: ["先跑一下测试"] };
		expect(
			ghost({ ...base, draft: "先跑", coreEnabled: false }).ghost,
		).not.toBe(null);
		expect(ghost({ ...base, draft: "先" }).ghost).toBeNull();
		expect(ghost({ ...base, draft: "a\n先跑" }).ghost).toBeNull();
		expect(ghost({ ...base, draft: "先跑", caret: 1 }).ghost).toBeNull();
		expect(
			ghost({ ...base, draft: "先跑", inserted: "先跑" }).ghost,
		).toBeNull();
		expect(ghost({ ...base, draft: "先跑", enabled: false }).ghost).toBeNull();
	});

	it("Core 轮换照旧（不动 predictionView 的规则）", () => {
		const v = ghost({ core: ["A", "B"], draft: "A", inserted: "A" });
		expect(v.source).toBe("core");
		expect(v.cycle?.next).toBe("B");
	});
});

describe("stripItems", () => {
	it("常用语置顶、最多 2 个习惯、总数 ≤ 4；按归一化键与 Core 候选、灰字、常用语去重", () => {
		const items = stripItems({
			phrases: ["继续", "先跑一下测试", "总结一下", "看 diff", "第五条"],
			habits: ["继续。", "部署", "Run tests", "回滚"],
			exclude: ["总结一下!", "部署"],
		});
		expect(items).toEqual([
			{ text: "继续", kind: "phrase" },
			{ text: "先跑一下测试", kind: "phrase" },
			{ text: "Run tests", kind: "habit" },
			{ text: "回滚", kind: "habit" },
		]);
	});

	it("习惯不够时常用语补满；没有习惯时最多 4 条常用语", () => {
		expect(
			stripItems({
				phrases: ["a1", "b2", "c3", "d4", "e5"],
				habits: ["h"],
			}).map((i) => i.text),
		).toEqual(["a1", "b2", "c3", "h"]);
		expect(
			stripItems({ phrases: ["a1", "b2", "c3", "d4", "e5"], habits: [] }),
		).toHaveLength(4);
	});
});

describe("shownSet / shownSignature", () => {
	it("灰字在前、按键去重；签名与顺序无关", () => {
		const shown = shownSet("继续", [
			{ text: "继续。", kind: "habit" },
			{ text: "部署", kind: "phrase" },
		]);
		expect(shown).toEqual(["继续", "部署"]);
		expect(shownSignature(shown)).toBe(shownSignature(["部署!", "继续"]));
	});
});
