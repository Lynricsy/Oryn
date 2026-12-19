/**
 * 主线对话的转录折叠：主线里大多是助手在幕后干活，读的人只关心发给自己的话。
 *
 * M41 之后（回合时间 ≥ `MainlineSpeech.since`）说话是工具调用：
 * - 每次 `tell_owner` 调用显示为一条助手气泡（正文取调用参数，流式中随参数增长）；兜底送达的消息（条目 id 在
 *   `anchors` 里）那条助手消息原样显示为气泡。
 * - 每日回顾（M54）的 `post_recap` 调用同样是发言，占一条气泡的位置，气泡里放原调用块，渲染成回顾卡
 *   （`RecapCard`）；出错或被打断的调用没有送达，留在幕后。
 * - 其余一切（助手的草稿正文、思考、工具卡、自动来料）收进相邻气泡之间的「幕后」行；由自动消息开头的回合，
 *   第一段幕后带上来料的描述。
 * - 一句话都没说的回合：由自动消息开头的整个收成一行「没有打扰你」；主人亲发的回合主人消息照常显示，其余收进幕后。
 * - 幕后里有结构化事件（M48：派出线程、线程回报、出卡与确认结果、设置定时）时，这一段不是折叠行而是活动行
 *   （`MainlineActivity`）：一行摘要 + 线程 chip，点开看的仍是同样的原始行。没有结构化事件的幕后照旧。
 *
 * 之前的回合（M19 规则）：
 * - 自动消息连同其后、到该回合助手最后一条有正文的消息之前的一切收成一行「幕后」；最后那条有正文的助手消息照常显示。
 *   行内文案描述来料：研究发现写「后台研究」（`mainline.sourceResearch`），其余取首行的描述。
 * - 由自动消息开头、且其中调用过 `stay_silent` 的回合整个收成一行「没有打扰你」，带上 `reason`。
 *   主人亲自发起的回合里 `stay_silent` 无效，不折叠。
 *
 * 回合以 user 消息或会话分隔为界（与 `layoutTurns` 相同）。纯函数，只改显示，不动条目，也不写回转录。
 */
import {
	type ConfirmationOutcome,
	parseOrynMessage,
} from "../../lib/oryn-message";
import { POST_RECAP_TOOL } from "../../lib/recap";
import { VIEW_TOOL_HTML, VIEW_TOOL_UI } from "../../lib/view/spec";
import type { JsonRecord } from "../../state/message-builder";
import type { TranscriptItem } from "../../state/transcript";
import { detailThreadIds } from "../../tool-render/tools/oryn";
import { isRecord } from "../../tool-render/util";
import { textOfContent } from "./MessageView";

/** 主线的发言工具名（`internal/transcript/speech.go` 的 `ToolTellOwner`）。 */
export const TELL_OWNER_TOOL = "tell_owner";

/** M41 之前主线的沉默工具名：切换之前的回合仍按它折叠。 */
export const LEGACY_STAY_SILENT_TOOL = "stay_silent";

/** 主线的发言口径（`GET threads/{id}/main-messages`）。 */
export interface MainlineSpeech {
	/** 主线改为「说话是工具调用」的时刻（毫秒） */
	since: number;
	/** 兜底送达的消息锚定的 assistant 条目 id */
	anchors: ReadonlySet<string>;
}

/** 折叠成一行的一段转录。 */
export interface MainlineFold {
	kind: "fold";
	key: string;
	seq: number;
	/** `auto`：自动消息与幕后过程；`work`：主人亲发的回合里的幕后过程；`silent`：一句话都没说的回合 */
	fold: "auto" | "work" | "silent";
	/** 被收起的原始行，展开时按原样渲染 */
	items: TranscriptItem[];
	/** 开头那条自动消息的正文（行内文案据此描述来料）；`work` 为空串 */
	source: string;
	/** `silent`：旧回合 `stay_silent` 调用里的理由（流式中还拿不到参数时为空串） */
	reason?: string;
}

/** 派出线程的宿主工具名（`internal/coord/profile.go` 的 `ToolCreateThread`）。 */
export const CREATE_THREAD_TOOL = "create_thread";
/** 设置定时的宿主工具名（`ToolSetSchedule`）。 */
export const SET_SCHEDULE_TOOL = "set_schedule";
/** 建事项与改事项的宿主工具名（M49，`internal/coord/items.go`）。 */
export const ITEM_ADD_TOOL = "item_add";
export const ITEM_UPDATE_TOOL = "item_update";

