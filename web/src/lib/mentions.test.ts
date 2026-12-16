/**
 * `@` 提及的纯逻辑：触发边界（不在邮箱、路径中间误触发）、命名空间与作用域、Tab 轮换、
 * Core 候选 → 输入框占位描述（每个类别）、首页 / 线程的列表组装。
 */
import { describe, expect, it } from "vitest";
import type { Thread } from "../api/client";
import { brandGlyph, GLYPH } from "./composer-glyphs";
import {
	buildMentionEntries,
	filterSecrets,
	isDirectoryCandidate,
	type MentionCandidate,
	mentionableThreads,
	mentionScopeToken,
	mentionSources,
	mentionTokenSpec,
	mentionTrigger,
	nextMentionScope,
	shortcutScope,
} from "./mentions";

const at = (text: string) => mentionTrigger(text, text.length);

describe("mentionTrigger", () => {
	it("行首、空白、开括号 / 引号 / = 之后与紧跟中文时触发", () => {
		expect(at("@")).toMatchObject({ start: 0, raw: "@", typed: "" });
		expect(at("看看 @src/app")).toMatchObject({ start: 3, typed: "src/app" });
		expect(at("看看@app")).toMatchObject({ start: 2, typed: "app" });
		expect(at("(@foo")?.start).toBe(1);
		expect(at("x=@foo")?.start).toBe(2);
		expect(at("第一行\n@fo")).toMatchObject({ start: 4, typed: "fo" });
	});

	it("邮箱、路径中间、已结束的词与多个 @ 不触发", () => {
		expect(at("mail me at a@b.com")).toBeNull();
		expect(at("foo/@bar")).toBeNull();
		expect(at("user@host")).toBeNull();
		expect(at("@foo bar")).toBeNull();
		expect(at("@foo@bar")).toBeNull();
		expect(at("")).toBeNull();
	});

	it("只看光标之前", () => {
		expect(mentionTrigger("@abc def", 3)).toMatchObject({
			start: 0,
			end: 3,
			typed: "ab",
		});
		expect(mentionTrigger("@abc def", 6)).toBeNull();
	});

	it("命名空间决定作用域，命名空间之后才是查询", () => {
		expect(at("@m:opus:high")).toMatchObject({
			namespace: "m",
			typed: "opus:high",
			scope: "models",
		});
		expect(at("@S:git")).toMatchObject({ scope: "secrets", typed: "git" });
		expect(at("@chat:")).toMatchObject({ scope: "chat", typed: "" });
		expect(at("@git:pr:12")?.scope).toBe("git");
		expect(at("@int:x")?.scope).toBe("mcp");
		expect(at("@ssh:")?.scope).toBe("ssh");
		// 不认识的前缀不是命名空间（文件名带冒号、Windows 盘符）
		expect(at("@src:42")).toMatchObject({ typed: "src:42" });
		expect(at("@src:42")?.scope).toBeUndefined();
	});

	it("路径语法与引号是 Files，@# 是 Git，裸 @查询 不限作用域", () => {
		expect(at("@./src")?.scope).toBe("files");
		expect(at("@~/x")?.scope).toBe("files");
		expect(at('@"my file')).toMatchObject({
			scope: "files",
			typed: '"my file',
		});
		expect(at('@"done" ')).toBeNull();
		expect(at("@#12")?.scope).toBe("git");
		expect(at("@opus")?.scope).toBeUndefined();
	});
});

describe("作用域", () => {
	it("切换作用域时改写记号、保留查询；Files 没有记号", () => {
		expect(mentionScopeToken("models", "opus")).toBe("@m:opus");
		expect(mentionScopeToken("secrets", "")).toBe("@s:");
		expect(mentionScopeToken("git", "")).toBe("@git:");
		expect(mentionScopeToken("files", "src")).toBe("@src");
		expect(mentionScopeToken(undefined, "src")).toBe("@src");
	});

	it("Tab 从不限进 Files、依次轮换并回绕；Shift+Tab 反向", () => {
		expect(nextMentionScope(undefined, 1)).toBe("files");
		expect(nextMentionScope("files", 1)).toBe("models");
		expect(nextMentionScope("secrets", 1)).toBe("files");
		expect(nextMentionScope(undefined, -1)).toBe("secrets");
		expect(nextMentionScope("files", -1)).toBe("secrets");
		// 没有 Chat 候选的首页只有 Secrets 可用：两个方向都直接到 Secrets
		const home = (s: string) => s === "secrets";
		expect(nextMentionScope(undefined, 1, home)).toBe("secrets");
		expect(nextMentionScope("models", -1, home)).toBe("secrets");
		// 首页有 Chat 候选：只在 Chat 与 Secrets 之间轮换
		const homeChat = (s: string) => s === "secrets" || s === "chat";
		expect(nextMentionScope(undefined, 1, homeChat)).toBe("chat");
		expect(nextMentionScope("chat", 1, homeChat)).toBe("secrets");
		expect(nextMentionScope("secrets", 1, homeChat)).toBe("chat");
		expect(nextMentionScope(undefined, -1, homeChat)).toBe("secrets");
	});
});

