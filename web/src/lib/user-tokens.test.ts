import { describe, expect, it } from "vitest";
import { fileGlyph, GLYPH, modelGlyph } from "./composer-glyphs";
import { DEFAULT_MENTION_LABELS } from "./mentions";
import { rememberSentTokens } from "./sent-token-labels";
import { splitAttBlocks, userSource, userTokens } from "./user-tokens";

/** 记号的 [种类, 原文, 标签]，便于整体比较。 */
function kinds(text: string, hints?: Parameters<typeof userTokens>[1]) {
	return userTokens(text, hints).map((t) => [t.kind, t.raw, t.label]);
}

describe("userTokens", () => {
	it("认出密钥、图片、附件、提及、模型与文件，范围对应原文", () => {
		const text =
			"用 @s:github-token 看 [Image #1] 和 [Attachment #2: report.pdf]，参考 pr://12 与 git://branch/main 与 @src/app.ts 再问 ^anthropic/claude-opus-5:high";
		const tokens = userTokens(text);
		expect(tokens.map((t) => [t.kind, t.raw, t.label])).toEqual([
			["secret", "@s:github-token", "#github-token"],
			["image", "[Image #1]", "#1"],
			["attachment", "[Attachment #2: report.pdf]", "#2"],
			["mention", "pr://12", "#12"],
			["mention", "git://branch/main", "main"],
			["file", "@src/app.ts", "app.ts"],
			// 没有目录：由 id 规整（`claude-opus-5` → `Claude Opus 5`），再去掉品牌系列名
			["model", "^anthropic/claude-opus-5:high", "Opus 5 · high"],
		]);
		for (const t of tokens) expect(text.slice(t.from, t.to)).toBe(t.raw);
		expect(tokens[0]?.glyph).toBe(GLYPH.secret);
		// 附件按扩展名取类型图标
		expect(tokens[2]?.glyph).toBe(fileGlyph("report.pdf"));
		expect(tokens[3]?.glyph).toBe(GLYPH.pr);
		expect(tokens[6]?.glyph).toBe(modelGlyph("anthropic/claude-opus-5:high"));
		// 配色：密钥、图片、附件按种类，提及按类别；悬停看完整路径 / 选择器
		expect(tokens.map((t) => [t.tone, t.category])).toEqual([
			["secret", undefined],
			["image", undefined],
			["file", undefined],
			["mention", "vcs"],
			["mention", "vcs"],
			["mention", "files"],
			["mention", "models"],
		]);
		expect(tokens[5]?.title).toBe("src/app.ts");
		expect(tokens[6]?.title).toBe("anthropic/claude-opus-5:high");
	});

	it("PR / issue：同仓库只写 #N，别的仓库写 仓库名#N，能推出网页地址时可点开", () => {
		const text =
			"看 pr://acme/web/24 与 issue://other/lib/7 和 pr://ghe.acme.io/acme/web/3 和 pr://9";
		const view = (repo?: string) =>
			userTokens(text, {}, { repo }).map((t) => [
				t.glyph,
				t.label,
				t.href,
				t.title,
			]);
		expect(view("Acme/Web")).toEqual([
			[
				GLYPH.pr,
				"#24",
				"https://github.com/acme/web/pull/24",
				"pr://acme/web/24",
			],
			[
				GLYPH.issue,
				"lib#7",
				"https://github.com/other/lib/issues/7",
				"issue://other/lib/7",
			],
			// 主机不同：即便 owner/repo 相同也写仓库名
			[
				GLYPH.pr,
				"web#3",
				"https://ghe.acme.io/acme/web/pull/3",
				"pr://ghe.acme.io/acme/web/3",
			],
			[GLYPH.pr, "#9", "https://github.com/Acme/Web/pull/9", "pr://9"],
		]);
		// 不知道当前仓库：带仓库的写全，只有编号的没有链接
		expect(view().map((v) => [v[1], v[2]])).toEqual([
			["web#24", "https://github.com/acme/web/pull/24"],
			["lib#7", "https://github.com/other/lib/issues/7"],
			["web#3", "https://ghe.acme.io/acme/web/pull/3"],
			["#9", undefined],
		]);
		expect(kinds("pr://acme/24 pr://a/b/c/d/1 issue://acme/web/0")).toEqual([]);
	});

	it("各类提及的图标与标签同 Core", () => {
		expect(
			userTokens(
				"agent://reviewer session://0123456789ab git://commit/abcdef1234 git://diff/staged git://diff issue://7 mcp://srv/res/ ssh://prod/var/log ssh://h%20x",
				{},
				{ labels: { ...DEFAULT_MENTION_LABELS, uncommitted: "未提交改动" } },
			).map((t) => [t.glyph, t.label]),
		).toEqual([
			[GLYPH.agent, "reviewer"],
			[GLYPH.session, "01234567"],
			[GLYPH.commit, "abcdef1"],
			[GLYPH.diff, "staged"],
			[GLYPH.diff, "未提交改动"],
			[GLYPH.issue, "#7"],
			[GLYPH.mcp, "res"],
			[GLYPH.ssh, "prod:var/log"],
			// 解码后含空白：保留转义
			[GLYPH.ssh, "h%20x"],
		]);
	});

	it("句末标点不算进提及与模型", () => {
		expect(kinds("看 pr://3. 再用 ^openai/gpt-6!")).toEqual([
			["mention", "pr://3", "#3"],
			// 厂商 logo 已表明系列：短名去掉 gpt（`shortModelName`）
			["model", "^openai/gpt-6", "6"],
		]);
	});

	it("不误认普通文本", () => {
		for (const text of [
			"邮件 me@example.com 与 a@s:token",
			"@张三 你好，@someone 在吗",
			"x^2 + y ^2 = z^2",
			"^opus 不是 provider/id 形式",
			"pr://abc issue://0 git://foo git://branch agent://all session://a/b",
			"http://example.com/pr://1",
			"[Image #0] [Attachment #1] [Image 1]",
			"@s:Upper 与 @s:-bad",
			"价格 $$ABCD$$ 不是已知的占位",
		])
			expect(kinds(text), text).toEqual([]);
	});

	it("Core 没给显示信息时，用发送时记下的提及标签与一次性密钥编号；Core 给的优先", () => {
		rememberSentTokens([
			{
				kind: "mention",
				display: `${GLYPH.mentionFile}\u2009修复登录重定向循环`,
				value: "session://01a25df4-0000-7000-8000-000000000001",
				category: "chat",
			},
			{
				kind: "secret",
				display: `${GLYPH.secret}\u2009#3`,
				id: "e-sent01",
				n: 3,
			},
		]);
		const text =
			"参考 session://01a25df4-0000-7000-8000-000000000001 用 @s:e-sent01";
		expect(kinds(text).map((k) => k[2])).toEqual(["修复登录重定向循环", "#3"]);
		expect(
			kinds(text, {
				mentions: new Map([
					["session://01a25df4-0000-7000-8000-000000000001", "Core 的标题"],
				]),
				secrets: new Map([["e-sent01", { n: 1, ephemeral: true }]]),
			}).map((k) => k[2]),
		).toEqual(["Core 的标题", "#1"]);
	});

	it("线程提及 thread://<id>：标签是线程的现标题（优先于发送时记下的），不在索引里写 id 前缀；非法 id 照常是正文", () => {
		const id = "T-0193a1b2-0000-7000-8000-000000000b01";
		rememberSentTokens([
			{
				kind: "mention",
				display: `${GLYPH.session}\u2009旧标题`,
				value: `thread://${id}`,
				category: "chat",
			},
		]);
		const text = `看 thread://${id} 还有 thread://T-nope`;
		const live = userTokens(
			text,
			{},
			{ threadTitle: (x) => (x === id ? "  修复登录 重定向  " : undefined) },
		);
		expect(
			live.map((t) => [t.kind, t.raw, t.label, t.glyph, t.category]),
		).toEqual([
			["mention", `thread://${id}`, "修复登录 重定向", GLYPH.session, "chat"],
		]);
		expect(userTokens(text).map((t) => t.label)).toEqual(["旧标题"]);
		const fresh = "T-0193a1b2-0000-7000-8000-000000000b02";
		expect(userTokens(`thread://${fresh}`).map((t) => t.label)).toEqual([
			"0193a1b2",
		]);
		const long = userTokens(
			`thread://${id}`,
			{},
			{ threadTitle: () => "一".repeat(40) },
		);
		expect(long[0]?.label).toBe(`${"一".repeat(27)}…`);
	});

	it("本地执行草稿（! / $ 开头）不认提及与模型，密钥照认", () => {
		expect(kinds("! cat pr://1 ^openai/gpt-6 @s:tok")).toEqual([
			["secret", "@s:tok", "#tok"],
		]);
	});

	it("文件提及：带引号的路径、目录；`@s:` 等命名空间不是文件", () => {
		const tokens = userTokens('读 @"my notes.md" 和 @docs/ 以及 @m:opus');
		expect(tokens.map((t) => [t.raw, t.label, t.glyph])).toEqual([
			['@"my notes.md"', "my notes.md", GLYPH.mentionFile],
			["@docs/", "docs/", GLYPH.folder],
		]);
	});

	it("线程级密钥：有编号显示 #n，没有提示时不显示 id", () => {
		expect(kinds("@s:e-abc123")).toEqual([["secret", "@s:e-abc123", ""]]);
		expect(
			kinds("@s:e-abc123", {
				secrets: new Map([["e-abc123", { n: 2, ephemeral: true }]]),
			}),
		).toEqual([["secret", "@s:e-abc123", "#2"]]);
	});

	it("提示里的模型名与提及标签优先", () => {
		expect(
			kinds("^opus session://abc", {
				models: new Map([["opus", "Opus 5.5"]]),
				mentions: new Map([["session://abc", "修登录"]]),
			}),
		).toEqual([
			["model", "^opus", "Opus 5.5"],
			["mention", "session://abc", "修登录"],
		]);
	});

	it("模型：richText 的显示名 > 模型目录的显示名 > 由 id 规整；悬停是完整 selector", () => {
		const catalog: Record<string, string> = {
			"anthropic/claude-opus-5-5": "Claude Opus 5.5",
			"openai/gpt-6": "GPT-6",
		};
		const env = {
			// 同 findCatalogModel：按去掉 `:级别` 的 selector 找
			modelName: (s: string) => catalog[s.replace(/:[^/]*$/, "")],
		};
		const view = (text: string, hints = {}) =>
			userTokens(text, hints, env).map((t) => [t.label, t.title]);
		expect(view("^anthropic/claude-opus-5-5:high")).toEqual([
			["Opus 5.5 · high", "anthropic/claude-opus-5-5:high"],
		]);
		expect(view("^openai/gpt-6:low:fast")).toEqual([
			["6 · low · fast", "openai/gpt-6:low:fast"],
		]);
		// 目录里没有：id 规整，相邻数字段接成版本号
		expect(view("^acme/claude-opus-5-5")).toEqual([
			["Opus 5.5", "acme/claude-opus-5-5"],
		]);
		expect(view("^google/gemini-3-pro")).toEqual([
			["3 Pro", "google/gemini-3-pro"],
		]);
		// richText 给的名字优先于目录
		expect(
			view("^openai/gpt-6", {
				models: new Map([["openai/gpt-6", "GPT-6 Turbo"]]),
			}),
		).toEqual([["6 Turbo", "openai/gpt-6"]]);
	});
});