/**
 * 一次事项变更（M49）：`add` 新建；`item_update` 按目标状态分 `wait`（进入等待，`note` 是等待说明）/ `close`（完成）/
 * `cancel`（取消，`note` 是理由）/ `start`（开始做或重新打开）/ `plan`（放回计划），没有改状态时是 `comment`（只留言）或 `edit`。
 * `pending`：结果还没到（流式中）。
 */
export interface ItemChange {
	op:
		| "add"
		| "wait"
		| "close"
		| "cancel"
		| "start"
		| "plan"
		| "comment"
		| "edit";
	/** 事项编号；结果未到的新建为 null */
	number: number | null;
	/** `add` 的标题（参数里的）；其余为空串 */
	title: string;
	/** `wait` 的等待说明、`cancel` 的理由；其余为空串 */
	note: string;
	pending: boolean;
}

/** 一次定时变更：`set` 带 `scheduleId` 是修改、不带是新建；`pending`：结果还没到（流式中）。 */
export interface ScheduleChange {
	op: "create" | "update" | "pause" | "resume" | "delete";
	/** 定时名（参数或结果里的）；取不到为空串 */
	name: string;
	pending: boolean;
}

/** 出卡时的动作：工具名与调用的意图（`i`）。 */
export interface AskAction {
	tool: string;
	intent?: string;
}

/**
 * 活动行里的一组事件；同一段幕后里连续的同类事件合并成一组（「派出了 3 个线程」）。
 * - `spawn`：`create_thread` 的结果 `details.threadIds`；`pending` 是结果还没到的调用数。
 * - `report`：线程回报（`[Oryn thread report]`），`state` 是回报时的线程状态，`title` 是回报里的标题快照。
 * - `ask`：工具结果 `status: "awaiting_owner"`（确认卡或守门人卡；按结果识别，不按工具名）。
 * - `decision`：确认结果（`[Oryn confirmation]`）。
 * - `schedule`：`set_schedule` 的结果。
 * - `suggestion`：主人从巡视建议开始了一件事（`[Oryn suggestion · started by owner] <标题>`，M49）。
 * - `item`：`item_add` / `item_update` 的调用（M49，结果未到时为占位）。
 * - `itemOwner`：主人改了（或新建了）事项（`[Oryn item · automatic]`，M49）。
 */
export type MainlineEvent =
	| { kind: "spawn"; threadIds: string[]; pending: number }
	| { kind: "report"; threadId: string; state: string; title: string }
	| { kind: "ask"; actions: AskAction[] }
	| {
			kind: "decision";
			action: string;
			target: string;
			outcome: ConfirmationOutcome;
			error?: string;
			/** 结果消息第二行的对象名（定时名、事项……）；旧消息没有 */
			subject?: string;
	  }
	| { kind: "schedule"; changes: ScheduleChange[] }
	| { kind: "suggestion"; title: string }
	| { kind: "item"; changes: ItemChange[] }
	| { kind: "itemOwner"; number: number; created: boolean };

/**
 * 带结构化事件的一段幕后（M48）：一行摘要，点开原样渲染 `items`。占的位置与键都和它取代的折叠行相同，
 * `fold` / `source` 的含义也相同（结果到达、折叠行变成活动行时原地交接）。
 */
export interface MainlineActivity {
	kind: "activity";
	key: string;
	seq: number;
	fold: MainlineFold["fold"];
	events: MainlineEvent[];
	items: TranscriptItem[];
	source: string;
}

export type MainlineRow = TranscriptItem | MainlineFold | MainlineActivity;

/**
 * 工具调用的结果查找（转录上下文的 `toolResults` 与在途工具）。不给时只认自动消息里的事件（回报、确认结果）。
 */
export interface MainlineTools {
	/** 调用的结果（落盘的，或在途已结束的；`{content, details, isError}`）；还没有时为 undefined */
	result(toolCallId: string): unknown;
	/** 调用被打断、不会再有结果（agent 崩溃）：不算「结果未到」 */
	interrupted(toolCallId: string): boolean;
}

