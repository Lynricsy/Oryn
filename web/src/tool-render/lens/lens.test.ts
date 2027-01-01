/**
 * 命令透镜解析器：每种格式用真实输出（已脱敏，见 fixtures/）验证结构化结果，再用截断后的同一份输出验证
 * 「只解析可见部分、不推断全部通过」。截断样例按 Core 的方式构造：保留头 / 尾若干行，末尾追加
 * `[Showing lines a-b of N. Read local://3.log for full output]` 提示。
 */
import { describe, expect, it } from "vitest";
import bunTest from "./fixtures/bun-test.txt?raw";
import cargo from "./fixtures/cargo.txt?raw";
import cargoWarning from "./fixtures/cargo-warning.txt?raw";
import eslint from "./fixtures/eslint.txt?raw";
import gitLog from "./fixtures/git-log.txt?raw";
import gitLogOneline from "./fixtures/git-log-oneline.txt?raw";
import gitStatus from "./fixtures/git-status.txt?raw";
import gitStatusShort from "./fixtures/git-status-short.txt?raw";
import goTest from "./fixtures/go-test.txt?raw";
import goTestBuild from "./fixtures/go-test-build.txt?raw";
import goTestV from "./fixtures/go-test-v.txt?raw";
import playwright from "./fixtures/playwright.txt?raw";
import pytest from "./fixtures/pytest.txt?raw";
import tsc from "./fixtures/tsc.txt?raw";
import tscPretty from "./fixtures/tsc-pretty.txt?raw";
import vitest from "./fixtures/vitest.txt?raw";
import {
	commandHint,
	type Lens,
	type LensTruncation,
	lensWindow,
	parseLens,
	type TestsLens,
	testReadout,
	testVerdict,
} from "./index";

const NO_ARGS = { details: null, head: null, tail: null };

function linesOf(text: string): string[] {
	return text.replace(/\n+$/, "").split("\n");
}

/** Core 的尾部截断：只留最后 `keep` 行。 */
function cutTail(text: string, keep: number): string {
	const lines = linesOf(text);
	const total = lines.length;
	return `${lines.slice(-keep).join("\n")}\n\n[Showing lines ${total - keep + 1}-${total} of ${total}. Read local://3.log for full output]`;
}

/** Core 的头部截断：只留前 `keep` 行。 */
function cutHead(text: string, keep: number): string {
	const lines = linesOf(text);
	return `${lines.slice(0, keep).join("\n")}\n\n[Showing lines 1-${keep} of ${lines.length}. Use :${keep + 1}- to continue]`;
}

function lensOf(
	raw: string,
	hint: string | null = null,
): { lens: Lens | null; truncated: LensTruncation | null } {
	const w = lensWindow(raw, NO_ARGS);
	return { lens: parseLens(w.text, hint), truncated: w.truncated };
}

function testsOf(raw: string, hint: string | null = null) {
	const { lens, truncated } = lensOf(raw, hint);
	if (lens?.kind !== "tests") throw new Error(`不是测试输出：${lens?.kind}`);
	return { lens, truncated };
}

function verdictOf(lens: TestsLens, truncated: LensTruncation | null) {
	return {
		counts: testReadout(lens, truncated),
		verdict: testVerdict(lens, truncated, true),
	};
}

