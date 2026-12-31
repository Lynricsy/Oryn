/**
 * 整轮折叠（T01）：已结束的回合把过程（思考、工具卡、中途说明，以及插在其间的后台通知、压缩记录、顾问消息、标题变更）
 * 收成回合头下的一行，只留说完的答复；进行中的回合只展开当前这一批工具卡，更早的过程收进同一行。
 * 点开以后怎么按段看见 `fold-segments.ts`。纯函数：只看显示行，不读 store。
 *
 * 后台任务结束会在同一回合里再唤醒 agent，所以一个回合可以有几段说完的答复，每段都留着。
 *
 * 不随折叠收起的内容：用户消息、视图（render_ui / render_html）、提问表单（ask：还没作答的，和主人答过的）、生成的图片与录屏
 * （generate_image、`media-work.ts` 与助手消息里的图片块）、没恢复的出错 / 中止提示、回合用量脚注，以及不在 `isProcessRow` 之列的行
 * （崩溃提示、协调者停止、清空上下文……）。答复之后才到的通知也留着：后面没有答复交代它。
 * 失败、待确认、后台任务、顾问阻断的标记由折叠行自己汇总显示（见 TurnFoldLine）。
 */
import { ANSWER_STOPS, turnAnswers } from "../../lib/answers";
import { ASYNC_RESULT_TYPE, JOB_EVENT_TYPES } from "../../lib/async-jobs";
import { CHARACTER_CARD_TOOLS } from "../../lib/character-tools";
import {
	ADVISOR_MESSAGE_TYPE,
	IRC_CUSTOM_TYPES,
	isSkillPromptCustomMessage,
	LSP_LATE_DIAGNOSTIC_MESSAGE_TYPE,
	parseAdvisorMessage,
} from "../../lib/custom-messages";
import { HEALTH_CARD_TOOL } from "../../lib/health-card";
import { VIEW_TOOL_HTML, VIEW_TOOL_UI } from "../../lib/view/spec";
import type { JsonRecord } from "../../state/message-builder";
import { isRecord, isResultImage } from "../../tool-render/util";
import { CHECK_ROW } from "../review/check-rows";
import type { BubbleRow } from "./bubble-rows";
import {
	type FoldSegment,
	keepSegments,
	noteOf,
	segmentsOf,
} from "./fold-segments";
import { isAutoMessage } from "./mainline";
import { isProse } from "./thinking-presentation";

/** 折叠时仍然显示的工具：视图、健康卡片、制作角色的卡片、生成的图片。 */
const KEEP_TOOLS: Readonly<Record<string, true>> = {
	[VIEW_TOOL_UI]: true,
	[VIEW_TOOL_HTML]: true,
	[HEALTH_CARD_TOOL]: true,
	...Object.fromEntries(CHARACTER_CARD_TOOLS.map((name) => [name, true])),
	generate_image: true,
};

/** 调用是否已有结果。 */
type HasResult = (toolCallId: string) => boolean;

/** 提问留在外面：还等着主人的要作答，答过的主人会回来看当时问了什么；没得到回答就结束的与普通工具一样收起。 */
function keepTool(
	name: string,
	id: string,
	{ hasResult, answered }: FoldHints,
): boolean {
	return name === "ask"
		? !hasResult(id) || answered?.(id) === true
		: Object.hasOwn(KEEP_TOOLS, name);
}

/** 插在回合过程里的 Core 消息：后台任务事件、顾问、迟到的诊断、agent 之间的来信。 */
const PROCESS_MESSAGES: ReadonlySet<unknown> = new Set([
	...JOB_EVENT_TYPES,
	...Object.keys(IRC_CUSTOM_TYPES),
	ADVISOR_MESSAGE_TYPE,
	LSP_LATE_DIAGNOSTIC_MESSAGE_TYPE,
]);

/** 自定义消息的负载：落盘的条目，或还在途的 role=custom 消息。 */
export function customOf(row: BubbleRow | undefined): JsonRecord | undefined {
	if (row?.kind === "custom_message") return row.entry;
	return row?.kind === "message" && row.message.role === "custom"
		? row.message
		: undefined;
}

function isTitleRow(row: BubbleRow): boolean {
	return row.kind === "meta" && row.entry.type === "title_change";
}

/** 不是 agent 行、但属于过程的行：夹在过程中间时随折叠收起。 */
function isProcessRow(row: BubbleRow): boolean {
	if (row.kind === "compaction") return true;
	if (row.kind === "notice")
		return (
			row.notice.kind === "irc_message" || row.notice.kind === "compaction_done"
		);
	if (row.kind === "meta")
		return (
			isTitleRow(row) ||
			row.entry.type === "mode_change" ||
			row.entry.type === "ttsr_injection"
		);
	const custom = customOf(row);
	// 后台任务的图片只附在交付消息上，不在工具卡的最后一帧里。
	if (
		custom?.customType === ASYNC_RESULT_TYPE &&
		Array.isArray(custom.content) &&
		custom.content.some(isResultImage)
	)
		return false;
	return PROCESS_MESSAGES.has(custom?.customType);
}

