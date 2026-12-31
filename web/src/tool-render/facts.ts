/**
 * 工具调用的结构化事实（T01 折叠行读数、T02 本轮改动回看共用）：把一次调用的参数与结果收成与渲染无关的数据——
 * 工具名、状态、目标文件、实际改动的文件与计数读数。卡片的 Summary / Meta 仍各自渲染 JSX；这里只给要做汇总的地方用。
 *
 * 目前逐工具覆盖 `edit`（含 `apply_patch`）、`write`、`bash`、`task`；其余工具只给通用的状态与空读数。
 * edit / write 另给逐文件的改动（`changes`：路径、操作、diff、首个改动行），供 `lib/run-changes.ts` 按回合聚合。
 * 「调用是否失败」（`status`）与「文件是否实际改动」（`changed` / `changes`）分开算：Core 对部分操作被拒、
 * 其余已落地的编辑返回 `isError: true`，这时 `status` 为 `error`，已落地的文件仍在 `changes` 里（带 `rejected`）。
 * 派发调用（`write xd://…`、只调用了一次工具命令的 `bash`）先换成真实工具与参数，与卡片显示的一致。
 * 纯函数：同样的输入给出同样的结果，不读任何 store。
 */
import { asyncFrameOf } from "../lib/async-jobs";
import { diffStats } from "./parts";
import { baseToolName } from "./registry";
import { editOutcome, editPaths, landed } from "./tools/edit";
import { rosterCounts, rosterOf, taskItems } from "./tools/task";
import { countLines } from "./tools/write";
import { unwrapXdevResult, xdevCardOf } from "./tools/xdev";
import type { ToolJobStatus, ToolResultLike } from "./types";
import {
	askEndedBy,
	detailsRecord,
	isAbortedResult,
	isRecord,
	num,
	splitPathSel,
	str,
} from "./util";

/**
 * 一次调用的状态：
 * - `running`：调用还在执行（含参数仍在流式）；
 * - `background`：调用已返回、转入后台的任务还在跑；
 * - `ok` / `error`：有了结果（后台任务以失败结束也算 `error`）；
 * - `interrupted`：主人按了中断（`isAbortedResult`），或被 agent 崩溃打断（宿主推断，或结果带 `details.orynInterrupted`）；
 * - `pending`：没有结果、也不在跑（历史里悬挂的调用）。
 */
export type ToolCallStatus =
	| "running"
	| "background"
	| "ok"
	| "error"
	| "interrupted"
	| "pending";

/** `toolFacts` 的输入：与 `ToolView` 拿到的同一组数据。 */
export interface ToolCallInput {
	/** 改动的路径照结果里写的给，不换成参数里的写法（那是给人看的，几个仓库有同名文件时会认错）。 */
	rawPaths?: boolean;
	/** 线路上的工具名（可带 `computer_` 前缀）。 */
	name: string;
	/** 调用参数（可带意图字段 `i`）。 */
	args?: unknown;
	result?: ToolResultLike;
	/** 运行中的部分结果（派发调用据此认出真实工具）。 */
	partialResult?: ToolResultLike;
	running?: boolean;
	/** 宿主推断的崩溃中断（没有结果、不在跑、后面已有崩溃提示）。 */
	interrupted?: boolean;
	/** 转入后台的任务此刻的状态（宿主合成，见 `ToolJobMark`）。 */
	jobStatus?: ToolJobStatus;
	/** 这次调用转入后台的任务里还在跑的、已失败的个数（一次 `task` 可派出多个子 agent）。 */
	jobsRunning?: number;
	jobsFailed?: number;
}

/** 计数类读数；只出现这次调用有意义的项。 */
export interface ToolCounts {
	/** 改动新增 / 删除的行数（edit、write）。 */
	added?: number;
	removed?: number;
	/** 命令退出码（bash）。 */
	exitCode?: number;
	/** 子 agent 总数、完成数、未成功数（失败 / 中止 / 合并失败）与累计 token（task）。 */
	agents?: number;
	agentsDone?: number;
	agentsFailed?: number;
	tokens?: number;
}

/**
 * 一次调用对一个文件的一次改动（T02 本轮改动回看）。只含结果确认实际改动了的文件（含部分操作被拒、其余已落地的）；
 * 整个文件没改成的（逐文件失败、操作全被拒）不在其中。
 */
