/**
 * 主线的消息气泡行：主线读起来像聊天软件，聊天里只有发给主人的消息。
 *
 * M41 之后（回合时间 ≥ `MainlineSpeech.since`）：
 * - 每次送达的 `tell_owner` 是一条 Bot 文字气泡（正文取调用参数，流式中随参数增长）；兜底送达的那条助手消息
 *   同样是一条气泡。
 * - 视图（`render_ui` / `render_html`）与每日回顾（`post_recap`）各是一条卡片消息；出错或被打断的没有送达，不出行。
 * - 派出的线程与 Bot 直接建成的定时汇成一张实况卡，排在其后的第一条消息之前（或回合末）。
 * - 主人亲发的消息、主人发起的自定义消息与出错提示原样出行；回合以出错结束时多一行「出错了」。
 * - 其余（草稿正文、思考、工具卡、自动来料、沉默回合）一律不出行，到「查看过程」里看。
 *
 * 之前的回合（M41 之前）：每轮最后一段助手正文是一条气泡；调用过 `stay_silent` 的自动回合整个不出行。
 *
 * 相隔 ≥ 10 分钟或跨天的消息之间插一条时间分隔。纯函数，只改显示，不动条目。
 */
import { dayStart } from "../../lib/attention";
import { POST_RECAP_TOOL } from "../../lib/recap";
import { type SoloMedia, soloMediaOf } from "../../lib/solo-media";
import { VIEW_TOOL_HTML, VIEW_TOOL_UI } from "../../lib/view/spec";
import type { JsonRecord } from "../../state/message-builder";
import type { TranscriptItem } from "../../state/transcript";
import { isRecord } from "../../tool-render/util";
import { textOfContent } from "./MessageView";
import {
	CREATE_THREAD_TOOL,
	callEvent,
	isAutoMessage,
	isBoundary,
	type MainlineSpeech,
	type MainlineTools,
	resultRecord,
	SET_SCHEDULE_TOOL,
	segmentSilence,
	segmentTime,
	TELL_OWNER_TOOL,
} from "./mainline";

/** 一条 Bot 文字消息（或单媒体消息：`media` 非 null）。 */
export interface BubbleSay {
	kind: "say";
	key: string;
	seq: number;
	/** 来源转录行的 `key` */
	src: string;
	text: string;
	at?: number;
	live: boolean;
	streaming: boolean;
	entryId: string | undefined;
	/** 正文来自 `tell_owner` 参数：嵌入内容按原条目的快照取，这一行不能充当回退或分支锚点 */
	snapshotOnly: boolean;
	media: SoloMedia | null;
}

/** 一条卡片消息：视图或每日回顾；`block` 是原 `toolCall` 块（不克隆）。 */
export interface BubbleCard {
	kind: "card";
	key: string;
	seq: number;
	src: string;
	at?: number;
	block: JsonRecord;
	streaming: boolean;
	entryId: string | undefined;
}

/** 实况卡：派出的线程与 Bot 直接建成的定时；`spawning` / `scheduling` 是结果还没到的调用数。 */
export interface BubbleLive {
	kind: "live";
	key: string;
	seq: number;
	src: string;
	threads: string[];
	spawning: number;
	schedules: { id: string; name: string }[];
	scheduling: number;
}

/** 居中的时间分隔。 */
export interface BubbleTime {
	kind: "time";
	key: string;
	seq: number;
	at: number;
}

/** 回合以出错结束、没能回复。 */
export interface BubbleFailed {
	kind: "failed";
	key: string;
	seq: number;
	src: string;
	entryId: string | undefined;
	text: string;
}

export type BubbleRow =
	| TranscriptItem
	| BubbleSay
	| BubbleCard
	| BubbleLive
	| BubbleTime
	| BubbleFailed;

/** 两条消息相隔这么久（毫秒）插一条时间分隔。 */
export const TIME_GAP_MS = 600_000;

