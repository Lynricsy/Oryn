/** 行下标 → 新旧行号的映射与精确引用的格式（T03；U4 / U14 复用这些导出）。 */
import { describe, expect, it } from "vitest";
import { textHash } from "../../lib/text-hash";
import {
	getReviewDraft,
	resetReviewDrafts,
	reviewKey,
	seenMarkOf,
	setFileSeen,
} from "../../state/review-drafts";
import {
	fileFingerprint,
	formatPatchQuote,
	patchLines,
	patchRawLines,
	patchSelection,
	patchSideLines,
	syncReviewDiff,
} from "./FileDiff";

const PATCH = [
	"diff --git a/src/a.ts b/src/a.ts",
	"index 1111111..2222222 100644",
	"--- a/src/a.ts",
	"+++ b/src/a.ts",
	"@@ -10,4 +10,5 @@ export function a() {",
	" keep10",
	"--- removed11",
	"+added11",
	"+added12",
	" keep12",
	" keep13",
	"@@ -40,0 +42,1 @@",
	"+tail42",
	"\\ No newline at end of file",
	"",
].join("\n");

const raw = patchRawLines(PATCH);
const lines = patchLines(raw);

describe("patchLines", () => {
	it("上下文行两侧都有行号，删除行只有旧行号，新增行只有新行号；文件头与 hunk 头没有行号", () => {
		expect(lines.slice(0, 5).map((l) => l.kind)).toEqual([
			"meta",
			"meta",
			"meta",
			"meta",
			"hunk",
		]);
		expect(lines[5]).toMatchObject({ kind: "context", old: 10, new: 10 });
		// 内容以 `--- ` 开头的删除行按 hunk 行数消费，不误判为文件头
		expect(lines[6]).toEqual({ kind: "del", old: 11, hunk: 4 });
		expect(lines[7]).toEqual({ kind: "add", new: 11, hunk: 4 });
		expect(lines[8]).toEqual({ kind: "add", new: 12, hunk: 4 });
		expect(lines[9]).toMatchObject({ kind: "context", old: 12, new: 13 });
		expect(lines[10]).toMatchObject({ kind: "context", old: 13, new: 14 });
		// 旧侧行数为 0 的 hunk：新侧从 42 起
		expect(lines[12]).toEqual({ kind: "add", new: 42, hunk: 11 });
		expect(lines[13]).toEqual({ kind: "note", hunk: 11 });
	});

	it("某一侧的行：行号 + 去掉前缀的原文", () => {
		expect(patchSideLines(raw, lines, "old")).toEqual([
			{ line: 10, text: "keep10" },
			{ line: 11, text: "-- removed11" },
			{ line: 12, text: "keep12" },
			{ line: 13, text: "keep13" },
		]);
		expect(patchSideLines(raw, lines, "new").map((l) => l.line)).toEqual([
			10, 11, 12, 13, 14, 42,
		]);
	});
});

