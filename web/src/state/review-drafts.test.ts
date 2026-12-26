/** 私有评审草稿：存储键隔离、按引用原文重新定位、已看哈希、汇总交给 agent（T04 / T14）。 */
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import i18n from "../i18n";
import { textHash } from "../lib/text-hash";
import { getComposerDraft, resetComposerDrafts } from "./composer-drafts";
import {
	addReviewComment,
	formatHandoff,
	getReviewDraft,
	handOffReview,
	locateQuote,
	parseReviewKey,
	quoteAnchor,
	quoteAround,
	type ReviewView,
	relocateComments,
	resetReviewDrafts,
	reviewKey,
	type SideLine,
	seenMarkOf,
	setFileSeen,
	syncReviewFile,
	syncSeenVersions,
} from "./review-drafts";

const T = "T-review";
const side = (from: number, texts: string[]): SideLine[] =>
	texts.map((text, i) => ({ line: from + i, text }));
const NO_SIDE = { old: [], new: [] };

beforeEach(() => {
	localStorage.clear();
	resetReviewDrafts();
	resetComposerDrafts();
});
afterEach(() => {
	localStorage.clear();
	resetReviewDrafts();
});

/** 在一个视图里写一条评论，返回该视图的键。 */
function commentIn(view: ReviewView, body: string): string {
	const key = reviewKey(view);
	addReviewComment(key, {
		path: "a.ts",
		side: "new",
		line: 1,
		quote: "x",
		body,
	});
	return key;
}

const bodies = (view: ReviewView) =>
	getReviewDraft(reviewKey(view)).comments.map((c) => c.body);

describe("存储键隔离", () => {
	it("切 root / mount / base / scope 后看不到原评论；切回来（含重新从 localStorage 读）原样恢复", () => {
		const home: ReviewView = { threadId: T, scope: { scope: "all" } };
		commentIn(home, "原评论");
		const others: ReviewView[] = [
			{ ...home, root: "/home/user/workspace/other" },
			{ ...home, mount: "oryn-core" },
			{ ...home, base: "release/1.0" },
			{ ...home, scope: { scope: "uncommitted" } },
			{ ...home, scope: { scope: "commit", sha: "1a2b3c4" } },
			{ ...home, threadId: "T-other" },
		];
		for (const v of others) expect(bodies(v)).toEqual([]);
		resetReviewDrafts();
		expect(bodies(home)).toEqual(["原评论"]);
		// root 末尾的 / 不算不同仓库
		expect(reviewKey({ ...home, root: "/w/repo/" })).toBe(
			reviewKey({ ...home, root: "/w/repo" }),
		);
	});

	it("仓库 / 基线里的点号不会碰撞：root foo.all + base main 与 root foo + base all.main 互不串评", () => {
		const a: ReviewView = {
			threadId: T,
			root: "foo.all",
			base: "main",
			scope: { scope: "all" },
		};
		const b: ReviewView = {
			threadId: T,
			root: "foo",
			base: "all.main",
			scope: { scope: "all" },
		};
		commentIn(a, "A");
		commentIn(b, "B");
		resetReviewDrafts();
		expect(bodies(a)).toEqual(["A"]);
		expect(bodies(b)).toEqual(["B"]);
	});

	it("名为 default 的分支与空基线互不串评；commit 范围忽略 base", () => {
		const empty: ReviewView = { threadId: T, scope: { scope: "all" } };
		const named: ReviewView = { ...empty, base: "default" };
		commentIn(empty, "空基线");
		commentIn(named, "default 分支");
		expect(bodies(empty)).toEqual(["空基线"]);
		expect(bodies(named)).toEqual(["default 分支"]);
		const commit = { scope: "commit", sha: "abc" } as const;
		expect(reviewKey({ ...empty, scope: commit })).toBe(
			reviewKey({ ...named, scope: commit }),
		);
	});

	it("键可以还原成视图（交给 agent 时按它重拉各仓库的 diff）", () => {
		const v: ReviewView = {
			threadId: T,
			mount: "oryn-core",
			base: "dev.x",
			scope: { scope: "uncommitted" },
		};
		expect(parseReviewKey(reviewKey(v))).toEqual(v);
		expect(
			parseReviewKey(
				reviewKey({ threadId: T, scope: { scope: "commit", sha: "s" } }),
			),
		).toEqual({ threadId: T, scope: { scope: "commit", sha: "s" } });
		expect(parseReviewKey("oryn.changes.root.T")).toBeNull();
	});
});