describe("Playwright", () => {
	it("汇总行给计数，失败块给标题、位置与原文", () => {
		const { lens, truncated } = testsOf(playwright);
		expect(lens.format).toBe("playwright");
		expect(lens.summary).toEqual({ passed: 2, failed: 1, skipped: 1 });
		expect(lens.failures).toHaveLength(1);
		expect(lens.failures[0]?.title).toMatch(/^页面正往底下滑时按下鼠标/);
		expect(lens.failures[0]?.location).toEqual({
			path: "e2e/regress/scroll-up.e2e.ts",
			line: 835,
			column: 1,
		});
		expect(lens.failures[0]?.text).toContain("Received:    30");
		expect(verdictOf(lens, truncated).verdict).toBe("failed");
	});

	it("筛过的输出：只剩没过的几条和汇总，照样数得对", () => {
		const { lens } = testsOf(
			"  ✘  16 [webkit-desktop] › e2e/a.e2e.ts:10:1 › 甲 (1.2s)\n  15 failed\n  5 passed (1.0m)",
		);
		expect(lens.summary).toEqual({ passed: 5, failed: 15, skipped: 0 });
		expect(lens.failures.map((f) => f.title)).toEqual(["甲"]);
	});

	it("同一条用例只在另一个浏览器上重试后过了：没过的那条还列着", () => {
		const at = "e2e/a.e2e.ts:10:1 › 甲";
		const { lens } = testsOf(
			`  1) [chromium] › ${at} ───\n    Error: 甲坏了\n  2) [webkit] › ${at} ───\n    Error: 偶发\n  1 failed\n    [chromium] › ${at} ───\n  1 flaky\n    [webkit] › ${at} ───\n  5 passed (1.0m)`,
		);
		expect(lens.failures.map((f) => f.text.trim())).toEqual(["Error: 甲坏了"]);
	});

	it("普通输出里的「2 passed」不认", () => {
		expect(parseLens("检查 2 passed\n  2 passed", null)).toBeNull();
	});
});

describe("Vitest", () => {
	it("汇总行给计数，失败块给用例名、位置与片段，RUN 行给根目录", () => {
		const { lens, truncated } = testsOf(vitest);
		expect(lens.format).toBe("vitest");
		expect(lens.root).toBe("/home/dev/shop/web");
		expect(lens.summary).toEqual({ passed: 2, failed: 1, skipped: 1 });
		expect(lens.failures).toHaveLength(1);
		expect(lens.failures[0]?.title).toBe(
			"src/price.test.ts > price > adds tax",
		);
		expect(lens.failures[0]?.location).toEqual({
			path: "src/price.test.ts",
			line: 6,
			column: 22,
		});
		expect(lens.failures[0]?.text).toContain("expected 110.00000000000001");
		expect(verdictOf(lens, truncated).verdict).toBe("failed");
	});

	it("头部截断看不到汇总行：没有计数，结论 unknown", () => {
		const { lens, truncated } = testsOf(cutHead(vitest, 6));
		expect(truncated?.ranges).toEqual([{ start: 1, end: 6 }]);
		expect(truncated?.total).toBe(33);
		expect(lens.summary).toBeNull();
		expect(verdictOf(lens, truncated)).toEqual({
			counts: null,
			verdict: "unknown",
		});
	});
});

describe("bun test", () => {
	it("错误与调用栈归到其后的 (fail) 用例，位置取调用栈帧", () => {
		const { lens } = testsOf(bunTest);
		expect(lens.format).toBe("bun");
		expect(lens.summary).toEqual({ passed: 1, failed: 1, skipped: 1 });
		expect(lens.failures).toHaveLength(1);
		const f = lens.failures[0];
		expect(f?.title).toBe("cart > sums");
		expect(f?.location).toEqual({
			path: "/home/dev/shop/web/src/b.test.ts",
			line: 3,
			column: 35,
		});
		expect(f?.text).toContain("Expected: 3");
		expect(f?.text).toContain("(fail) cart > sums");
	});

	it("头部截断：失败仍可见，汇总没看到就不给计数", () => {
		const { lens, truncated } = testsOf(cutHead(bunTest, 14));
		expect(lens.failures.map((f) => f.title)).toEqual(["cart > sums"]);
		expect(verdictOf(lens, truncated)).toEqual({
			counts: null,
			verdict: "failed",
		});
	});
});