describe("patchSelection / formatPatchQuote", () => {
	it("只选一行删除行：旧行号、新侧插入点前一行的 0 行 @@ 头，代码块里是原始补丁行", () => {
		const sel = patchSelection(raw, lines, 6, 6);
		expect(sel).toEqual({
			old: [11, 11],
			new: undefined,
			header: "@@ -11,1 +10,0 @@",
			lines: ["--- removed11"],
		});
		if (!sel) throw new Error("no selection");
		expect(
			formatPatchQuote({
				prefix: "请修改这里：",
				path: "src/a.ts",
				repo: "oryn-core",
				sel,
			}),
		).toBe(
			[
				"请修改这里：`src/a.ts` 旧 11（仓库：oryn-core）",
				"```diff",
				"@@ -11,1 +10,0 @@",
				"--- removed11",
				"```",
			].join("\n"),
		);
	});

	it("跨 hunk、反向拖选：首尾的文件头 / hunk 头不进代码块，中间的 hunk 头保留；两侧范围分别统计", () => {
		const sel = patchSelection(raw, lines, 13, 2);
		expect(sel?.new).toEqual([10, 42]);
		expect(sel?.old).toEqual([10, 13]);
		expect(sel?.header).toBe("@@ -10,4 +10,33 @@");
		expect(sel?.lines[0]).toBe(" keep10");
		expect(sel?.lines).toContain("@@ -40,0 +42,1 @@");
		expect(sel?.lines.at(-1)).toBe("+tail42");
	});

	describe("并排时只取拖选的那一侧", () => {
		// 旧 60 是上下文，旧 61–62 换成新 61–63，之后新 64 / 旧 63 是上下文；第二个 hunk 删一行
		const split = [
			"@@ -60,5 +60,6 @@",
			" keep",
			"-old61",
			"-old62",
			"+new61",
			"+new62",
			"+new63",
			" after1",
			" after2",
			"@@ -90,3 +91,2 @@",
			" far1",
			"-far2",
			" far3",
		];
		const map = patchLines(split);
		const pick = (from: number, to: number, side?: "old" | "new") =>
			patchSelection(split, map, from, to, side);

		it("右侧：上下文 + 新增行，不带左侧的删除行；行数与内容相符", () => {
			expect(pick(1, 4, "new")).toEqual({
				new: [60, 61],
				old: [60, 60],
				header: "@@ -60,1 +60,2 @@",
				lines: [" keep", "+new61"],
			});
		});

		it("左侧：上下文 + 删除行，不带右侧的新增行", () => {
			expect(pick(1, 7, "old")).toEqual({
				old: [60, 63],
				header: "@@ -60,4 +60,2 @@",
				lines: [" keep", "-old61", "-old62", " after1"],
			});
		});

		it("右侧选区跨过整个改动块：另一侧行号不连续，不写它的范围", () => {
			expect(pick(1, 7, "new")).toEqual({
				new: [60, 64],
				header: "@@ -60,2 +60,5 @@",
				lines: [" keep", "+new61", "+new62", "+new63", " after1"],
			});
		});

		it("只选到改动行：另一侧写插入点、0 行", () => {
			expect(pick(5, 6, "new")).toEqual({
				new: [62, 63],
				header: "@@ -62,0 +62,2 @@",
				lines: ["+new62", "+new63"],
			});
		});

		it("跨 hunk：每段各有自己的头，不照抄带着另一侧行数的原头", () => {
			expect(pick(8, 12, "new")).toEqual({
				new: [65, 92],
				header: "@@ -64,1 +65,1 @@",
				lines: [" after2", "@@ -90,2 +91,2 @@", " far1", " far3"],
			});
		});

		it("不给侧别（单栏）照旧取整段", () => {
			expect(pick(1, 4)).toEqual({
				new: [60, 61],
				old: [60, 62],
				header: "@@ -60,3 +60,2 @@",
				lines: [" keep", "-old61", "-old62", "+new61"],
			});
		});
	});

	it("只选了文件头或 hunk 头：没有可引用的内容", () => {
		expect(patchSelection(raw, lines, 0, 4)).toBeNull();
	});
});

describe("已看的内容标识", () => {
	it.each(["binary", "large"] as const)(
		"%s：同路径同大小换了内容（diff 不变、版本变了）即取消已看；版本不变保留",
		(kind) => {
			localStorage.clear();
			resetReviewDrafts();
			const key = reviewKey({ threadId: "T-fp", scope: { scope: "all" } });
			const diff = (v: string) => ({
				path: "blob",
				kind,
				patch: "",
				truncated: false,
				contentVersion: v,
			});
			setFileSeen(key, "blob", seenMarkOf(fileFingerprint(diff("v1"))));
			syncReviewDiff(key, "blob", diff("v1"));
			expect(getReviewDraft(key).fileSeen.blob).toEqual({ v: "v1" });
			syncReviewDiff(key, "blob", diff("v2"));
			expect(getReviewDraft(key).fileSeen.blob).toBeUndefined();
		},
	);

	it("空 patch 没有哈希：旧的空补丁记录不会被任意新版本的空补丁 diff 升级成已看", () => {
		const key = reviewKey({ threadId: "T-fp-empty", scope: { scope: "all" } });
		localStorage.setItem(
			key,
			JSON.stringify({ fileSeen: { "run.sh": textHash("") }, comments: [] }),
		);
		resetReviewDrafts();
		const empty = {
			path: "run.sh",
			kind: "text" as const,
			patch: "",
			truncated: false,
			contentVersion: "any-new",
		};
		expect(fileFingerprint(empty)).toEqual({ v: "any-new", h: undefined });
		syncReviewDiff(key, "run.sh", empty);
		expect(getReviewDraft(key).fileSeen["run.sh"]).toBeUndefined();
		// 会话内的空补丁记录也不带哈希：内容是否变化只能靠版本
		setFileSeen(key, "run.sh", { h: textHash(""), temp: true });
		syncReviewDiff(key, "run.sh", empty);
		expect(getReviewDraft(key).fileSeen["run.sh"]).toBeUndefined();
	});

	it("截断的 patch 不算完整哈希：没有版本时无法确认未变", () => {
		expect(
			fileFingerprint({
				path: "a",
				kind: "text",
				patch: "@@ -1 +1 @@\n-a\n+b\n",
				truncated: true,
			}),
		).toEqual({ v: undefined, h: undefined });
	});
});
