/**
 * edit / write / ast_edit / resolve：带号 diff 的解析（跳过的未改动行补成省略行）、逐文件小节、
 * 补丁输入的分段、预览横幅与结局横幅。
 */
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import i18n from "../../i18n";
import { parseDiagnostics, parseDiff } from "../parts";
import { ToolView } from "../ToolView";
import type { ToolResultLike } from "../types";
import { describeOpLine, editRenderer, parseFindReplace } from "./edit";

function ok(text: string, details?: unknown): ToolResultLike {
	return { content: [{ type: "text", text }], details };
}

describe("parseDiff", () => {
	it("omp 的带号 diff：删除行用旧行号，行号跳跃处补上省略行及其行数", () => {
		const rows = parseDiff(" 1|a\n-2|b\n+2|B\n 3|c\n 40|x\n+41|y");
		expect(rows.map((r) => [r.kind, r.no ?? r.count])).toEqual([
			["ctx", 1],
			["del", 2],
			["add", 2],
			["ctx", 3],
			["gap", 36],
			["ctx", 40],
			["add", 41],
		]);
	});

	it("统一 diff 按 `@@` 头推算行号，分段头显示所在上下文", () => {
		const rows = parseDiff("@@ -10,2 +10,3 @@ class A {\n x\n-y\n+Y\n+Z");
		expect(rows[0]).toEqual({ kind: "hunk", text: "class A {" });
		expect(rows.slice(1).map((r) => [r.kind, r.no])).toEqual([
			["ctx", 10],
			["del", 11],
			["add", 11],
			["add", 12],
		]);
	});
});

describe("parseDiagnostics", () => {
	it("平铺与分组两种格式，来源与代码拆出", () => {
		const { diags, status } = parseDiagnostics(
			"1 error(s):\n# src/\n## a.ts\n  12:5 [error] [ts] Cannot find name 'x' (2304)\nsrc/b.ts:3:1 [warning] unused\n✓ src/c.ts: no issues",
		);
		expect(diags).toEqual([
			{
				file: "src/a.ts",
				line: 12,
				col: 5,
				severity: "error",
				message: "Cannot find name 'x'",
				source: "ts",
				code: "2304",
			},
			{
				file: "src/b.ts",
				line: 3,
				col: 1,
				severity: "warning",
				message: "unused",
				source: null,
				code: null,
			},
		]);
		expect(status).toEqual([
			{ file: "src/c.ts", tone: "ok", text: "no issues" },
		]);
	});
});