function rowKeyOf(it: TranscriptItem): string {
	return ("rowKey" in it && it.rowKey) || it.key;
}

function timeOf(it: TranscriptItem): number | undefined {
	if (it.kind === "message") {
		const ts = it.message.timestamp;
		return typeof ts === "number" ? ts : undefined;
	}
	if (it.kind === "custom_message") {
		const ts = it.entry.timestamp;
		if (typeof ts === "number") return ts;
		if (typeof ts === "string") {
			const n = Date.parse(ts);
			return Number.isNaN(n) ? undefined : n;
		}
	}
	return undefined;
}

/** 主人发起的自定义消息（`/skill:<name>` 写成的 `custom_message`，在途时是 role=custom 的消息）。 */
function isOwnerCustom(it: TranscriptItem): boolean {
	if (it.kind === "custom_message") return it.entry.attribution === "user";
	return (
		it.kind === "message" &&
		it.message.role === "custom" &&
		it.message.attribution === "user"
	);
}

/** 主人行：主人亲发的 user 消息与主人发起的自定义消息。 */
function isOwnerRow(row: BubbleRow): boolean {
	if (
		row.kind === "say" ||
		row.kind === "card" ||
		row.kind === "live" ||
		row.kind === "time" ||
		row.kind === "failed"
	)
		return false;
	return (
		(row.kind === "message" && row.message.role === "user") ||
		isOwnerCustom(row)
	);
}

/** 正在汇的实况组。 */
interface LiveGroup {
	key: string;
	src: string;
	seq: number;
	threads: string[];
	spawning: number;
	schedules: { id: string; name: string }[];
	scheduling: number;
}

/** 一个回合出行的过程状态（时间分隔要跨回合接着算）。 */
interface Emit {
	out: BubbleRow[];
	lastAt: number | undefined;
}

/** 出一条带时间的消息行：需要时先出时间分隔。 */
function pushTimed(e: Emit, row: BubbleRow, at: number | undefined): void {
	if (at !== undefined) {
		const last = e.lastAt;
		if (
			last === undefined ||
			at - last >= TIME_GAP_MS ||
			dayStart(at) !== dayStart(last)
		)
			e.out.push({
				kind: "time",
				key: `time:${row.key}`,
				seq: row.seq - 0.25,
				at,
			});
		e.lastAt = at;
	}
	e.out.push(row);
}

/** 一次调用是否没送达：结果出错，或结果没到而调用已被打断。 */
function undelivered(id: string, tools: MainlineTools): boolean {
	const res = tools.result(id);
	return (
		(isRecord(res) && res.isError === true) ||
		(res === undefined && tools.interrupted(id))
	);
}

/** 定时变更落到的定时 id：结果里的 `schedule.id`，没有时取参数的 `scheduleId`。 */
function scheduleIdOf(id: string, args: unknown, tools: MainlineTools): string {
	const res = tools.result(id);
	const d = isRecord(res) ? resultRecord(res) : null;
	const sc = d && isRecord(d.schedule) ? d.schedule : null;
	if (sc && typeof sc.id === "string" && sc.id) return sc.id;
	const a = isRecord(args) ? args : {};
	return typeof a.scheduleId === "string" ? a.scheduleId : "";
}

