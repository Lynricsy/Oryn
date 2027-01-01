/** 一步工具调用「说的是什么」。只截取参数和结果里有的，不归纳、不猜。 */

import { toolFacts } from "../facts";
import { CODE, errorLines, wallTime } from "../glance";
import { testReadout } from "../lens";
import { parseDiff, parseGrouped, tightRows } from "../parts";
import { bashLens } from "../registry";
import { jobsOf } from "../tools/job";
import type { ToolRenderer, ToolRenderProps, ToolResultLike } from "../types";
import {
	detailsRecord,
	isRecord,
	num,
	replaceTabs,
	resultImagesOf,
	resultTextOf,
	str,
	stripAnsi,
} from "../util";
import { named, say } from "./say";
import { verbOf } from "./verbs";

export type StepKind =
	| "cmd"
	| "script"
	| "search"
	| "edit"
	| "test"
	| "wait"
	| "image"
	| "web"
	| "agent"
	| "thread"
	| "todo"
	| "memory"
	| "github"
	| "mcp"
	| "misc";

/** `deny` 被拦下；`ask` 正等主人点头 */
export type StepStatus =
	| "run"
	| "ok"
	| "err"
	| "int"
	| "part"
	| "pending"
	| "deny"
	| "ask";

export interface StepProps {
	/** 这张卡的名字：认不出的工具、设备文档靠它 */
	label: string;
	/** 是主人停的，还是环境断了 */
	stopNote?: string | undefined;
	/** 停着等主人：批准，或回答 */
	waiting?: "approval" | "answer" | null;
	id: string;
	renderer: ToolRenderer;
	renderProps: ToolRenderProps;
	intent: string | undefined;
	computer: boolean;
	mcp: { server: string; tool: string } | null;
	status: StepStatus;
	job: { id: string; status: string; output?: string } | undefined;
	open: boolean;
	/** 正在收起：展开的画面还在，合着才有的那几行已经可以淡入 */
	closing: boolean;
	startedAt: number | undefined;
	tookMs: number | undefined;
	/** 正在跑的最近输出 */
	partial: string;
	onToggle: () => void;
}

const SETS = {
	script: new Set(["eval", "js", "python", "notebook"]),
	search: new Set(["grep", "search", "glob", "find", "ast_grep", "lsp"]),
	edit: new Set(["edit", "apply_patch", "write", "ast_edit"]),
	wait: new Set(["wait", "github_ci_wait", "job"]),
	web: new Set(["web_search", "fetch"]),
	image: new Set(["browser", "puppeteer", "generate_image"]),
	memory: new Set(["recall", "reflect", "retain", "memory_edit"]),
	thread: new Set([
		"create_thread",
		"send_message",
		"fork_thread",
		"read_thread",
		"archive_thread",
		"wake_thread",
		"abort_thread",
	]),
	cmd: new Set(["bash", "terminal", "sandbox_exec"]),
};

