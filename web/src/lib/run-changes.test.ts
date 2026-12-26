import { describe, expect, it } from "vitest";
import {
	formatPatchQuote,
	patchSelection,
} from "../components/changes/FileDiff";
import { type ToolCallInput, toolFacts } from "../tool-render/facts";
import {
	collectRunChanges,
	newFileDiff,
	runQuoteTarget,
	toolPatchModel,
} from "./run-changes";

const ok = (details: Record<string, unknown>, isError = false) => ({
	content: [{ type: "text" as const, text: "ok" }],
	details,
	isError,
});

/** 一个回合的调用：`[id, 输入]`，按转录顺序。 */
function run(calls: [string, ToolCallInput][], cwd?: string) {
	return collectRunChanges(
		calls.map(([id]) => ({ id })),
		calls.map(([, input]) => toolFacts(input)),
		cwd,
	);
}

describe("collectRunChanges", () => {
	it("一次多文件 edit 按文件拆开：每个文件一次改动，改动次数按文件计", () => {
		const r = run([
			[
				"c1",
				{
					name: "edit",
					args: { input: "[a.ts]\nPUT 1.=1:\n+x\n[b.ts]\nPUT 1.=1:\n+y" },
					result: ok({
						perFileResults: [
							{ path: "a.ts", diff: "+1|x", firstChangedLine: 1 },
							{ path: "b.ts", diff: "+1|y", firstChangedLine: 1 },
						],
					}),
				},
			],
		]);
		expect(r.files.map((f) => f.path)).toEqual(["a.ts", "b.ts"]);
		expect(r.files.map((f) => f.changes.length)).toEqual([1, 1]);
		expect(r.edits).toBe(2);
	});

	it("同一文件多次改动：按调用顺序逐次保留各自的 diff，不相加", () => {
		const r = run([
			[
				"c1",
				{
					name: "edit",
					args: { path: "a.ts" },
					result: ok({
						path: "a.ts",
						diff: "-2|v0\n+2|v1",
						firstChangedLine: 2,
					}),
				},
			],
			["c2", { name: "read", args: { path: "b.ts" }, result: ok({}) }],
			[
				"c3",
				{
					name: "edit",
					args: { path: "a.ts" },
					result: ok({
						path: "a.ts",
						diff: "-7|w0\n+7|w1",
						firstChangedLine: 7,
					}),
				},
			],
		]);
		expect(r.files).toHaveLength(1);
		const [a] = r.files;
		expect(
			a?.changes.map((c) => [c.callId, c.diff, c.firstChangedLine]),
		).toEqual([
			["c1", "-2|v0\n+2|v1", 2],
			["c3", "-7|w0\n+7|w1", 7],
		]);
		expect(r.edits).toBe(2);
	});

	it("新建文件的 write 没有 diff：记为新建、diff 为空；覆盖写入记为覆盖", () => {
		const r = run([
			[
				"w1",
				{
					name: "write",
					args: { path: "NOTES.md", content: "# x\n" },
					result: ok({}),
				},
			],
			[
				"w2",
				{
					name: "write",
					args: { path: "old.md", content: "y" },
					result: ok({ overwritten: true }),
				},
			],
		]);
		expect(
			r.files.map((f) => [f.path, f.changes[0]?.op, f.changes[0]?.diff]),
		).toEqual([
			["NOTES.md", "create", null],
			["old.md", "overwrite", null],
		]);
	});

	it("失败、中断、仍在跑的调用与逐文件失败的条目都不计入", () => {
		const r = run([
			[
				"bad",
				{
					name: "edit",
					args: { path: "a.ts" },
					result: ok({ path: "a.ts", diff: "+1|x" }, true),
				},
			],
			[
				"half",
				{
					name: "edit",
					args: { input: "[b.ts]\nPUT 1.=1:\n+x\n[c.ts]\nPUT 1.=1:\n+y" },
					result: ok({
						perFileResults: [
							{ path: "b.ts", diff: "+1|x" },
							{ path: "c.ts", isError: true, errorText: "no match" },
						],
					}),
				},
			],
			[
				"cut",
				{
					name: "write",
					args: { path: "d.ts", content: "x" },
					result: ok({ orynInterrupted: true }),
				},
			],
			["run", { name: "edit", args: { path: "e.ts" }, running: true }],
			[
				"wfail",
				{
					name: "write",
					args: { path: "f.ts", content: "x" },
					result: ok({}, true),
				},
			],
		]);
		expect(r.files.map((f) => f.path)).toEqual(["b.ts"]);
		expect(r.edits).toBe(1);
	});

	it("工作目录下的绝对路径与相对路径归到同一个文件；移动记在目标路径上并带原路径", () => {
		const r = run(
			[
				[
					"c1",
					{
						name: "write",
						args: { path: "/repo/src/a.ts", content: "x" },
						result: ok({}),
					},
				],
				[
					"c2",
					{
						name: "edit",
						args: { path: "src/a.ts" },
						result: ok({ path: "/repo/src/a.ts", diff: "+2|y" }),
					},
				],
				[
					// Core 的移动结果：path 与 move 都是目标，原路径在 sourcePath
					"c3",
					{
						name: "edit",
						args: { path: "src/a.ts" },
						result: ok({
							path: "/repo/src/b.ts",
							move: "/repo/src/b.ts",
							sourcePath: "/repo/src/a.ts",
							op: "update",
							diff: "",
						}),
					},
				],
			],
			"/repo",
		);
		expect(r.files.map((f) => [f.path, f.changes.length])).toEqual([
			["src/a.ts", 2],
			["src/b.ts", 1],
		]);
		expect(r.files[1]?.changes[0]?.from).toBe("src/a.ts");
	});

	it("部分操作被拒、其余已落地（Core 返回 isError）：已落地的改动照常计入并带被拒说明", () => {
		const r = run([
			[
				"p1",
				{
					name: "edit",
					args: { path: "a.ts" },
					result: ok(
						{
							path: "a.ts",
							op: "update",
							diff: "-2|v0\n+2|v1",
							firstChangedLine: 2,
							rejected: "Operation 2 makes no change",
						},
						true,
					),
				},
			],
			[
				"p2",
				{
					name: "edit",
					args: { input: "[b.ts]\nPUT 1.=1:\n+x\n[c.ts]\nPUT 1.=1:\n+y" },
					result: ok(
						{
							rejected: "c.ts: no match",
							perFileResults: [
								{ path: "b.ts", op: "update", diff: "+1|x" },
								{ path: "c.ts", op: "update", diff: "", rejected: "no match" },
							],
						},
						true,
					),
				},
			],
		]);
		expect(
			r.files.map((f) => [
				f.path,
				f.changes[0]?.callId,
				f.changes[0]?.rejected,
			]),
		).toEqual([
			["a.ts", "p1", "Operation 2 makes no change"],
			["b.ts", "p2", undefined],
		]);
		expect(r.edits).toBe(2);
	});
});

