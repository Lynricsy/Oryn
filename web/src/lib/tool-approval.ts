/**
 * Core 的工具审批（RPC 下是一条 select，整段英文提示在 title 里：`Allow tool: <名>` + `Origin:` / `Reason:` + 各工具的参数行，
 * 见 oryn-core `tools/approval.ts` 的 `buildApprovalPrompt`）→ 审批卡要的内容与轻重。
 *
 * 轻重只看 Core 给的原因与能核对的参数，不猜；它只改变样子与防误触，要不要问由 Core 决定。认不出来的一律「无法判断」。
 * - `high`：命中 Core 的危险命令规则，或主人设的受限目录。
 * - `low`：参数能确认只是读，或只改工作区里的文件。
 * - `unknown`：其余，含没命中危险规则的命令与第三方工具。没命中不等于安全：危险规则只收删根目录、下载后直接执行这一类。
 */
import type { ExtensionUiRequest } from "../omp/types";
import { isRecord } from "../tool-render/util";
import {
	parseWorkspaceDeletion,
	type WorkspaceDeletion,
} from "./workspace-deletion";

export type ApprovalLevel = "high" | "unknown" | "mid" | "low";

/** 审批所指的那次工具调用（按帧里的 `toolCallId` 从对话里取），参数是原样的全文。 */
export interface ApprovalCall {
	name: string;
	args: unknown;
	intent?: string;
}

export interface ToolApproval {
	tool: string;
	kind: "command" | "edit" | "read" | "mcp" | "code" | "other";
	level: ApprovalLevel;
	/** 会删掉整个工作区或仓库；有它时不再写 `why` */
	wipe?: WorkspaceDeletion;
	/** 主人要知道的那句原因；其余英文原因原样放在 `raw` */
	why?:
		| { code: "critical" }
		| { code: "folder" | "rule" | "raw"; text: string };
	intent?: string;
	/** 完整的命令、代码或写入内容；没有时看 `detail` */
	source?: { text: string; lang: string | null };
	/** 涉及的文件（按提示里的次序） */
	paths: string[];
	/** 编辑的参数全文：交给编辑卡的输入段显示改了什么 */
	edit?: Record<string, unknown>;
	/** 上面没有覆盖到的提示原文 */
	detail: string;
	/** 提示被 Core 截断、又取不到能对上的全文：只能拒绝 */
	truncated: boolean;
	approve: string;
	deny: string;
	/** 其余选项（本会话都允许、记住目录……），按帧的顺序 */
	more: string[];
}

const HEAD = "Allow tool: ";
const DENY = "Deny";
const CRITICAL = "Critical pattern detected";
/** Core `truncateForPrompt` 的上限与它留下的记号 */
const PROMPT_CHARS = 2000;
const ELIDED = /\[…\d+ch elided…\]/;
/** 主人设了命令规则时逐句列出：`  ? <句> (requires approval)`、`  ✓ <句> (allowed: …)` */
const CLAUSE =
	/^ {2}[?✓] (.*?) \((?:requires approval|critical pattern|(?:prompt|allowed): .*)\)$/;
const CRITICAL_CLAUSE = /^ {2}\? .*\(critical pattern\)$/m;
/** 只列目录、读文件、搜内容；其余工具不在这里就是认不出 */
const READ_TOOLS = new Set(["read", "grep", "glob", "find", "ast_grep"]);
const ARGUMENTS = "Arguments:\n";
/** 跑命令的三个工具；Core 只给它们核对要删的目录（同 `internal/uiprompt` 的 `workspaceDeletion`） */
const SHELL_TOOLS = new Set(["bash", "terminal", "computer_bash"]);
const WIPE = "Workspace deletion: ";
const EDIT_TOOLS = new Set(["edit", "apply_patch", "write"]);

function parseRecord(json: string): Record<string, unknown> | null {
	try {
		const v: unknown = JSON.parse(json);
		return isRecord(v) ? v : null;
	} catch {
		return null;
	}
}