/** M41 之后的回合。 */
function bubbleSpeech(
	seg: readonly TranscriptItem[],
	start: number,
	sp: MainlineSpeech,
	tools: MainlineTools,
	e: Emit,
): void {
	let live: LiveGroup | null = null;
	const flushLive = () => {
		if (
			live &&
			live.threads.length +
				live.spawning +
				live.schedules.length +
				live.scheduling >
				0
		)
			e.out.push({
				kind: "live",
				key: live.key,
				seq: live.seq,
				src: live.src,
				threads: live.threads,
				spawning: live.spawning,
				schedules: live.schedules,
				scheduling: live.scheduling,
			});
		live = null;
	};
	/** 把一次派线程 / 定时调用并进实况组。 */
	const addCall = (
		it: TranscriptItem,
		id: string,
		name: string,
		args: unknown,
	) => {
		const ev = callEvent(id, name, args, undefined, tools);
		if (!ev) return;
		const group = (): LiveGroup => {
			live ??= {
				key: `${rowKeyOf(it)}:live:${id}`,
				src: it.key,
				seq: it.seq,
				threads: [],
				spawning: 0,
				schedules: [],
				scheduling: 0,
			};
			return live;
		};
		if (ev.kind === "spawn") {
			const g = group();
			for (const t of ev.threadIds)
				if (!g.threads.includes(t)) g.threads.push(t);
			g.spawning += ev.pending;
			return;
		}
		if (ev.kind !== "schedule") return;
		for (const c of ev.changes) {
			if (c.op !== "create" && c.op !== "update" && c.op !== "resume") continue;
			if (c.pending) {
				group().scheduling += 1;
				continue;
			}
			const sid = scheduleIdOf(id, args, tools);
			if (!sid) continue;
			const g = group();
			const at = g.schedules.findIndex((s) => s.id === sid);
			if (at >= 0) g.schedules[at] = { id: sid, name: c.name };
			else g.schedules.push({ id: sid, name: c.name });
		}
	};

	let lastAssistant = -1;
	for (let j = seg.length - 1; j >= start; j--) {
		const it = seg[j] as TranscriptItem;
		if (it.kind === "message" && it.message.role === "assistant") {
			lastAssistant = j;
			break;
		}
	}

	for (let j = start; j < seg.length; j++) {
		const it = seg[j] as TranscriptItem;
		if (it.kind === "notice") {
			if (it.notice.level === "error") {
				flushLive();
				e.out.push(it);
			}
			continue;
		}
		if (isOwnerCustom(it)) {
			flushLive();
			pushTimed(e, it, timeOf(it));
			continue;
		}
		if (it.kind === "tool") {
			if (
				it.toolName === CREATE_THREAD_TOOL ||
				it.toolName === SET_SCHEDULE_TOOL
			)
				addCall(it, it.toolCallId, it.toolName, undefined);
			continue;
		}
		if (it.kind !== "message" || it.message.role !== "assistant") continue;
		const rk = rowKeyOf(it);
		const at = timeOf(it);
		if (it.entryId !== undefined && sp.anchors.has(it.entryId)) {
			flushLive();
			const text = textOfContent(it.message.content);
			pushTimed(
				e,
				{
					kind: "say",
					key: `${rk}:say`,
					seq: it.seq,
					src: it.key,
					text,
					...(at !== undefined ? { at } : {}),
					live: it.live,
					streaming: it.live,
					entryId: it.entryId,
					snapshotOnly: false,
					media: soloMediaOf(text),
				},
				at,
			);
		} else {
			const content = it.message.content;
			if (Array.isArray(content))
				content.forEach((b, i) => {
					if (
						!isRecord(b) ||
						b.type !== "toolCall" ||
						typeof b.name !== "string"
					)
						return;
					const id = typeof b.id === "string" && b.id ? b.id : `${i}`;
					const streaming =
						it.live && i === content.length - 1 && !it.endedBlocks?.includes(i);
					if (b.name === TELL_OWNER_TOOL) {
						const args = isRecord(b.arguments) ? b.arguments : {};
						const text = typeof args.text === "string" ? args.text : "";
						if (text.trim() === "" || undelivered(id, tools)) return;
						flushLive();
						pushTimed(
							e,
							{
								kind: "say",
								key: `${rk}:say:${id}`,
								seq: it.seq,
								src: it.key,
								text,
								...(at !== undefined ? { at } : {}),
								live: it.live,
								streaming,
								entryId: it.entryId,
								snapshotOnly: true,
								media: soloMediaOf(text),
							},
							at,
						);
						return;
					}
					if (
						b.name === VIEW_TOOL_UI ||
						b.name === VIEW_TOOL_HTML ||
						b.name === POST_RECAP_TOOL
					) {
						if (undelivered(id, tools)) return;
						flushLive();
						pushTimed(
							e,
							{
								kind: "card",
								key: `${rk}:card:${id}`,
								seq: it.seq,
								src: it.key,
								...(at !== undefined ? { at } : {}),
								block: b,
								streaming,
								entryId: it.entryId,
							},
							at,
						);
						return;
					}
					if (b.name === CREATE_THREAD_TOOL || b.name === SET_SCHEDULE_TOOL)
						addCall(it, id, b.name, b.arguments);
				});
		}
		if (j === lastAssistant && it.message.stopReason === "error") {
			flushLive();
			e.out.push({
				kind: "failed",
				key: `${rk}:failed`,
				seq: it.seq,
				src: it.key,
				entryId: it.entryId,
				text:
					typeof it.message.errorMessage === "string"
						? it.message.errorMessage
						: "",
			});
		}
	}
	flushLive();
}

