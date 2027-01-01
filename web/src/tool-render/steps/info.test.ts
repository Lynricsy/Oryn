import { describe, expect, it } from "vitest";
import { jsonText } from "../parts";
import type { ToolResultLike } from "../types";
import { actOf, failLines, looksOnly, recoveredIn } from "./info";

const text = (t: string, isError = true) => ({
	content: [{ type: "text" as const, text: t }],
	isError,
});

describe("looksOnly", () => {
	it.each([
		"cat a.ts | head -20",
		"sed -n '1,40p' a.ts && git log --oneline -3",
		"git branch -a",
		"find . -name '*.ts'",
	])("只看：%s", (command) => expect(looksOnly({ command })).toBe(true));
	it.each([
		"git branch -D old",
		"find . -name '*.tmp' -delete",
		"sed -n -i '1p' a.ts",
		"cat a.ts > b.ts",
		"cat a.ts | sort -o b.ts",
	])("会改东西的不算：%s", (command) => {
		expect(looksOnly({ command })).toBe(false);
		expect(actOf(command)).not.toBe("look");
	});
});

describe("recoveredIn", () => {
	const run = (
		calls: { id: string; name: string; args: Record<string, unknown> }[],
		bad: string[],
	) =>
		recoveredIn([{ calls }], (id) =>
			text(bad.includes(id) ? "boom" : "ok", bad.includes(id)),
		);
	const bash = (id: string, command: string) => ({
		id,
		name: "bash",
		args: { command },
	});

	it("同一条命令后来过了", () => {
		expect([
			...run(
				[
					bash("a", "cd web && npm test"),
					bash("b", "cd web && npm test | tail -5"),
				],
				["a"],
			),
		]).toEqual(["a"]);
	});
	it("管道吞了退出码、输出还写着没过的，不算过了", () => {
		const out: Record<string, ToolResultLike> = {
			a: text("boom", true),
			b: text("Tests  2 failed | 5 passed (7)", false),
		};
		expect(
			recoveredIn(
				[{ calls: [bash("a", "npm test"), bash("b", "npm test | tail -5")] }],
				(id) => out[id],
			).size,
		).toBe(0);
	});
	it("同一个文件改两处：写的对得上才算重来", () => {
		const edit = (id: string, next: string) => ({
			id,
			name: "edit",
			args: { path: "a.ts", old_text: "const wait = 1;", new_text: next },
		});
		const other = {
			id: "b",
			name: "edit",
			args: {
				path: "a.ts",
				old_text: "function other() {",
				new_text: "function renamed() {",
			},
		};
		expect(run([edit("a", "const wait = 2;"), other], ["a"]).size).toBe(0);
		expect([
			...run(
				[edit("a", "const wait = 2;"), other, edit("c", "const wait = 2;")],
				["a"],
			),
		]).toEqual(["a"]);
	});
	it("换了目录就不是同一件事", () => {
		expect(
			run(
				[bash("a", "cd web && npm test"), bash("b", "cd api && npm test")],
				["a"],
			).size,
		).toBe(0);
	});
});

describe("failLines", () => {
	it.each([
		[
			"schema.d.ts is stale: 3 operations missing\n- (and 2 more schemas)",
			"schema.d.ts is stale: 3 operations missing",
		],
		[
			"--- FAIL: TestReconnectBackoff (0.21s)\n    backoff_test.go:41: delay 16s exceeds cap 15s\nFAIL\nexit 2",
			"delay 16s exceeds cap 15s",
		],
		[
			"internal/realtime/socket.go:88:2: ineffectual assignment to err (ineffassign)\n\terr = conn.Close()\n\t^\n1 issues:\n* ineffassign: 1\nexit status 1",
			"ineffectual assignment to err",
		],
		[
			'src/realtime/socket.ts:61:7 lint/correctness/noUnusedVariables  ━━━━━━━━━━\n  ✖ This variable attempt is unused.\n\nFound 1 error.\nerror: script "lint" exited with code 1',
			"This variable attempt is unused.",
		],
		["1 error: missing dependency", "missing dependency"],
		["Found 3 errors.", "Found 3 errors."],
	])("说得出原因：%#", (out, why) => {
		expect(failLines(text(out)).join()).toContain(why);
	});
});

describe("jsonText", () => {
	it("只动空白：大整数、重复的键、转义都照原文", () => {
		const src = String.raw`{"id":9007199254740993,"a":[],"b":{},"a":[1.0,"x\u4e2d, {y}"]}`;
		const out = jsonText(src) ?? "";
		expect(out.replace(/\n\s*/g, "").replace(/": /g, '":')).toBe(src);
		expect(out.split("\n").length).toBe(9);
	});
	it("不是 JSON 就不碰", () => expect(jsonText("[exit code 0]")).toBeNull());
});