describe("pytest", () => {
	it("FAILURES 区按用例分块，位置取块尾的 文件:行，rootdir 作根目录", () => {
		const { lens } = testsOf(pytest);
		expect(lens.format).toBe("pytest");
		expect(lens.root).toBe("/home/dev/shop/api");
		expect(lens.summary).toEqual({ passed: 2, failed: 2, skipped: 1 });
		expect(lens.failures.map((f) => [f.title, f.location])).toEqual([
			["test_total_empty", { path: "tests/test_cart.py", line: 7 }],
			["test_import", { path: "tests/test_err.py", line: 2 }],
		]);
		expect(lens.failures[0]?.text).toContain("E       assert 1 == 0");
	});

	it("尾部截断掉了 FAILURES 区：退回简要汇总里的 FAILED 行；汇总行仍可见就照它", () => {
		const { lens, truncated } = testsOf(cutTail(pytest, 5));
		expect(truncated?.ranges).toEqual([{ start: 25, end: 29 }]);
		expect(lens.failures.map((f) => f.title)).toEqual([
			"tests/test_cart.py::test_total_empty",
			"tests/test_err.py::test_import",
		]);
		expect(verdictOf(lens, truncated).counts).toEqual({
			passed: 2,
			failed: 2,
			skipped: 1,
		});
	});
});

describe("go test", () => {
	it("非 -v：失败日志在 --- FAIL 之下，父用例因子用例失败时不重复列；包级结果", () => {
		const { lens, truncated } = testsOf(goTest);
		expect(lens.format).toBe("go");
		expect(lens.summary).toBeNull();
		expect(lens.failures.map((f) => f.title)).toEqual([
			"TestMul/small",
			"TestMul/zero",
		]);
		expect(lens.failures[0]?.text).toBe(
			"--- FAIL: TestMul/small (0.00s)\ncalc_test.go:16: Mul(2, 3) = 5, want 6",
		);
		// 日志里只有文件名：显示但不可点
		expect(lens.failures[0]?.location).toEqual({
			path: "calc_test.go",
			line: 16,
			unresolved: true,
		});
		expect(lens.packages).toEqual([
			{ name: "example.com/shop/calc", ok: false, note: "0.012s" },
			{ name: "example.com/shop/str", ok: true, note: "(cached)" },
		]);
		expect(verdictOf(lens, truncated).verdict).toBe("failed");
	});

	it("-v：日志在 === RUN 之后；逐条计数含子用例与跳过", () => {
		const { lens, truncated } = testsOf(goTestV);
		expect(lens.seen).toEqual({ passed: 2, failed: 3, skipped: 1 });
		expect(testReadout(lens, truncated)).toEqual(lens.seen);
		expect(lens.failures[1]?.text).toContain("Mul(0, 5) = 5, want 0");
	});

	it("编译失败：# 包 之后的 路径:行:列 成为可点的失败片段", () => {
		const { lens } = testsOf(goTestBuild);
		expect(lens.failures[0]).toEqual({
			title: "undefined: strings",
			location: { path: "str/bad.go", line: 3, column: 38 },
			text: "str/bad.go:3:38: undefined: strings",
		});
		expect(lens.packages?.[1]).toEqual({
			name: "example.com/shop/str",
			ok: false,
			note: "[build failed]",
		});
	});

	it("全部 ok 才给「全部通过」；同样的输出一旦截断就不推断", () => {
		const ok =
			"ok  \texample.com/shop/str\t0.002s\nok  \texample.com/shop/calc\t0.001s\n";
		const whole = testsOf(ok);
		expect(testVerdict(whole.lens, whole.truncated, true)).toBe("passed");
		const cut = testsOf(cutTail(ok, 1));
		expect(cut.truncated).not.toBeNull();
		expect(testVerdict(cut.lens, cut.truncated, true)).toBe("unknown");
	});

	it("截断时逐条数出来的数不作读数", () => {
		const { lens, truncated } = testsOf(cutTail(goTestV, 8));
		expect(lens.seen.passed).toBeGreaterThan(0);
		expect(testReadout(lens, truncated)).toBeNull();
	});
});