export interface ToolFileChange {
	/** 改动后的路径（移动时为目标路径），写法与 `ToolFacts.changed` 一致。 */
	path: string;
	/** 移动前的路径（只有移动时才有；取自 Core 的 `sourcePath`）。 */
	from?: string;
	/** 这个文件里被拒绝的操作说明（部分成功：diff 是已落地的那部分）。 */
	rejected?: string;
	/**
	 * 操作：edit 取结果里的 `op`（`create` / `delete` / `update` …，没写时为 null）；
	 * write 为 `create`（新建）或 `overwrite`（覆盖已有文件）。
	 */
	op: string | null;
	/** 工具记录的 diff（Core 的带行号格式）；没有时为 null（如新建文件的 write）。 */
	diff: string | null;
	/** 新建文件的 write 写入的全文：没有 diff 时据此显示新增的内容。 */
	content?: string;
	/** 第一处改动所在的新文件行号（从 1 起）。 */
	firstChangedLine: number | null;
}

export interface ToolFacts {
	/** 真实工具名：去掉 `computer_` 前缀，派发调用换成被调用的工具。 */
	tool: string;
	status: ToolCallStatus;
	/** 还在后台跑的任务个数（`background` 时才有）。 */
	jobsRunning?: number;
	/** 这次调用要改的文件（取自参数，结果出来前就有；去重保序）。只读工具为空。 */
	files: string[];
	/**
	 * 结果确认已改动的文件（失败的文件不在内，部分操作被拒但已落地的在内；移动时原路径与目标路径都在）。
	 * 与调用状态无关：调用 `error` 时也可能有。没有结果或只读工具为空。
	 */
	changed: string[];
	counts: ToolCounts;
	/** 逐文件的改动，按结果里的顺序；只有 edit / write 确认改动了文件时才有。 */
	changes?: ToolFileChange[];
	/** 转入后台、还不知道结局的命令（任务被取消，或分享页这类看不到任务状态的地方）：`ok` 只说明启动了。 */
	unsettled?: true;
	/** 应用了暂存的改动（`resolve`）：写过文件，但结果没有逐文件记录，不进 `changed`。 */
	applied?: true;
	/** agent 给这次调用写的意图（参数 `i`）；旧记录没有。 */
	intent?: string;
	/** 命令原文（bash）。 */
	command?: string;
	/** 读的文件（read，去掉行号选择器；网址与内部地址不算）。 */
	read?: string;
}

/** 一组调用（如一个回合）的汇总。 */
export interface ToolFactsSummary {
	/** 调用次数。 */
	steps: number;
	running: number;
	/** 在后台跑的任务个数（按任务计，不按调用计）。 */
	background: number;
	/** 失败的调用次数；失败的是子 agent 时不算在这里，记在 `agentsFailed`。 */
	failed: number;
	/** 未成功的子 agent 个数。 */
	agentsFailed: number;
	interrupted: number;
	pending: number;
	/** 实际改动过的文件（移动只记目标路径，与本轮改动芯片同一口径），按首次改动的顺序去重。 */
	files: string[];
	/** 改动了文件的调用次数。 */
	edits: number;
	added: number;
	removed: number;
}

const INTENT_FIELD = "i";
const URI_PATH_RE = /^[A-Za-z][A-Za-z0-9+.-]*:\/\//;

function isWorkspacePath(path: string): boolean {
	return !URI_PATH_RE.test(path);
}

function argsRecord(raw: unknown): Record<string, unknown> {
	if (!isRecord(raw)) return {};
	if (!(INTENT_FIELD in raw)) return raw;
	const out: Record<string, unknown> = {};
	for (const k in raw) if (k !== INTENT_FIELD) out[k] = raw[k];
	return out;
}

/** 状态判定与工具卡头部一致（`ToolView` 的 `ToolCardChrome`）。 */
export function toolCallStatus(input: ToolCallInput): ToolCallStatus {
	const details = input.result?.details;
	const interrupted =
		input.interrupted === true ||
		(isRecord(details) && details.orynInterrupted === true) ||
		isAbortedResult(input.result);
	if (input.running && !input.result) return "running";
	if (input.jobStatus === "running") return "background";
	if (interrupted) return "interrupted";
	if (askEndedBy(input.result) === "owner") return "ok";
	if (input.result?.isError === true || input.jobStatus === "failed")
		return "error";
	if (input.result) return "ok";
	return input.running ? "running" : "pending";
}

