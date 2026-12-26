import { describe, expect, it } from "vitest";
import { type ToolCallInput, toolFacts } from "../../tool-render/facts";
import { checkOf, fileNames, summarizeTurn } from "./turn-summary";

const ok = (details: unknown = {}) => ({ content: [], details });
const edit = (path: string, i?: string, lines = 1): ToolCallInput => ({
	name: "edit",
	args: { path, ...(i ? { i } : {}) },
	result: ok({ path, diff: "+1|x\n".repeat(lines).trimEnd() }),
});
const bash = (command: string, exitCode = 0): ToolCallInput => ({
	name: "bash",
	args: { command },
	result: exitCode ? { ...ok({ exitCode }), isError: true } : ok(),
});
const read = (path: string): ToolCallInput => ({
	name: "read",
	args: { path },
	result: ok(),
});

function sum(calls: ToolCallInput[], filesListed = false) {
	const facts = calls.map(toolFacts);
	const files = [...new Set(facts.flatMap((f) => f.changed))];
	return summarizeTurn(facts, { files, filesListed });
}

describe("checkOf", () => {
	it.each([
		["bun run check", "bun run check"],
		["cd web && CI=1 bun run test src/a.test.ts 2>&1", "bun run test"],
		["timeout 60 go test ./internal/api/...", "go test"],
		["bunx vitest run src/a.test.ts", "bunx vitest"],
		["bun run check && bun run build", "bun run build"],
		["pnpm --filter web exec vitest run", "pnpm exec vitest"],
		["python -m pytest tests", "python pytest"],
	])("%s → %s", (command, name) => {
		expect(checkOf(command)?.name).toBe(name);
	});

	it.each([
		"bun test | tail -5",
		"bun test || true",
		"bun test; echo done",
		"bun test &",
		"cat test.txt",
		"ls build",
		"git commit -m test",
		"npm install -D vitest",
		"python -m pip install pytest",
		"npx playwright install",
		"tsc --version",
		"bun add eslint",
	])("%s 说明不了检查结果", (command) => {
		expect(checkOf(command)).toBeNull();
	});
});

describe("summarizeTurn", () => {
	it("改了文件：写文件名，最后一次改动之后的检查算结果，之前的失败算中途", () => {
		expect(
			sum([
				read("src/a.ts"),
				edit("src/a.ts"),
				bash("bun test", 1),
				edit("src/b.ts"),
				bash("bun run check"),
			]),
		).toEqual({
			leads: [{ kind: "edited", files: ["a.ts", "b.ts"], total: 2 }],
			check: { name: "bun run check", passed: true },
			recovered: true,
		});
	});

	it("检查之后又改过文件：不写检查结果", () => {
		const s = sum([edit("a.ts"), bash("bun test"), edit("a.ts")]);
		expect(s.check).toBeUndefined();
		expect(s.recovered).toBe(false);
	});

	it("几条命令连着跑、中间断了：说不清停在哪一个，不点名", () => {
		expect(
			sum([bash("bun run check && bun run build", 1)]).check,
		).toBeUndefined();
		expect(sum([bash("cd web && bun run test", 1)]).check).toEqual({
			name: "bun run test",
			passed: false,
		});
	});

	it("转入后台的检查：只有任务明确完成了才写通过", () => {
		const started: ToolCallInput = {
			name: "bash",
			args: { command: "bun run test" },
			result: ok({ async: { state: "running", jobId: "j1", type: "bash" } }),
		};
		expect(sum([started]).check).toBeUndefined();
		expect(sum([{ ...started, jobStatus: "cancelled" }]).check).toBeUndefined();
		expect(sum([{ ...started, jobStatus: "completed" }]).check).toEqual({
			name: "bun run test",
			passed: true,
		});
	});

	it("检查之后应用了暂存的改动、或派过子 agent：不写检查结果；放弃预览不影响", () => {
		const resolve = (action: string): ToolCallInput => ({
			name: "resolve",
			args: { action, reason: "r" },
			result: ok({ action, reason: "r", sourceToolName: "ast_edit" }),
		});
		expect(sum([bash("bun test"), resolve("apply")]).check).toBeUndefined();
		expect(sum([bash("bun test"), resolve("discard")]).check?.passed).toBe(
			true,
		);
		expect(
			sum([
				bash("bun test"),
				{ name: "task", args: { agent: "task", task: "改一处" }, result: ok() },
			]).check,
		).toBeUndefined();
	});

	it("说完结论、顾问插话后又改了文件而没再检查：不能还写通过", () => {
		const before = [edit("a.ts"), bash("bun run check")];
		expect(sum(before).check?.passed).toBe(true);
		expect(sum([...before, edit("b.ts")]).check).toBeUndefined();
	});

	it("检查通过之后又有一步失败：不算已经修好", () => {
		const s = sum([edit("a.ts"), bash("bun test"), bash("git push", 1)]);
		expect(s.check?.passed).toBe(true);
		expect(s.recovered).toBe(false);
	});

	it("最后的检查没通过", () => {
		expect(sum([edit("a.ts"), bash("bun test", 2)]).check).toEqual({
			name: "bun test",
			passed: false,
		});
	});

	it("改动卡已列出文件：写改得最多的两处意图，按发生的先后排", () => {
		expect(
			sum(
				[
					edit("a.ts", "补一行", 1),
					edit("a.ts", "改退避", 5),
					edit("b.ts", "续传", 9),
				],
				true,
			).leads,
		).toEqual([
			{ kind: "deeds", texts: ["改退避", "续传"], total: 3, more: 1 },
		]);
	});

	it("改动没写意图（旧记录）：只写有意图的，都没有就不写，文件名留给改动卡", () => {
		expect(sum([edit("a.ts", "改退避"), edit("b.ts")], true).leads).toEqual([
			{ kind: "deeds", texts: ["改退避"], total: 1, more: 0 },
		]);
		expect(sum([read("a.ts"), edit("a.ts")], true).leads).toEqual([]);
	});

	it("没写成的编辑不算改过，意图也不写进摘要", () => {
		const failed: ToolCallInput = {
			name: "edit",
			args: { path: "a.ts", i: "改退避" },
			result: { content: [], isError: true },
		};
		expect(sum([failed, read("b.ts")], true).leads).toEqual([
			{ kind: "read", files: ["b.ts"], total: 1 },
		]);
	});

	it("被停下的回合写停在哪一步，已经改掉的文件照写", () => {
		const cut: ToolCallInput = {
			name: "bash",
			args: { command: "bun run build", i: "打包" },
			interrupted: true,
		};
		expect(sum([edit("a.ts"), cut]).leads).toEqual([
			{ kind: "stopped", at: "打包" },
			{ kind: "edited", files: ["a.ts"], total: 1 },
		]);
	});

	it("认不出做了什么：什么都不写，由折叠行退回计数", () => {
		const other: ToolCallInput = { name: "eval", args: {}, result: ok() };
		expect(sum([other, other])).toEqual({ leads: [], recovered: false });
	});
});

it("重名的文件带上一级目录", () => {
	expect(fileNames(["src/a/index.ts", "src/b/index.ts", "src/c.ts"])).toEqual([
		"a/index.ts",
		"b/index.ts",
		"c.ts",
	]);
});
