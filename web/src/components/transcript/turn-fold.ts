/**
 * 整轮折叠（T01）：已结束的回合把过程（思考、工具卡、中途说明）收成回合头下的一行，只留说完的答复；
 * 进行中的回合只展开最近几行，更早的过程收进同一行。纯函数：只看显示行，不读 store。
 *
 * 不随折叠收起的内容：用户消息与回合外的行（提示、分隔、自定义消息……本来就不是 agent 行）、视图（render_ui /
 * render_html）、提问表单（ask）、生成的图片与录屏（generate_image、`media-work.ts` 与助手消息里的图片块）、没恢复的出错 /
 * 中止提示、回合用量脚注。后台任务结束会在同一回合里再唤醒 agent，所以一个回合可以有几段说完的答复，每段都留着。
 * 失败、待确认、后台任务的标记由折叠行自己汇总显示（见 TurnFoldLine）。
 */
import { isSkillPromptCustomMessage } from "../../lib/custom-messages";
import { HEALTH_CARD_TOOL } from "../../lib/health-card";
import { VIEW_TOOL_HTML, VIEW_TOOL_UI } from "../../lib/view/spec";
import type { JsonRecord } from "../../state/message-builder";
import { isRecord } from "../../tool-render/util";
import type { BubbleRow } from "./bubble-rows";
import { isAutoMessage } from "./mainline";

/** 进行中的回合保持展开的最近 agent 行数（当前这条消息与上一批工具调用）。 */
export const LIVE_TAIL_ROWS = 2;

/** 折叠时仍然显示的工具：视图、健康卡片、提问表单、生成的图片。 */
const KEEP_TOOLS: Readonly<Record<string, true>> = {
	[VIEW_TOOL_UI]: true,
	[VIEW_TOOL_HTML]: true,
	[HEALTH_CARD_TOOL]: true,
	ask: true,
	generate_image: true,
};

function keepTool(name: string): boolean {
	return Object.hasOwn(KEEP_TOOLS, name);
}

/** 属于 agent 回合的行：助手消息与独立的运行中工具卡。 */
export function isAgentRow(item: BubbleRow | undefined): boolean {
	if (!item) return false;
	if (item.kind === "tool") return true;
	return item.kind === "message" && item.message.role === "assistant";
}

/** 回合里的一次工具调用（折叠行据此汇总读数）。 */
export interface FoldCall {
	id: string;
	name: string;
	/** toolCall 块里的参数；还没并入助手消息的运行中工具没有（由宿主从在途工具补上）。 */
	args?: unknown;
}

export interface TurnFold {
	/** 折叠行挂在这一行（回合首行）的回合头下面。 */
	start: number;
	/** 回合最后一条 agent 行。 */
	end: number;
	/** 开合状态的键：回合首行的行键。 */
	key: string;
	/** 回合还在进行（线程工作中的最后一个回合）。 */
	live: boolean;
	/** 整个回合的工具调用（含不随折叠收起的）。 */
	calls: FoldCall[];
	/** 收起时整行不画的行。 */
	hidden: number[];
	/** 收起时只画保留块的行 → 只含保留块的消息（回合首行没有保留块时是空消息：行里只剩回合头与折叠行）。 */
	trimmed: Map<number, JsonRecord>;
	/** 回合开始时刻：回合前那条用户消息的时间，没有时取第一条助手消息的时间。 */
	startedAt?: number;
	/** 已结束回合的结束时刻：最后一条助手消息流式结束的时间。 */
	endedAt?: number;
}

/** 说完的一段：不是为了调用工具而停下。被断开、截断或中止的正文也是主人正在读的答复。 */
const ANSWER_STOPS: Readonly<Record<string, true>> = {
	stop: true,
	length: true,
	error: true,
	aborted: true,
};

function isAnswer(message: JsonRecord): boolean {
	return (
		Object.hasOwn(ANSWER_STOPS, String(message.stopReason)) && hasText(message)
	);
}