const cand = (
	group: string,
	value: string,
	label: string,
	description?: string,
): MentionCandidate => ({ group, value, label, description });

describe("候选 → 占位描述", () => {
	it("文件：相对路径，太长只留文件名；value 去掉尾随空格", () => {
		expect(
			mentionTokenSpec(cand("files", "@src/app.ts ", "app.ts", "src/app.ts")),
		).toEqual({
			kind: "mention",
			glyph: GLYPH.mentionFile,
			label: "src/app.ts",
			value: "@src/app.ts",
			category: "files",
		});
		const long = "packages/coding-agent/src/autocomplete/mentions/engine.ts";
		expect(
			mentionTokenSpec(cand("files", `@${long}:10-20 `, "engine.ts:10-20")),
		).toMatchObject({ label: "engine.ts:10-20", value: `@${long}:10-20` });
		expect(
			mentionTokenSpec(cand("files", '@"my docs/a b.md" ', "a b.md")),
		).toMatchObject({ label: "my docs/a b.md", value: '@"my docs/a b.md"' });
	});

	it("目录：文件夹字形，目录与跳转行能认出来", () => {
		const dir = cand("files", "@src/", "src/", "src");
		expect(isDirectoryCandidate(dir)).toBe(true);
		expect(mentionTokenSpec(dir).glyph).toBe(GLYPH.folder);
		expect(isDirectoryCandidate(cand("files", "@a.ts ", "a.ts"))).toBe(false);
		expect(shortcutScope(cand("models", "@m:", "Models"))).toBe("models");
		expect(shortcutScope(cand("secrets", "@s:", "Secrets"))).toBe("secrets");
		expect(shortcutScope(cand("files", "@src/", "src/"))).toBeNull();
	});

	it("模型：厂商 logo + 去掉系列名的短名 + 思考级别，value 是 ^selector", () => {
		expect(
			mentionTokenSpec(
				cand(
					"models",
					"^anthropic/claude-opus-5-5:high ",
					"anthropic/claude-opus-5-5:high",
					"Claude Opus 5.5 · high",
				),
			),
		).toEqual({
			kind: "mention",
			glyph: brandGlyph("anthropic"),
			label: "Opus 5.5 · high",
			value: "^anthropic/claude-opus-5-5:high",
			category: "models",
		});
		// 认不出厂商：通用芯片图标；没有 description 时从选择器取
		expect(
			mentionTokenSpec(cand("models", "^acme/zeta-1:low ", "acme/zeta-1:low")),
		).toMatchObject({ glyph: GLYPH.model, label: "zeta-1 · low" });
	});

	it("会话与子 agent：标题（过长截断）", () => {
		expect(
			mentionTokenSpec(cand("chat", "session://abc ", "修复登录", "2h")),
		).toMatchObject({
			glyph: GLYPH.session,
			label: "修复登录",
			value: "session://abc",
		});
		expect(
			mentionTokenSpec(
				cand("chat", "agent://42 ", "a very long peer title that keeps going"),
			),
		).toMatchObject({
			glyph: GLYPH.agent,
			label: "a very long peer title that…",
		});
	});

	it("Git：分支 / 提交 / 标签 / 改动 / PR / issue", () => {
		const spec = (value: string, label = "") =>
			mentionTokenSpec(cand("vcs", `${value} `, label), {
				uncommitted: "未提交",
				staged: "已暂存",
				unstaged: "未暂存",
				diffVs: (b) => `对比 ${b}`,
			});
		expect(spec("git://branch/feat/x")).toMatchObject({
			glyph: GLYPH.branch,
			label: "feat/x",
			value: "git://branch/feat/x",
		});
		expect(spec("git://commit/abc1234")).toMatchObject({
			glyph: GLYPH.commit,
			label: "abc1234",
		});
		expect(spec("git://tag/v1.2")).toMatchObject({
			glyph: GLYPH.tag,
			label: "v1.2",
		});
		expect(spec("git://diff")).toMatchObject({
			glyph: GLYPH.diff,
			label: "未提交",
		});
		expect(spec("git://diff/staged").label).toBe("已暂存");
		expect(spec("git://diff/unstaged").label).toBe("未暂存");
		expect(spec("git://diff/main").label).toBe("对比 main");
		expect(spec("pr://acme/widgets/12")).toMatchObject({
			glyph: GLYPH.pr,
			label: "#12",
			value: "pr://acme/widgets/12",
		});
		expect(spec("issue://7")).toMatchObject({
			glyph: GLYPH.issue,
			label: "#7",
		});
	});

	it("MCP、SSH、密钥", () => {
		expect(
			mentionTokenSpec(
				cand("integrations", "mcp://docs/readme ", "Readme", "docs"),
			),
		).toMatchObject({ glyph: GLYPH.mcp, label: "Readme", category: "mcp" });
		expect(
			mentionTokenSpec(cand("ssh", "ssh://my%20box/ ", "my box")),
		).toMatchObject({
			glyph: GLYPH.ssh,
			label: "my box",
			value: "ssh://my%20box/",
		});
		expect(
			mentionTokenSpec(cand("secrets", "@s:github-token", "github-token")),
		).toEqual({
			kind: "mention",
			glyph: GLYPH.secret,
			label: "github-token",
			value: "@s:github-token",
			category: "secrets",
		});
	});
});