type MessageItem = Extract<TranscriptItem, { kind: "message" }>;

/** 结果里的结构化内容：`details`，没有时退回正文 JSON（形如 `{status: "awaiting_owner", …}`）。 */
function resultRecord(result: JsonRecord): JsonRecord | null {
	if (isRecord(result.details)) return result.details;
	const text = textOfContent(result.content).trim();
	if (!text.startsWith("{")) return null;
	try {
		const v: unknown = JSON.parse(text);
		return isRecord(v) ? v : null;
	} catch {
		return null;
	}
}

/** 一次工具调用产生的事件；不是结构化事件（含出错的结果）时为 null。 */
function callEvent(
	id: string,
	name: string,
	args: unknown,
	intent: string | undefined,
	tools: MainlineTools,
): MainlineEvent | null {
	const raw = tools.result(id);
	const a = isRecord(args) ? args : {};
	if (!isRecord(raw)) {
		// 结果未到（流式中）：只有按工具名就知道是结构化事件的给占位；出卡要等结果才认得出
		if (tools.interrupted(id)) return null;
		if (name === CREATE_THREAD_TOOL)
			return { kind: "spawn", threadIds: [], pending: 1 };
		if (name === SET_SCHEDULE_TOOL) {
			const change = scheduleChange(a, null, true);
			return change ? { kind: "schedule", changes: [change] } : null;
		}
		if (name === ITEM_ADD_TOOL || name === ITEM_UPDATE_TOOL) {
			const change = itemChange(name, a, null, true);
			return change ? { kind: "item", changes: [change] } : null;
		}
		return null;
	}
	if (raw.isError === true) return null;
	const d = resultRecord(raw);
	if (d?.status === "awaiting_owner")
		return {
			kind: "ask",
			actions: [{ tool: name, ...(intent ? { intent } : {}) }],
		};
	if (name === CREATE_THREAD_TOOL) {
		const threadIds = detailThreadIds(d);
		return threadIds.length > 0
			? { kind: "spawn", threadIds, pending: 0 }
			: null;
	}
	if (name === SET_SCHEDULE_TOOL) {
		const change = scheduleChange(a, d, false);
		return change ? { kind: "schedule", changes: [change] } : null;
	}
	if (name === ITEM_ADD_TOOL || name === ITEM_UPDATE_TOOL) {
		const change = itemChange(name, a, d, false);
		return change ? { kind: "item", changes: [change] } : null;
	}
	return null;
}

/** 正整数（参数或结果里的事项编号）；不是时为 null。 */
function itemNumber(v: unknown): number | null {
	const n = typeof v === "string" ? Number(v) : v;
	return typeof n === "number" && Number.isSafeInteger(n) && n > 0 ? n : null;
}

/** `item_add` / `item_update` 的参数与结果 → 一次事项变更；改事项却不知道编号时为 null。 */
function itemChange(
	name: string,
	args: JsonRecord,
	details: JsonRecord | null,
	pending: boolean,
): ItemChange | null {
	const str = (v: unknown) => (typeof v === "string" ? v : "");
	const number = itemNumber(details?.number) ?? itemNumber(args.number);
	if (name === ITEM_ADD_TOOL)
		return { op: "add", number, title: str(args.title), note: "", pending };
	if (number === null) return null;
	const status = str(args.status);
	const op: ItemChange["op"] =
		status === "waiting"
			? "wait"
			: status === "done"
				? "close"
				: status === "canceled"
					? "cancel"
					: status === "working"
						? "start"
						: status === "planned"
							? "plan"
							: str(args.comment).trim()
								? "comment"
								: "edit";
	const note =
		op === "wait"
			? str(details?.waitNote) || str(args.note)
			: op === "cancel"
				? str(args.reason)
				: "";
	return { op, number, title: "", note, pending };
}

/** `set_schedule` 的参数与结果 → 一次定时变更；认不出的动作为 null。 */
function scheduleChange(
	args: JsonRecord,
	details: JsonRecord | null,
	pending: boolean,
): ScheduleChange | null {
	const action = typeof args.action === "string" ? args.action : "set";
	const op =
		action === "set"
			? typeof args.scheduleId === "string" && args.scheduleId
				? "update"
				: "create"
			: action === "pause" || action === "resume" || action === "delete"
				? action
				: null;
	if (!op) return null;
	const sc = details && isRecord(details.schedule) ? details.schedule : null;
	const name =
		(typeof args.name === "string" && args.name) ||
		(sc && typeof sc.name === "string" && sc.name) ||
		"";
	return { op, name, pending };
}