/** M41 之前的回合：最后一段助手正文是一条气泡。 */
function bubbleLegacy(
	seg: readonly TranscriptItem[],
	start: number,
	auto: boolean,
	e: Emit,
): void {
	if (auto && segmentSilence(seg) !== undefined) return;
	for (let j = seg.length - 1; j >= start; j--) {
		const it = seg[j] as TranscriptItem;
		if (it.kind !== "message" || it.message.role !== "assistant") continue;
		const text = textOfContent(it.message.content);
		if (text.trim() === "") continue;
		const at = timeOf(it);
		pushTimed(
			e,
			{
				kind: "say",
				key: `${rowKeyOf(it)}:say`,
				seq: it.seq,
				src: it.key,
				text,
				...(at !== undefined ? { at } : {}),
				live: it.live,
				streaming: it.live,
				entryId: it.entryId,
				snapshotOnly: false,
				media: soloMediaOf(text),
			},
			at,
		);
		return;
	}
}

/** 一个回合的行。 */
function bubbleTurn(
	seg: readonly TranscriptItem[],
	sp: MainlineSpeech,
	tools: MainlineTools,
	e: Emit,
): void {
	const head = seg[0] as TranscriptItem;
	let start = 0;
	let auto = false;
	if (isBoundary(head)) {
		start = 1;
		if (head.kind === "message") {
			auto = isAutoMessage(head);
			if (!auto) pushTimed(e, head, timeOf(head));
		}
	}
	const at = segmentTime(seg);
	if (at !== undefined && at >= sp.since)
		bubbleSpeech(seg, start, sp, tools, e);
	else bubbleLegacy(seg, start, auto, e);
}

/**
 * 增量缓存：流式输出期间只有最后一个回合在变动，之前的回合在前缀引用与 speech / tools 未变时直接复用
 * （同 `foldMainline` 曾经的做法），并记下前缀结束时的「上一条时间」。
 */
interface BubbleMemo {
	items: readonly TranscriptItem[];
	speech: MainlineSpeech;
	tools: MainlineTools;
	prefixEnd: number;
	prefixRows: readonly BubbleRow[];
	prefixAt: number | undefined;
}
let lastMemo: BubbleMemo | null = null;