/** 换人查的一遍检查。 */
export function isCheckRow(row: BubbleRow | undefined): boolean {
	return customOf(row)?.customType === CHECK_ROW;
}

/** 会话分隔、换人查与技能开场：其后的 agent 行另起一个回合（用户消息之外的回合边界）。 */
export function isTurnBreak(row: BubbleRow | undefined): boolean {
	if (row?.kind === "session_divider" || isCheckRow(row)) return true;
	const custom = customOf(row);
	return custom !== undefined && isSkillPromptCustomMessage(custom);
}

/** 顾问消息里「阻断」的条数。转录每次变化都会重算折叠，解析结果按消息对象记住。 */
const blockerCache = new WeakMap<JsonRecord, number>();
function blockersIn(row: BubbleRow): number {
	const message = customOf(row);
	if (message?.customType !== ADVISOR_MESSAGE_TYPE) return 0;
	let count = blockerCache.get(message);
	if (count === undefined) {
		count =
			parseAdvisorMessage(message)?.counts.find((c) => c.rank === "blocker")
				?.count ?? 0;
		blockerCache.set(message, count);
	}
	return count;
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
	/** 已经有一段说完的答复：回合又动起来时改动卡仍留在它下面。 */
	settled: boolean;
	/** 整个回合的工具调用（含不随折叠收起的）。 */
	calls: FoldCall[];
	/** 收起时整行不画的行。 */
	hidden: number[];
	/** 收起时只画保留块的行 → 只含保留块的消息（回合首行没有保留块时是空消息：行里只剩回合头与折叠行）。 */
	trimmed: Map<number, JsonRecord>;
	/** 收起的过程分成的段；说完的答复不在里面。点开或进行中才用得到，第一次要时才算。 */
	segments: () => FoldSegment<FoldCall>[];
	/** 最近一段说完的答复所在的行（进行中的回合），没有时是 -1：它之前的过程不再列出来，不把正在读的答复推走。 */
	settledAt: number;
	/** 最后一条说完的答复是回合的末行（已结束的回合）：过程都在它上面。 */
	answered: boolean;
	/** 收起的顾问消息里「阻断」的条数。 */
	blockers: number;
	/** 顾问提醒之后的补充：答复所在的行 → 它与上一段答复之间收起的顾问消息所在的行。 */
	followUps: Map<number, number[]>;
	/** 回合开始时刻：回合前那条用户消息的时间，没有时取第一条助手消息的时间。 */
	startedAt?: number;
	/** 已结束回合的结束时刻：最后一条助手消息流式结束的时间。 */
	endedAt?: number;
}

function hasText(message: JsonRecord): boolean {
	return Array.isArray(message.content) && message.content.some(isProse);
}

function isAnswer(message: JsonRecord): boolean {
	return (
		Object.hasOwn(ANSWER_STOPS, String(message.stopReason)) && hasText(message)
	);
}

/** 要另外看结果才知道的事（由 Transcript 给出）。 */
export interface FoldHints {
	/** 进行中的回合从哪一行起保持展开（行键）；主人往上翻着看时不往后推，正在看的卡不会收起来 */
	tail?: string;
	/** 调用是否已有结果：用来认出已作答的提问 */
	hasResult: HasResult;
	/** 提问得到了主人的回答 */
	answered?: (toolCallId: string) => boolean;
	/** 这次调用的结果是成果（见 `media-work.ts`）：卡片不收 */
	isWork?(call: FoldCall): boolean;
	/** 已自动恢复的失败（见 `retry-errors.ts`）：提示算过程，随折叠收起 */
	recovered?: ReadonlySet<number>;
}

function callOf(b: JsonRecord): FoldCall {
	return {
		id: typeof b.id === "string" ? b.id : "",
		name: typeof b.name === "string" ? b.name : "tool",
		args: b.arguments,
	};
}

/**
 * 收起时的消息：过程行只留图片与保留的工具；答复（`answer`）只去掉其余的工具卡，正文与思考原样。
 * 留下的块没变时返回同一个对象（行的 memo 不被打破）；提问作答、成果出来、失败恢复之后会变，重新裁。
 */
const trimCache = new WeakMap<
	JsonRecord,
	JsonRecord & { content: unknown[] }