describe("edit / write / ast_edit / resolve 卡片", () => {
	it("hashline 补丁输入按文件分段，操作行是分段头；结果里的绝对路径按补丁写法显示", () => {
		const { container } = render(
			<ToolView
				name="edit"
				args={{ input: "[src/a.ts#AB12]\nPUT 3.=3:\n+x" }}
				result={ok("[src/a.ts#CD34]\n3:x", {
					diff: " 2|w\n-3|old\n+3|x",
					path: "/repo/src/a.ts",
					firstChangedLine: 3,
				})}
				defaultOpen
			/>,
		);
		fireEvent.click(screen.getByRole("button", { name: "编辑指令" }));
		expect(container.querySelector(".tv-cl-row--hunk")?.textContent).toContain(
			"PUT 3.=3:",
		);
		const out = container.querySelector(".tv-sec--out");
		expect(out?.querySelector(".tv-fh-path")?.textContent).toBe("src/a.ts:3");
		expect(container.querySelector(".sp-read")?.textContent).toBe("+1−1");
	});

	it("`@@:open` 写法按文件分段，正文行首的 + - [ 是内容；结果里的绝对路径按指令写法显示", () => {
		const input = [
			"@@:open src/a.ts",
			"@@:find",
			"- 旧的一项",
			"@@:rep",
			"- 新的一项",
			"[不是文件头]",
			"\\@@:open 也是内容",
			'@@:open "docs/带 空格.md"',
			"@@:find",
			"x",
			"@@:after",
			"y",
		].join("\n");
		const paths = (el: Element | null) =>
			[...(el?.querySelectorAll(".tv-fh-path") ?? [])].map(
				(p) => p.textContent,
			);
		const { container, rerender } = render(
			<ToolView name="edit" args={{ input }} running defaultOpen />,
		);
		expect(paths(container)).toEqual(["src/a.ts", "docs/带 空格.md"]);
		for (const row of ["- 旧的一项", "- 新的一项", "@@:open 也是内容"])
			expect(screen.getByText(row)).toBeInTheDocument();
		expect(container.textContent).toContain("[不是文件头]");
		rerender(
			<ToolView
				name="edit"
				args={{ input }}
				result={ok("ok", {
					perFileResults: [
						{ path: "/repo/src/a.ts", diff: "-1|- 旧的一项\n+1|- 新的一项" },
						{ path: "/repo/docs/带 空格.md", diff: "+2|y" },
					],
				})}
				defaultOpen
			/>,
		);
		expect(paths(container.querySelector(".tv-sec--out"))).toEqual([
			"src/a.ts",
			"docs/带 空格.md",
		]);
	});

	it("一次改几个同名文件，各自显示自己的路径", () => {
		const named = ["package.json", "web/package.json"];
		const { container } = render(
			<ToolView
				name="edit"
				args={{
					input: named
						.map((p) => `@@:open ${p}\n@@:find\na\n@@:rep\nb`)
						.join("\n"),
				}}
				result={ok("ok", {
					perFileResults: named.map((p) => ({
						path: `/repo/${p}`,
						diff: "-1|a\n+1|b",
					})),
				})}
				defaultOpen
			/>,
		);
		expect(
			[...container.querySelectorAll(".tv-sec--out .tv-fh-path")].map(
				(p) => p.textContent,
			),
		).toEqual(named);
	});

	it("别的写法正文里提到 `@@:open`，不当成文件", () => {
		const { container } = render(
			<ToolView
				name="edit"
				args={{ input: "[src/a.ts#AB12]\nPUT 1.=1:\n+x\n@@:open src/b.ts" }}
				running
				defaultOpen
			/>,
		);
		expect(
			[...container.querySelectorAll(".tv-fh-path")].map((p) => p.textContent),
		).toEqual(["src/a.ts"]);
	});

	describe("写成了的编辑先看改动", () => {
		const patch = `[src/a.ts#AB12]\nPUT 1.=1:\n${Array.from({ length: 30 }, (_, i) => `+第 ${i} 行`).join("\n")}`;
		const card = (result?: ToolResultLike) => (
			<ToolView
				name="edit"
				args={{ input: patch }}
				running={!result}
				result={result}
				defaultOpen
			/>
		);
		const done = ok("ok", { path: "src/a.ts", diff: "+1|新内容" });

		it("指令收在改动后面，点开直接是全文", () => {
			const { container } = render(card(done));
			const row = screen.getByRole("button", { name: "编辑指令" });
			expect(row).toHaveAttribute("aria-expanded", "false");
			expect(container.textContent).not.toContain("第 0 行");
			const diff = screen.getByText("新内容");
			expect(
				diff.compareDocumentPosition(row) & Node.DOCUMENT_POSITION_FOLLOWING,
			).toBeTruthy();
			fireEvent.click(row);
			expect(container.textContent).toContain("第 29 行");
			expect(
				screen.getByRole("button", { name: "复制编辑指令" }),
			).toBeInTheDocument();
		});

		it("还在写时先显示已有的指令，写完换成改动", () => {
			const { container, rerender } = render(card());
			expect(container.textContent).toContain("第 0 行");
			expect(screen.queryByRole("button", { name: "编辑指令" })).toBeNull();
			rerender(card(done));
			expect(container.textContent).toContain("新内容");
			expect(container.textContent).not.toContain("第 0 行");
		});

		it("一处都没写成：指令和原因都直接显示", () => {
			const { container } = render(
				card({ ...ok("stale anchor", { path: "src/a.ts" }), isError: true }),
			);
			expect(container.textContent).toContain("第 0 行");
			expect(container.textContent).toContain("stale anchor");
			expect(screen.queryByRole("button", { name: "编辑指令" })).toBeNull();
		});
	});

	it("write 覆盖：结局写「覆盖原文件」与字节数，附上 diff", () => {
		const { container } = render(
			<ToolView
				name="write"
				args={{ path: "a.txt", content: "A\nB\n" }}
				result={ok("Successfully wrote 4 bytes to a.txt", {
					overwritten: true,
					diff: " 1|A\n-2|b\n+2|B",
				})}
				defaultOpen
			/>,
		);
		expect(container.querySelector(".tv-wstat")?.textContent).toBe(
			"覆盖原文件4 B",
		);
		expect(
			container.querySelectorAll('.tv-sec--out .df-cell[data-kind="add"]'),
		).toHaveLength(1);
	});

	it("部分操作被拒：已落地的 diff、改动数和被拒的原因都显示", () => {
		const { container } = render(
			<ToolView
				name="edit"
				args={{ path: "a.ts" }}
				result={{
					...ok("Operation 2 makes no change", {
						path: "/w/a.ts",
						op: "update",
						diff: "-2|v0\n+2|v1",
						rejected: "Operation 2 makes no change",
					}),
					isError: true,
				}}
				defaultOpen
			/>,
		);
		const text = container.textContent ?? "";
		expect(text).toContain("v1");
		expect(text).toContain("+1");
		expect(text).toContain("Operation 2 makes no change");
		expect(text).toContain("部分写入");
	});

	it("多文件里有的操作全被拒：头部只算落地的文件，各文件的原因都显示", () => {
		const { container } = render(
			<ToolView
				name="edit"
				args={{ input: "[b.ts]\nPUT 1.=1:\n+x\n[c.ts]\nPUT 1.=1:\n+y" }}
				result={{
					...ok("partly", {
						rejected: "b.ts: …\n\nc.ts: …",
						perFileResults: [
							{ path: "/w/b.ts", op: "update", diff: "+1|x" },
							{
								path: "/w/c.ts",
								op: "update",
								diff: "",
								rejected: "op 1 is stale",
							},
						],
					}),
					isError: true,
				}}
				defaultOpen
			/>,
		);
		expect(container.querySelector(".sp-read .df-num")?.textContent).toBe("+1");
		expect(container.textContent).toContain("op 1 is stale");
		const heads = [...container.querySelectorAll(".tv-sec--out .tv-fgroup")];
		expect(heads.map((h) => h.textContent?.includes("未写入"))).toEqual([
			false,
			true,
		]);
	});

	it("移动文件：头条是原路径，后面写移动到哪", () => {
		const { container } = render(
			<ToolView
				name="edit"
				args={{ input: "[old.ts]\nMV new.ts" }}
				result={ok("Moved", {
					path: "/w/new.ts",
					move: "/w/new.ts",
					sourcePath: "/w/old.ts",
					op: "update",
				})}
				defaultOpen
			/>,
		);
		expect(container.querySelector(".tv-fgroup .tv-fh-path")?.textContent).toBe(
			"old.ts",
		);
		expect(container.querySelector(".tv-edit-move")?.textContent).toContain(
			"new.ts",
		);
	});

	it("ast_edit 预览：标明文件尚未修改，逐文件列出改动", () => {
		const { container } = render(
			<ToolView
				name="ast_edit"
				args={{ ops: [{ pat: "a($X)", out: "b($X)" }], path: "src" }}
				result={ok(
					"Staged as a proposal — files NOT modified yet.\n\n# src/\n## a.ts#7F3A (1 replacement)\n-3:a(1)\n+3:b(1)",
					{
						totalReplacements: 1,
						filesTouched: 1,
						applied: false,
						fileReplacements: [{ path: "src/a.ts", count: 1 }],
					},
				)}
				defaultOpen
			/>,
		);
		expect(container.querySelector(".tv-stage")).not.toBeNull();
		expect(
			container.querySelector(".tv-sec--out .tv-fh-path")?.textContent,
		).toBe("src/a.ts");
		expect(container.querySelector(".sp-read")?.textContent).toContain("预览");
	});

	it("resolve 应用 / reject 放弃两种结局的横幅与来源工具", () => {
		const apply = render(
			<ToolView
				name="resolve"
				args={{ reason: "ok" }}
				result={ok("Applied 1 replacement in 1 file.", {
					action: "apply",
					reason: "ok",
					sourceToolName: "ast_edit",
					label: "AST Edit: 1 replacement in 1 file",
				})}
				defaultOpen
			/>,
		).container;
		expect(
			apply.querySelector(".tv-outcome--apply .tv-outcome-title")?.textContent,
		).toBe("已应用 ast_edit 的预览");
		expect(apply.querySelector(".tv-outcome-sub")?.textContent).toBe(
			"1 replacement in 1 file",
		);
		const discard = render(
			<ToolView
				name="reject"
				args={{ reason: "no" }}
				result={ok("Discarded.", {
					action: "discard",
					reason: "no",
					sourceToolName: "ast_edit",
				})}
				defaultOpen
			/>,
		).container;
		expect(discard.querySelector(".tv-outcome--discard")).not.toBeNull();
		expect(discard.querySelector(".sp-read")?.textContent).toBe("已放弃");
	});
});