/** 一行转录里的结构化事件（按出现顺序）。 */
function itemEvents(
	it: TranscriptItem,
	tools: MainlineTools | undefined,
): MainlineEvent[] {
	if (it.kind === "message" && it.message.role === "user") {
		const text = autoText(it);
		const msg = text === null ? null : parseOrynMessage(text);
		const h = msg?.header;
		if (h?.kind === "report")
			return [
				{
					kind: "report",
					threadId: h.threadId,
					state: h.state,
					title: msg?.report?.title ?? h.title,
				},
			];
		if (h?.kind === "confirmation")
			return [
				{
					kind: "decision",
					action: h.action,
					target: h.target,
					outcome: h.outcome,
					...(h.error !== undefined ? { error: h.error } : {}),
					...(h.subject !== undefined ? { subject: h.subject } : {}),
				},
			];
		if (h?.kind === "suggestion")
			return [{ kind: "suggestion", title: h.title }];
		if (h?.kind === "item")
			return [{ kind: "itemOwner", number: h.number, created: h.created }];
		return [];
	}
	if (!tools) return [];
	if (it.kind === "tool") {
		const e = callEvent(
			it.toolCallId,
			it.toolName,
			undefined,
			undefined,
			tools,
		);
		return e ? [e] : [];
	}
	if (
		it.kind !== "message" ||
		it.message.role !== "assistant" ||
		!Array.isArray(it.message.content)
	)
		return [];
	const out: MainlineEvent[] = [];
	for (const b of it.message.content) {
		if (!isRecord(b) || b.type !== "toolCall" || typeof b.id !== "string")
			continue;
		if (typeof b.name !== "string") continue;
		const intent = typeof b.intent === "string" ? b.intent : undefined;
		const e = callEvent(b.id, b.name, b.arguments, intent, tools);
		if (e) out.push(e);
	}
	return out;
}

/** 同类的后一个事件并进前一个；不同类时为 false。 */
function mergeEvent(into: MainlineEvent, next: MainlineEvent): boolean {
	if (into.kind === "spawn" && next.kind === "spawn") {
		for (const id of next.threadIds)
			if (!into.threadIds.includes(id)) into.threadIds.push(id);
		into.pending += next.pending;
		return true;
	}
	if (into.kind === "ask" && next.kind === "ask") {
		into.actions.push(...next.actions);
		return true;
	}
	if (into.kind === "schedule" && next.kind === "schedule") {
		into.changes.push(...next.changes);
		return true;
	}
	if (into.kind === "item" && next.kind === "item") {
		into.changes.push(...next.changes);
		return true;
	}
	return false;
}

/** 一段幕后里的结构化事件，连续的同类事件合并成一组。 */
export function activityEvents(
	items: readonly TranscriptItem[],
	tools?: MainlineTools,
): MainlineEvent[] {
	const out: MainlineEvent[] = [];
	for (const it of items)
		for (const e of itemEvents(it, tools)) {
			const last = out[out.length - 1];
			if (!last || !mergeEvent(last, e)) out.push(e);
		}
	return out;
}

/** 一段要收起的转录：有结构化事件时是活动行，否则是折叠行。 */
function behindRow(
	fold: Omit<MainlineFold, "kind">,
	tools: MainlineTools | undefined,
): MainlineFold | MainlineActivity {
	const events = activityEvents(fold.items, tools);
	if (events.length === 0) return { kind: "fold", ...fold };
	return {
		kind: "activity",
		key: fold.key,
		seq: fold.seq,
		fold: fold.fold,
		events,
		items: fold.items,
		source: fold.source,
	};
}

/** 自动消息的正文；不是自动消息（含别的 agent 经 irc 发来的消息）时为 null。 */
function autoText(it: TranscriptItem): string | null {
	if (it.kind !== "message" || it.message.role !== "user") return null;
	if (isRecord(it.message.parentIrc)) return null;
	const text = textOfContent(it.message.content);
	return parseOrynMessage(text) ? text : null;
}

