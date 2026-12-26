/**
 * 长回合的过程按段看：每段一行，点开是原来的工具卡。
 *
 * 分段只看记录里有的东西：agent 说了话再动手，这句话就是这一段的标题；没说话的，一条消息（并行的几次调用在同一条里）一段，
 * 标题由段落行从调用的意图或参数取。不归纳阶段，也不调用模型。
 * 说完的答复不属于任何一段，也不当标题；答复、主人的插话把前后隔成两段。
 */
import type { JsonRecord } from "../../state/message-builder";
import { isRecord } from "../../tool-render/util";
import { isProse } from "./thinking-presentation";

/** 到这么多步为止，点开直接是原来的卡：7、8 张收起的卡一屏看得完，再多才值得先按段。 */
export const SHORT_STEPS = 8;
/** 段数到这里为止全部列出；更多时中间的收成一行。 */
const LISTED = 8;
/** 中间收起时开头、末尾各留几段。 */
const HEAD = 2;
const TAIL = 3;
/** 进行中：折叠行下面留最近几段。 */
export const LIVE_SEGMENTS = 3;

export interface FoldSegment<Call> {
	/** 开合状态的键，也是滚动锚点。 */
	key: string;
	/** 段落行画在这一行上面。 */
	start: number;
	/** 这一段的全部行（含夹在里面的通知、顾问消息）。 */
	rows: number[];
	calls: Call[];
	/** agent 动手之前说的话（一行，已去掉 Markdown 记号）。 */
	note?: string;
}

/** 分段时一行有的东西；没有调用也没有话的行（思考、通知）给 `null`，一直显示的行给 `"break"`。 */
export type SegmentRow<Call> = {
	key: string;
	calls: Call[];
	note?: string;
};

export function segmentsOf<Call>(
	from: number,
	to: number,
	rowAt: (i: number) => SegmentRow<Call> | null | "break",
): FoldSegment<Call>[] {
	const out: FoldSegment<Call>[] = [];
	let cur: FoldSegment<Call> | undefined;
	let waiting: number[] = [];
	for (let i = from; i < to; i++) {
		const row = rowAt(i);
		if (row === "break") {
			cur = undefined;
			waiting = [];
		} else if (row === null) {
			(cur?.rows ?? waiting).push(i);
		} else if (
			cur?.note !== undefined &&
			row.note === undefined &&
			cur.calls.length + row.calls.length <= SHORT_STEPS
		) {
			cur.rows.push(i);
			cur.calls.push(...row.calls);
		} else {
			const rows: number[] = [...waiting, i];
			waiting = [];
			cur = {
				key: `seg:${row.key}`,
				start: rows[0] as number,
				rows,
				calls: [...row.calls],
				note: row.note,
			};
			out.push(cur);
		}
	}
	return out;
}

/**
 * 流式中每个增量都会重新分段：内容没变的段沿用上次的对象，段落行不跟着重画。
 */
export function keepSegments<Call extends { id: string; args?: unknown }>(
	prev: readonly FoldSegment<Call>[] | undefined,
	next: FoldSegment<Call>[],
): FoldSegment<Call>[] {
	if (!prev) return next;
	const byKey = new Map(prev.map((s) => [s.key, s]));
	return next.map((s) => {
		const old = byKey.get(s.key);
		return old &&
			old.start === s.start &&
			old.note === s.note &&
			old.rows.length === s.rows.length &&
			old.calls.length === s.calls.length &&
			old.calls.every(
				(c, i) => c.id === s.calls[i]?.id && c.args === s.calls[i]?.args,
			)
			? old
			: s;
	});
}

/** 消息里 agent 说的第一行话，去掉标题、加粗与行内代码的记号。 */
export function noteOf(message: JsonRecord): string | undefined {
	if (!Array.isArray(message.content)) return undefined;
	const block = message.content.find(isProse);
	if (!isRecord(block)) return undefined;
	const text = String(block.type === "text" ? block.text : block.thinking);
	for (const line of text.split("\n")) {
		const flat = line
			.replace(/^\s*(?:#{1,6}|[-*>])\s+/, "")
			.replace(/\*\*|__|`/g, "")
			.trim();
		if (flat) return flat.slice(0, 240);
	}
	return undefined;
}

export type SegmentLine<Call> =
	| { kind: "segment"; segment: FoldSegment<Call>; open: boolean }
	/** `key` 是收着的第一段的键：点开后那一段就在原处，滚动按它对齐 */
	| { kind: "gap"; key: string; segments: number; steps: number };

/**
 * 要画的段落行：行号 → 段落行，或「中间还有 N 段」。点开过的段一直列出。
 * `live`：折叠行收着的进行中回合，只留最近几段。`marked`：失败或转入后台的调用，所在的段不收进中间。
 */
export function segmentLines<Call>(
	segments: readonly FoldSegment<Call>[],
	{
		live,
		gapsOpen,
		isOpen,
		marked,
	}: {
		live: boolean;
		gapsOpen: boolean;
		isOpen: (key: string) => boolean;
		marked: (call: Call) => boolean;
	},
): Map<number, SegmentLine<Call>> {
	const out = new Map<number, SegmentLine<Call>>();
	const n = segments.length;
	const clip = !live && !gapsOpen && n > LISTED;
	let gap: Extract<SegmentLine<Call>, { kind: "gap" }> | undefined;
	const single = (at: number) => {
		// 只收一段省不下高度：直接列出来
		const segment = segments[at];
		if (gap?.segments === 1 && segment)
			out.set(segment.start, { kind: "segment", segment, open: false });
	};
	segments.forEach((segment, k) => {
		const open = isOpen(segment.key);
		let listed = open || !(live || clip);
		if (!listed)
			listed = live
				? k >= n - LIVE_SEGMENTS
				: k < HEAD || k >= n - TAIL || segment.calls.some(marked);
		if (listed) {
			single(k - 1);
			gap = undefined;
			out.set(segment.start, { kind: "segment", segment, open });
		} else if (clip) {
			if (!gap) {
				gap = { kind: "gap", key: segment.key, segments: 0, steps: 0 };
				out.set(segment.start, gap);
			}
			gap.segments++;
			gap.steps += segment.calls.length;
		}
	});
	return out;
}