/** 主线的气泡行。 */
export function bubbleRows(
	items: readonly TranscriptItem[],
	speech: MainlineSpeech,
	tools: MainlineTools,
): BubbleRow[] {
	const e: Emit = { out: [], lastAt: undefined };
	let i = 0;
	const memo = lastMemo;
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
		e.out.push(...memo.prefixRows);
		e.lastAt = memo.prefixAt;
		i = memo.prefixEnd;
	}
	let prefixEnd = i;
	let prefixLen = e.out.length;
	let prefixAt = e.lastAt;
	while (i < items.length) {
		let end = i + 1;
		while (end < items.length && !isBoundary(items[end] as TranscriptItem))
			end++;
		bubbleTurn(items.slice(i, end), speech, tools, e);
		// 只缓存最后一个回合之前的前缀
		if (end < items.length) {
			prefixEnd = end;
			prefixLen = e.out.length;
			prefixAt = e.lastAt;
		}
		i = end;
	}
	lastMemo =
		prefixEnd > 0
			? {
					items,
					speech,
					tools,
					prefixEnd,
					prefixRows: e.out.slice(0, prefixLen),
					prefixAt,
				}
			: null;
	return e.out;
}

/** 原始行（`TranscriptItem.key`）对应的气泡行下标：原样出行的行，或由它出的第一条消息；没有出行时为 null。 */
export function bubbleRowOf(
	rows: readonly BubbleRow[],
	key: string,
): number | null {
	const direct = rows.findIndex((r) => r.key === key);
	if (direct >= 0) return direct;
	const from = rows.findIndex(
		(r) =>
			(r.kind === "say" || r.kind === "card" || r.kind === "failed") &&
			r.src === key,
	);
	return from >= 0 ? from : null;
}

type GapClass = "owner" | "bot" | "time" | "other";

function gapClass(row: BubbleRow): GapClass {
	if (row.kind === "time") return "time";
	if (row.kind === "say" || row.kind === "card") return "bot";
	return isOwnerRow(row) ? "owner" : "other";
}

/** 各行上方的间距（px）：同一方连续的消息挨得近，换人或隔开时更远；实况卡不占间距。 */
export function bubbleGaps(rows: readonly BubbleRow[]): number[] {
	const out: number[] = [];
	let prev: GapClass | undefined;
	for (const row of rows) {
		if (row.kind === "live") {
			out.push(0);
			continue;
		}
		const cls = gapClass(row);
		out.push(
			prev === undefined
				? 0
				: cls === "time"
					? 18
					: prev === "time"
						? 8
						: cls === prev && (cls === "owner" || cls === "bot")
							? 4
							: 14,
		);
		prev = cls;
	}
	return out;
}

/** 气泡在同一方连发里的位置：同一方相邻的消息（中间只隔实况卡）连成一组，组内靠发送方一侧的上角收小，读起来是一串。 */
export type BubbleRun = "single" | "first" | "middle" | "last";

/** 各行的连发位置（主人行与 Bot 行才有；时间分隔、出错行等打断连发，实况卡不打断）。 */
export function bubbleRuns(
	rows: readonly BubbleRow[],
): (BubbleRun | undefined)[] {
	const cls = rows.map((r) => (r.kind === "live" ? null : gapClass(r)));
	const out: (BubbleRun | undefined)[] = new Array(rows.length);
	const neighbor = (i: number, step: 1 | -1): GapClass | undefined => {
		for (let j = i + step; j >= 0 && j < rows.length; j += step) {
			const c = cls[j];
			if (c !== null) return c;
		}
		return undefined;
	};
	for (let i = 0; i < rows.length; i++) {
		const c = cls[i];
		if (c !== "owner" && c !== "bot") continue;
		const joinsPrev = neighbor(i, -1) === c;
		const joinsNext = neighbor(i, 1) === c;
		out[i] = joinsPrev
			? joinsNext
				? "middle"
				: "last"
			: joinsNext
				? "first"
				: "single";
	}
	return out;
}

/** 最后一条消息（不算实况卡）还在流式生成：这时不用再显示「正在输入」。 */
export function tailStreaming(rows: readonly BubbleRow[]): boolean {
	for (let i = rows.length - 1; i >= 0; i--) {
		const row = rows[i] as BubbleRow;
		if (row.kind === "live") continue;
		return (row.kind === "say" || row.kind === "card") && row.streaming;
	}
	return false;
}