/** 是否自动消息：控制面代发、不是主人亲手输入的 user 消息（转录里铺满正文列、不放用户头像）。 */
export function isAutoMessage(it: TranscriptItem): boolean {
	return autoText(it) !== null;
}

/** 助手消息里第一个 `stay_silent` 调用的理由；没有调用时为 undefined。 */
function silentReason(message: JsonRecord): string | undefined {
	if (!Array.isArray(message.content)) return undefined;
	for (const b of message.content) {
		if (
			!isRecord(b) ||
			b.type !== "toolCall" ||
			b.name !== LEGACY_STAY_SILENT_TOOL
		)
			continue;
		const args = isRecord(b.arguments) ? b.arguments : {};
		return typeof args.reason === "string" ? args.reason : "";
	}
	return undefined;
}

/** 旧回合（M41 之前）里 `stay_silent` 调用的理由：调用过时为字符串（可能为空），没有调用时为 undefined。 */
export function segmentSilence(
	seg: readonly TranscriptItem[],
): string | undefined {
	for (const it of seg) {
		if (it.kind === "tool" && it.toolName === LEGACY_STAY_SILENT_TOOL)
			return "";
		if (it.kind === "message" && it.message.role === "assistant") {
			const reason = silentReason(it.message);
			if (reason !== undefined) return reason;
		}
	}
	return undefined;
}

/** 助手消息有没有正文（非空 text 块）。 */
export function hasAssistantText(it: MainlineRow): boolean {
	return (
		it.kind === "message" &&
		it.message.role === "assistant" &&
		textOfContent(it.message.content).trim() !== ""
	);
}

/** 回合边界：user 消息或会话分隔。 */
export function isBoundary(it: TranscriptItem): boolean {
	return (
		(it.kind === "message" && it.message.role === "user") ||
		it.kind === "session_divider"
	);
}

/** 回合的时间：第一条带 `timestamp` 的消息的时间；都没有时为 undefined。 */
export function segmentTime(
	seg: readonly TranscriptItem[],
): number | undefined {
	for (const it of seg)
		if (it.kind === "message" && typeof it.message.timestamp === "number")
			return it.message.timestamp;
	return undefined;
}

/** 发言调用说出口的正文：`tell_owner` 的 `text`、`post_recap` 的 `headline`（M54）；不是发言调用时为 null。 */
function spokenText(b: JsonRecord): string | null {
	if (b.name !== TELL_OWNER_TOOL && b.name !== POST_RECAP_TOOL) return null;
	const args = isRecord(b.arguments) ? b.arguments : {};
	const text = b.name === TELL_OWNER_TOOL ? args.text : args.headline;
	return typeof text === "string" ? text : "";
}

/**
 * 助手消息里各次发言调用（id 与正文）：`tell_owner` 取正文，`post_recap` 取 `headline`；正文为空（流式中参数还没到）的跳过。
 */
export function spokenCalls(
	message: JsonRecord,
): { id: string; text: string }[] {
	if (message.role !== "assistant" || !Array.isArray(message.content))
		return [];
	const out: { id: string; text: string }[] = [];
	message.content.forEach((b, i) => {
		if (!isRecord(b) || b.type !== "toolCall") return;
		const text = spokenText(b);
		if (text === null || text.trim() === "") return;
		out.push({ id: typeof b.id === "string" && b.id ? b.id : `${i}`, text });
	});
	return out;
}

/** 挂到发言气泡下的一次视图调用：原 `toolCall` 块（不克隆）与它是否还在流式生成参数。 */
interface AttachedView {
	block: JsonRecord;
	streaming: boolean;
}

/**
 * 一条 `tell_owner` 消息的投递信息（M55，取自工具结果的 `delivery`、`watch`、`basis`）：气泡下的来源行据此显示
 * 是不是主动消息、是否推送了（没推送的原因）、由什么触发、在盯哪条定时、依据。
 */
export interface SayMeta {
	proactive: boolean;
	urgent: boolean;
	pushed: boolean;
	reason?: "focused" | "quota";
	trigger?: { kind: string; name?: string };
	watch?: { scheduleId: string; name: string; endsAt?: number };
	basis: { kind: string; ref: string }[];
}

