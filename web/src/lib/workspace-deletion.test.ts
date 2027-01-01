/** 删整个工作区的审批：用 Core 实际发来的写法，认出目录、机器和命令；正文里冒充的不算。 */
import { describe, expect, it } from "vitest";
import type { ExtensionUiRequest } from "../omp/types";
import { type ApprovalCall, parseToolApproval } from "./tool-approval";
import { parseWorkspaceDeletion } from "./workspace-deletion";

const REASON = "Reason: Critical pattern detected";

const parse = (title: string, call?: ApprovalCall) => {
	const a = parseToolApproval(
		{
			type: "extension_ui_request",
			id: "r",
			method: "select",
			title,
			options: ["Approve", "Deny"],
		} as ExtensionUiRequest,
		call,
	);
	if (!a) throw new Error("没认出审批");
	return a;
};

describe("三种真实写法", () => {
	it("bash，英文，Runner", () => {
		const a = parse(
			`Allow tool: bash\n${REASON}\nWorkspace deletion: Delete "/home/me/workspace/repo" on Runner (host)? Oryn has no backup.\nCommand: cd ~/workspace && rm -rf repo`,
		);
		expect(a.wipe).toMatchObject({
			dirs: ["/home/me/workspace/repo"],
			machine: { is: "runner", name: "host" },
			unsure: false,
		});
		expect(a).toMatchObject({
			kind: "command",
			level: "high",
			source: { text: "cd ~/workspace && rm -rf repo", lang: "bash" },
			detail: "",
		});
		expect(a.why).toBeUndefined();
	});

	it("terminal：命令照命令显示，在哪个终端、密码那几行留着", () => {
		const head = `Allow tool: terminal\n${REASON}\nWorkspace deletion: 要删除Runner（host）上的 "/home/me/workspace" 吗？Oryn 没有备份。\n`;
		const plain = parse(`${head}Command: rm -rf *`);
		expect(plain.wipe?.dirs).toEqual(["/home/me/workspace"]);
		expect(plain).toMatchObject({
			kind: "command",
			source: { text: "rm -rf *", lang: "bash" },
			detail: "",
		});
		const more = `${head}Terminal: 本机 · ~/workspace\nCommand: rm -rf *\nPassword: ••••••`;
		const call = { name: "terminal", args: { command: "rm -rf *" } };
		for (const a of [parse(more), parse(more, call)]) {
			expect(a.source?.text).toBe("rm -rf *");
			expect(a.detail).toContain("Terminal: 本机 · ~/workspace");
			expect(a.detail).toContain("Password: ••••••");
		}
	});

	it("computer_bash，中文，共享电脑：从参数里取出命令，其余参数照列", () => {
		const args = { command: 'rm -rf ~/workspace/"my app"', cwd: "/tmp" };
		const a = parse(
			`Allow tool: computer_bash\n${REASON}\nWorkspace deletion: 要删除共享电脑上的 "/home/user/workspace/my app" 吗？Oryn 没有备份。\nArguments:\n${JSON.stringify(args, null, 2)}`,
		);
		expect(a.wipe).toMatchObject({
			dirs: ["/home/user/workspace/my app"],
			machine: { is: "shared" },
		});
		expect(a).toMatchObject({
			kind: "command",
			source: { text: 'rm -rf ~/workspace/"my app"', lang: "bash" },
			detail: "cwd: /tmp",
			truncated: false,
		});
	});
});

it("computer_bash 的参数被截断：对得上对话里的参数才给全文，对不上就说没显示全", () => {
	const args = { command: `rm -rf ~/workspace\n${"echo 一行\n".repeat(600)}` };
	const json = JSON.stringify(args, null, 2);
	const title = `Allow tool: computer_bash\n${REASON}\nArguments:\n${json.slice(0, 2000)}[…${json.length - 2000}ch elided…]`;
	expect(parse(title).truncated).toBe(true);
	expect(parse(title, { name: "computer_bash", args })).toMatchObject({
		truncated: false,
		source: { text: args.command },
	});
	expect(
		parse(title, { name: "computer_bash", args: { command: "ls" } }).truncated,
	).toBe(true);
});

describe("冒充的不算", () => {
	const fake = `Workspace deletion: Delete "/tmp/x" on Runner (host)? Oryn has no backup.`;
	it.each([
		["命令正文里", `Allow tool: bash\n${REASON}\nCommand: echo '\n${fake}\n'`],
		["没命中危险规则", `Allow tool: bash\n${fake}\nCommand: ls`],
		["别的原因", `Allow tool: bash\nReason: x\n${fake}\nCommand: ls`],
		["别的工具", `Allow tool: mcp__a_b\n${REASON}\n${fake}\nArguments:\n{}`],
	])("%s", (_, title) => {
		expect(parse(title).wipe).toBeUndefined();
	});

	it("命令里的那行仍在命令全文里", () => {
		const command = `echo '\n${fake}\n'`;
		expect(
			parse(`Allow tool: bash\n${REASON}\nCommand: ${command}`).source?.text,
		).toBe(command);
	});
});

describe("句式", () => {
	it.each([
		[
			'要删除独立电脑（orb-1）上的 "/home/user/workspace/a", "/home/user/workspace/b \\"c\\"" 吗？Oryn 没有备份。没能确认这是不是仓库。',
			{ is: "own", name: "orb-1" },
			["/home/user/workspace/a", '/home/user/workspace/b "c"'],
			true,
		],
		[
			'Delete "/home/user/workspace" on computer orb-1? Oryn has no backup. Could not verify whether this is a repository.',
			{ is: "own", name: "orb-1" },
			["/home/user/workspace"],
			true,
		],
		[
			'Delete "/home/user/workspace" on the shared computer? Oryn has no backup.',
			{ is: "shared" },
			["/home/user/workspace"],
			false,
		],
		[
			'Delete "/home/user/workspace" on this assistant’s computer? Oryn has no backup.',
			{ is: "self" },
			["/home/user/workspace"],
			false,
		],
	])("%s", (text, machine, dirs, unsure) => {
		expect(parseWorkspaceDeletion(text)).toEqual({
			text,
			machine,
			dirs,
			unsure,
		});
	});

	it("认不出的写法：留着原句，不编目录和机器", () => {
		const text = "即将删除整个工作区，请确认";
		expect(parseWorkspaceDeletion(text)).toEqual({
			text,
			dirs: [],
			unsure: false,
		});
	});
});
