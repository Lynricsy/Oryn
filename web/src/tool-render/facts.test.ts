import { describe, expect, it } from "vitest";
import { summarizeToolFacts, toolCallStatus, toolFacts } from "./facts";
import type { ToolResultLike } from "./types";

const ok = (details: unknown, text = "ok"): ToolResultLike => ({
	content: [{ type: "text", text }],
	details,
});

const DIFF_A = "--- a\n+++ b\n@@ -1,2 +1,3 @@\n ctx\n-old\n+new\n+more";

describe("toolCallStatus", () => {
	it("按与卡片头部相同的优先级判定状态", () => {
		expect(toolCallStatus({ name: "bash", running: true })).toBe("running");
		expect(
			toolCallStatus({ name: "bash", result: ok({}), jobStatus: "running" }),
		).toBe("background");
		// orbd 补的出错结果算中断，不算普通失败
		expect(
			toolCallStatus({
				name: "bash",
				result: { ...ok({ orynInterrupted: true }), isError: true },
			}),
		).toBe("interrupted");
		expect(
			toolCallStatus({ name: "bash", result: ok({}), jobStatus: "failed" }),
		).toBe("error");
		expect(
			toolCallStatus({ name: "bash", result: { ...ok({}), isError: true } }),
		).toBe("error");
		expect(toolCallStatus({ name: "bash", result: ok({}) })).toBe("ok");
		expect(toolCallStatus({ name: "bash", interrupted: true })).toBe(
			"interrupted",
		);
		expect(toolCallStatus({ name: "bash" })).toBe("pending");
	});
});

describe("toolFacts", () => {
	it("edit：逐文件结局里只算成功改动的文件，行数累加，失败的文件不算", () => {
		const input =
			"[src/a.ts#1A2B]\nPUT 1.=1:\n+x\n[src/b.ts#3C4D]\nPUT 2.=2:\n+y\n[src/c.ts]\nREM 3";
		const f = toolFacts({
			name: "edit",
			args: { i: "改三个文件", input },
			result: {
				...ok({
					perFileResults: [
						{ path: "/w/src/a.ts", diff: DIFF_A },
						{ path: "/w/src/b.ts", diff: "-gone" },
						{ path: "/w/src/c.ts", isError: true, errorText: "stale" },
					],
				}),
				isError: true,
			},
		});
		expect(f.tool).toBe("edit");
		expect(f.status).toBe("error");
		expect(f.files).toEqual(["src/a.ts", "src/b.ts", "src/c.ts"]);
		expect(f.changed).toEqual(["src/a.ts", "src/b.ts"]);
		expect(f.counts).toEqual({ added: 2, removed: 2 });
	});

	it("edit：结果出来前只有目标文件，没有改动", () => {
		const f = toolFacts({
			name: "edit",
			args: { path: "README.md", edits: [] },
			running: true,
		});
		expect(f).toMatchObject({
			status: "running",
			files: ["README.md"],
			changed: [],
			counts: {},
		});
	});

	it("edit：移动文件时目标路径也算改动", () => {
		const f = toolFacts({
			name: "apply_patch",
			args: { input: "*** Update File: old.ts\n@@\n-a\n+b" },
			result: ok({ path: "/w/old.ts", move: "new.ts", diff: "-a\n+b" }),
		});
		expect(f.changed).toEqual(["old.ts", "new.ts"]);
		expect(f.counts).toEqual({ added: 1, removed: 1 });
	});

	it("write：新建按正文行数记新增，覆盖按 diff 记增删，失败不算改动", () => {
		const created = toolFacts({
			name: "write",
			args: { path: "a.txt", content: "1\n2\n3\n" },
			result: ok({}, "Successfully wrote 6 bytes to a.txt"),
		});
		expect(created).toMatchObject({
			changed: ["a.txt"],
			counts: { added: 3, removed: 0 },
		});
		const overwritten = toolFacts({
			name: "write",
			args: { path: "a.txt", content: "x" },
			result: ok({ overwritten: true, diff: "-1\n-2\n+x" }),
		});
		expect(overwritten.counts).toEqual({ added: 1, removed: 2 });
		const failed = toolFacts({
			name: "write",
			args: { path: "a.txt", content: "x" },
			result: { ...ok({}), isError: true },
		});
		expect(failed).toMatchObject({ files: ["a.txt"], changed: [] });
	});

	it("write xd://：派发调用按真实工具算，不当成写文件", () => {
		const f = toolFacts({
			name: "write",
			args: { path: "xd://checkpoint", content: '{"goal":"g"}' },
			result: ok({
				xdev: { tool: "checkpoint", mode: "execute", args: { goal: "g" } },
			}),
		});
		expect(f.tool).toBe("checkpoint");
		expect(f.files).toEqual([]);
		expect(f.changed).toEqual([]);
	});

	it("bash：读出退出码；computer_ 前缀去掉", () => {
		expect(
			toolFacts({
				name: "bash",
				args: { command: "false" },
				result: { ...ok({ exitCode: 1 }), isError: true },
			}),
		).toMatchObject({ tool: "bash", status: "error", counts: { exitCode: 1 } });
		expect(toolFacts({ name: "computer_bash", args: {} }).tool).toBe("bash");
	});

	it("task：按名册数完成与未成功的子 agent，累计 token；还没有进度时按派工数", () => {
		const f = toolFacts({
			name: "task",
			args: { tasks: [{ task: "a" }, { task: "b" }, { task: "c" }] },
			result: ok({
				results: [
					{ index: 0, id: "A", exitCode: 0, tokens: 100 },
					{ index: 1, id: "B", exitCode: 1, tokens: 50 },
				],
				progress: [
					{ index: 0, id: "A", status: "completed" },
					{ index: 1, id: "B", status: "failed" },
					{ index: 2, id: "C", status: "running", tokens: 7 },
				],
			}),
		});
		expect(f.counts).toEqual({
			agents: 3,
			agentsDone: 1,
			agentsFailed: 1,
			tokens: 157,
		});
		expect(
			toolFacts({
				name: "task",
				args: { tasks: [{ task: "a" }, { task: "b" }] },
				running: true,
			}).counts,
		).toEqual({ agents: 2, agentsDone: 0 });
	});

	it("其他工具：只有状态，读数为空", () => {
		expect(
			toolFacts({ name: "read", args: { path: "a.ts" }, result: ok({}) }),
		).toEqual({
			tool: "read",
			status: "ok",
			files: [],
			changed: [],
			counts: {},
		});
	});
});

describe("summarizeToolFacts", () => {
	it("按状态计数，改动文件跨调用去重，行数相加", () => {
		const s = summarizeToolFacts([
			toolFacts({
				name: "write",
				args: { path: "a.ts", content: "1\n" },
				result: ok({}),
			}),
			toolFacts({
				name: "write",
				args: { path: "a.ts", content: "x" },
				result: ok({ overwritten: true, diff: "-1\n+x" }),
			}),
			toolFacts({
				name: "write",
				args: { path: "b.ts", content: "y" },
				result: ok({}),
			}),
			toolFacts({ name: "bash", result: { ...ok({}), isError: true } }),
			toolFacts({ name: "bash", running: true }),
			toolFacts({ name: "task", result: ok({}), jobStatus: "running" }),
			toolFacts({ name: "read", interrupted: true }),
		]);
		expect(s).toEqual({
			steps: 7,
			running: 1,
			background: 1,
			failed: 1,
			interrupted: 1,
			pending: 0,
			files: ["a.ts", "b.ts"],
			edits: 3,
			added: 3,
			removed: 1,
		});
	});
});