>();
function trimMessage(
	message: JsonRecord,
	keepCall: (call: FoldCall) => boolean,
	answer: boolean,
	recovered = false,
): JsonRecord & { content: unknown[] } {
	const blocks: unknown[] = Array.isArray(message.content)
		? message.content
		: [];
	const content = blocks.filter((b) => {
		if (!isRecord(b)) return answer;
		return b.type === "toolCall"
			? keepCall(callOf(b))
			: answer || b.type === "image";
	});
	const stopReason = recovered ? undefined : message.stopReason;
	const hit = trimCache.get(message);
	if (
		hit?.stopReason === stopReason &&
		hit?.content.length === content.length &&
		content.every((b, i) => b === hit.content[i])
	)
		return hit;
	const out = { ...message, content, stopReason };
	trimCache.set(message, out);
	return out;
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
 * 顾问提醒后的补充（`turnAnswers` 判定）→ 它与上一段答复之间收起的顾问消息。流式中的消息先不算：后面可能还有工具调用。
 */
function followUpsIn(
	rows: readonly BubbleRow[],
	start: number,
	end: number,
	hidden: readonly number[],
): Map<number, number[]> {
	const out = new Map<number, number[]>();
	const advisors = hidden.filter(
		(i) => customOf(rows[i])?.customType === ADVISOR_MESSAGE_TYPE,
	);
	if (advisors.length === 0) return out;
	const at: number[] = [];
	const messages: JsonRecord[] = [];
	for (let i = start; i <= end; i++) {
		const row = rows[i];
		const custom = customOf(row);
		const message = custom
			? { ...custom, role: "custom" }
			: row?.kind === "message" && !row.live
				? row.message
				: undefined;
		if (!message) continue;
		at.push(i);
		messages.push(message);
	}
	let previous = -1;
	for (const { index, supplement } of turnAnswers(messages)) {
		const i = at[index] as number;
		const between = advisors.filter((a) => a > previous && a < i);
		if (supplement && between.length > 0) out.set(i, between);
		previous = i;
	}
	return out;
}

/** 回合首行的消息 → 上次分出的段。 */
const segmentCache = new WeakMap<JsonRecord, FoldSegment<FoldCall>[]>();

function callsIn(message: JsonRecord): FoldCall[] {
	return Array.isArray(message.content)
		? message.content.flatMap((b) =>
				isRecord(b) && b.type === "toolCall" && typeof b.id === "string"
					? [callOf(b)]
					: [],
			)
		: [];
}

/**
 * 进行中的回合从 `agent` 的第几行起保持展开：最近一批调用所在的消息，连同后面还没有调用的话。
 * `held` 是主人往上翻时按住的那一行，比最近一批早就用它。
 */
function liveTail(
	rows: readonly BubbleRow[],
	agent: readonly number[],
	rowKey: (row: BubbleRow) => string,
	held: string | undefined,
): number {
	const rowAt = (k: number) => rows[agent[k] as number];
	const busy = (k: number) => {
		const row = rowAt(k);
		return (
			row?.kind === "tool" ||
			(row?.kind === "message" && callsIn(row.message).length > 0)
		);
	};
	let k = agent.length - 1;
	while (k > 0 && !busy(k)) k--;
	// 还没并入消息的运行中工具各占一行：连着的都是当前这一批
	while (k > 0 && rowAt(k)?.kind === "tool" && busy(k - 1)) k--;
	if (held === undefined) return k;
	const at = agent.findIndex((i) => rowKey(rows[i] as BubbleRow) === held);
	return at === -1 ? k : Math.min(k, at);
}

/** 进行中回合当前展开的第一行（行键）：主人往上翻的那一刻按住它。 */
export function liveTailKey(
	rows: readonly BubbleRow[],
	start: number,
	rowKey: (row: BubbleRow) => string,
): string | undefined {
	const agent: number[] = [];
	for (let i = start; i < rows.length; i++)
		if (isAgentRow(rows[i])) agent.push(i);
	const row = rows[agent[liveTail(rows, agent, rowKey, undefined)] as number];
	return row && rowKey(row);
}

/**
 * 按回合首行（`starts`）切出各回合，给出折叠方案。只折有工具调用的回合；进行中的回合只在当前这一批
 * 之前还有内容、或已经说完过一段答复时才折：答复之后顾问插话、后台任务结束会让 agent 又动起来，
 * 答复之前的过程这时保持收起，不重新铺开把主人正在读的答复推走。
 */
export function foldTurns(
	rows: readonly BubbleRow[],
	starts: ReadonlySet<number>,
	liveStart: number | undefined,
	rowKey: (row: BubbleRow) => string,
	hints: FoldHints,
): TurnFold[] {
	const { isWork, recovered, tail: tailKey } = hints;
	const keepCall = (call: FoldCall) =>
		keepTool(call.name, call.id, hints) || isWork?.(call) === true;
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
			else if (row.kind === "message") calls.push(...callsIn(row.message));
		}
		if (calls.length === 0) return;
		const live = start === liveStart;
		const last = agent[agent.length - 1] as number;
		const tail = rows[last];
		const answered = !live && tail?.kind === "message" && hasText(tail.message);
		// 进行中：最近几行保持展开；已结束：最后一条带正文的助手消息是答复。答复只收附带的工具卡
		const settled = agent.findLastIndex((i) => {
			const row = rows[i];
			// 流式中的消息先带着 `stop`，后面可能还有工具调用；出错、中止的正文后面多半是自动重试：都不算说完
			return (
				row?.kind === "message" &&
				!row.live &&
				isAnswer(row.message) &&
				(row.message.stopReason === "stop" ||
					row.message.stopReason === "length")
			);
		});
		const folded = live
			? agent.slice(
					0,
					Math.max(liveTail(rows, agent, rowKey, tailKey), settled + 1),
				)
			: answered
				? agent.slice(0, -1)
				: agent;
		const hidden: number[] = [];
		const trimmed = new Map<number, JsonRecord>();
		const trimAnswer = (i: number, message: JsonRecord) => {
			const out = trimMessage(message, keepCall, true);
			if (out.content.length < (message.content as unknown[]).length)
				trimmed.set(i, out);
		};
		if (answered) trimAnswer(last, tail.message);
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
			// 说完的答复不论在回合的哪里都留着
			if (isAnswer(row.message)) {
				trimAnswer(i, row.message);
				continue;
			}
			const message = trimMessage(
				row.message,
				keepCall,
				false,
				recovered?.has(i),
			);
			const stop = message.stopReason;
			// 回合首行要承载折叠行；末行带用量脚注；没恢复的出错 / 中止的提示不收
			const shell =
				i === start || i === last || stop === "error" || stop === "aborted";
			if (shell || message.content.length > 0) trimmed.set(i, message);
			else hidden.push(i);
		}
		if (hidden.length === 0 && trimmed.size === 0) return;
		// 夹在过程中间的通知等：收到第一条仍展开的 agent 行为止（已结束的回合收到答复为止）
		// 进行中：最后一段答复之后才到的顾问、通知留在外面，直到它后面的步骤也收起
		const shownFrom = !live
			? last
			: folded.length > settled + 1
				? (agent[folded.length] as number)
				: (agent[settled] ?? start);
		let blockers = 0;
		for (let i = start + 1; i < shownFrom; i++) {
			const row = rows[i];
			if (!row || !isProcessRow(row)) continue;
			hidden.push(i);
			blockers += blockersIn(row);
		}
		// 标题多在回合的首尾生成：第一条 agent 行之前、答复之后的也收
		const hideTitles = (from: number, step: 1 | -1) => {
			for (let i = from; ; i += step) {
				const row = rows[i];
				if (
					!row ||
					isAgentRow(row) ||
					isTurnBreak(row) ||
					(row.kind === "message" && row.message.role === "user")
				)
					return;
				if (isTitleRow(row)) hidden.push(i);
			}
		};
		const within = new Set(folded);
		const segmentRow = (i: number) => {
			const row = rows[i];
			if (!row) return "break";
			if (!isAgentRow(row)) return isProcessRow(row) ? null : "break";
			if (!within.has(i)) return "break";
			if (row.kind === "tool")
				return {
					key: rowKey(row),
					calls: [{ id: row.toolCallId, name: row.toolName }],
				};
			if (row.kind !== "message" || isAnswer(row.message)) return "break";
			// 一直显示的调用（视图、没答的提问）不算进段里
			const made = callsIn(row.message).filter((c) => !keepCall(c));
			const note = noteOf(row.message);
			return made.length > 0 || note
				? { key: rowKey(row), calls: made, note }
				: null;
		};
		const first = rows[start];
		const cacheKey = first?.kind === "message" ? first.message : undefined;
		let parts: FoldSegment<FoldCall>[] | undefined;
		const segments = () => {
			if (parts) return parts;
			parts = keepSegments(
				cacheKey && segmentCache.get(cacheKey),
				segmentsOf(start, live ? shownFrom : last + 1, segmentRow),
			);
			if (cacheKey) segmentCache.set(cacheKey, parts);
			return parts;
		};
		hideTitles(start - 1, -1);
		if (!live) hideTitles(last + 1, 1);
		hidden.sort((a, b) => a - b);
		const followUps = followUpsIn(rows, start, last, hidden);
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
			settled: settled >= 0,
			calls,
			hidden,
			trimmed,
			blockers,
			followUps,
			segments,
			settledAt: live ? (agent[settled] ?? -1) : -1,
			answered,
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
		// 会话分隔、技能开启的回合没有可重发的用户消息
		if (isTurnBreak(row)) break;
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