describe("重新定位", () => {
	const before = side(10, ["a", "b", "target", "d", "e"]);
	const quote = quoteAround(before, 12) ?? "";

	it("引用该行及上下各 2 行；行号变了按引用原文找回，只有一处才认", () => {
		expect(quote).toBe("a\nb\ntarget\nd\ne");
		// 上面插了两行：原文整体下移
		const shifted = side(10, ["x", "y", "a", "b", "target", "d", "e"]);
		expect(locateQuote(shifted, { quote, line: 12 })).toBe(14);
		// 同一段出现两次：原行号上还是它就不动，否则分不清是哪处
		const twice = side(1, [
			"a",
			"b",
			"target",
			"d",
			"e",
			"-",
			"-",
			"-",
			"-",
			"a",
			"b",
			"target",
			"d",
			"e",
		]);
		expect(locateQuote(twice, { quote, line: 12 })).toBe(12);
		expect(locateQuote(twice, { quote, line: 4 })).toBeNull();
	});

	const T1 = ["a1", "b1", "target", "d1", "e1"];
	it.each<[string, string[], number, string[], number | null]>([
		["只改了上一行", T1, 3, ["a1", "B!", "target", "d1", "e1"], 3],
		["只改了下一行", T1, 3, ["a1", "b1", "target", "D!", "e1"], 3],
		["紧挨着上面插了行", T1, 3, ["a1", "b1", "new", "target", "d1", "e1"], 4],
		[
			"上下文全变了，这一行全文件唯一",
			T1,
			3,
			["x", "y", "z", "target", "w"],
			4,
		],
		["这一行自己改了", T1, 3, ["a1", "b1", "target!", "d1", "e1"], null],
		["这一行删了", T1, 3, ["a1", "b1", "d1", "e1"], null],
		// 单独的括号认不出是哪一个
		[
			"括号行，上下文全变",
			["a1", "b1", "}", "d1", "e1"],
			3,
			["x", "y", "}", "z"],
			null,
		],
		[
			"括号行，还对得上一行上下文",
			["a1", "b1", "}", "d1", "e1"],
			3,
			["a1", "B!", "}", "d1"],
			3,
		],
		// 两段完全相同，评论在第一段（第 3 行）
		["两段都没动", [...T1, ...T1], 3, [...T1, ...T1], 3],
		["两段一起下移", [...T1, "-", ...T1], 3, ["n", ...T1, "-", ...T1], null],
		[
			"两段相邻，插入的行数恰好等于一段",
			[...T1, ...T1],
			8,
			["n1", "n2", "n3", "n4", "n5", ...T1, ...T1],
			null,
		],
		[
			"评论的那段删了，另一段补到原来的行号",
			[...T1, ...T1, ...T1],
			8,
			[...T1, ...T1],
			null,
		],
		[
			"评论的那段改了相邻行，另一段原样",
			["-", "-", ...T1, "-", "-", ...T1],
			5,
			["-", "-", "a1", "B!", "target", "d1", "e1", "-", "-", ...T1],
			null,
		],
		// 同样的行有两处、上下文不同：一处没了，剩下的不当成它
		[
			"同样的行删了一处",
			[...T1, "p1", "q1", "target", "d1"],
			3,
			["p1", "q1", "target", "d1"],
			null,
		],
		[
			"同样的行都在，改了相邻行",
			[...T1, "p1", "q1", "target", "r1"],
			3,
			["a1", "B!", "target", "d1", "e1", "p1", "q1", "target", "r1"],
			3,
		],
	])("%s", (_name, was, line, now, want) => {
		const from = quoteAnchor(side(1, was), line);
		expect(from).not.toBeNull();
		if (from) expect(locateQuote(side(1, now), { ...from, line })).toBe(want);
	});

	it("旧数据没有定位信息：引用满 5 行的，相邻行变了也能找回；不满的只认整段原文", () => {
		expect(
			locateQuote(side(1, ["a1", "B!", "target", "d1", "e1"]), {
				quote: T1.join("\n"),
				line: 3,
			}),
		).toBe(3);
		expect(
			locateQuote(side(1, ["target", "D!", "e1"]), {
				quote: "target\nd1\ne1",
				line: 1,
			}),
		).toBeNull();
	});

	it("相邻行变了：引用更新成现在的原文，再变一次仍跟得上", () => {
		const from = quoteAnchor(side(1, T1), 3);
		if (!from) throw new Error("没有引用");
		const comment = {
			...from,
			id: "1",
			path: "a.ts",
			side: "new" as const,
			line: 3,
			body: "改这里",
			status: "open" as const,
			createdAt: 0,
		};
		const step = (list: (typeof comment)[], texts: string[]) =>
			relocateComments(list, "a.ts", {
				old: [],
				new: side(1, texts),
			}) as (typeof comment)[];
		const once = step([comment], ["a1", "B!", "target", "d1", "e1"]);
		expect(once[0]).toMatchObject({
			line: 3,
			status: "open",
			quote: "a1\nB!\ntarget\nd1\ne1",
		});
		const twice = step(once, ["n", "A!", "B!", "target", "D!", "E!"]);
		expect(twice[0]).toMatchObject({ line: 4, status: "open" });
	});

	it("原文改了就标过期；已处理的评论不动", () => {
		const comments = [
			{
				id: "1",
				path: "a.ts",
				side: "new" as const,
				line: 12,
				quote,
				body: "改这里",
				status: "open" as const,
				createdAt: 0,
			},
			{
				id: "2",
				path: "a.ts",
				side: "new" as const,
				line: 12,
				quote,
				body: "已改",
				status: "done" as const,
				createdAt: 0,
			},
		];
		const edited = side(10, ["a", "b", "target!", "d", "e"]);
		const next = relocateComments(comments, "a.ts", {
			old: [],
			new: edited,
		});
		expect(next.map((c) => c.status)).toEqual(["stale", "done"]);
		// 没有任何变化时返回原数组（不写存储）
		expect(relocateComments(comments, "a.ts", { old: [], new: before })).toBe(
			comments,
		);
	});
});