export function kindOf(props: ToolRenderProps, mcp: boolean): StepKind {
	const { name, args, result } = props;
	if (mcp) return "mcp";
	// 写到 agent:// 是给子 agent 捎话，不是改文件
	if (name === "write" && /^agent:\/\//.test(str(args.path) ?? ""))
		return "thread";
	if (name === "todo") return "todo";
	if (name === "task") return "agent";
	if (name.startsWith("github") && name !== "github_ci_wait") return "github";
	for (const k of [
		"edit",
		"wait",
		"web",
		"image",
		"memory",
		"thread",
		"search",
	] as const)
		if (SETS[k].has(name)) return k;
	if (resultImagesOf(result).length > 0) return "image";
	if (name === "bash" && testsOf(props)) return "test";
	if (SETS.cmd.has(name)) return "cmd";
	return SETS.script.has(name) ? "script" : "misc";
}

/** 没写说明时的叫法，也是无障碍名字里的动作。工具的英文名不露给主人。 */
/** 参数里的叫法不止一种写法 */
const ALIAS: Record<string, string> = {
	q: "query",
	search: "query",
	message: "text",
	content: "text",
	status: "state",
	fileKey: "file",
	nodeId: "node",
};
export const nameOf = (p: StepProps): string =>
	p.mcp
		? p.mcp.tool.replace(/_/g, " ")
		: (verbOf(p.renderProps.name, p.renderProps.args) ??
			named("name", p.renderProps.name) ??
			(/^[a-z]+(?:_[a-z]+)*$/.test(p.label)
				? p.label.replace(/_/g, " ")
				: p.label));

export const wordOf = (kind: StepKind): string =>
	say(
		kind === "edit"
			? "editFailed"
			: kind === "cmd" || kind === "script"
				? "cmdFailed"
				: "failed",
	);

/** 被拦下的写法是 Core 固定的英文句子；认不出就按普通失败。 */
export function denialOf(
	result: ToolResultLike | undefined,
): { who: string; why: string } | null {
	if (result?.isError !== true) return null;
	const text = resultTextOf(result).trim();
	const why = /^Reason:\s*(.+)$/m.exec(text)?.[1] ?? "";
	if (/Tool call denied by user/.test(text)) return { who: say("denied"), why };
	if (/blocked by (?:user|tool) policy|was blocked by/.test(text))
		return { who: say("blocked"), why };
	return null;
}

const EXT =
	"tsx?|jsx?|mjs|cjs|go|css|md|json|ya?ml|sh|py|rs|kt|swift|html|sql|toml|svg|txt";
const FILE_RE = new RegExp(
	`(?:^|['"\`\\s=>(])((?:[\\w.@~-]*/)*[\\w.@-]+\\.(?:${EXT}))(?=['"\`\\s:;,|)]|$)`,
	"g",
);
export const baseOf = (path: string): string =>
	path.replace(/\/$/, "").split("/").pop() ?? path;

export function filesIn(text: string): string[] {
	const out = new Map<string, string>();
	for (const m of text.matchAll(FILE_RE)) {
		const path = m[1] as string;
		// 同一个文件写过全路径和短名的，算一个
		const twin = [...out.keys()].find(
			(p) => p === path || p.endsWith(`/${path}`) || path.endsWith(`/${p}`),
		);
		if (!twin) out.set(path, path);
	}
	return [...out.values()];
}

/** 命令碰的是哪几个文件；引号里的、临时目录里的不算。一个也没有就为空，由命令自己说 */
export function filesOfCmd(raw: string): string[] {
	const bare = raw.replace(/"(?:\\.|[^"\\])*"|'[^']*'/g, " ");
	return filesIn(bare).filter((f) => !/^\/(?:var\/)?tmp\//.test(f));
}

export interface Cmd {
	line: string;
	/** 内嵌脚本：语言、行数、里面写到的文件 */
	script: { lang: string; count: number; files: string[] } | null;
	/** 后面还有几行 */
	more: number;
}
export function parseCmd(raw: string): Cmd {
	const cmd = raw.replace(/^\s*(?:cd\s+[^\s;&]+\s*(?:&&|;|\n)\s*)+/, "").trim();
	const lines = cmd.split("\n");
	const at = lines.findIndex((l) => /<<-?\s*['"]?\w+/.test(l));
	if (at >= 0 && at < 3) {
		const head = (lines[at] ?? "")
			.replace(/\s*<<-?\s*['"]?\w+['"]?/, "")
			.replace(/\s+-(?=\s|$)/, "")
			.trim();
		const tag = /<<-?\s*['"]?(\w+)/.exec(lines[at] ?? "")?.[1];
		const end = lines.findIndex((l, i) => i > at && l.trim() === tag);
		const body = lines.slice(at + 1, end < 0 ? undefined : end);
		const target = /^cat\s*>+\s*(\S+)/.exec(head)?.[1];
		return {
			line: head,
			script: {
				lang: /python/.test(head)
					? "Python"
					: /\b(?:node|bun)\b/.test(head)
						? "JavaScript"
						: "",
				count: body.length,
				files: target ? [target] : filesIn(body.join("\n")),
			},
			more: end < 0 ? 0 : lines.length - end - 1,
		};
	}
	const first = lines.findIndex((l) => l.trim() && !/^\s*#/.test(l));
	return {
		line: lines[Math.max(0, first)]?.trim() ?? "",
		script: null,
		more: lines.length - Math.max(0, first) - 1,
	};
}

const NOISE =
	/^(?:\d*:?\s*0x[0-9a-f]+$|\[(?:backgrounded|exit code|took|shell|next call|cut|display only|Some lines|timed out)|↺|…|\.\.\. \[|```|[-=~_*─━]{3,}$|[{}()[\];,]+$)/;
/** 最后几行看得懂的输出；工具自己加的尾注不算。 */
export function lastLines(text: string, n: number): string[] {
	const lines = replaceTabs(stripAnsi(text.slice(-4000)))
		.split("\n")
		.map((l) => l.trimEnd())
		.filter((l) => l.trim() && !NOISE.test(l.trim()))
		.slice(-n)
		// 前面带行号的，行号后面的缩进一并去掉
		.map((l) => l.replace(/^(\s*(?:[\w./@-]+:)?\d+[:|-])\s{2,}/, "$1 "));
	const pad = Math.min(...lines.map((l) => /^\s*/.exec(l)?.[0].length ?? 0));
	return lines.map((l) =>
		l.slice(lines.length ? pad : 0, 240).replace(/(\S) {3,}/g, "$1  "),
	);
}

export const testsOf = (props: ToolRenderProps) => {
	if (props.name !== "bash" || !props.result) return null;
	const l = bashLens(props.args, props.result);
	const n = l?.lens.kind === "tests" ? testReadout(l.lens, l.truncated) : null;
	if (!l || !n || n.passed + n.failed === 0) return null;
	const names =
		l.lens.kind === "tests"
			? l.lens.failures
					.map((f) => str((f as { title?: unknown }).title) ?? "")
					.filter(Boolean)
			: [];
	return { passed: n.passed, failed: n.failed, skipped: n.skipped, names };
};

export interface Hits {
	count: number | null;
	files: number | null;
	shown: { path: string; no: number | null; text: string }[];
	/** 没露出来的文件 */
	rest: string[];
	query: string;
	re: RegExp | null;
	/** 找的范围 */
	where: string;
}
/** 各个搜索工具说「没有」的写法 */
const NONE = /^\s*(?:no |0 |nothing )/i;

export function hitsOf({ name, args, result }: ToolRenderProps): Hits {
	const d = detailsRecord(result);
	const q = args.pattern ?? args.pat ?? args.query ?? args.symbol;
	const listing = name === "glob" || name === "find";
	const paths = Array.isArray(args.paths) ? args.paths : [args.path];
	const query =
		typeof q === "string"
			? q
			: listing
				? paths.filter((x) => typeof x === "string").join("  ")
				: "";
	const text = result && !result.isError ? resultTextOf(result) : "";
	if (listing) {
		const files = Array.isArray(d?.files)
			? d.files.filter((x): x is string => typeof x === "string")
			: text
					.split("\n")
					.map((x) => x.trim())
					.filter((x) => x && !/\s/.test(x) && /\w/.test(x));
		return {
			count: null,
			files:
				num(d?.fileCount) ??
				(files.length > 0 || NONE.test(text) || !text.trim()
					? files.length
					: null),
			shown: [],
			rest: files,
			query,
			re: null,
			where: typeof q === "string" ? whereOf(paths) : "",
		};
	}
	const { groups } = parseGrouped(str(d?.displayContent) ?? text);
	// 只搜一个文件时，输出里不写文件名
	const only = paths.length === 1 ? (str(paths[0]) ?? "") : "";
	const named = groups
		.map((g) => (g.path ? g : { ...g, path: only }))
		.filter((g) => g.path);
	const found = groups.reduce(
		(n, g) => n + g.rows.filter((r) => r.kind === "hit").length,
		0,
	);
	// 一行也没认出来、又没说没有：说不准，不写「没有」
	const known =
		!!result && (found > 0 || NONE.test(text) || text.trim() === "");
	const shown: Hits["shown"] = [];
	// 先各文件取一条，不够再从第一个文件补
	for (let round = 0; round < 2 && shown.length < 2; round++)
		for (const g of named) {
			const hit = g.rows.filter((r) => r.kind === "hit")[round];
			if (hit && shown.length < 2)
				shown.push({ path: g.path, no: hit.no ?? null, text: hit.text.trim() });
		}
	let re: RegExp | null = null;
	if (query && name !== "ast_grep" && name !== "lsp")
		try {
			re = new RegExp(query, args.case === false ? "gi" : "g");
		} catch {
			re = null;
		}
	return {
		count: num(d?.matchCount) ?? (known ? found : null),
		files: num(d?.fileCount) ?? (known ? named.length : null),
		shown,
		rest: named
			.map((g) => g.path)
			.filter((x) => !shown.some((s) => s.path === x)),
		query,
		re,
		where: whereOf(paths),
	};
}

export interface Plan {
	done: number;
	total: number;
	near: { text: string; state: "done" | "now" | "next" }[];
}
/** 待办：刚做完的、正在做的、接下来的。 */
export function planOf(result: unknown): Plan | null {
	const d =
		isRecord(result) && isRecord(result.details) ? result.details : null;
	const phases = Array.isArray(d?.phases) ? d.phases : [];
	const tasks = phases.flatMap((x) =>
		isRecord(x) && Array.isArray(x.tasks) ? x.tasks.filter(isRecord) : [],
	);
	if (tasks.length === 0) return null;
	const at = tasks.findIndex((x) => x.status === "in_progress");
	const now = at >= 0 ? at : tasks.findIndex((x) => x.status !== "completed");
	const near: Plan["near"] = [];
	const text = (i: number) => str(tasks[i]?.content) ?? "";
	const last = now < 0 ? tasks.length - 1 : now - 1;
	if (last >= 0 && tasks[last]?.status === "completed")
		near.push({ text: text(last), state: "done" });
	if (now >= 0) near.push({ text: text(now), state: "now" });
	if (now >= 0 && tasks[now + 1])
		near.push({ text: text(now + 1), state: "next" });
	return {
		done: tasks.filter((x) => x.status === "completed").length,
		total: tasks.length,
		near,
	};
}

/** 测试没过：哪一条、期望什么、实际是什么。三样凑不齐就不写。 */
export function verdictOf(
	raw: string,
): { name: string; want: string; got: string } | null {
	const text = stripAnsi(raw);
	const name =
		/^\s*(?:\(fail\)|[✗×✘]|FAIL|--- FAIL:)\s+(.+?)(?:\s+[[(][\d.]+\s?m?s[\])])?$/m.exec(
			text,
		)?.[1];
	const want = /^\s*(?:error:\s*)?Expected:?\s+(.+?)(?:\s+Received:.*)?$/m.exec(
		text,
	)?.[1];
	const got = /Received:?\s+(.+)$/m.exec(text)?.[1];
	if (!name || !want || !got) return null;
	const short = (t: string) => t.trim().slice(0, 160);
	return { name: short(name), want: short(want), got: short(got) };
}

/** 只说「有错」、没说是什么错：退出码、总数、「还有几个」 */
const HOLLOW_ERR =
	/^(?:exit(?:ed)?(?: status| code| with code)?:? ?-?\d+|.*\bexited with (?:exit )?(?:code|status) \d+\.?|(?:found )?\d+ (?:errors?|issues?|problems?)\b(?!\s*:\s*\S).*|[-*]? ?\(?(?:and )?\d+ more\b.*|\* [\w-]+: \d+|make(?:\[\d+\])?: \*\*\* .*)$/i;
/** 只有总数的那种，别的都没有时也比「没有输出」强 */
const TOTAL_ERR = /\b\d+ (?:errors?|issues?|problems?)\b/i;

/** 检查工具逐条报的：`文件:行:列: 说明`；说明另起一行、前面带叉的取那一行 */
const AT_LINE = /^\S+\.\w+:\d+(?::\d+)?:?\s+\S/;
const CROSSED = /^[✖×✗]\s+(\S.*)$/;

/** 认得出是报错的那几行 */
const errorsOf = (from: ToolResultLike | undefined): string[] => [
	...new Set(
		errorLines(from)
			.map((l) => plainError(l).replace(/^FAIL\s+/, ""))
			// 光秃秃的 FAIL、「unknown,」这种代码碎片不是一句话
			.filter(
				(l) =>
					l &&
					!/^(?:FAIL|["'\w.]+[,;({])$/.test(l.trim()) &&
					!HOLLOW_ERR.test(l.trim()),
			),
	),
];

/**
 * 没成的总要露一句：认得出的报错行；认不出就是输出的最后一两行；什么都没输出就写退出码。
 * `output` 是后台任务自己的输出，结果里只有一句「转到后台」时用它。
 */
export function failLines(
	result: ToolResultLike | undefined,
	output = "",
): string[] {
	const from: ToolResultLike | undefined = output
		? { content: [{ type: "text", text: output }] }
		: result;
	const known = errorsOf(from);
	if (known.length > 0) return known.slice(0, 1);
	const all = lastLines(resultTextOf(from), 200).map((l) => l.trim());
	const crossed = all.map((l) => CROSSED.exec(l)?.[1]).find(Boolean);
	const at = crossed ?? all.find((l) => AT_LINE.test(l) && !CODE.test(l));
	if (at) return [at];
	const tail = lastLines(resultTextOf(from), 12)
		.map((l) => l.replace(/[⎯─━]{3,}/g, "").trim())
		.filter(
			(l) =>
				/[\p{L}\p{N}]/u.test(l) &&
				!/^[\w ]+:$/.test(l) &&
				!HOLLOW_ERR.test(l) &&
				!/^\(no output/i.test(l),
		);
	// 命令行工具自己报的错：「程序: 错误码: 说明」
	const told = tail.findLast((l) => /^(?:GraphQL|[\w-]+: \w+_\w+): /.test(l));
	if (told) return [told];
	// 只剩一句总数：行里已经有了，说清楚缺的是什么
	if (/^Tests?\s+\d+ failed/.test(tail.at(-1) ?? "")) return [say("unlisted")];
	const code = num(detailsRecord(result)?.exitCode) ?? null;
	const last = tail.at(-1) ?? all.findLast((l) => TOTAL_ERR.test(l));
	// 总共就一句：它就是原因
	if (last && code === null && tail.length <= 1) return [last];
	// 最后一行不一定是原因，照实写成「最后一行」
	if (code === null)
		return [last ? say("lastLine", { line: last }) : say("noOutput")];
	return [
		last
			? say("lastLineExit", { code, line: last })
			: say("noOutputExit", { code }),
	];
}

/** 报错读起来像一句话：去掉测试工具的前后缀。 */
export const plainError = (l: string) =>
	l
		.replace(/^\(fail\)\s*/, "")
		.replace(/\s*\[[\d.]+m?s\]$/, "")
		.replace(/^error:\s*/i, "");

/** 代码格自己给每一格记了时长，没有整次的。 */
function cellsTime({ result }: ToolRenderProps): number | undefined {
	const cells = detailsRecord(result)?.cells;
	if (!Array.isArray(cells)) return undefined;
	const sum = cells.reduce<number>(
		(n, c) => n + (isRecord(c) ? (num(c.durationMs) ?? 0) : 0),
		0,
	);
	return sum > 0 ? sum : undefined;
}

/** 太长时先露结尾的输出：没成的，和跑命令、脚本打印的。看文件、认出格式的（测试清单、提交记录）从头露。 */
export function tailsOut(props: ToolRenderProps, failed: boolean): boolean {
	if (failed) return true;
	const kind = kindOf(props, false);
	if (kind === "script") return true;
	if (kind !== "cmd" && kind !== "test") return false;
	// JSON 的结尾只有一串括号，开头才看得出是什么
	if (/^\s*[[{]/.test(resultTextOf(props.result))) return false;
	return (
		!looksOnly(props.args) &&
		(props.name !== "bash" || bashLens(props.args, props.result) === null)
	);
}

export const tookOf = (p: StepProps): number | undefined =>
	wallTime(p.renderProps.result) ?? cellsTime(p.renderProps) ?? p.tookMs;

/** 时长写成人话。 */
export function spell(ms: number): string {
	if (ms < 1000) return say("subSecond");
	const s = Math.round(ms / 1000);
	if (s < 60) return say("seconds", { s });
	const m = Math.floor(s / 60);
	if (m < 60)
		return s % 60
			? say("minutesSeconds", { m, s: s % 60 })
			: say("minutes", { m });
	return say("hoursMinutes", { h: Math.floor(m / 60), m: m % 60 });
}

/** 只读的查看命令：每一段都是才算，认不出的算「跑」。 */
const LOOK_CMD =
	/^(?:cat|sed\s+-n|grep|rg|ls|find|fd|head|tail|wc|tree|stat|file|jq|awk|diff|pwd|which|git\s+(?:log|show|diff|status|blame|branch(?=\s*$|(?:\s+(?:-[arv]+|--(?:all|remotes|list|show-current|contains|merged|no-merged|sort|format)\b\S*))+)|grep|rev-parse|ls-files|merge-tree|tag\s+(?:--contains|-l|--list))|gh\s+(?:pr|run|issue)\s+(?:view|list|diff|checks))\b/;
/** 查看用的程序也能改东西、跑别的程序：带了这些写法就不算看 */
const LOOK_ACTS =
	/\s-(?:delete|exec|execdir|ok|okdir|fprintf?|fls)\b|\bfd\b.*\s(?:-[xX]\b|--exec)|\bsed\s+(?:\S+\s+)*(?:-[a-zA-Z]*i|--in-place)|\s--output\b|\bgit\s+branch\b.*\s(?:-[dDmMcCfu]\b|--(?:delete|move|copy|force|edit-description|set-upstream|unset-upstream))/;
/** 排序后写进文件 */
const SORT_WRITES = /\bsort\b[^|;&\n]*\s(?:-[a-zA-Z]*o|--output)\b/;
export function looksOnly(args: unknown): boolean {
	const raw = isRecord(args) ? args.command : undefined;
	if (typeof raw !== "string") return false;
	// 里面还套着别的命令，或 sed、awk 自己写文件：说不准
	if (/\$\(|`|\bsystem\s*\(|\/[gpI\d]*w\s+\S/.test(raw)) return false;
	// 引号里的内容不是命令
	const cmd = raw.replace(/"(?:\\.|[^"\\])*"|'[^']*'/g, "Q");
	if (SORT_WRITES.test(cmd)) return false;
	const parts = cmd
		.split(/&&|\|\||[;|\n]/)
		.map((x) => x.trim())
		.filter((x) => x && !/^(?:cd|echo|true|sort|uniq|cut|tr)\b/.test(x));
	return (
		parts.length > 0 &&
		parts.every((x) => LOOK_CMD.test(x) && !LOOK_ACTS.test(x)) &&
		!/(?:^|[^0-9&>])>{1,2}\s*(?!\/dev\/null|&)\S/.test(cmd)
	);
}

/** 等的那几件里没过的：任务自己失败，或汇总行写着没过。 */
export const failedJobs = (result: ToolResultLike) =>
	jobsOf(detailsRecord(result)).filter(
		(j) => j.status === "failed" || saysFailed(jobSay(j)),
	);

/** 对方最后说的一句；光秃秃的 FAIL、ok 不算话。 */
export const jobSay = (j: {
	errorText?: unknown;
	resultText?: unknown;
}): string =>
	lastLines(str(j.errorText) || str(j.resultText) || "", 6)
		.filter((l) => l.trim().length > 5)
		.pop() ?? "";

/** 命令自己没报错，但测试工具的汇总行写着有没过的。 */
export const saysFailed = (line: string): boolean =>
	/^\s*(?:-+ )?FAIL\b|^\s*Tests\s+\d+ failed\b/.test(line);

/** 没有任务可等时，结果是 Core 固定的英文句子：换成短句，顺带列出早先做完的。 */
export function idleWait(text: string): {
	say: string;
	jobs: { id: string; failed: boolean }[];
} | null {
	const jobs = [
		...text.matchAll(/^- (\S+) \[\w+\] (completed|failed|cancelled)/gm),
	].map((m) => ({ id: m[1] ?? "", failed: m[2] !== "completed" }));
	if (/^Wait interrupted/.test(text)) return { say: say("interrupted"), jobs };
	if (/^Nothing to wait for/.test(text))
		return {
			say: say(jobs.length > 0 ? "finishedBefore" : "nothingToWait"),
			jobs,
		};
	if (/^No (?:reply|job|service|message)\b.*\bwithin\b/.test(text))
		return { say: say("noReply"), jobs };
	return null;
}

const MCP_VERB = [
	[/^(?:search|find|query|lookup)/, "mcp.find"],
	[/^(?:list|browse)/, "mcp.list"],
	[/^(?:get|read|fetch|retrieve|describe)/, "mcp.read"],
	[/^(?:create|add|insert|new)/, "mcp.create"],
	[/^(?:update|edit|set|patch|modify)/, "mcp.update"],
	[/^(?:delete|remove|archive)/, "mcp.delete"],
	[/^(?:send|post|publish|comment)/, "mcp.send"],
] as const;
/** 没写说明的接入工具：只按名字开头那个动词写，认不出就写「调用」。 */
export const mcpVerb = (tool: string) =>
	MCP_VERB.find(([re]) => re.test(tool.toLowerCase()))?.[1];
export const mcpTitle = (tool: string): string =>
	say(mcpVerb(tool) ?? "mcp.call");

/** 参数名换成人话；不认识的照原样。 */
export const argWord = (k: string): string => named("arg", ALIAS[k] ?? k) ?? k;

/** 命令自己没报错，但它最后一行说没过。 */
export const tailFailed = (p: StepProps): boolean =>
	actOf(str(p.renderProps.args.command) ?? "") === "test" &&
	lastLines(p.job?.output || resultTextOf(p.renderProps.result), 1).some(
		saysFailed,
	);

/** 由名字算出的固定色相：没有图标时拿来区分。 */
export function hueOf(name: string): number {
	let h = 0;
	for (const c of name) h = (h * 31 + c.charCodeAt(0)) % 360;
	// 金色那一段留给思考
	return h >= 70 && h < 125 ? h + 60 : h;
}

const whereOf = (paths: readonly unknown[]): string =>
	paths
		.flatMap((x) => (str(x) ? [str(x) as string] : []))
		.slice(0, 2)
		.join(say("listSep"));

/* ------------------------------------------------------------------ 收紧 */

export type Act = "look" | "edit" | "test" | "install" | "git" | "build";
/** 一条命令从正事写起：换目录、赋值、看一眼状态这些铺垫跳过；全是铺垫就照原样 */
export function gistOf(line: string): string {
	const rest = line.replace(
		/^(?:\s*(?:\w+=(?:\$?'(?:\\.|[^'\\])*'|"(?:\\.|[^"\\])*"|[^\s;&"']*)|(?:cd|echo|sleep|mkdir|set|for)\s[^;&\n]*|git\s+(?:status|fetch)\b[^;&\n]*)\s*(?:;|&&|\n)\s*(?:do\s+)?)+/,
		"",
	);
	const gist = rest.trim().replace(/^(?:done|fi)\s*(?:&&|;)\s*/, "");
	// 循环写成好几行时，这一行剥完只剩一个 do
	return /^(?:do|then)?$/.test(gist) ? line : gist;
}

const RUNNER =
	"(?:bunx?|npx|npm|pnpm|yarn)(?:\\s+(?:run|exec|x))?\\s+(?:--\\S+\\s+)*";
const ACTS: [Act, RegExp][] = [
	[
		"test",
		new RegExp(
			`^(?:go\\s+(?:test|vet)|gofmt\\s+-l|cargo\\s+(?:test|nextest)|make\\s+(?:test|check|lint)|pytest|vitest|jest|tsc|(?:${RUNNER})(?:test|vitest|jest|playwright\\s+test|tsc|biome\\s+check(?!.*--write)|check|lint|typecheck))\\b`,
		),
	],
	[
		"build",
		new RegExp(
			`^(?:go\\s+build|cargo\\s+build|make(?:\\s+(?:build|all)|\\s*$)|vite\\s+build|\\S*gradlew|(?:${RUNNER})build)`,
		),
	],
	[
		"install",
		/^(?:(?:bun|npm|pnpm|yarn)\s+(?:i|install|add|ci)|pip3?\s+install|uv\s+(?:sync|add|pip)|(?:sudo\s+)?pacman\s+-S|(?:sudo\s+)?apt(?:-get)?\s+install|go\s+(?:get|mod\s+(?:download|tidy))|cargo\s+(?:add|fetch))\b/,
	],
	[
		"git",
		/^(?:git\s+(?:add|commit|push|pull|fetch|merge(?!-)|rebase|switch|checkout|cherry-pick|tag(?!\s+(?:--contains|-l\b|--list))|worktree|stash|reset|restore)|gh\s+(?:pr|run|release|issue)\s+(?:create|merge|ready|comment|edit|close|rerun|cancel))\b/,
	],
	[
		"edit",
		/^(?:sed\s+-i|perl\s+-\w*i|tee|mv|cp|rm|touch|patch|gofmt\s+-w|(?:bunx?|npx)\s+(?:biome|prettier)\s+.*--write)(?=\s|$)/,
	],
];
/** 不算一件事的：换目录、打印、等一等 */
const SKIP =
	/^(?:cd|echo|printf|true|false|export|set|sleep|mkdir|wait|exit|for|done|fi|read|test|\[+|break|continue)(?=\s|$)|^#|^\w+=\S*$/;
/** 顺手确认一下现场：旁边有正事时不算「又看了别的」 */
const GLANCE =
	/^(?:ls|pwd|wc|git\s+(?:status|rev-parse|ls-remote|fetch|diff\s+--(?:stat|check|name-only)|log\s+(?:-1|--oneline\s+-\d))|gofmt\s+-l)(?=\s|$)/;
/**
 * 这条命令在干什么：只认写得明明白白的程序名，而且从头到尾只干一件事才归类。
 * 又改又测、又看又跑、有认不出的程序，都不归类，用终端。
 */
export function actOf(raw: string): Act | null {
	const heredoc = /<<-?\s*['"]?(\w+)['"]?([^\n]*)\n([\s\S]*?)\n\1(?=\n|$)/g;
	const found = new Set<Act>();
	let glance = false;
	let unknown = false;
	const shell = raw.replace(heredoc, (_all, _tag, rest, body, at) => {
		const head =
			raw
				.slice(0, at)
				.split(/[\n;&]/)
				.pop() ?? "";
		if (/^\s*cat\s*>/.test(head)) found.add("edit");
		else if (
			/python|node|bun/.test(head) &&
			/open\([^)]*,\s*['"]w|write_text|writeFile|Bun\.write/.test(body) &&
			!/subprocess|os\.system|child_process/.test(body)
		)
			found.add("edit");
		else unknown = true;
		return ` HEREDOC ${rest}\n`;
	});
	const plain = shell
		.replace(/\$?"(?:\\.|[^"\\])*"|\$'(?:\\.|[^'\\])*'|'[^']*'/g, "Q")
		.replace(/\$\([^()]*\)/g, "Q")
		.replace(/\\\n/g, " ");
	for (const part of plain.split(/&&|\|\||[;\n]/)) {
		const [first = "", ...pipes] = part.split("|");
		const head = first
			.trim()
			.replace(/^(?:(?:do|then|else|if|while|until|!)\s+|[({]\s*)+/, "")
			.replace(/^(?:\w+=\S*\s+)+/, "")
			.replace(
				/^(?:timeout\s+(?:-\S+\s+)*\S+|time|nohup|env(?:\s+-u\s+\S+)*(?:\s+\w+=\S*)*)\s+/,
				"",
			)
			.replace(/^(?:\w+=\S*\s+)+/, "")
			.replace(/^git\s+(?:-[Cc]\s+\S+\s+)+/, "git ")
			.replace(/\s*[)}]$/, "");
		if (
			pipes.some((x) => /^\s*(?:ba|z)?sh\b|^\s*(?:sudo|tee|xargs)\b/.test(x)) ||
			SORT_WRITES.test(part)
		)
			unknown = true;
		if (!head || SKIP.test(head) || head.includes("HEREDOC")) continue;
		if (GLANCE.test(head)) {
			glance = true;
			continue;
		}
		const act = ACTS.find(([, re]) => re.test(head))?.[0];
		if (act) found.add(act);
		else if (
			LOOK_CMD.test(head) &&
			!LOOK_ACTS.test(head) &&
			!/(?:^|[^0-9&>])>{1,2}\s*(?!\/dev\/null|\/(?:var\/)?tmp\/|&)\S/.test(part)
		)
			found.add("look");
		else unknown = true;
	}
	if (unknown || found.size > 1) return null;
	return [...found][0] ?? (glance ? "look" : null);
}

/** 后台任务是哪一步起的：结果里带着任务号。 */
export function originOf(
	results: ReadonlyMap<string, unknown>,
	job: string,
): string | null {
	for (const [id, r] of results) {
		const a = detailsRecord(r as ToolResultLike)?.async;
		if (isRecord(a) && a.jobId === job) return id;
	}
	return null;
}

/** 不点也开着的编辑，展开后最多占几行 */
const ALONE_ROWS = 16;

/** 不点也开着的：展开后不超过十六行的编辑，不管改了几个文件。其余一律合着，等人点。 */
export function opensAlone(props: ToolRenderProps): boolean {
	if (!SETS.edit.has(props.name) || !props.result || props.result.isError)
		return false;
	const { counts, changes = [] } = toolFacts(props);
	const lines = (counts.added ?? 0) + (counts.removed ?? 0);
	if (lines === 0 || lines > ALONE_ROWS) return false;
	// 文件名那一行比代码行高，算一行半；写文件还会把全文列一遍
	const rows = changes.reduce(
		(n, c) =>
			n +
			1.5 +
			(c.diff ? tightRows(parseDiff(c.diff)).length : lines) +
			(c.op === "overwrite"
				? (str(props.args.content) ?? "").split("\n").length
				: 0),
		0,
	);
	return rows <= ALONE_ROWS;
}

/** 参数对象不会改，算过一次就记着：流式时每来一段都要重新对一遍 */
const KEYS = new WeakMap<object, string>();

/** 同一件事：同一个目录里的同一条命令（不管怎么截输出）、同样的文件、同样的参数。 */
function sameAs(name: string, args: Record<string, unknown>): string {
	let key = KEYS.get(args);
	if (key === undefined) {
		const cmd = str(args.command);
		const files = SETS.edit.has(name)
			? toolFacts({ name, args, result: undefined }).files
			: [];
		if (files.length > 0) key = `edit ${files.join()}`;
		else if (cmd) {
			const cd = /^\s*(?:cd\s+[^\s;&]+\s*(?:&&|;|\n)\s*)+/.exec(cmd)?.[0] ?? "";
			const dirs = [...cd.matchAll(/cd\s+([^\s;&]+)/g)].map((m) => m[1]);
			const bare = cmd
				.slice(cd.length)
				.replace(/\s*(?:2>&1)?\s*\|\s*(?:tail|head|grep)\b[^|]*$/, "")
				.trim();
			key = [str(args.cwd) ?? "", ...dirs, bare].join("\n");
		} else key = `${name} ${JSON.stringify({ ...args, i: undefined })}`;
		KEYS.set(args, key);
	}
	return key;
}

/** 一次编辑写了哪些行：去掉路径、标记和太短的。 */
function linesIn(args: Record<string, unknown>): Set<string> {
	const { files } = toolFacts({ name: "edit", args, result: undefined });
	const out = new Set<string>();
	const walk = (v: unknown): void => {
		if (typeof v === "string") {
			for (const line of v.split("\n")) {
				const l = line.replace(/^[+-]/, "").trim();
				if (
					l.length >= 4 &&
					!/^(?:@@|\*\*\*|---|\+\+)/.test(l) &&
					!files.some((f) => l.includes(f))
				)
					out.add(l);
			}
		} else if (Array.isArray(v)) v.forEach(walk);
		else if (isRecord(v))
			for (const [k, x] of Object.entries(v)) if (k !== "i") walk(x);
	};
	walk(args);
	return out;
}

/** 改的是同一处：没成的那次写的行，后来这次至少有一半。对不上就当是另一处。 */
function redoes(
	failed: Record<string, unknown>,
	later: Record<string, unknown>,
): boolean {
	const want = linesIn(failed);
	if (want.size === 0) return false;
	const got = linesIn(later);
	let shared = 0;
	for (const l of want) if (got.has(l)) shared++;
	return shared * 2 >= want.size;
}

/** 管道会吞掉退出码：输出末尾还写着有几项没过，就不算过了。 */
const stillFails = (result: ToolResultLike): boolean =>
	lastLines(resultTextOf(result), 6).some(
		(l) =>
			saysFailed(l) ||
			/\b[1-9]\d* (?:failed|failing|failures?|errors?)\b/i.test(l),
	);

/** 没成、但同一轮里后来同样的事做成了的那些调用。 */
export function recoveredIn(
	rounds: readonly {
		calls: readonly { id: string; name: string; args?: unknown }[];
	}[],
	resultOf: (id: string) => unknown,
): Set<string> {
	const out = new Set<string>();
	for (const { calls } of rounds) {
		const failed = new Map<
			string,
			{ id: string; args: Record<string, unknown> }[]
		>();
		for (const { id, name, args } of calls) {
			const result = resultOf(id);
			if (!isRecord(result) || !isRecord(args)) continue;
			if (result.isError !== true && failed.size === 0) continue;
			const key = sameAs(name, args);
			const before = failed.get(key) ?? [];
			if (result.isError === true) {
				failed.set(key, [...before, { id, args }]);
				continue;
			}
			if (
				before.length === 0 ||
				(args.command && stillFails(result as unknown as ToolResultLike))
			)
				continue;
			// 同一个文件也可能是改两处：写的对得上才算重来
			const rest = key.startsWith("edit ")
				? before.filter((was) => !redoes(was.args, args))
				: [];
			for (const was of before) if (!rest.includes(was)) out.add(was.id);
			if (rest.length > 0) failed.set(key, rest);
			else failed.delete(key);
		}
	}
	return out;
}