describe("列表组装", () => {
	const secrets = [
		cand("secrets", "@s:gh", "gh"),
		cand("secrets", "@s:npm", "npm"),
	];
	const core = [
		cand("files", "@src/ ", "src/"),
		cand("models", "^a/b ", "a/b"),
		cand("files", "@a.ts ", "a.ts"),
	];

	it("Chat 作用域只列线程；其它作用域丢掉 Core 的 chat 候选（保留 @chat: 跳转行）；混排各附至多 3 条线程与密钥", () => {
		const threads = ["a", "b", "c", "d"].map((x) =>
			cand("chat", `thread://T-${x}`, x),
		);
		const withChat = [
			...core,
			cand("chat", "session://abc ", "旧会话"),
			cand("chat", "@chat:", "Chat"),
		];
		const keys = (o: Partial<Parameters<typeof buildMentionEntries>[0]>) =>
			buildMentionEntries({
				inThread: true,
				scope: undefined,
				typed: "",
				core: withChat,
				secrets,
				threads,
				canCreate: true,
				...o,
			}).map((e) => e.key);
		expect(keys({ scope: "chat", typed: "x" })).toEqual(
			threads.map((c) => `chat:${c.value}`),
		);
		expect(keys({})).not.toContain("chat:session://abc ");
		expect(keys({})).toContain("chat:@chat:");
		const mixed = keys({ typed: "q" });
		expect(mixed.filter((k) => k.startsWith("chat:thread://"))).toHaveLength(3);
		expect(mixed.filter((k) => k.startsWith("secrets:"))).toHaveLength(2);
	});

	it("能提及的线程：按控制面给的顺序，补标题后按标题过滤；索引里没有的与刚归档的跳过", () => {
		const th = (id: string, extra: Partial<Thread> = {}): Thread => ({
			id,
			title: id,
			titleSource: "user",
			state: "idle",
			stateChangedAt: 1,
			pinned: false,
			labels: [],
			unread: false,
			createdAt: 1,
			updatedAt: 1,
			...extra,
		});
		const all: Record<string, Thread> = {
			old: th("old", { title: "Old Space" }),
			fresh: th("fresh", { title: "新的", updatedAt: 9 }),
			gone: th("gone", { archivedAt: 3 }),
		};
		const ids = (typed: string, limit?: number) =>
			mentionableThreads(
				all,
				["old", "missing", "gone", "fresh"],
				typed,
				limit,
			).map((t) => t.id);
		expect(ids("")).toEqual(["old", "fresh"]);
		expect(ids("SPACE")).toEqual(["old"]);
		expect(ids("", 1)).toEqual(["old"]);
		expect(mentionableThreads(all, undefined, "")).toEqual([]);
	});

	it("Secrets 作用域：顶部固定「新建密钥…」，查询作为名字提示", () => {
		const out = buildMentionEntries({
			inThread: false,
			scope: "secrets",
			typed: " git ",
			core: undefined,
			secrets,
			canCreate: true,
		});
		expect(out[0]).toEqual({
			kind: "create",
			key: "create-secret",
			nameHint: "git",
		});
		expect(out).toHaveLength(3);
		const bare = buildMentionEntries({
			inThread: true,
			scope: "secrets",
			typed: "",
			core,
			secrets: [],
			canCreate: true,
		});
		expect(bare).toEqual([{ kind: "create", key: "create-secret" }]);
		// 调用方没给回调就没有这一条
		expect(
			buildMentionEntries({
				inThread: true,
				scope: "secrets",
				typed: "",
				core,
				secrets,
				canCreate: false,
			}).every((e) => e.kind === "candidate"),
		).toBe(true);
	});

	it("首页：不限作用域只列密钥，其它作用域为空", () => {
		const base = { inThread: false, typed: "", core, secrets, canCreate: true };
		expect(
			buildMentionEntries({ ...base, scope: undefined }).map((e) => e.key),
		).toEqual(["secrets:@s:gh", "secrets:@s:npm"]);
		expect(buildMentionEntries({ ...base, scope: "files" })).toEqual([]);
		expect(buildMentionEntries({ ...base, scope: "models" })).toEqual([]);
	});

	it("首页的线程候选：Chat 作用域全列；不限作用域有输入时先附至多 3 条，再列密钥", () => {
		const threads = ["a", "b", "c", "d"].map((x) =>
			cand("chat", `thread://T-${x}`, x),
		);
		const base = { inThread: false, core, secrets, threads, canCreate: true };
		expect(
			buildMentionEntries({ ...base, scope: "chat", typed: "" }).map(
				(e) => e.key,
			),
		).toEqual(threads.map((c) => `chat:${c.value}`));
		expect(
			buildMentionEntries({ ...base, scope: undefined, typed: "x" }).map(
				(e) => e.key,
			),
		).toEqual([
			"chat:thread://T-a",
			"chat:thread://T-b",
			"chat:thread://T-c",
			"secrets:@s:gh",
			"secrets:@s:npm",
		]);
		// 空查询的不限作用域只列密钥（线程要 Tab 进 Chat）
		expect(
			buildMentionEntries({ ...base, scope: undefined, typed: "" }).map(
				(e) => e.key,
			),
		).toEqual(["secrets:@s:gh", "secrets:@s:npm"]);
	});

	it("数据源：首页 Chat 只在有候选来源时取；线程里不限作用域有输入才混排", () => {
		const src = (o: Partial<Parameters<typeof mentionSources>[0]>) =>
			mentionSources({
				inThread: false,
				chat: false,
				scope: undefined,
				typed: "",
				...o,
			});
		expect(src({ scope: "chat" })).toEqual({
			core: false,
			secrets: false,
			threads: false,
		});
		expect(src({ scope: "chat", chat: true }).threads).toBe(true);
		expect(src({ chat: true, typed: "q" })).toEqual({
			core: false,
			secrets: true,
			threads: true,
		});
		expect(src({ chat: true }).threads).toBe(false);
		expect(src({ scope: "files", chat: true })).toEqual({
			core: false,
			secrets: false,
			threads: false,
		});
		expect(src({ inThread: true, chat: true, typed: "q" })).toEqual({
			core: true,
			secrets: true,
			threads: true,
		});
	});

	it("线程：Files 作用域只留文件类；不限作用域有输入时附至多 3 条密钥", () => {
		const base = { inThread: true, typed: "a", core, secrets, canCreate: true };
		expect(
			buildMentionEntries({ ...base, scope: "files" }).map((e) => e.key),
		).toEqual(["files:@src/ ", "files:@a.ts "]);
		expect(buildMentionEntries({ ...base, scope: undefined })).toHaveLength(5);
		expect(
			buildMentionEntries({ ...base, scope: undefined, typed: "" }),
		).toHaveLength(3);
	});

	it("密钥过滤：id 或种类名包含查询，id 前缀命中在前", () => {
		const list = [
			{ id: "my-github", scope: "global", updatedAt: 3 },
			{ id: "npm", scope: "global", label: "GitHub token", updatedAt: 2 },
			{ id: "github-ci", scope: "project", updatedAt: 1 },
		];
		expect(filterSecrets(list, "GIT").map((s) => s.id)).toEqual([
			"github-ci",
			"my-github",
			"npm",
		]);
		expect(filterSecrets(list, "")).toHaveLength(3);
		expect(filterSecrets(list, "zzz")).toEqual([]);
	});

	it("与项目密钥同名的全局密钥被遮蔽，不作为候选", () => {
		const project = { id: "db", scope: "project", updatedAt: 3 };
		const shadowed = { id: "db", scope: "global", updatedAt: 2 };
		const npm = { id: "npm", scope: "global", updatedAt: 1 };
		const list = [project, shadowed, npm];
		expect(filterSecrets(list, "")).toEqual([project, npm]);
		expect(filterSecrets(list, "db")).toEqual([project]);
		// 没有同名项目密钥时全局的照常列出
		expect(filterSecrets([shadowed], "")).toEqual([shadowed]);
	});
});