describe("splitAttBlocks", () => {
	it("切出包成块的粘贴，块外正文原样保留", () => {
		const text = '看这个\n<ATT id="3">\n第一行\n第二行\n</ATT>\n怎么修';
		const blocks = splitAttBlocks(text);
		expect(blocks).toEqual([
			{ kind: "text", text: "看这个\n" },
			{
				kind: "att",
				id: "3",
				body: "第一行\n第二行",
				raw: '<ATT id="3">\n第一行\n第二行\n</ATT>',
			},
			{ kind: "text", text: "\n怎么修" },
		]);
		expect(
			blocks.map((b) => (b.kind === "att" ? b.raw : b.text)).join(""),
		).toBe(text);
	});

	it("不完整的标记照常是正文", () => {
		const text = '<ATT id="1">没有换行</ATT> <ATT id="x">\na\n</ATT>';
		expect(splitAttBlocks(text)).toEqual([{ kind: "text", text }]);
	});
});

describe("userSource", () => {
	it("没有 richText 时就是 content 的文本", () => {
		expect(userSource(undefined, "你好")).toEqual({ text: "你好" });
	});

	it("由 richText 还原原文：线程级密钥、包成块的粘贴、模型与提及", () => {
		const { text, hints } = userSource(
			[
				"token ",
				{ type: "secret", id: "e-abc123", n: 1, ephemeral: true },
				" 与 ",
				{ type: "secret", id: "gh" },
				" ",
				{ type: "secret", id: "", ref: "ABCD1234" },
				"\n",
				{
					type: "paste",
					n: 1,
					ref: 2,
					wrapped: true,
					content: ["日志 ", { type: "secret", id: "gh" }],
				},
				{ type: "paste", n: 3, content: "\n展开的" },
				" ",
				{
					type: "model",
					selector: "anthropic/opus",
					name: "Opus",
					agent: "m1",
				},
				" ",
				{ type: "mention", url: "pr://4", category: "vcs", label: "#4 修复" },
			],
			"token  与 @s:gh",
		);
		expect(text).toBe(
			'token @s:e-abc123 与 @s:gh $$ABCD1234$$\n<ATT id="2">\n日志 @s:gh\n</ATT>\n展开的 ^anthropic/opus pr://4',
		);
		expect(kinds(text, hints)).toEqual([
			["secret", "@s:e-abc123", "#1"],
			["secret", "@s:gh", "#gh"],
			["secret", "$$ABCD1234$$", ""],
			["secret", "@s:gh", "#gh"],
			["model", "^anthropic/opus", "Opus"],
			["mention", "pr://4", "#4 修复"],
		]);
	});
});
