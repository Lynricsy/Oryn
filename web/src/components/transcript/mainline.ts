/**
 * 主线对话转录的判定：回合边界与时间、自动消息、发言调用、旧回合的沉默，以及结构化事件（派出线程、线程回报、
 * 出卡与确认结果、定时、事项；右栏时间线与气泡行的实况卡据此认出）。主线的显示行见 `bubble-rows.ts`。
 *
 * 回合以 user 消息或会话分隔为界。纯函数，只读条目，不写回转录。
 */
import {
	type ConfirmationOutcome,
	parseAutoMessage,
	parseOrynMessage,
} from "../../lib/oryn-message";
import { POST_RECAP_TOOL } from "../../lib/recap";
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
	/** 每日回顾没写成的告知：回顾运行 id → 正文（控制面写的，转录里没有） */
	recapNotes?: ReadonlyMap<string, string>;
}

/** 这一回合是没写成的每日回顾时，控制面写给主人的告知。 */
export function recapNote(
	head: TranscriptItem,
	sp: MainlineSpeech,
): string | undefined {
	if (!sp.recapNotes?.size || head.kind !== "message") return undefined;
	const h = parseOrynMessage(textOfContent(head.message.content))?.header;
	return h?.kind === "recap" ? sp.recapNotes.get(h.runId) : undefined;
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
 * 工具调用的结果查找（转录上下文的 `toolResults` 与在途工具）。不给时只认自动消息里的事件（回报、确认结果）。
 */
export interface MainlineTools {
	/** 调用的结果（落盘的，或在途已结束的；`{content, details, isError}`）；还没有时为 undefined */
	result(toolCallId: string): unknown;
	/** 调用被打断、不会再有结果（agent 崩溃）：不算「结果未到」 */
	interrupted(toolCallId: string): boolean;
}

/** 结果里的结构化内容：`details`，没有时退回正文 JSON（形如 `{status: "awaiting_owner", …}`）。 */
export function resultRecord(result: JsonRecord): JsonRecord | null {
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
export function callEvent(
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
		const msg = parseAutoMessage(it.message, textOfContent(it.message.content));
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

/** 是否自动消息：不是主人说的 user 消息（转录里是铺满正文列的卡片、不放用户头像）。 */
export function isAutoMessage(it: TranscriptItem): boolean {
	return (
		it.kind === "message" &&
		parseAutoMessage(it.message, textOfContent(it.message.content)) !== null
	);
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
export function hasAssistantText(it: TranscriptItem): boolean {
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

/**
 * 一条 `tell_owner` 消息的投递信息（M55，取自工具结果的 `delivery`、`watch`、`basis`）：气泡菜单里的「消息来源」据此显示
 * 是不是主动消息、是否推送了（没推送的原因）、由什么触发、在盯哪条定时、依据。
 */
export interface SayMeta {
	proactive: boolean;
	urgent: boolean;
	pushed: boolean;
	reason?: "focused" | "quota";
	trigger?: { kind: string; name?: string };
	watch?: { scheduleId: string; name: string; endsAt?: number };
	/** `title` 是网页标题（只有 `url` 带；旧消息没有） */
	basis: { kind: string; ref: string; title?: string }[];
}

/** `tell_owner` 结果里的投递信息；结果还没到、出错或没有 `delivery`（旧版服务端）时为 undefined。 */
export function sayMeta(result: unknown): SayMeta | undefined {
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
						? [
								{
									kind: b.kind,
									ref: b.ref,
									...(typeof b.title === "string" && b.title
										? { title: b.title }
										: {}),
								},
							]
						: [],
				)
			: [],
	};
}
