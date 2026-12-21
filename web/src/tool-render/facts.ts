/**
 * 工具调用的结构化事实（T01 折叠行读数、T02 本轮改动回看共用）：把一次调用的参数与结果收成与渲染无关的数据——
 * 工具名、状态、目标文件、实际改动的文件与计数读数。卡片的 Summary / Meta 仍各自渲染 JSX；这里只给要做汇总的地方用。
 *
 * 目前逐工具覆盖 `edit`（含 `apply_patch`）、`write`、`bash`、`task`；其余工具只给通用的状态与空读数。
 * 派发调用（`write xd://…`、只调用了一次工具命令的 `bash`）先换成真实工具与参数，与卡片显示的一致。
 * 纯函数：同样的输入给出同样的结果，不读任何 store。
 */
import { diffStats } from "./parts";
import { baseToolName } from "./registry";
import { editOutcome, editPaths } from "./tools/edit";
import { outcomeOf, rosterOf, taskItems } from "./tools/task";
import { countLines } from "./tools/write";
import { unwrapXdevResult, xdevCardOf } from "./tools/xdev";
import type { ToolJobStatus, ToolResultLike } from "./types";
import { detailsRecord, isRecord, num, str } from "./util";

/**
 * 一次调用的状态：
 * - `running`：调用还在执行（含参数仍在流式）；
 * - `background`：调用已返回、转入后台的任务还在跑；
 * - `ok` / `error`：有了结果（后台任务以失败结束也算 `error`）；
 * - `interrupted`：被 agent 崩溃打断（宿主推断，或结果带 `details.orynInterrupted`）；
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

export interface ToolFacts {
	/** 真实工具名：去掉 `computer_` 前缀，派发调用换成被调用的工具。 */
	tool: string;
	status: ToolCallStatus;
	/** 这次调用要改的文件（取自参数，结果出来前就有；去重保序）。只读工具为空。 */
	files: string[];
	/** 结果确认已改动的文件（失败的文件不在内；移动时另含目标路径）。没有结果或只读工具为空。 */
	changed: string[];
	counts: ToolCounts;
}

/** 一组调用（如一个回合）的汇总。 */
export interface ToolFactsSummary {
	/** 调用次数。 */
	steps: number;
	running: number;
	background: number;
	failed: number;
	interrupted: number;
	pending: number;
	/** 实际改动过的文件，按首次改动的顺序去重。 */
	files: string[];
	/** 改动了文件的调用次数。 */
	edits: number;
	added: number;
	removed: number;
}

const INTENT_FIELD = "i";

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
		(isRecord(details) && details.orynInterrupted === true);
	if (input.running && !input.result) return "running";
	if (input.jobStatus === "running") return "background";
	if (interrupted) return "interrupted";
	if (input.result?.isError === true || input.jobStatus === "failed")
		return "error";
	if (input.result) return "ok";
	return input.running ? "running" : "pending";
}

function editFacts(
	args: Record<string, unknown>,
	result: ToolResultLike | undefined,
): Pick<ToolFacts, "files" | "changed" | "counts"> {
	const files = editPaths(args);
	if (!result) return { files, changed: [], counts: {} };
	const changed: string[] = [];
	let added = 0;
	let removed = 0;
	for (const e of editOutcome(args, result)) {
		if (e.isError || !e.path) continue;
		const touched = e.diff !== null || e.op !== null || e.move !== null;
		if (!touched) continue;
		changed.push(e.path);
		if (e.move) changed.push(e.move);
		if (e.diff) {
			const s = diffStats(e.diff);
			added += s.added;
			removed += s.removed;
		}
	}
	const counts: ToolCounts = changed.length > 0 ? { added, removed } : {};
	return {
		files: [...new Set([...files, ...changed])],
		changed: [...new Set(changed)],
		counts,
	};
}

function writeFacts(
	args: Record<string, unknown>,
	result: ToolResultLike | undefined,
): Pick<ToolFacts, "files" | "changed" | "counts"> {
	const path = str(args.file_path) ?? str(args.path);
	const files = path ? [path] : [];
	if (!result || result.isError || !path)
		return { files, changed: [], counts: {} };
	const d = detailsRecord(result);
	const diff = d ? str(d.diff) : null;
	if (diff) return { files, changed: files, counts: diffStats(diff) };
	const content = typeof args.content === "string" ? args.content : null;
	const overwritten = d?.overwritten === true;
	return {
		files,
		changed: files,
		counts:
			content !== null && !overwritten
				? { added: content ? countLines(content) : 0, removed: 0 }
				: {},
	};
}

function taskCounts(
	args: Record<string, unknown>,
	result: ToolResultLike | undefined,
	partial: ToolResultLike | undefined,
): ToolCounts {
	const details = detailsRecord(result ?? partial);
	const list = (v: unknown) => (Array.isArray(v) ? v.filter(isRecord) : []);
	const rows = rosterOf(list(details?.results), list(details?.progress));
	if (rows.length === 0) {
		const planned = taskItems(args).length;
		return planned > 0 ? { agents: planned, agentsDone: 0 } : {};
	}
	let done = 0;
	let failed = 0;
	let tokens = 0;
	for (const row of rows) {
		const rec = row.kind === "result" ? row.res : row.p;
		tokens += num(rec.tokens) ?? 0;
		if (row.kind !== "result") continue;
		if (outcomeOf(row.res) === "done") done++;
		else failed++;
	}
	return {
		agents: rows.length,
		agentsDone: done,
		agentsFailed: failed,
		...(tokens > 0 ? { tokens } : {}),
	};
}

/** 一次调用的结构化事实。 */
export function toolFacts(input: ToolCallInput): ToolFacts {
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
	switch (tool) {
		case "edit":
		case "apply_patch":
			return { tool, status, ...editFacts(args, result) };
		case "write":
			return { tool, status, ...writeFacts(args, result) };
		case "bash": {
			const code = num(detailsRecord(result)?.exitCode);
			return {
				tool,
				status,
				files: [],
				changed: [],
				counts: code === null ? {} : { exitCode: code },
			};
		}
		case "task":
			return {
				tool,
				status,
				files: [],
				changed: [],
				counts: taskCounts(args, result, unwrap(input.partialResult)),
			};
		default:
			return { tool, status, files: [], changed: [], counts: {} };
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
		else if (f.status === "background") sum.background++;
		else if (f.status === "error") sum.failed++;
		else if (f.status === "interrupted") sum.interrupted++;
		else if (f.status === "pending") sum.pending++;
		if (f.changed.length > 0) sum.edits++;
		for (const p of f.changed)
			if (!seen.has(p)) {
				seen.add(p);
				sum.files.push(p);
			}
		sum.added += f.counts.added ?? 0;
		sum.removed += f.counts.removed ?? 0;
	}
	return sum;
}