/** 折叠时要另外看结果才知道的事（由 Transcript 给出）。 */
export interface FoldHints {
	/** 这次调用的结果是成果（见 `media-work.ts`）：卡片不收 */
	isWork?(call: FoldCall): boolean;
	/** 已自动恢复的失败（见 `retry-errors.ts`）：提示算过程，随折叠收起 */
	recovered?: ReadonlySet<number>;
}

function hasText(message: JsonRecord): boolean {
	return (
		Array.isArray(message.content) &&
		message.content.some(
			(b) =>
				isRecord(b) &&
				b.type === "text" &&
				typeof b.text === "string" &&
				b.text.trim() !== "",
		)
	);
}

/** 收起时的消息：只留保留块；结果对同一消息对象稳定（行的 memo 不被打破），保留的块变多或失败恢复了才换。 */
const trimCache = new WeakMap<JsonRecord, JsonRecord>();
function trimMessage(
	message: JsonRecord,
	recovered: boolean,
	keepCall: (call: FoldCall) => boolean,
): JsonRecord {
	const content = (
		Array.isArray(message.content) ? message.content : []
	).filter(
		(b) =>
			isRecord(b) &&
			(b.type === "image" || (b.type === "toolCall" && keepCall(callOf(b)))),
	);
	const stopReason = recovered ? undefined : message.stopReason;
	const hit = trimCache.get(message);
	if (
		hit &&
		hit.stopReason === stopReason &&
		(hit.content as unknown[]).length === content.length
	)
		return hit;
	const out = { ...message, content, stopReason };
	trimCache.set(message, out);
	return out;
}

function callOf(b: JsonRecord): FoldCall {
	return {
		id: typeof b.id === "string" ? b.id : "",
		name: typeof b.name === "string" ? b.name : "tool",
		args: b.arguments,
	};
}

function stamp(v: unknown): number | undefined {
	return typeof v === "number" && Number.isFinite(v) ? v : undefined;
}

/** 消息流式结束的时间：Core 在 message_end 打的 `completedAt`，旧会话退回开始时间 + 耗时。 */
function messageEnd(message: JsonRecord): number | undefined {
	const done = stamp(message.completedAt);
	if (done !== undefined) return done;
	const at = stamp(message.timestamp);
	const dur = stamp(message.duration);
	return at !== undefined && dur !== undefined ? at + dur : at;
}

/**
 * 按回合首行（`starts`）切出各回合，给出折叠方案。只折有工具调用的回合；进行中的回合只在最近
 * `LIVE_TAIL_ROWS` 行之前还有内容时才折。
 */