/** `tell_owner` 结果里的投递信息；结果还没到、出错或没有 `delivery`（旧版服务端）时为 undefined。 */
function sayMeta(result: unknown): SayMeta | undefined {
	if (!isRecord(result) || result.isError === true) return undefined;
	const d = resultRecord(result);
	const delivery = d?.delivery;
	if (!d || !isRecord(delivery)) return undefined;
	const tr = delivery.trigger;
	const w = d.watch;
	const reason = delivery.reason;
	return {
		proactive: delivery.class === "proactive",
		urgent: delivery.urgent === true,
		pushed: delivery.pushed === true,
		...(reason === "focused" || reason === "quota" ? { reason } : {}),
		...(isRecord(tr) && typeof tr.kind === "string"
			? {
					trigger: {
						kind: tr.kind,
						...(typeof tr.name === "string" && tr.name
							? { name: tr.name }
							: {}),
					},
				}
			: {}),
		...(isRecord(w) &&
		typeof w.scheduleId === "string" &&
		typeof w.name === "string"
			? {
					watch: {
						scheduleId: w.scheduleId,
						name: w.name,
						...(typeof w.endsAt === "number" ? { endsAt: w.endsAt } : {}),
					},
				}
			: {}),
		basis: Array.isArray(d.basis)
			? d.basis.flatMap((b) =>
					isRecord(b) && typeof b.kind === "string" && typeof b.ref === "string"
						? [{ kind: b.kind, ref: b.ref }]
						: [],
				)
			: [],
	};
}

/**
 * 一次发言；`recap`：这是 `post_recap`（M54），气泡里放原调用块（不克隆，渲染成回顾卡），`ended` 是它的参数已流完。
 * `meta`：`tell_owner` 结果里的投递信息（结果到了才有）。
 */
interface SayPart {
	kind: "say";
	id: string;
	text: string;
	recap?: { block: JsonRecord; ended: boolean };
	meta?: SayMeta;
}

type SpeechPart = SayPart | { kind: "view"; view: AttachedView };

/**
 * 助手消息里按块顺序排列的发言（`tell_owner`，正文为空的跳过；`post_recap` 从参数开始流就占气泡的位置，出错或被打断的
 * 不算——那次回顾没有送达，留在幕后）与视图调用（`render_ui` / `render_html`）。
 */
function speechParts(
	it: MessageItem,
	tools: MainlineTools | undefined,
): SpeechPart[] {
	const content = it.message.content;
	if (!Array.isArray(content)) return [];
	const out: SpeechPart[] = [];
	content.forEach((b, i) => {
		if (!isRecord(b) || b.type !== "toolCall") return;
		if (b.name === POST_RECAP_TOOL) {
			const id = typeof b.id === "string" && b.id ? b.id : `${i}`;
			const result = tools?.result(id);
			if (
				(isRecord(result) && result.isError === true) ||
				(result === undefined && tools?.interrupted(id))
			)
				return;
			out.push({
				kind: "say",
				id,
				text: spokenText(b) ?? "",
				recap: {
					block: b,
					ended:
						!it.live || i < content.length - 1 || !!it.endedBlocks?.includes(i),
				},
			});
			return;
		}
		if (b.name === TELL_OWNER_TOOL) {
			const args = isRecord(b.arguments) ? b.arguments : {};
			const text = typeof args.text === "string" ? args.text : "";
			if (text.trim() === "") return;
			const id = typeof b.id === "string" && b.id ? b.id : `${i}`;
			const result = tools?.result(id);
			// 被拒的调用（如「我在盯」没带核验过的盯守）没有发给主人，不成气泡
			if (isRecord(result) && result.isError === true) return;
			const meta = sayMeta(result);
			out.push({ kind: "say", id, text, ...(meta ? { meta } : {}) });
			return;
		}
		if (
			(b.name === VIEW_TOOL_UI || b.name === VIEW_TOOL_HTML) &&
			typeof b.id === "string" &&
			b.id
		)
			out.push({
				kind: "view",
				view: {
					block: b,
					streaming:
						it.live && i === content.length - 1 && !it.endedBlocks?.includes(i),
				},
			});
	});
	return out;
}

/** 第一个仍在流式的视图在合成正文里的下标（视图从 `offset` 起排）；没有时为 undefined。 */
function streamingAt(
	views: readonly AttachedView[],
	offset: number,
): number | undefined {
	const k = views.findIndex((v) => v.streaming);
	return k < 0 ? undefined : offset + k;
}