describe("已看", () => {
	const key = reviewKey({ threadId: T, scope: { scope: "all" } });
	const stored = () =>
		JSON.parse(localStorage.getItem(key) ?? "{}").fileSeen as
			| Record<string, unknown>
			| undefined;

	it("有版本时只按版本判断：相同保留；不同或当前缺失版本即取消（patch 哈希相同也不算未变）", () => {
		setFileSeen(key, "a.ts", seenMarkOf({ v: "v1", h: "h1" }));
		syncReviewFile(key, "a.ts", { v: "v1", h: "other" }, NO_SIDE);
		expect(getReviewDraft(key).fileSeen).toEqual({ "a.ts": { v: "v1" } });
		syncReviewFile(key, "b.ts", { v: "v9" }, NO_SIDE);
		expect(getReviewDraft(key).fileSeen).toEqual({ "a.ts": { v: "v1" } });
		syncReviewFile(key, "a.ts", { h: "h1" }, NO_SIDE);
		expect(getReviewDraft(key).fileSeen).toEqual({});
		setFileSeen(key, "a.ts", seenMarkOf({ v: "v1" }));
		syncReviewFile(key, "a.ts", { v: "v2", h: "h1" }, NO_SIDE);
		expect(getReviewDraft(key).fileSeen).toEqual({});
	});

	it("按 status 的版本校验：版本变了或缺失即取消，不在列表里的不动；前台刷新作废没有任何标识的会话内记录", () => {
		setFileSeen(key, "same.bin", { v: "a" });
		setFileSeen(key, "swapped.bin", { v: "a" });
		setFileSeen(key, "huge.bin", { v: "a" });
		setFileSeen(key, "gone.ts", { v: "a" });
		setFileSeen(key, "deleted.bin", seenMarkOf({}));
		setFileSeen(key, "deleted.ts", seenMarkOf({ h: "h" }));
		const files = [
			{ path: "same.bin", contentVersion: "a" },
			{ path: "swapped.bin", contentVersion: "b" },
			{ path: "huge.bin" },
			{ path: "deleted.bin" },
			{ path: "deleted.ts" },
		];
		syncSeenVersions(key, files);
		expect(Object.keys(getReviewDraft(key).fileSeen).sort()).toEqual([
			"deleted.bin",
			"deleted.ts",
			"gone.ts",
			"same.bin",
		]);
		syncSeenVersions(key, files, true);
		expect(Object.keys(getReviewDraft(key).fileSeen).sort()).toEqual([
			"deleted.ts",
			"gone.ts",
			"same.bin",
		]);
	});

	it("拿不到版本的已看只在本次会话有效：不写 localStorage，重新读取后消失", () => {
		setFileSeen(key, "v.ts", seenMarkOf({ v: "v1", h: "h1" }));
		setFileSeen(key, "legacy.txt", seenMarkOf({ h: "h2" }));
		expect(getReviewDraft(key).fileSeen["legacy.txt"]).toEqual({
			h: "h2",
			temp: true,
		});
		expect(stored()).toEqual({ "v.ts": { v: "v1" } });
		resetReviewDrafts();
		expect(getReviewDraft(key).fileSeen).toEqual({ "v.ts": { v: "v1" } });
	});

	it("旧数据：文本的 diff 哈希继续按哈希校验，确认未变且有了版本后升级；按种类记的二进制 / 过大、空 patch 的作废", () => {
		localStorage.setItem(
			key,
			JSON.stringify({
				fileSeen: {
					"a.ts": "h1",
					"b.ts": "h2",
					"data.bin": textHash("\0binary"),
					"huge.log": textHash("\0large"),
					"empty.ts": textHash(""),
					// 已迁移成 { h } 的空 patch 记录同样作废
					"mode.sh": { h: textHash("") },
				},
				comments: [],
			}),
		);
		expect(getReviewDraft(key).fileSeen).toEqual({
			"a.ts": { h: "h1" },
			"b.ts": { h: "h2" },
		});
		syncReviewFile(key, "a.ts", { v: "v1", h: "h1" }, NO_SIDE);
		syncReviewFile(key, "b.ts", { v: "v2", h: "changed" }, NO_SIDE);
		expect(getReviewDraft(key).fileSeen).toEqual({ "a.ts": { v: "v1" } });
		expect(stored()).toEqual({ "a.ts": { v: "v1" } });
	});
});