describe("tsc", () => {
	it("普通格式：路径(行,列)、错误码与消息", () => {
		const { lens } = lensOf(tsc);
		expect(lens?.kind).toBe("diagnostics");
		if (lens?.kind !== "diagnostics") return;
		expect(lens.format).toBe("tsc");
		expect(lens.items.map((d) => [d.code, d.location])).toEqual([
			["TS2322", { path: "src/bad.ts", line: 2, column: 7 }],
			["TS2345", { path: "src/bad.ts", line: 3, column: 24 }],
		]);
	});

	it("--pretty：代码帧归到对应诊断，Found 行给汇总", () => {
		const { lens } = lensOf(tscPretty);
		if (lens?.kind !== "diagnostics") throw new Error("不是诊断");
		expect(lens.summary).toEqual({ errors: 2, warnings: 0 });
		expect(lens.items[0]?.text).toContain("2 const n: string = price(3);");
		expect(lens.items[0]?.text).not.toContain('price("x")');
	});

	it("尾部截断：只剩后一条诊断，汇总行仍可见", () => {
		const { lens, truncated } = lensOf(cutTail(tscPretty, 8));
		if (lens?.kind !== "diagnostics") throw new Error("不是诊断");
		expect(truncated).not.toBeNull();
		expect(lens.items.map((d) => d.code)).toEqual(["TS2345"]);
		expect(lens.summary?.errors).toBe(2);
	});
});

describe("rustc / cargo", () => {
	it("错误码、--> 位置与代码帧；could not compile 行给汇总、不当成诊断", () => {
		const { lens } = lensOf(cargo);
		if (lens?.kind !== "diagnostics") throw new Error("不是诊断");
		expect(lens.format).toBe("rust");
		expect(lens.items.map((d) => [d.code, d.location?.line])).toEqual([
			["E0425", 4],
			["E0308", 3],
		]);
		expect(lens.items[0]?.text).toContain("help: a local variable");
		expect(lens.summary).toEqual({ errors: 2, warnings: 0 });
	});

	it("只有警告：generated N warning 给警告数", () => {
		const { lens } = lensOf(cargoWarning);
		if (lens?.kind !== "diagnostics") throw new Error("不是诊断");
		expect(lens.items.map((d) => d.severity)).toEqual(["warning"]);
		expect(lens.summary).toEqual({ errors: 0, warnings: 1 });
	});

	it("头部截断掉了汇总：只解析可见的那条", () => {
		const { lens, truncated } = lensOf(cutHead(cargo, 12));
		if (lens?.kind !== "diagnostics") throw new Error("不是诊断");
		expect(truncated?.ranges).toEqual([{ start: 1, end: 12 }]);
		expect(lens.items.map((d) => d.code)).toEqual(["E0425"]);
		expect(lens.summary).toBeNull();
	});
});

describe("ESLint", () => {
	it("文件分组下的 行:列、级别、消息与规则；✖ 行给汇总", () => {
		const { lens } = lensOf(eslint);
		if (lens?.kind !== "diagnostics") throw new Error("不是诊断");
		expect(lens.format).toBe("eslint");
		expect(
			lens.items.map((d) => [
				d.severity,
				d.code,
				d.location?.path,
				d.location?.line,
			]),
		).toEqual([
			["warning", "no-console", "/home/dev/shop/web/src/app.js", 2],
			["error", "eqeqeq", "/home/dev/shop/web/src/app.js", 3],
			["error", "no-unused-vars", "/home/dev/shop/web/src/util.js", 2],
		]);
		expect(lens.items[1]?.message).toBe("Expected '===' and instead saw '=='");
		expect(lens.summary).toEqual({ errors: 2, warnings: 1 });
	});

	it("尾部截断掉了第一个文件头：它下面的条目不再归到错误的文件", () => {
		const { lens, truncated } = lensOf(cutTail(eslint, 6));
		if (lens?.kind !== "diagnostics") throw new Error("不是诊断");
		expect(truncated).not.toBeNull();
		expect(lens.items.map((d) => d.location?.path)).toEqual([
			"/home/dev/shop/web/src/util.js",
		]);
	});
});

