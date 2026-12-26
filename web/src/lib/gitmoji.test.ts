import { describe, expect, it } from "vitest";
import { describeCommit, emojify, parseCommitSubject } from "./gitmoji";

describe("parseCommitSubject", () => {
	it.each([
		// Conventional Commits 前缀之后的 emoji：拆出来，前缀保留
		[
			"chore(assets): 📈 更新 star history 图表",
			{ glyph: "📈", text: "chore(assets): 更新 star history 图表" },
		],
		// 短码形式
		[
			"feat(mcp)!: :sparkles: 支持 :bug: 修复",
			{ glyph: "✨", text: "feat(mcp)!: 支持 🐛 修复" },
		],
		// 开头就是 gitmoji；带变体选择符与 ZWJ 序列
		["⚡️ 提速", { glyph: "⚡️", text: "提速" }],
		["🧑‍💻 开发体验", { glyph: "🧑‍💻", text: "开发体验" }],
		// 没有 gitmoji、不认识的短码、emoji 不在开头
		["lib: greet world", { text: "lib: greet world" }],
		[":unknown: x", { text: ":unknown: x" }],
		["fix: 修好 🐛", { text: "fix: 修好 🐛" }],
	])("%s", (subject, want) => {
		expect(parseCommitSubject(subject)).toEqual(want);
	});
});

describe("emojify", () => {
	it("只换已知短码，时间等冒号文本不动", () => {
		expect(emojify("10:30 :rocket: :nope:")).toBe("10:30 🚀 :nope:");
	});
});

describe("describeCommit", () => {
	it.each([
		[
			"fix(web): 🐛 顶栏到期放行 (#603)",
			{
				glyph: "🐛",
				kind: "fix",
				scope: "web",
				pull: 603,
				title: "顶栏到期放行",
			},
		],
		// 没写 gitmoji 时按类型取图
		["feat!: drop v1", { glyph: "✨", kind: "feat", title: "drop v1" }],
		// 不是提交类型的前缀留在标题里，也没有图
		["lib: greet world", { title: "lib: greet world" }],
		[
			"Merge branch 'main' into dev",
			{ glyph: "🔀", title: "Merge branch 'main' into dev" },
		],
		// ci 归到构建；没写类型时从 gitmoji 认
		["ci: 👷 拆成两片", { glyph: "👷", kind: "build", title: "拆成两片" }],
		["💄 换个颜色", { glyph: "💄", kind: "style", title: "换个颜色" }],
		// 去完什么都不剩时用原文
		["fix: (#12)", { glyph: "🐛", kind: "fix", pull: 12, title: "fix: (#12)" }],
	])("%s", (subject, want) => {
		expect(describeCommit(subject)).toEqual(want);
	});
});