describe("新建文件的 write", () => {
	it("带上写入的全文，写成全是新增行的 diff：行号从 1 起，末尾换行不多算一行", () => {
		const { files } = run([
			[
				"w1",
				{
					name: "write",
					args: { path: "a.md", content: "# x\n\n第三行\n" },
					result: ok({}),
				},
			],
		]);
		const change = files[0]?.changes[0];
		expect(change).toMatchObject({ op: "create", diff: null });
		const { raw, lines } = toolPatchModel(newFileDiff(change?.content ?? ""));
		expect(raw).toEqual(["+# x", "+", "+第三行"]);
		expect(lines.map((l) => [l.kind, l.new])).toEqual([
			["add", 1],
			["add", 2],
			["add", 3],
		]);
	});
});

describe("toolPatchModel：没有 @@ 头的编号 diff 的精确引用", () => {
	// Core 的编号 diff：没有 hunk 头，上下文行写旧行号，跳过的区段是空行
	const diff = [
		" 1|a",
		"-2|v0",
		"+2|v1",
		" 3|c",
		"",
		" 9|x",
		"+10|y",
		" 10|z",
	].join("\n");
	const select = (from: number, to: number) => {
		const { raw, lines } = toolPatchModel(diff);
		return patchSelection(raw, lines, from, to);
	};

	it("只选一条新增行：旧侧写插入点（被删的旧第 2 行之后）", () => {
		expect(select(2, 2)).toMatchObject({
			header: "@@ -2,0 +2,1 @@",
			new: [2, 2],
			old: undefined,
			lines: ["+v1"],
		});
		// diff 第一行就是删除行（审查发现的写成 `@@ -0,0 +2,1 @@` 的情形）
		const bare = toolPatchModel("-2|v0\n+2|v1");
		expect(patchSelection(bare.raw, bare.lines, 1, 1)?.header).toBe(
			"@@ -2,0 +2,1 @@",
		);
		// 文件开头的新增：两侧此前都没有行
		const top = toolPatchModel("+1|first\n 1|a");
		expect(patchSelection(top.raw, top.lines, 0, 0)?.header).toBe(
			"@@ -0,0 +1,1 @@",
		);
	});

	it("只选一条删除行：新侧写插入点（新第 1 行之后）", () => {
		expect(select(1, 1)).toMatchObject({
			header: "@@ -2,1 +1,0 @@",
			old: [2, 2],
			new: undefined,
			lines: ["-v0"],
		});
	});

	it("跨段选区：跳过的区段两侧同步前进，新增行之后的上下文行新行号按增删推算", () => {
		const sel = select(5, 7);
		expect(sel).toMatchObject({
			header: "@@ -9,2 +9,3 @@",
			old: [9, 10],
			new: [9, 11],
			lines: [" x", "+y", " z"],
		});
		// 从第一段一直选到第二段的新增行
		expect(select(2, 6)?.header).toBe("@@ -3,7 +2,9 @@");
	});
});

