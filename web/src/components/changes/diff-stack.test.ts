import { describe, expect, it } from "vitest";
import {
	changeStarts,
	foldedByDefault,
	markHtml,
	type StackBody,
	sameNameDirs,
	sideTexts,
	stackRowKey,
	stackRows,
} from "./diff-stack";
import { patchLines, patchRawLines } from "./FileDiff";

const PATCH = `diff --git a/a.ts b/a.ts
index 1..2 100644
--- a/a.ts
+++ b/a.ts
@@ -5,4 +5,5 @@ function f() {
 ctx5
-old6
+new6
+new7
 ctx7
 ctx8
@@ -20,3 +21,3 @@
 ctx20
-old21
+new22
 ctx22
`;
const parts = (patch: string) => {
	const raw = patchRawLines(patch);
	return { raw, lines: patchLines(raw) };
};
const ready = (patch: string, context = 3): StackBody => ({
	state: "ready",
	diff: { path: "a.ts", kind: "text", patch, truncated: false },
	parts: parts(patch),
	context,
});

it("重名的文件带上分得清的那几级目录，不重名的不带", () => {
	expect(
		Object.fromEntries(
			sameNameDirs([
				"index.ts",
				"src/a/index.ts",
				"src/b/index.ts",
				"lib/b/index.ts",
				"src/a/only.ts",
			]),
		),
	).toEqual({
		"index.ts": "",
		"src/a/index.ts": "a",
		"src/b/index.ts": "src/b",
		"lib/b/index.ts": "lib/b",
	});
});

describe("连续审阅的显示行", () => {
	it("不显示原始文件头与 @@，藏着的行数写在省略行里", () => {
		const { raw } = parts(PATCH);
		expect(
			stackRows(0, ready(PATCH), false).map((r) =>
				r.kind === "line"
					? raw[r.row]
					: r.kind === "gap"
						? `省略 ${r.hidden}`
						: r.kind,
			),
		).toEqual([
			"head",
			"省略 4",
			" ctx5",
			"-old6",
			"+new6",
			"+new7",
			" ctx7",
			" ctx8",
			"省略 11",
			" ctx20",
			"-old21",
			"+new22",
			" ctx22",
		]);
	});

	it("收着的只有文件头；二进制、没有内容改动的写一句说明", () => {
		expect(stackRows(0, { state: "folded" }, false)).toHaveLength(1);
		const note = (body: StackBody) => {
			const r = stackRows(0, body, false)[1];
			return r?.kind === "note" ? r.note : null;
		};
		expect(
			note({
				state: "ready",
				diff: { path: "x", kind: "binary", patch: "", truncated: false },
				parts: null,
				context: 3,
			}),
		).toBe("binary");
		expect(
			note(ready("diff --git a/x b/x\nold mode 100644\nnew mode 100755\n")),
		).toBe("empty");
	});

	it("展开上下文后，同一行的键不变", () => {
		const wider = PATCH.replace(
			"@@ -5,4 +5,5 @@ function f() {\n",
			"@@ -4,5 +4,6 @@\n ctx4\n",
		);
		const keys = (patch: string) => {
			const body = ready(patch);
			const { lines } = parts(patch);
			return stackRows(0, body, false).map((r) => stackRowKey(r, "a", lines));
		};
		const before = keys(PATCH);
		expect(new Set(before).size).toBe(before.length);
		const after = new Set(keys(wider));
		expect(before.filter((k) => /\0[no]\d/.test(k) && !after.has(k))).toEqual(
			[],
		);
	});

	it("连续的增删算一处；没有内容的文件以文件头算一处", () => {
		const rows = [
			...stackRows(0, ready(PATCH), false),
			...stackRows(1, { state: "folded" }, false),
			...stackRows(2, { state: "loading" }, false),
		];
		const { lines } = parts(PATCH);
		const at = changeStarts(rows, (f) => (f === 0 ? lines : undefined));
		expect(at.map((i) => rows[i]?.kind)).toEqual([
			"line",
			"line",
			"head",
			"head",
		]);
		// 并排时同样两处
		expect(
			changeStarts(stackRows(0, ready(PATCH), true), () => lines),
		).toHaveLength(2);
	});

	it("锁文件、生成的文件和改动太多的先收着", () => {
		const f = (path: string, additions = 1) =>
			foldedByDefault({ path, status: "modified", additions } as never);
		expect(
			["web/bun.lock", "go.sum", "a/api.gen.go", "x/dist/a.js"].map((p) =>
				f(p),
			),
		).toEqual([true, true, true, true]);
		expect([f("src/lock.ts"), f("src/builder.ts"), f("a.ts", 1001)]).toEqual([
			false,
			false,
			true,
		]);
	});
});

describe("着色", () => {
	it("两侧原文分开拼，上下文行取新的一侧", () => {
		const p = parts(PATCH);
		const s = sideTexts(p, (i) => (p.raw[i] ?? "").slice(1));
		expect(s.old.split("\n")).toContain("old6");
		expect(s.old).not.toContain("new6");
		const at = (text: string) => s.at.get(p.raw.indexOf(text));
		expect(at("-old6")?.[0]).toBe("old");
		expect(at(" ctx5")?.[0]).toBe("new");
		const [side, n] = at("+new22") ?? ["old", -1];
		expect(s[side].split("\n")[n]).toBe("new22");
	});

	it("在标签与实体之间标出改动的字", () => {
		const plain = (h: string) => h.replace(/<[^>]*>/g, "");
		const html = '<span class="k">if</span> (a &lt; b)';
		const out = markHtml(html, [
			[1, 4],
			[6, 7],
		]);
		expect(plain(out)).toBe("if (a &lt; b)");
		expect(
			[...out.matchAll(/<span class="tv-diff-word">(.*?)<\/span>/g)].map(
				(m) => m[1],
			),
		).toEqual(["f", " (", "&lt;"]);
	});
});