export function foldTurns(
	rows: readonly BubbleRow[],
	starts: ReadonlySet<number>,
	liveStart: number | undefined,
	rowKey: (row: BubbleRow) => string,
	{ isWork, recovered }: FoldHints = {},
): TurnFold[] {
	const keepCall = (call: FoldCall) =>
		keepTool(call.name) || isWork?.(call) === true;
	const order = [...starts].sort((a, b) => a - b);
	const folds: TurnFold[] = [];
	order.forEach((start, k) => {
		const next = order[k + 1] ?? rows.length;
		const agent: number[] = [];
		const calls: FoldCall[] = [];
		for (let i = start; i < next; i++) {
			const row = rows[i];
			if (!row || !isAgentRow(row)) continue;
			agent.push(i);
			if (row.kind === "tool")
				calls.push({ id: row.toolCallId, name: row.toolName });
			else if (row.kind === "message" && Array.isArray(row.message.content))
				for (const b of row.message.content)
					if (isRecord(b) && b.type === "toolCall" && typeof b.id === "string")
						calls.push(callOf(b));
		}
		if (calls.length === 0) return;
		const live = start === liveStart;
		const last = agent[agent.length - 1] as number;
		const tail = rows[last];
		// 进行中：最近几行保持展开；已结束：最后一条带正文的助手消息是答复。说完的答复不论在哪都保持原样
		const folded = (
			live
				? agent.slice(0, Math.max(0, agent.length - LIVE_TAIL_ROWS))
				: tail?.kind === "message" && hasText(tail.message)
					? agent.slice(0, -1)
					: agent
		).filter((i) => {
			const row = rows[i];
			return row?.kind !== "message" || !isAnswer(row.message);
		});
		if (folded.length === 0) return;
		const hidden: number[] = [];
		const trimmed = new Map<number, JsonRecord>();
		for (const i of folded) {
			const row = rows[i];
			if (row?.kind === "tool") {
				if (
					!keepCall({ id: row.toolCallId, name: row.toolName }) &&
					i !== start
				)
					hidden.push(i);
				continue;
			}
			if (row?.kind !== "message") continue;
			const message = trimMessage(
				row.message,
				recovered?.has(i) === true,
				keepCall,
			);
			const stop = message.stopReason;
			// 回合首行要承载折叠行；末行带用量脚注；没恢复的出错 / 中止的提示不收
			const shell =
				i === start || i === last || stop === "error" || stop === "aborted";
			if (shell || (message.content as unknown[]).length > 0)
				trimmed.set(i, message);
			else hidden.push(i);
		}
		let startedAt: number | undefined;
		for (let i = start - 1; i >= 0; i--) {
			const row = rows[i];
			if (row?.kind === "message" && row.message.role === "user") {
				startedAt = stamp(row.message.timestamp);
				break;
			}
			if (isAgentRow(row) || row?.kind === "session_divider") break;
		}
		if (startedAt === undefined) {
			const first = rows[start];
			if (first?.kind === "message") startedAt = stamp(first.message.timestamp);
		}
		let endedAt: number | undefined;
		if (!live)
			for (let j = agent.length - 1; j >= 0 && endedAt === undefined; j--) {
				const row = rows[agent[j] as number];
				if (row?.kind === "message") endedAt = messageEnd(row.message);
			}
		folds.push({
			start,
			end: last,
			key: rowKey(rows[start] as BubbleRow),
			live,
			calls,
			hidden,
			trimmed,
			startedAt,
			endedAt,
		});
	});
	return folds;
}

/** 线程里最新一个已结束回合（T16「复制 / 重新生成」挂在它的脚注上）。 */
export interface LatestTurn {
	/** 带脚注的那一行（回合最后一条助手消息）。 */
	index: number;
	/** 回合前主人亲手发的那条用户消息：重新生成时回到它之前重发。回合不是由主人消息开始的（自动消息、技能）时没有。 */
	userEntryId?: string;
	/** 回合以出错结束：重新生成改为重试这一轮。 */
	failed: boolean;
}

/**
 * 最新的已结束回合：最后一个带脚注的行，其后不再有 agent 行与用户消息。`footers` 是各回合脚注所在的行。
 */
export function latestTurnOf(
	rows: readonly BubbleRow[],
	footers: ReadonlyMap<number, unknown>,
): LatestTurn | undefined {
	let index = -1;
	for (const i of footers.keys()) if (i > index) index = i;
	if (index < 0) return undefined;
	for (let i = index + 1; i < rows.length; i++) {
		const row = rows[i];
		if (isAgentRow(row)) return undefined;
		if (row?.kind === "message" && row.message.role === "user")
			return undefined;
	}
	const tail = rows[index];
	if (tail?.kind !== "message") return undefined;
	let userEntryId: string | undefined;
	for (let i = index - 1; i >= 0; i--) {
		const row = rows[i];
		// 与 layoutTurns 同样的回合边界：会话分隔、技能开启的回合没有可重发的用户消息
		if (
			row?.kind === "session_divider" ||
			(row?.kind === "custom_message" &&
				isSkillPromptCustomMessage(row.entry)) ||
			(row?.kind === "message" &&
				row.message.role === "custom" &&
				isSkillPromptCustomMessage(row.message))
		)
			break;
		if (row?.kind !== "message" || row.message.role !== "user") continue;
		if (!isAutoMessage(row)) userEntryId = row.entryId;
		break;
	}
	return {
		index,
		...(userEntryId ? { userEntryId } : {}),
		failed: tail.message.stopReason === "error",
	};
}