function editFacts(
	args: Record<string, unknown>,
	result: ToolResultLike | undefined,
): Pick<ToolFacts, "files" | "changed" | "counts" | "changes"> {
	const files = editPaths(args).filter(isWorkspacePath);
	if (!result) return { files, changed: [], counts: {} };
	const changed: string[] = [];
	const changes: ToolFileChange[] = [];
	let added = 0;
	let removed = 0;
	for (const e of editOutcome(args, result)) {
		if (e.isError || !e.path) continue;
		if (!landed(e)) continue;
		const to = e.move ?? e.path;
		// Core：`path` / `move` 都是目标、原路径在 `sourcePath`；旧形状 `path` 是原路径
		const from =
			e.sourcePath ?? (e.move !== null && e.move !== e.path ? e.path : null);
		if (!isWorkspacePath(to)) continue;
		if (from && isWorkspacePath(from)) changed.push(from);
		changed.push(to);
		changes.push({
			path: to,
			...(from ? { from } : {}),
			...(e.rejected ? { rejected: e.rejected } : {}),
			op: e.op,
			diff: e.diff || null,
			firstChangedLine: e.firstChangedLine,
		});
		if (e.diff) {
			const s = diffStats(e.diff);
			added += s.added;
			removed += s.removed;
		}
	}
	if (changed.length === 0)
		return { files: [...new Set(files)], changed: [], counts: {} };
	return {
		files: [...new Set([...files, ...changed])],
		changed: [...new Set(changed)],
		counts: { added, removed },
		changes,
	};
}

function writeFacts(
	args: Record<string, unknown>,
	result: ToolResultLike | undefined,
): Pick<ToolFacts, "files" | "changed" | "counts" | "changes"> {
	const path = str(args.file_path) ?? str(args.path);
	const files = path && isWorkspacePath(path) ? [path] : [];
	if (!result || result.isError || !path || !isWorkspacePath(path))
		return { files, changed: [], counts: {} };
	const d = detailsRecord(result);
	const diff = (d ? str(d.diff) : null) || null;
	const overwritten = d?.overwritten === true;
	const content = typeof args.content === "string" ? args.content : null;
	const changes: ToolFileChange[] = [
		{
			path,
			op: overwritten ? "overwrite" : "create",
			...(!diff && !overwritten && content !== null ? { content } : {}),
			diff,
			firstChangedLine: d ? num(d.firstChangedLine) : null,
		},
	];
	if (diff) return { files, changed: files, counts: diffStats(diff), changes };
	return {
		files,
		changed: files,
		counts:
			content !== null && !overwritten
				? { added: content ? countLines(content) : 0, removed: 0 }
				: {},
		changes,
	};
}

function taskCounts(
	args: Record<string, unknown>,
	result: ToolResultLike | undefined,
	partial: ToolResultLike | undefined,
	jobsFailed: number,
): ToolCounts {
	const details = detailsRecord(result ?? partial);
	const list = (v: unknown) => (Array.isArray(v) ? v.filter(isRecord) : []);
	const rows = rosterOf(list(details?.results), list(details?.progress));
	if (rows.length === 0) {
		const planned = taskItems(args).length;
		return {
			...(planned > 0 ? { agents: planned, agentsDone: 0 } : {}),
			...(jobsFailed > 0 ? { agentsFailed: jobsFailed } : {}),
		};
	}
	const { done, failed } = rosterCounts(rows);
	// 任务列表里失败的后台子 agent，减去名册已经记下的（后台的只在进度行里，阻塞的在结果行里）
	const recorded = rows.filter(
		(row) => row.kind === "progress" && row.p.status === "failed",
	).length;
	const late = Math.max(0, jobsFailed - recorded);
	let tokens = 0;
	for (const row of rows)
		tokens += num((row.kind === "result" ? row.res : row.p).tokens) ?? 0;
	return {
		agents: rows.length,
		agentsDone: done,
		agentsFailed: failed + late,
		...(tokens > 0 ? { tokens } : {}),
	};
}