it.each([
	["PUT 8.=8:", true, "替换第 8 行"],
	["PUT 8.=10:", true, "替换第 8–10 行"],
	["PUT 8.=10:", false, "删除第 8–10 行"],
	["PUT 8*:", false, "删除第 8 行起的整块"],
	["PUT 8*:", true, "替换第 8 行起的整块"],
	["PUT <8:", true, "第 8 行前插入"],
	["PUT >8*:", true, "第 8 行起的整块后插入"],
	["PUT >$:", true, "末尾插入"],
	["PUT >8 @fn", false, "剪下的内容（fn）贴到第 8 行后"],
	["PUT 8.=9 @fn", false, "第 8–9 行换成剪下的内容（fn）"],
	["CUT 8.=10 @fn", false, "删除第 8–10 行，存为 fn"],
	["CUT 8.=10", false, "删除第 8–10 行"],
	["PUT >8", false, "剪下的内容贴到第 8 行后"],
	["REM", false, "删除这个文件"],
	["MV src/b.ts", false, "移到 src/b.ts"],
	// 认不出的不猜，照原样显示
	["PUT 8..10:", true, null],
	["CUT >8", false, null],
	["PUT >8:", false, null],
	["PUT 8.=9", false, null],
	["REM", true, null],
	["MV src/b.ts", true, null],
	["PUT 8.=9 @fn:", false, null],
	["PUT 8.=9 @fn", true, null],
	["CUT 8.=9", true, null],
	// 正文没写 `+`，说不准归谁
	["PUT 8.=9:", null, null],
	["@@ -1,2 +1,2 @@", true, null],
])("审批里的操作行 %s 写成人话", (line, body, want) => {
	expect(describeOpLine(line, body, i18n.t)).toBe(want);
});