describe("runQuoteTarget", () => {
	const ctx = {
		cwd: "/home/user/workspace/repo",
		mounts: ["oryn-core"],
	};

	it("工作目录下的相对路径：主仓库（不知道工作目录时相对路径同样是主仓库）", () => {
		expect(runQuoteTarget("src/a.ts", ctx)).toEqual({
			repo: "主仓库",
			path: "src/a.ts",
		});
		expect(runQuoteTarget("src/a.ts", {})).toEqual({
			repo: "主仓库",
			path: "src/a.ts",
		});
	});

	it("关联仓库下的文件：挂载名 + 仓库内路径", () => {
		expect(
			runQuoteTarget(
				"/home/user/workspace/linked/oryn-core/packages/x.ts",
				ctx,
			),
		).toEqual({ repo: "oryn-core", path: "packages/x.ts" });
	});

	it("改动面板里选定的目录下：写「目录 <root>」与目录内路径", () => {
		expect(
			runQuoteTarget("proj/src/a.ts", {
				cwd: "/home/user/workspace",
				root: "/home/user/workspace/proj",
			}),
		).toEqual({ repo: "目录 /home/user/workspace/proj", path: "src/a.ts" });
	});

	it("不在任何已知仓库里：按所在目录写", () => {
		expect(runQuoteTarget("/etc/hosts", ctx)).toEqual({
			repo: "目录 /etc",
			path: "hosts",
		});
	});
});

describe("toolPatchModel", () => {
	const diff = [
		"@@ -10,4 +10,5 @@",
		" 10|const a = 1;",
		"-11|const b = 2;",
		"+11|const b = 3;",
		"+12|const c = 4;",
		" 12|export { a, b };",
	].join("\n");

	it("带行号 diff：删除 / 上下文行用旧行号，新增行用新行号，上下文行的新行号按之前的增删推算", () => {
		const { raw, lines } = toolPatchModel(diff);
		expect(raw[2]).toBe("-const b = 2;");
		expect(lines.map((l) => [l.kind, l.old, l.new])).toEqual([
			["hunk", undefined, undefined],
			["context", 10, 10],
			["del", 11, undefined],
			["add", undefined, 11],
			["add", undefined, 12],
			["context", 12, 13],
		]);
	});

	it("选区引用带路径、新旧行号与合成的 @@ 头，补丁行去掉行号前缀", () => {
		const { raw, lines } = toolPatchModel(diff);
		const sel = patchSelection(raw, lines, 2, 5);
		expect(sel).not.toBeNull();
		if (!sel) return;
		expect(sel.header).toBe("@@ -11,2 +11,3 @@");
		const text = formatPatchQuote({
			prefix: "请修改这里：",
			path: "src/a.ts",
			repo: "主仓库",
			sel,
		});
		expect(text).toContain("`src/a.ts`");
		expect(text).toContain("+const c = 4;\n export { a, b };");
		expect(text).not.toContain("12|");
	});
});