describe("交给 agent", () => {
	it("引用的代码里的密钥引用不生效，评论里主人写的照常生效", () => {
		addReviewComment(reviewKey({ threadId: T, scope: { scope: "all" } }), {
			path: "a.sh",
			side: "new",
			line: 1,
			quote: "curl -H @s:agent-key",
			body: "改用 @s:mine",
		});
		handOffReview(T);
		const text = getComposerDraft(T).insert?.text;
		expect(text).toContain("curl -H @ s:agent-key");
		expect(text).toContain("改用 @s:mine");
	});
	it("按仓库、文件分组汇总（@@ 头、侧别、行号、引用、评论），放进输入框并记下 sentAt；再交一次没有新内容", () => {
		const main = reviewKey({ threadId: T, scope: { scope: "all" } });
		const linked = reviewKey({
			threadId: T,
			mount: "oryn-core",
			scope: { scope: "all" },
		});
		addReviewComment(main, {
			path: "src/util.ts",
			side: "new",
			line: 3,
			quote: "const a = 1;",
			body: "改成常量表",
		});
		addReviewComment(linked, {
			path: "packages/x.ts",
			side: "old",
			line: 12,
			quote: "\treturn { ok: true };",
			body: "别删这一行",
		});
		// 别的线程的评论不混进来
		addReviewComment(reviewKey({ threadId: "T-x", scope: { scope: "all" } }), {
			path: "z.ts",
			side: "new",
			line: 1,
			quote: "z",
			body: "无关",
		});
		expect(handOffReview(T, { now: 1000 })).toEqual({
			n: 2,
			moved: 0,
			recorded: true,
		});
		const text = getComposerDraft(T).insert?.text ?? "";
		expect(text).toContain(i18n.t("review.handoff.title", { n: 2 }));
		expect(text).toContain(
			i18n.t("review.handoff.repo", { repo: i18n.t("review.repoMain") }),
		);
		expect(text).toContain(
			i18n.t("review.handoff.repo", { repo: "oryn-core" }),
		);
		expect(text).toContain("### `packages/x.ts`");
		expect(text).toContain(
			`- @@ -12 @@ ${i18n.t("review.side.oldLine", { line: 12 })}`,
		);
		expect(text).toContain(
			`- @@ +3 @@ ${i18n.t("review.side.newLine", { line: 3 })}`,
		);
		expect(text).toContain("  \treturn { ok: true };");
		expect(text).toContain(`${i18n.t("review.handoff.comment")}别删这一行`);
		expect(text).not.toContain("无关");
		expect(getReviewDraft(linked).comments[0]?.sentAt).toBe(1000);
		expect(handOffReview(T, { now: 2000 }).n).toBe(0);
		// 输入框被清空后可以再交一次，内容不变
		resetComposerDrafts();
		expect(handOffReview(T, { now: 3000, again: true }).n).toBe(2);
		expect(getComposerDraft(T).insert?.text).toBe(text);
	});

	it("不同目录下的同名文件分在两组，标题写出目录", () => {
		const comment = {
			id: "c",
			path: "src/index.ts",
			side: "new" as const,
			line: 1,
			quote: "x",
			status: "open" as const,
			createdAt: 0,
		};
		const text =
			formatHandoff([
				{
					view: { threadId: T, scope: { scope: "all" } },
					comments: [{ ...comment, body: "默认目录" }],
				},
				{
					view: { threadId: T, root: "/srv/b", scope: { scope: "all" } },
					comments: [{ ...comment, body: "另一个目录" }],
				},
			]) ?? "";
		const headers = text
			.split("\n")
			.filter((l) => l.startsWith(i18n.t("review.handoff.repo", { repo: "" })));
		expect(headers).toEqual([
			i18n.t("review.handoff.repo", { repo: i18n.t("review.repoMain") }),
			i18n.t("review.handoff.repo", {
				repo: i18n.t("review.repoDir", { root: "/srv/b" }),
			}),
		]);
	});

	it("没有评论时不生成消息", () => {
		expect(
			formatHandoff([
				{ view: { threadId: T, scope: { scope: "all" } }, comments: [] },
			]),
		).toBeNull();
	});
});