it.each(["delete cache[key];", 'PUT("/items", handler);', "MV"])(
	"审批里没写加号的正文不说成删除，整行照原样显示：%s",
	(body) => {
		const Input = editRenderer.Input;
		if (!Input) throw new Error("没有输入段");
		const { container } = render(
			<Input
				name="edit"
				args={{ input: `[a.js]\nPUT 8.=8:\n${body}` }}
				plainOps
			/>,
		);
		expect(container.textContent).toContain("PUT 8.=8:");
		expect(container.textContent).not.toContain("删除第 8 行");
	},
);

describe("审批里 Core 默认的编辑写法", () => {
	const open = "@@:open a.ts\n";
	const rows = (input: string) =>
		parseFindReplace(input, i18n.t)?.map((f) => [
			f.path,
			f.ops,
			f.rows.map((r) => `${r.kind} ${r.text}`),
		]);

	it("换掉的原文是删除行，插入时的原文是上下文，删掉的内容也看得到", () => {
		expect(
			rows(
				`${open}@@:find\nold\n@@:rep\nnew\n\n@@:find\ngone\n@@:rep\n@@:open b.ts\n@@:find\nanchor\n@@:before\nfirst\n@@:find\nword\n@@:repn\nWord`,
			),
		).toEqual([
			[
				"a.ts",
				2,
				["hunk 第 1 处", "del old", "add new", "hunk 第 2 处", "del gone"],
			],
			[
				"b.ts",
				2,
				[
					"hunk 第 1 处",
					"add first",
					"ctx anchor",
					"hunk 第 2 处 · 所有相同的地方都改",
					"del word",
					"add Word",
				],
			],
		]);
	});

	it.each([
		["old\n%rep\n\n", ["del old", "add "]],
		["old\n%rep\nnew\n\n", ["del old", "add new"]],
		["old\n\n%rep\nnew\n\n", ["del old", "del ", "add new", "add "]],
		["old\n%rep\nold\n\n", ["del old", "add old", "add "]],
		["old\n%after\nnew\n\n", ["ctx old", "add new", "add "]],
	])("空行按 Core 的规则：真会写进去的才显示 %j", (input, want) => {
		expect(
			rows(`${open}@@:find\n${input.replace("%", "@@:")}`)?.[0]?.[2],
		).toEqual(want);
	});

	it("转义的行还原成文件里的样子", () => {
		expect(rows(`${open}@@:find\nx\n@@:rep\n\\@@:find`)?.[0]?.[2]).toEqual([
			"del x",
			"add @@:find",
		]);
	});

	it.each([
		"[a.ts]\nPUT 1.=1:\n+x",
		`${open}@@:find\nx`,
		`${open}@@:rep\nx`,
		`${open}@@:mv b.ts`,
		`${open}text`,
		"@@:open \n@@:find\nx\n@@:rep\ny",
	])("认不出就不拆，照原样显示：%j", (input) => {
		expect(parseFindReplace(input, i18n.t)).toBeNull();
	});
});