/** 一次调用的结构化事实。 */
export function toolFacts(input: ToolCallInput): ToolFacts {
	const facts = factsOf(input);
	const raw = isRecord(input.args) ? input.args[INTENT_FIELD] : undefined;
	const intent = typeof raw === "string" ? raw.trim() : "";
	return intent ? { ...facts, intent } : facts;
}

function factsOf(input: ToolCallInput): ToolFacts {
	const outer = argsRecord(input.args);
	const xdev = xdevCardOf({
		name: input.name,
		args: outer,
		result: input.result,
		partialResult: input.partialResult,
	});
	const tool = baseToolName(xdev?.tool ?? input.name);
	const args = xdev?.args ?? outer;
	const unwrap = (r: ToolResultLike | undefined) =>
		xdev?.unwrap ? unwrapXdevResult(r) : r;
	const result = unwrap(input.result);
	const status = toolCallStatus(input);
	// 中断的结果是宿主补的（`orynInterrupted`），不能证明文件改动了
	const landed = status === "interrupted" ? undefined : result;
	const background =
		status === "background" && input.jobsRunning
			? { jobsRunning: input.jobsRunning }
			: undefined;
	switch (tool) {
		case "edit":
		case "apply_patch":
			return {
				tool,
				status,
				...editFacts(input.rawPaths ? {} : args, landed),
			};
		case "write":
			return { tool, status, ...writeFacts(args, landed) };
		case "read": {
			const { path } = splitPathSel(str(args.path) ?? "");
			return {
				tool,
				status,
				files: [],
				changed: [],
				counts: {},
				...(path && !path.includes("://") ? { read: path } : {}),
			};
		}
		case "bash": {
			const code = num(detailsRecord(result)?.exitCode);
			const command = str(args.command);
			const frame = asyncFrameOf(result?.details);
			return {
				tool,
				status,
				...(command ? { command } : {}),
				...(frame &&
				frame.state !== "completed" &&
				input.jobStatus !== "completed"
					? { unsettled: true }
					: {}),
				...background,
				files: [],
				changed: [],
				counts: code === null ? {} : { exitCode: code },
			};
		}
		case "resolve":
			return {
				tool,
				status,
				files: [],
				changed: [],
				counts: {},
				...(status === "ok" && detailsRecord(result)?.action === "apply"
					? { applied: true }
					: {}),
			};
		case "task": {
			// 结果停在转入后台那一刻：后台子 agent 的结局不全在名册里，另看任务列表
			const counts = taskCounts(
				args,
				result,
				unwrap(input.partialResult),
				asyncFrameOf(result?.details)?.state === "running"
					? (input.jobsFailed ?? 0)
					: 0,
			);
			return { tool, status, ...background, files: [], changed: [], counts };
		}
		default:
			return {
				tool,
				status,
				...background,
				files: [],
				changed: [],
				counts: {},
			};
	}
}

/** 汇总一组调用：各状态的次数、去重的改动文件与行数。 */
export function summarizeToolFacts(
	facts: readonly ToolFacts[],
): ToolFactsSummary {
	const sum: ToolFactsSummary = {
		steps: facts.length,
		running: 0,
		background: 0,
		failed: 0,
		agentsFailed: 0,
		interrupted: 0,
		pending: 0,
		files: [],
		edits: 0,
		added: 0,
		removed: 0,
	};
	const seen = new Set<string>();
	for (const f of facts) {
		if (f.status === "running") sum.running++;
		else if (f.status === "background") sum.background += f.jobsRunning ?? 1;
		else if (f.status === "error" && !f.counts.agentsFailed) sum.failed++;
		else if (f.status === "interrupted") sum.interrupted++;
		else if (f.status === "pending") sum.pending++;
		// 被中断的调用只记一次「中断」，里面没跑完的子 agent 不再算失败
		if (f.status !== "interrupted")
			sum.agentsFailed += f.counts.agentsFailed ?? 0;
		if (f.changed.length > 0) sum.edits++;
		for (const p of f.changes?.map((c) => c.path) ?? f.changed)
			if (!seen.has(p)) {
				seen.add(p);
				sum.files.push(p);
			}
		sum.added += f.counts.added ?? 0;
		sum.removed += f.counts.removed ?? 0;
	}
	return sum;
}