/**
 * 一次 `tell_owner` 显示成的助手气泡：沿用原消息的模型、时间与在途状态，正文是调用参数，其后接本回合挂给它的视图调用。
 * `streamAt` 指向仍在流式的视图；没有时为正文（在途时正文显示光标）。
 */
function speechItem(
	it: MessageItem,
	call: SayPart,
	views: readonly AttachedView[],
): MessageItem {
	const key = `${it.rowKey ?? it.key}:say:${call.id}`;
	return {
		kind: "message",
		key,
		seq: it.seq,
		embedEntryId: it.entryId,
		message: {
			...it.message,
			content: [
				call.recap ? call.recap.block : { type: "text", text: call.text },
				...views.map((v) => v.block),
			],
		},
		live: it.live,
		streamAt: streamingAt(views, 1) ?? 0,
		// 回顾卡的参数流完后不再按流式渲染（工具卡据此放开按钮）
		...(call.recap?.ended ? { endedBlocks: [0] } : {}),
		...(call.meta ? { say: call.meta } : {}),
		...(it.trail ? { trail: it.trail } : {}),
	};
}

/** 给已有的发言行追加视图调用（发言之后才渲染的视图挂到本回合最后一条发言）。 */
function withViews(
	item: MessageItem,
	views: readonly AttachedView[],
): MessageItem {
	const content = Array.isArray(item.message.content)
		? item.message.content
		: [];
	return {
		...item,
		message: {
			...item.message,
			content: [...content, ...views.map((v) => v.block)],
		},
		streamAt: streamingAt(views, content.length) ?? item.streamAt,
	};
}

/** M41 之前的回合。 */
function foldLegacy(seg: readonly TranscriptItem[], out: MainlineRow[]): void {
	const head = seg[0] as TranscriptItem;
	const source = autoText(head);
	if (source === null) {
		out.push(...seg);
		return;
	}
	const fold = { key: `fold:${head.key}`, seq: head.seq, source };
	const reason = segmentSilence(seg);
	if (reason !== undefined) {
		out.push({
			kind: "fold",
			fold: "silent",
			items: [...seg],
			reason,
			...fold,
		});
		return;
	}
	let cut = seg.length;
	for (let k = seg.length - 1; k > 0; k--)
		if (hasAssistantText(seg[k] as TranscriptItem)) {
			cut = k;
			break;
		}
	out.push({ kind: "fold", fold: "auto", items: seg.slice(0, cut), ...fold });
	out.push(...seg.slice(cut));
}

/** M41 之后的回合：只有 `tell_owner` 与兜底消息是气泡，其余收进幕后（有结构化事件的幕后是活动行）。 */
function foldSpeech(
	seg: readonly TranscriptItem[],
	sp: MainlineSpeech,
	tools: MainlineTools | undefined,
	out: MainlineRow[],
): void {
	const head = seg[0] as TranscriptItem;
	const source = autoText(head);
	const rows: MainlineRow[] = [];
	let behind: TranscriptItem[] = [];
	let spoke = false;
	// 本回合里还没挂出去的视图调用，与 rows 里最近一条发言行的下标
	let pending: AttachedView[] = [];
	let lastSpeech = -1;
	const flush = () => {
		if (behind.length === 0) return;
		const first = behind[0] as TranscriptItem;
		const auto = source !== null && first === head;
		rows.push(
			behindRow(
				{
					key: `fold:${first.key}`,
					seq: first.seq,
					fold: auto ? "auto" : "work",
					items: behind,
					source: auto ? source : "",
				},
				tools,
			),
		);
		behind = [];
	};
	let start = 0;
	if (source === null) {
		// 主人亲发的消息或会话分隔：照常显示
		rows.push(head);
		start = 1;
	}
	for (let j = start; j < seg.length; j++) {
		const it = seg[j] as TranscriptItem;
		if (it.kind !== "message" || it.message.role !== "assistant") {
			behind.push(it);
			continue;
		}
		if (it.entryId !== undefined && sp.anchors.has(it.entryId)) {
			flush();
			rows.push(it);
			spoke = true;
			// 兜底送达之前没挂出去的视图留在幕后
			pending = [];
			continue;
		}
		behind.push(it);
		let flushed = false;
		for (const part of speechParts(it, tools)) {
			if (part.kind === "view") {
				pending.push(part.view);
				continue;
			}
			if (!flushed) {
				flush();
				flushed = true;
			}
			rows.push(speechItem(it, part, pending));
			lastSpeech = rows.length - 1;
			pending = [];
			spoke = true;
		}
	}
	if (pending.length > 0 && lastSpeech >= 0)
		rows[lastSpeech] = withViews(rows[lastSpeech] as MessageItem, pending);
	if (!spoke && source !== null) {
		out.push(
			behindRow(
				{
					key: `fold:${head.key}`,
					seq: head.seq,
					fold: "silent",
					items: [...seg],
					source,
				},
				tools,
			),
		);
		return;
	}
	flush();
	out.push(...rows);
}

