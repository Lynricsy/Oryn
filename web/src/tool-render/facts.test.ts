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
	it("edit：内部 proc 地址不是工作区文件，不计入编辑文件", () => {
		const f = toolFacts({
			name: "edit",
			args: { path: "proc://oryn-thread-2/kill" },
			result: ok({
				path: "proc://oryn-thread-2/kill",
				op: "update",
				diff: "-1|running\n+1|killed",
			}),
		});
		expect(f.files).toEqual([]);
		expect(f.changed).toEqual([]);
		expect(f.changes).toBeUndefined();
		expect(f.counts).toEqual({});
	});
	it("write：proc 地址是进程控制，不计入编辑文件", () => {
		const f = toolFacts({
			name: "write",
			args: { path: "proc://oryn-thread-2/kill", content: "" },
			result: ok({}),
		});
		expect(f.files).toEqual([]);
		expect(f.changed).toEqual([]);
		expect(f.changes).toBeUndefined();
		expect(f.counts).toEqual({});
	});

	it("edit：移动文件（Core 形状：path / move 都是目标，原路径在 sourcePath）记目标路径并带原路径", () => {
		const f = toolFacts({
			name: "apply_patch",
			args: { input: "*** Update File: old.ts\n@@\n-a\n+b" },
			result: ok({
				path: "/w/new.ts",
				move: "/w/new.ts",
				sourcePath: "/w/old.ts",
				op: "update",
				diff: "-1|a\n+1|b",
			}),
		});
		expect(f.changed).toEqual(["old.ts", "/w/new.ts"]);
		expect(f.changes).toEqual([
			{
				path: "/w/new.ts",
				from: "old.ts",
				op: "update",
				diff: "-1|a\n+1|b",
				firstChangedLine: null,
			},
		]);
		expect(f.counts).toEqual({ added: 1, removed: 1 });
	});

	it("edit：部分操作被拒、其余已落地——调用算失败，已落地的文件仍算改动；操作全被拒的文件不算", () => {
		// 单文件：Core 返回 isError，顶层 details 带 rejected 与已落地的 diff
		const single = toolFacts({
			name: "edit",
			args: { path: "a.ts" },
			result: {
				...ok({
					path: "/w/a.ts",
					op: "update",
					diff: "-2|v0\n+2|v1",
					firstChangedLine: 2,
					rejected: "Operation 2 makes no change",
				}),
				isError: true,
			},
		});
		expect(single.status).toBe("error");
		expect(single.changed).toEqual(["a.ts"]);
		expect(single.changes?.[0]).toMatchObject({
			path: "a.ts",
			diff: "-2|v0\n+2|v1",
			rejected: "Operation 2 makes no change",
		});
		expect(single.counts).toEqual({ added: 1, removed: 1 });

		// 多文件：b 落地了一部分，c 的操作全被拒（Core 给 op update、空 diff）
		const multi = toolFacts({
			name: "edit",
			args: { input: "[b.ts]\nPUT 1.=1:\n+x\n[c.ts]\nPUT 1.=1:\n+y" },
			result: {
				...ok({
					rejected: "b.ts: …\n\nc.ts: …",
					perFileResults: [
						{ path: "/w/b.ts", op: "update", diff: "+1|x", rejected: "op 2" },
						{ path: "/w/c.ts", op: "update", diff: "", rejected: "op 1" },
					],
				}),
				isError: true,
			},
		});
		expect(multi.status).toBe("error");
		expect(multi.changed).toEqual(["b.ts"]);
		expect(multi.changes?.map((c) => [c.path, c.rejected])).toEqual([
			["b.ts", "op 2"],
		]);

		// 整次失败（没有 rejected）：没有改动
		const failed = toolFacts({
			name: "edit",
			args: { path: "a.ts" },
			result: { ...ok({ diff: "", errorKind: "no_match" }), isError: true },
		});
		expect(failed.changed).toEqual([]);
		expect(failed.changes).toBeUndefined();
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

	it("被中断停下的调用算中断，不算失败；中断之前自己失败的仍算失败", () => {
		const status = (text: string, details?: unknown) =>
			toolFacts({
				name: "bash",
				args: { command: "sleep 60" },
				result: {
					content: [{ type: "text", text }],
					details,
					isError: true,
				},
			}).status;
		expect(status("[aborted]")).toBe("interrupted");
		expect(status("第一行\n\n[aborted]")).toBe("interrupted");
		expect(status("Operation aborted")).toBe("interrupted");
		expect(
			status("Tool execution was aborted: Interrupted by user", {
				__synthetic: true,
				source: "assistant_stop_aborted",
			}),
		).toBe("interrupted");
		expect(status("make: *** [all] Error 2")).toBe("error");
		expect(
			status("not executed", {
				__synthetic: true,
				source: "assistant_stop_error",
			}),
		).toBe("error");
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

	it("读文件：给出去掉行号的路径；网址与内部地址不算文件", () => {
		const read = (path: string) =>
			toolFacts({ name: "read", args: { path }, result: ok({}) }).read;
		expect(read("src/a.ts:50-60:raw")).toBe("src/a.ts");
		expect(read("https://example.com/a")).toBeUndefined();
		expect(read("skill://react")).toBeUndefined();
	});

	it("其他工具：只有状态，读数为空", () => {
		expect(
			toolFacts({ name: "glob", args: { path: "a" }, result: ok({}) }),
		).toEqual({
			tool: "glob",
			status: "ok",
			files: [],
			changed: [],
			counts: {},
		});
	});
});

describe("混合批次里后台子 agent 的失败", () => {
	const facts = (bStatus: string) =>
		toolFacts({
			name: "task",
			args: { tasks: [{ name: "A" }, { name: "B" }, { name: "C" }] },
			result: {
				content: [],
				details: {
					results: [{ index: 0, id: "A", exitCode: 1 }],
					progress: [
						{ index: 0, id: "A", status: "failed" },
						{ index: 1, id: "B", status: bStatus },
						{ index: 2, id: "C", status: "running" },
					],
					async: { state: "running", jobId: "B", jobIds: ["B", "C"] },
				},
			},
			jobStatus: "running",
			jobsRunning: 1,
			jobsFailed: 1,
		}).counts.agentsFailed;

	it("名册已经记下的不再加一次，没记下的补上", () => {
		expect(facts("failed")).toBe(2);
		expect(facts("pending")).toBe(2);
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
			// 移动只记目标路径（与本轮改动芯片同一口径）
			toolFacts({
				name: "edit",
				args: { path: "c.ts" },
				result: ok({ path: "d.ts", move: "d.ts", sourcePath: "c.ts" }),
			}),
		]);
		expect(s).toEqual({
			steps: 8,
			running: 1,
			background: 1,
			failed: 1,
			agentsFailed: 0,
			interrupted: 1,
			pending: 0,
			files: ["a.ts", "b.ts", "d.ts"],
			edits: 4,
			added: 3,
			removed: 1,
		});
	});
});