/** Core 截断长字符串的写法。 */
function truncated(text: string): string {
	return text.length <= PROMPT_CHARS
		? text
		: `${text.slice(0, PROMPT_CHARS)}[…${text.length - PROMPT_CHARS}ch elided…]`;
}

/** 确定是工作区内的普通相对路径。绝对路径、`..`、协议地址、`.git` 里的，和 Core 会先换算的写法（`~`、`@`、`[路径#标签]`）都不算。 */
function inWorkspace(path: string): boolean {
	return (
		/^[\p{L}\p{N}._-][^:]*$/u.test(path) &&
		!path.split(/[/\\]/).some((p) => p === ".." || p === ".git")
	);
}

/** 编辑会删掉整个文件（hashline 的 `REM`、apply_patch 的 `*** Delete File`、逐项的 `delete`）。 */
function removesFile(args: Record<string, unknown>): boolean {
	const text = JSON.stringify(args);
	return (
		/(?:^|\\n|")\s*REM\b/.test(text) ||
		/(?:\\n|")delete\b/.test(text) ||
		text.includes("*** Delete File") ||
		/"(?:op|type|kind)":"(?:delete|remove)"/i.test(text)
	);
}

function str(v: unknown): string | undefined {
	return typeof v === "string" && v !== "" ? v : undefined;
}

/** 请求对应的那次工具调用；旧 Core 不带。 */
export function callIdOf(req: ExtensionUiRequest): string | undefined {
	return "toolCallId" in req && typeof req.toolCallId === "string"
		? req.toolCallId
		: undefined;
}

/** 通知里的一触作答问的是不是工具审批。 */
export function isApprovalText(question: string): boolean {
	return question.startsWith(HEAD);
}

export function isToolApproval(req: ExtensionUiRequest): boolean {
	return req.method === "select" && req.title.startsWith(HEAD);
}

/** 认不全（选项不是已知的写法）时为 null，按普通选择题显示原文。 */
export function parseToolApproval(
	req: ExtensionUiRequest,
	call?: ApprovalCall,
): ToolApproval | null {
	if (req.method !== "select" || !req.title.startsWith(HEAD)) return null;
	// 有「Approve Once」时，「Approve」是把这个对象记住，不是只批这一次
	const approve = ["Approve Once", "Approve"].find((o) =>
		req.options.includes(o),
	);
	if (!approve || !req.options.includes(DENY)) return null;
	const [head = "", ...rest] = req.title.split("\n");
	const tool = head.slice(HEAD.length);
	const mcp = tool.startsWith("mcp__");
	let reason: string | undefined;
	// 固定行只在最前面：命令正文里就算有「Reason:」也不会被当成原因
	if (rest[0]?.startsWith("Origin: ")) rest.shift();
	if (rest[0]?.startsWith("Reason: ")) reason = rest.shift()?.slice(8);
	const wipe =
		reason === CRITICAL && SHELL_TOOLS.has(tool) && rest[0]?.startsWith(WIPE)
			? parseWorkspaceDeletion(rest.shift()?.slice(WIPE.length) ?? "")
			: undefined;
	let detail = rest.join("\n").trimEnd();
	const args =
		call && call.name === tool && isRecord(call.args) ? call.args : null;

	let source: ToolApproval["source"];
	let complete = !ELIDED.test(detail);
	/** 提示与对话里的参数逐字对得上，才拿全文替换它；多出来的行（安全提示等）留在 `detail` */
	const replace = (want: string, text: string, lang: string | null) => {
		if (detail !== want && !detail.startsWith(`${want}\n`)) return false;
		detail = detail.slice(want.length + 1);
		source = { text, lang };
		complete = !ELIDED.test(detail);
		return true;
	};
	const criticalClause = CRITICAL_CLAUSE.test(detail);
	let paths: string[] = [];
	let edit: Record<string, unknown> | undefined;
	const command = str(args?.command);
	/** 提示里的参数自带的意图 */
	let said: string | undefined;
	if (tool === "bash") {
		if (command) {
			if (
				!replace(`Command: ${truncated(command)}`.trimEnd(), command, "bash") &&
				detail.startsWith("Command:\n") &&
				clauses(detail).every((c) => command.includes(c))
			) {
				source = { text: command, lang: "bash" };
				detail = detail
					.split("\n")
					.slice(1)
					.filter((l) => !CLAUSE.test(l))
					.join("\n");
				complete = !ELIDED.test(detail);
			}
		} else if (complete && detail.startsWith("Command: "))
			replace(detail, detail.slice("Command: ".length), "bash");
	} else if (tool === "terminal") {
		// 前面可能有一行「Terminal: 哪个终端」，后面可能有遮住的密码、按键
		const at = /^Terminal: .*\n(?=Command: )/.exec(detail)?.[0] ?? "";
		const tail = /(?:\nPassword: ••••••)?$/.exec(detail)?.[0] ?? "";
		const before = detail;
		detail = detail.slice(at.length);
		const taken = command
			? replace(`Command: ${truncated(command)}`.trimEnd(), command, "bash")
			: complete &&
				detail.startsWith("Command: ") &&
				replace(
					detail.slice(0, detail.length - tail.length),
					detail.slice("Command: ".length, detail.length - tail.length),
					"bash",
				);
		detail = taken ? `${at}${detail}`.trimEnd() : before;
	} else if (tool === "computer_bash") {
		const shown = detail.startsWith(ARGUMENTS)
			? detail.slice(ARGUMENTS.length)
			: "";
		// 提示里的 JSON 是全的就用它；被截断时，和对话里的参数逐字对得上才用对话里的
		const full =
			shown && complete
				? parseRecord(shown)
				: args && shown === truncated(JSON.stringify(args, null, 2))
					? args
					: null;
		const text = str(full?.command);
		if (full && text) {
			const { command: _, i, ...others } = full;
			source = { text, lang: "bash" };
			said = str(i);
			detail = Object.entries(others)
				.map(
					([k, v]) => `${k}: ${typeof v === "string" ? v : JSON.stringify(v)}`,
				)
				.join("\n");
			complete = true;
		}
	} else if (tool === "write") {
		const m = /^Path: (.*)\nContent:(?:\n|$)/.exec(`${detail}\n`);
		const path = m?.[1];
		if (path) {
			paths = [path];
			const content = typeof args?.content === "string" ? args.content : null;
			if (content !== null)
				replace(
					`Path: ${path}\nContent:\n${truncated(content)}`.trimEnd(),
					content,
					null,
				);
			else if (complete)
				replace(detail, detail.slice(`Path: ${path}\nContent:\n`.length), null);
		}
	} else if (tool === "eval") {
		const code = str(args?.code);
		const m = /^Language: (\S+).*\nCode:\n/.exec(detail);
		if (code && m)
			replace(
				`${m[0]}${truncated(code)}`.trimEnd(),
				code,
				m[1]?.toLowerCase() ?? null,
			);
	} else if (tool === "edit" || tool === "apply_patch") {
		const lines = detail.split("\n");
		paths = lines.flatMap((l) => (l.startsWith("File: ") ? [l.slice(6)] : []));
		// Core 自己也没认出要改哪些文件
		if (paths.length === 1 && paths[0] === "(unknown)") paths = [];
		if (lines.every((l) => l.startsWith("File: "))) detail = "";
		// 改之前被别处换过参数的，对话里的就不是要批准的那一份
		const text = args && JSON.stringify(args);
		if (
			text &&
			paths.every((p) => text.includes(JSON.stringify(p).slice(1, -1)))
		)
			edit = args;
		// 提示里只有文件名：看得到改动内容才让批
		if (!edit) complete = false;
	} else if (READ_TOOLS.has(tool)) {
		const path = /^Path: (.+)$/m.exec(detail)?.[1];
		if (path) paths = [path];
		if (detail === `Path: ${path}`) detail = "";
	}

	// 参数本身就看得出是参数，不留 Core 的英文小标题
	if (detail.startsWith(ARGUMENTS)) detail = detail.slice(ARGUMENTS.length);

	const critical = reason === CRITICAL || criticalClause;
	const folder = reason?.startsWith("Restricted folder: ")
		? reason.slice("Restricted folder: ".length)
		: undefined;
	const rule = /^Prompt required by bash pattern: (.+)$/.exec(
		reason ?? "",
	)?.[1];
	const safeEdit =
		EDIT_TOOLS.has(tool) &&
		detail === "" &&
		paths.length > 0 &&
		paths.every(inWorkspace) &&
		// 提示里不写会不会删文件：看不到参数就不能算轻
		(tool === "write" || (edit !== undefined && !removesFile(edit)));
	const safeRead =
		READ_TOOLS.has(tool) &&
		!/:\/\//.test(detail) &&
		!paths.some((p) => p.includes("://"));
	return {
		tool,
		kind: mcp
			? "mcp"
			: tool === "bash" || (SHELL_TOOLS.has(tool) && source)
				? "command"
				: tool === "eval"
					? "code"
					: EDIT_TOOLS.has(tool)
						? "edit"
						: READ_TOOLS.has(tool)
							? "read"
							: "other",
		level:
			critical || folder
				? "high"
				: reason === undefined && complete && (safeEdit || safeRead)
					? "low"
					: "unknown",
		...(wipe ? { wipe } : {}),
		why: wipe
			? undefined
			: critical
				? { code: "critical" }
				: folder
					? { code: "folder", text: folder }
					: rule
						? { code: "rule", text: rule }
						: reason
							? { code: "raw", text: reason }
							: undefined,
		intent: call?.intent ?? str(args?.i) ?? said,
		source,
		paths,
		edit,
		detail,
		truncated: !complete,
		approve,
		deny: DENY,
		more: req.options.filter((o) => o !== approve && o !== DENY),
	};
}

/** 逐句列出的命令（Core 只对 `&&` 连起来的这样列）里各句没有截断的部分。 */
function clauses(detail: string): string[] {
	return detail.split("\n").flatMap((l) => {
		const m = CLAUSE.exec(l);
		return m?.[1] ? [m[1].split(ELIDED)[0] ?? ""] : [];
	});
}

/** 记住的授权（Core `always-ask-cached`）：管文件、目录还是同一个对象，只管本会话还是以后都算。认不出的按原文显示。 */
export function grantOf(option: string): {
	what: "folder" | "file" | "target";
	always: boolean;
	name?: string;
} | null {
	const m = /^(Always )?Approve(?:( File)| Directory: ([\s\S]+))?$/.exec(
		option,
	);
	if (!m) return null;
	return {
		what: m[3] ? "folder" : m[2] ? "file" : "target",
		always: m[1] !== undefined,
		name: m[3],
	};
}

/** 「本会话都允许 X」选项里的 X；其余选项按原文显示。 */
export function sessionSubject(option: string): string | undefined {
	return /^Approve (.+) for this session$/.exec(option)?.[1];
}

/** 正文折起时先露出几行；超出就要看过全文才能批准。 */
export const FOLD_LINES = 7;
const FOLD_CHARS = 700;

/** 命令审批里的命令，压成一行；认不出时为空。 */
export function commandOf(a: ToolApproval): string {
	const parts = clauses(a.detail);
	const text =
		a.source?.text ??
		(parts.length > 0
			? parts.join(" && ")
			: a.detail.replace(/^Command: ?/, ""));
	return text.replace(/\s+/g, " ").trim();
}

/** 参数里全部的文字，一段一行起：嵌套的改动正文按它自己的行数算长短。 */
export function textOf(v: unknown): string {
	if (typeof v === "string") return v;
	if (typeof v !== "object" || v === null) return String(v ?? "");
	return Object.values(v).map(textOf).join("\n");
}

/** 折起后的正文与没显示的行数；不用折时 `hidden` 为 0。 */
export function foldSource(text: string): { shown: string; hidden: number } {
	const lines = text.split("\n");
	const shown = lines.slice(0, FOLD_LINES).join("\n").slice(0, FOLD_CHARS);
	if (shown.length === text.length) return { shown: text, hidden: 0 };
	return {
		shown,
		hidden: Math.max(1, lines.length - shown.split("\n").length),
	};
}