/**
 * 主线折叠的增量缓存：流式输出期间只有最后一个回合（最末边界之后）在变动，
 * 之前所有已结束回合的折叠结果在前缀引用与 speech / tools 未变时直接复用，避免每批重折全量历史（WT2-06）。
 */
interface FoldMemo {
	items: readonly TranscriptItem[];
	speech: MainlineSpeech | undefined;
	tools: MainlineTools | undefined;
	/** 倒数第二个回合结束后的项下标（前缀稳态边界） */
	prefixEnd: number;
	prefixRows: readonly MainlineRow[];
}
let lastFoldMemo: FoldMemo | null = null;

/**
 * 主线的显示行。`speech`：发言口径（不给时全部按旧规则）；`tools`：工具结果查找（M48 活动行据此认出派出线程、
 * 出卡与定时；不给时只认自动消息里的事件）。
 */
export function foldMainline(
	items: readonly TranscriptItem[],
	speech?: MainlineSpeech,
	tools?: MainlineTools,
): MainlineRow[] {
	const out: MainlineRow[] = [];
	let i = 0;
	const memo = lastFoldMemo;
	if (
		memo &&
		memo.speech === speech &&
		memo.tools === tools &&
		memo.prefixEnd > 0 &&
		items.length >= memo.prefixEnd &&
		items[0] === memo.items[0] &&
		items[memo.prefixEnd - 1] === memo.items[memo.prefixEnd - 1] &&
		(memo.prefixEnd >= items.length ||
			isBoundary(items[memo.prefixEnd] as TranscriptItem))
	) {
		out.push(...memo.prefixRows);
		i = memo.prefixEnd;
	}
	let prefixEnd = i;
	let prefixRowsLen = out.length;
	while (i < items.length) {
		let end = i + 1;
		while (end < items.length && !isBoundary(items[end] as TranscriptItem))
			end++;
		const seg = items.slice(i, end);
		// 仅缓存除最后一个回合外的全部已完成前缀
		if (end < items.length) {
			const at = speech ? segmentTime(seg) : undefined;
			if (speech && at !== undefined && at >= speech.since)
				foldSpeech(seg, speech, tools, out);
			else foldLegacy(seg, out);
			prefixEnd = end;
			prefixRowsLen = out.length;
		} else {
			const at = speech ? segmentTime(seg) : undefined;
			if (speech && at !== undefined && at >= speech.since)
				foldSpeech(seg, speech, tools, out);
			else foldLegacy(seg, out);
		}
		i = end;
	}
	lastFoldMemo =
		prefixEnd > 0
			? {
					items,
					speech,
					tools,
					prefixEnd,
					prefixRows: out.slice(0, prefixRowsLen),
				}
			: null;
	return out;
}

/**
 * 原始行（`TranscriptItem.key`）在显示行里的位置：原样显示的行直接对应；被收进折叠行或活动行的取该行，`folded` 为真。
 * 找不到为 null。不折叠的转录（显示行即原始行）同样适用。
 */
export function rowOfItem(
	rows: readonly MainlineRow[],
	key: string,
): { index: number; folded: boolean } | null {
	for (let i = 0; i < rows.length; i++) {
		const row = rows[i] as MainlineRow;
		if (row.key === key) return { index: i, folded: false };
		if (
			(row.kind === "fold" || row.kind === "activity") &&
			row.items.some((it) => it.key === key)
		)
			return { index: i, folded: true };
	}
	return null;
}
