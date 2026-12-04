/**
 * 主线对话的转录折叠：主线里大多是助手在幕后干活，读的人只关心发给自己的话。
 *
 * M37 之后（回合时间 ≥ `MainlineSpeech.since`）说话是工具调用：
 * - 每次 `tell_owner` 调用显示为一条助手气泡（正文取调用参数，流式中随参数增长）；兜底送达的消息（条目 id 在
 *   `anchors` 里）那条助手消息原样显示为气泡。
 * - 其余一切（助手的草稿正文、思考、工具卡、自动来料）收进相邻气泡之间的「幕后」行；由自动消息开头的回合，
 *   第一段幕后带上来料的描述。
 * - 一句话都没说的回合：由自动消息开头的整个收成一行「没有打扰你」；主人亲发的回合主人消息照常显示，其余收进幕后。
 *
 * 之前的回合（M19 规则）：
 * - 自动消息连同其后、到该回合助手最后一条有正文的消息之前的一切收成一行「幕后」；最后那条有正文的助手消息照常显示。
 *   行内文案描述来料：研究发现写「后台研究」（`mainline.sourceResearch`），其余取首行的描述。
 * - 由自动消息开头、且其中调用过 `stay_silent` 的回合整个收成一行「没有打扰你」，带上 `reason`。
 *   主人亲自发起的回合里 `stay_silent` 无效，不折叠。
 *
 * 回合以 user 消息或会话分隔为界（与 `layoutTurns` 相同）。纯函数，只改显示，不动条目。
 */
import { parseOrynMessage } from "../../lib/oryn-message";
import type { JsonRecord } from "../../state/message-builder";
import type { TranscriptItem } from "../../state/transcript";
import { isRecord } from "../../tool-render/util";
import { textOfContent } from "./MessageView";

/** 主线的发言工具名（`internal/transcript/speech.go` 的 `ToolTellOwner`）。 */
export const TELL_OWNER_TOOL = "tell_owner";

/** M37 之前主线的沉默工具名：切换之前的回合仍按它折叠。 */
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

export type MainlineRow = TranscriptItem | MainlineFold;

type MessageItem = Extract<TranscriptItem, { kind: "message" }>;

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

function segmentSilence(seg: readonly TranscriptItem[]): string | undefined {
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

function isBoundary(it: TranscriptItem): boolean {
	return (
		(it.kind === "message" && it.message.role === "user") ||
		it.kind === "session_divider"
	);
}

/** 回合的时间：第一条带 `timestamp` 的消息的时间；都没有时为 undefined。 */
function segmentTime(seg: readonly TranscriptItem[]): number | undefined {
	for (const it of seg)
		if (it.kind === "message" && typeof it.message.timestamp === "number")
			return it.message.timestamp;
	return undefined;
}

/** 助手消息里各次 `tell_owner` 调用（id 与正文）；正文为空（流式中参数还没到）的跳过。 */
export function spokenCalls(
	message: JsonRecord,
): { id: string; text: string }[] {
	if (message.role !== "assistant" || !Array.isArray(message.content))
		return [];
	const out: { id: string; text: string }[] = [];
	message.content.forEach((b, i) => {
		if (!isRecord(b) || b.type !== "toolCall" || b.name !== TELL_OWNER_TOOL)
			return;
		const args = isRecord(b.arguments) ? b.arguments : {};
		const text = typeof args.text === "string" ? args.text : "";
		if (text.trim() === "") return;
		out.push({ id: typeof b.id === "string" && b.id ? b.id : `${i}`, text });
	});
	return out;
}

/** 一次 `tell_owner` 显示成的助手气泡：沿用原消息的模型、时间与在途状态，正文是调用参数。 */
function speechItem(
	it: MessageItem,
	call: { id: string; text: string },
): MessageItem {
	const key = `${it.rowKey ?? it.key}:say:${call.id}`;
	return {
		kind: "message",
		key,
		seq: it.seq,
		message: { ...it.message, content: [{ type: "text", text: call.text }] },
		live: it.live,
		...(it.trail ? { trail: it.trail } : {}),
	};
}

/** M37 之前的回合。 */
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

/** M37 之后的回合：只有 `tell_owner` 与兜底消息是气泡，其余收进幕后。 */
function foldSpeech(
	seg: readonly TranscriptItem[],
	sp: MainlineSpeech,
	out: MainlineRow[],
): void {
	const head = seg[0] as TranscriptItem;
	const source = autoText(head);
	const rows: MainlineRow[] = [];
	let behind: TranscriptItem[] = [];
	let spoke = false;
	const flush = () => {
		if (behind.length === 0) return;
		const first = behind[0] as TranscriptItem;
		const auto = source !== null && first === head;
		rows.push({
			kind: "fold",
			key: `fold:${first.key}`,
			seq: first.seq,
			fold: auto ? "auto" : "work",
			items: behind,
			source: auto ? source : "",
		});
		behind = [];
	};
	let start = 0;
	if (source === null) {
		// 主人亲发的消息或会话分隔：照常显示
		rows.push(head);
		start = 1;
	}
	for (const it of seg.slice(start)) {
		if (it.kind !== "message" || it.message.role !== "assistant") {
			behind.push(it);
			continue;
		}
		if (it.entryId !== undefined && sp.anchors.has(it.entryId)) {
			flush();
			rows.push(it);
			spoke = true;
			continue;
		}
		behind.push(it);
		const calls = spokenCalls(it.message);
		if (calls.length === 0) continue;
		flush();
		spoke = true;
		for (const c of calls) rows.push(speechItem(it, c));
	}
	if (!spoke && source !== null) {
		out.push({
			kind: "fold",
			key: `fold:${head.key}`,
			seq: head.seq,
			fold: "silent",
			items: [...seg],
			source,
		});
		return;
	}
	flush();
	out.push(...rows);
}

export function foldMainline(
	items: readonly TranscriptItem[],
	speech?: MainlineSpeech,
): MainlineRow[] {
	const out: MainlineRow[] = [];
	let i = 0;
	while (i < items.length) {
		let end = i + 1;
		while (end < items.length && !isBoundary(items[end] as TranscriptItem))
			end++;
		const seg = items.slice(i, end);
		i = end;
		const at = speech ? segmentTime(seg) : undefined;
		if (speech && at !== undefined && at >= speech.since)
			foldSpeech(seg, speech, out);
		else foldLegacy(seg, out);
	}
	return out;
}

/**
 * 原始行（`TranscriptItem.key`）在显示行里的位置：原样显示的行直接对应；被收进折叠行的取该折叠行，`folded` 为真。
 * 找不到为 null。不折叠的转录（显示行即原始行）同样适用。
 */
export function rowOfItem(
	rows: readonly MainlineRow[],
	key: string,
): { index: number; folded: boolean } | null {
	for (let i = 0; i < rows.length; i++) {
		const row = rows[i] as MainlineRow;
		if (row.key === key) return { index: i, folded: false };
		if (row.kind === "fold" && row.items.some((it) => it.key === key))
			return { index: i, folded: true };
	}
	return null;
}