describe("git status", () => {
	const expected = [
		{ area: "staged", change: "modified", path: "a.txt" },
		{ area: "staged", change: "deleted", path: "b.txt" },
		{ area: "staged", change: "renamed", path: "new.txt", from: "old.txt" },
		{ area: "unstaged", change: "modified", path: "new.txt" },
		{ area: "untracked", change: "untracked", path: "b.txt" },
		{ area: "untracked", change: "untracked", path: "notes.md" },
	];

	it("长格式：分支、上游、领先数与各分区条目", () => {
		const { lens } = lensOf(gitStatus);
		if (lens?.kind !== "git-status") throw new Error("不是 git status");
		expect(lens.branch).toBe("main");
		expect(lens.upstream).toBe("origin/main");
		expect(lens.ahead).toBe(1);
		expect(lens.entries).toEqual(expected);
	});

	it("短格式（-sb）与长格式解析出同样的条目", () => {
		const { lens } = lensOf(gitStatusShort);
		if (lens?.kind !== "git-status") throw new Error("不是 git status");
		expect(lens.ahead).toBe(1);
		expect(lens.entries).toEqual(expected);
	});

	it("没有 ## 头行的短格式只在命令是 git 时才认", () => {
		const bare = cutTail(gitStatusShort, 2);
		expect(lensOf(bare).lens).toBeNull();
		const { lens, truncated } = lensOf(bare, "git");
		if (lens?.kind !== "git-status") throw new Error("不是 git status");
		expect(truncated).not.toBeNull();
		expect(lens.entries.map((e) => e.path)).toEqual(["b.txt", "notes.md"]);
	});
});

describe("git log", () => {
	it("默认格式：哈希、引用、作者、日期与标题（正文不当标题）", () => {
		const { lens } = lensOf(gitLog);
		if (lens?.kind !== "git-log") throw new Error("不是 git log");
		expect(lens.commits).toHaveLength(3);
		expect(lens.commits[0]).toMatchObject({
			refs: ["HEAD -> main", "tag: v0.1.0"],
			author: "Dev Two <dev2@example.com>",
			subject: "fix(api): handle empty body",
		});
		expect(lens.commits[2]?.subject).toBe("chore: init");
	});

	it("--oneline 只在命令是 git 时才认", () => {
		expect(lensOf(gitLogOneline).lens).toBeNull();
		const { lens } = lensOf(gitLogOneline, "git");
		if (lens?.kind !== "git-log") throw new Error("不是 git log");
		expect(lens.commits.map((c) => c.subject)).toEqual([
			"fix(api): handle empty body",
			"feat(cart): add totals",
			"chore: init",
		]);
	});

	it("尾部截断：只列可见的提交", () => {
		const { lens, truncated } = lensOf(cutTail(gitLog, 6));
		if (lens?.kind !== "git-log") throw new Error("不是 git log");
		expect(truncated).not.toBeNull();
		expect(lens.commits.map((c) => c.subject)).toEqual(["chore: init"]);
	});
});

describe("识别与输出窗口", () => {
	it("认不出的输出返回 null（卡片显示原文）", () => {
		expect(
			lensOf(
				"total 8\ndrwxr-xr-x 2 dev dev 4096 a\n-rw-r--r-- 1 dev dev 12 b\n",
			).lens,
		).toBeNull();
		expect(lensOf("").lens).toBeNull();
	});

	it("命令提示只取第一个词的文件名", () => {
		expect(commandHint("./node_modules/.bin/vitest run src")).toBe("vitest");
		expect(commandHint("  git status -sb")).toBe("git");
		expect(commandHint("")).toBeNull();
	});

	it("Core 的截断元数据优先，中间省略给头尾两段；ANSI 与省略标记去掉", () => {
		const raw =
			"\x1b[31mok  \texample.com/a\t0.1s\x1b[0m\n[…120ln elided…]\nok  \texample.com/b\t0.1s";
		const w = lensWindow(raw, {
			details: {
				meta: {
					truncation: {
						direction: "middle",
						totalLines: 200,
						headRange: { start: 1, end: 40 },
						tailRange: { start: 161, end: 200 },
					},
				},
			},
			head: null,
			tail: null,
		});
		expect(w.truncated?.ranges).toEqual([
			{ start: 1, end: 40 },
			{ start: 161, end: 200 },
		]);
		expect(w.truncated?.total).toBe(200);
		expect(w.text).toBe("ok  \texample.com/a\t0.1s\nok  \texample.com/b\t0.1s");
	});

	it("命令的 tail 参数也算截断", () => {
		const w = lensWindow("ok  \texample.com/a\t0.1s", {
			details: null,
			head: null,
			tail: 20,
		});
		expect(w.truncated).toEqual({
			ranges: [],
			total: null,
			head: null,
			tail: 20,
		});
	});
});
