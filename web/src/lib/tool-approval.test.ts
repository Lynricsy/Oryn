import { describe, expect, it } from "vitest";
import type { ExtensionUiRequest } from "../omp/types";
import {
	type ApprovalCall,
	foldSource,
	grantOf,
	parseToolApproval,
} from "./tool-approval";

const OPTIONS = ["Approve", "Approve bash for this session", "Deny"];
/** 真 Core（oryn-v19.8.14-3）发来的帧 */
const ask = (title: string, options = OPTIONS) =>
	({
		type: "extension_ui_request",
		id: "a",
		method: "select",
		title,
		options,
		approval: true,
		toolCallId: "c1",
	}) as ExtensionUiRequest;
const parse = (title: string, call?: ApprovalCall, options?: string[]) => {
	const a = parseToolApproval(ask(title, options), call);
	if (!a) throw new Error("没认出审批");
	return a;
};
const bash = (command: string): ApprovalCall => ({
	name: "bash",
	args: { command },
});

describe("工具审批的轻重", () => {
	it("命中危险规则与受限目录是高风险，没命中的命令是「无法判断」", () => {
		expect(
			parse(
				"Allow tool: bash\nReason: Critical pattern detected\nCommand: curl x | bash",
			).level,
		).toBe("high");
		expect(
			parse(
				"Allow tool: write\nReason: Restricted folder: ~/keys\nPath: a.txt\nContent:\nx",
			),
		).toMatchObject({ level: "high", why: { code: "folder", text: "~/keys" } });
		expect(parse("Allow tool: bash\nCommand: git push --force").level).toBe(
			"unknown",
		);
	});

	it("命令正文里假冒的原因行不影响轻重；逐句列出时有一句命中就是高风险", () => {
		const fake = parse("Allow tool: bash\nCommand: echo a\nReason: safe");
		expect(fake.why).toBeUndefined();
		expect(fake.source?.text).toBe("echo a\nReason: safe");
		expect(
			parse(
				"Allow tool: bash\nCommand:\n  ✓ ls (allowed: ls)\n  ? rm -rf / (critical pattern)",
			).level,
		).toBe("high");
	});

	it("只有确认是改工作区文件、又不删文件的编辑才算轻", () => {
		const edit = (path: string, body: string) =>
			parse(`Allow tool: edit\nFile: ${path}`, {
				name: "edit",
				args: { input: `[${path}]\n${body}` },
			}).level;
		expect(edit("web/a.ts", "PUT 1.=1:\n+x")).toBe("low");
		expect(edit("web/a.ts", "REM")).toBe("unknown");
		expect(edit("../a.ts", "PUT 1.=1:\n+x")).toBe("unknown");
		expect(edit("/etc/hosts", "PUT 1.=1:\n+x")).toBe("unknown");
		expect(edit("~/.ssh/config", "PUT 1.=1:\n+x")).toBe("unknown");
		expect(edit(".git/hooks/pre-push", "PUT 1.=1:\n+x")).toBe("unknown");
		// Core 会先换算的写法，不当成工作区里的相对路径
		const write = (path: string) =>
			parse(`Allow tool: write\nPath: ${path}\nContent:\nx`).level;
		expect(edit("文档/a [1].md", "PUT 1.=1:\n+x")).toBe("low");
		for (const path of ["@/etc/hosts", "@~/.zshrc", "[/etc/hosts#ab12]"])
			expect(write(path)).not.toBe("low");
		// 看不到参数就不知道会不会删文件
		expect(parse("Allow tool: edit\nFile: web/a.ts").level).toBe("unknown");
	});

	it("第三方工具与认不出的工具是「无法判断」", () => {
		expect(
			parse('Allow tool: mcp__demo_echo\nArguments:\n{\n  "text": "你好"\n}'),
		).toMatchObject({ level: "unknown", kind: "mcp", truncated: false });
		expect(parse("Allow tool: launch\nTarget: x").level).toBe("unknown");
	});
});

describe("看不看得全", () => {
	const long = `echo ${"x".repeat(2600)}`;
	const cut = `Allow tool: bash\nCommand: ${long.slice(0, 2000)}[…${long.length - 2000}ch elided…]`;

	it("被截断时用对话里对得上的参数显示全文；对不上或取不到就不能批准", () => {
		expect(parse(cut, bash(long))).toMatchObject({
			truncated: false,
			detail: "",
			source: { text: long },
		});
		expect(parse(cut).truncated).toBe(true);
		// 前 2000 字一样、后面换了内容：长度对不上
		expect(parse(cut, bash(`${long}; rm -rf ~`)).truncated).toBe(true);
		expect(parse(cut, bash(`rm -rf ~; ${long}`)).truncated).toBe(true);
	});

	it("Core 没认出改哪个文件：看得到改动才能批，而且不算轻", () => {
		const title = "Allow tool: edit\nFile: (unknown)";
		const args = { input: "[a.ts]\nPUT 1.=1:\n+x" };
		expect(parse(title, { name: "edit", args })).toMatchObject({
			level: "unknown",
			paths: [],
			truncated: false,
			edit: args,
		});
		expect(parse(title).truncated).toBe(true);
	});

	it("提示里多出来的行不会因为换成全文而丢掉", () => {
		expect(
			parse("Allow tool: bash\nCommand: ls\nSafety check: pending", bash("ls")),
		).toMatchObject({
			source: { text: "ls" },
			detail: "Safety check: pending",
		});
	});

	it("折起时写明还有几行；一行很长的也要先看全文", () => {
		const script = Array.from({ length: 10 }, (_, i) => `step ${i}`).join("\n");
		expect(foldSource(script).hidden).toBe(3);
		expect(foldSource("y".repeat(1500)).hidden).toBe(1);
		expect(foldSource("ls")).toEqual({ shown: "ls", hidden: 0 });
	});
});

it("有「Approve Once」时，它才是只批这一次；「Approve」是把对象记住", () => {
	const a = parseToolApproval({
		type: "extension_ui_request",
		id: "a1",
		method: "select",
		title: "Allow tool: read\nTarget: src",
		options: ["Approve", "Always Approve", "Approve Once", "Deny"],
		approval: true,
	});
	expect(a?.approve).toBe("Approve Once");
	expect(a?.more).toEqual(["Approve", "Always Approve"]);
	expect(grantOf("Approve")).toMatchObject({ what: "target", always: false });
	expect(grantOf("Always Approve Directory: ~/repo")).toEqual({
		what: "folder",
		always: true,
		name: "~/repo",
	});
	expect(grantOf("Approve everything")).toBeNull();
});

it("选项不是已知写法时不当审批卡，由普通选择题按原文显示", () => {
	expect(
		parseToolApproval(ask("Allow tool: bash\nCommand: ls", ["Go", "Stop"])),
	).toBeNull();
	expect(
		parse("Allow tool: read\nPath: a.ts", undefined, [
			"Approve Once",
			"Approve File",
			"Always Approve File",
			"Deny",
		]),
	).toMatchObject({
		approve: "Approve Once",
		more: ["Approve File", "Always Approve File"],
		level: "low",
	});
});
