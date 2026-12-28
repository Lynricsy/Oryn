/**
 * 按提问分段的滚动条（`TurnRail`）的纯规则：把转录切成一问一段、排出每段在滚动条上的位置、滚动位置与滚动条位置互换。
 *
 * - 每段的长度按文字量定，不跟着实际高度变：行高是边滚边测出来的，照实际高度画，段会一直挪。滑块在段内按实际滚动位置走。
 * - 正在写的那一轮先占固定长度，写完再定。
 * - 放不下时把相邻的短段合成一段，每段至少 {@link SEG_MIN} px。
 */
import type { Schemas } from "../../api/client";
import type { JsonRecord } from "../../state/message-builder";
import type { TranscriptItem } from "../../state/transcript";
import type { BubbleRow } from "./bubble-rows";

/** 不到这么多问就用普通滚动条 */
export const RAIL_MIN_TURNS = 4;
/** 内容不到这么多屏就用普通滚动条 */
export const RAIL_MIN_SCREENS = 3;
/** 跳到某一问时，那句提问停在页头下面多远 */
export const RAIL_LEAD = 8;
const SEG_MIN = 6;
const SEG_GAP = 2;
/** 各段保底长度最多占这么多，其余按文字量分 */
const FLOOR_SHARE = 0.6;
const BASE = 240;
const TEXT_CAP = 6000;
/** 正在写的那一轮 */
export const LIVE_WEIGHT = 1200;

export interface RailTurn {
	/** 起点那一行的行键 */
	key: string;
	/** 起点那条的序号 */
	seq: number;
	/** 起点行号；还没加载的为 -1 */
	row: number;
	/** 主人的提问；窗口开头还没到第一问的那一截、没加载的为 null */
	message: JsonRecord | null;
	/** 目录里的这一问（还没加载时预览用） */
	outline?: OutlineTurn;
	/** 没做完：最后一条回复出错或被停下 */
	stopped: boolean;
	weight: number;
}

/** 对话目录里的一次提问（`GET threads/{id}/outline`） */
export type OutlineTurn = Schemas["ThreadOutlineTurn"];

/** 这一段是不是主人的一次提问（不是窗口开头那半截） */
export const isQuestion = (turn: RailTurn | undefined): boolean =>
	!!turn && (turn.message !== null || turn.outline !== undefined);

/** 序号落在哪一问（下标）；`turns` 按序号升序。 */
export const turnAt = (turns: readonly RailTurn[], seq: number): number =>
	Math.max(
		0,
		turns.findLastIndex((x) => x.seq <= seq),
	);

const weights = new WeakMap<object, number>();

/** 一条消息的文字量：只数正文，过程与工具输出不算（多半收着）。 */
function weightOf(message: JsonRecord): number {
	const known = weights.get(message);
	if (known !== undefined) return known;
	const { content } = message;
	let n = 0;
	if (typeof content === "string") n = content.length;
	else if (Array.isArray(content))
		for (const b of content as unknown[]) {
			const text = (b as { text?: unknown } | null)?.text;
			if (typeof text === "string") n += text.length;
		}
	n = Math.min(n, TEXT_CAP);
	weights.set(message, n);
	return n;
}

/**
 * 转录切成一问一段。连着的几条主人消息算一问；自动消息不算提问，归在前一问里。
 * `live`：最后一问正在进行。
 */
export function railTurns(
	rows: readonly BubbleRow[],
	keyOf: (row: BubbleRow) => string,
	isOwnerRow: (row: BubbleRow) => boolean,
	live: boolean,
	/** `rows` 出自的转录条目 */
	items: readonly TranscriptItem[],
): RailTurn[] {
	const out: RailTurn[] = [];
	let owner = false;
	for (let i = 0; i < rows.length; i++) {
		const row = rows[i] as BubbleRow;
		const wasOwner = owner;
		owner = isOwnerRow(row);
		if (owner ? !wasOwner : i === 0)
			out.push({
				key: keyOf(row),
				seq: "seq" in row ? row.seq : 0,
				row: i,
				message: owner && row.kind === "message" ? row.message : null,
				stopped: false,
				weight: BASE,
			});
		const turn = out.at(-1);
		if (turn && row.kind === "message") turn.weight += weightOf(row.message);
		else if (turn && row.kind === "say") turn.weight += row.text.length;
	}
	// 做没做完看原始转录：主线气泡里没有被停下的回复那一行。只看最后一条，中途出错、之后接着做完的不算
	let at = 0;
	for (const it of items) {
		if (it.kind !== "message" || it.message.role !== "assistant") continue;
		while (at + 1 < out.length && (out[at + 1] as RailTurn).seq <= it.seq) at++;
		const turn = out[at];
		if (turn)
			turn.stopped =
				it.message.stopReason === "error" ||
				it.message.stopReason === "aborted";
	}
	const last = out.at(-1);
	if (live && last) {
		last.weight = LIVE_WEIGHT;
		last.stopped = false;
	}
	return out;
}

/** 还没加载的一次提问 */
export const aheadTurn = (o: OutlineTurn): RailTurn => ({
	key: `e${o.seq}`,
	seq: o.seq,
	row: -1,
	message: null,
	outline: o,
	stopped: o.stopped !== undefined,
	weight: BASE + o.chars,
});

/**
 * 接上还没加载的那些提问。窗口开头那半截并进它所属的那一问；加载进来之后段长仍按目录的字数，滚动条不因翻页变样
 * （目录里最后一问取的时候可能还没写完，不用它的）。
 */
export function withOutline(
	turns: readonly RailTurn[],
	outline: readonly OutlineTurn[],
	windowStart: number,
): RailTurn[] {
	const known = new Map(outline.slice(0, -1).map((o) => [o.seq, o]));
	const ahead: RailTurn[] = [];
	for (const o of outline) {
		if (o.seq > windowStart) break;
		ahead.push(aheadTurn(o));
	}
	const rest = turns.map((turn) => {
		const o = turn.message ? known.get(turn.seq) : undefined;
		return o
			? {
					...turn,
					weight: BASE + o.chars,
					stopped: turn.stopped || o.stopped !== undefined,
				}
			: turn;
	});
	// 窗口开头不是一次提问的起点：回复的后半，或连着发的几条里靠后的一条
	const owning = ahead.at(-1);
	if (owning) {
		const starts = new Set(outline.map((o) => o.seq));
		const newest = outline.at(-1)?.seq ?? 0;
		const whole = rest.findIndex(
			(turn) =>
				turn.message !== null && (turn.seq > newest || starts.has(turn.seq)),
		);
		const half = rest.splice(0, whole < 0 ? rest.length : whole).at(-1);
		if (half && rest.length === 0) owning.stopped = half.stopped;
	}
	return [...ahead, ...rest];
}

export interface RailSeg {
	/** 首尾两问的下标（含） */
	from: number;
	to: number;
	top: number;
	height: number;
}
export interface RailLayout {
	height: number;
	segs: RailSeg[];
	/** 每问在滚动条上的上下边 */
	tops: number[];
	bottoms: number[];
}

/** 相邻的并到文字量至少 `floor`；最后剩下的一小截并进前一段。 */
function group(sizes: readonly number[], floor: number): RailSeg[] {
	const out: RailSeg[] = [];
	let from = 0;
	let sum = 0;
	for (let i = 0; i < sizes.length; i++) {
		sum += sizes[i] as number;
		if (sum < floor) continue;
		out.push({ from, to: i, top: 0, height: 0 });
		from = i + 1;
		sum = 0;
	}
	const last = out.at(-1);
	if (from < sizes.length) {
		if (last) last.to = sizes.length - 1;
		else out.push({ from, to: sizes.length - 1, top: 0, height: 0 });
	}
	return out;
}

export function layoutRail(
	sizes: readonly number[],
	height: number,
): RailLayout {
	const room = Math.max(
		1,
		Math.floor((height * FLOOR_SHARE) / (SEG_MIN + SEG_GAP)),
	);
	const total = sizes.reduce((a, b) => a + b, 0);
	let segs = group(sizes, 0);
	if (segs.length > room) {
		// 找刚好放得下的最小并段门槛
		let lo = 0;
		let hi = total;
		for (let k = 0; k < 24; k++) {
			const mid = (lo + hi) / 2;
			if (group(sizes, mid).length > room) lo = mid;
			else hi = mid;
		}
		segs = group(sizes, hi);
	}
	const free = Math.max(
		0,
		height - segs.length * SEG_MIN - (segs.length - 1) * SEG_GAP,
	);
	const tops: number[] = [];
	const bottoms: number[] = [];
	let y = 0;
	for (const seg of segs) {
		let sum = 0;
		for (let i = seg.from; i <= seg.to; i++) sum += sizes[i] as number;
		seg.top = y;
		seg.height = SEG_MIN + (free * sum) / total;
		let at = y;
		for (let i = seg.from; i <= seg.to; i++) {
			tops[i] = at;
			at += (seg.height * (sizes[i] as number)) / sum;
			bottoms[i] = at;
		}
		y += seg.height + SEG_GAP;
	}
	return { height, segs, tops, bottoms };
}

/** 最后一个不大于 `value` 的下标（`list` 升序）；都大于时为 0。 */
function lastAtMost(list: ArrayLike<number>, value: number): number {
	let lo = 0;
	let hi = list.length - 1;
	while (lo < hi) {
		const mid = (lo + hi + 1) >> 1;
		if ((list[mid] as number) <= value) lo = mid;
		else hi = mid - 1;
	}
	return lo;
}

const clamp01 = (n: number) => Math.min(1, Math.max(0, n));

export interface RailPos {
	/** 第几问（下标） */
	turn: number;
	/** 在这一问里走到了多少（0–1） */
	part: number;
}

/** 滚动条上的位置 → 第几问的多少。 */
export function posAt(layout: RailLayout, y: number): RailPos {
	const turn = lastAtMost(layout.tops, y);
	const top = layout.tops[turn] as number;
	const size = (layout.bottoms[turn] as number) - top;
	return { turn, part: size > 0 ? clamp01((y - top) / size) : 0 };
}

export function railY(layout: RailLayout, pos: RailPos): number {
	const top = layout.tops[pos.turn] as number;
	return top + ((layout.bottoms[pos.turn] as number) - top) * pos.part;
}

/** 内容里的位置 → 第几问的多少。`starts` 是各问的起点，`end` 是最后一问的末尾。 */
export function posOf(
	starts: readonly number[],
	end: number,
	offset: number,
): RailPos {
	const turn = lastAtMost(starts, offset);
	const start = starts[turn] as number;
	const size = (starts[turn + 1] ?? end) - start;
	return { turn, part: size > 0 ? clamp01((offset - start) / size) : 0 };
}

export function offsetOf(
	starts: readonly number[],
	end: number,
	pos: RailPos,
): number {
	const start = starts[pos.turn] as number;
	return start + ((starts[pos.turn + 1] ?? end) - start) * pos.part;
}

export interface RailView {
	layout: RailLayout;
	starts: readonly number[];
	end: number;
	/** 滚动位置与它的上限 */
	top: number;
	max: number;
	/** 露在页头与输入坞之间的那一截内容 */
	from: number;
	to: number;
}

/**
 * 滑块的上边。以一个从视口顶边匀速移到底边的焦点定位（滚到顶时看顶边，滚到底时看底边），两端都能贴边，
 * 而且滚动位置越大滑块一定越靠下：各段的疏密差得再多，拖动时也不会往回跳。
 */
export function thumbTop(v: RailView, size: number): number {
	const { height } = v.layout;
	const focus = v.from + (v.to - v.from) * Math.min(1, v.top / v.max);
	const y = railY(v.layout, posOf(v.starts, v.end, focus));
	return y * (1 - size / height);
}

/** 滑块在 `held.y` 时，焦点落在滚动条的哪个高度。 */
export function railFocus(
	{ height }: RailLayout,
	held: { y: number; size: number },
): number {
	return (held.y * height) / Math.max(1, height - held.size);
}

/** `thumbTop` 反过来：滑块上边拖到 `y` 时的滚动位置。 */
export function dragOffset(
	v: RailView,
	held: { y: number; size: number },
): number {
	const focus = offsetOf(
		v.starts,
		v.end,
		posAt(v.layout, railFocus(v.layout, held)),
	);
	// focus = 滚动位置 + 顶边到内容的距离 + 视口高 × 滚动位置 / 上限
	const top = (focus - (v.from - v.top)) / (1 + (v.to - v.from) / v.max);
	return Math.min(v.max, Math.max(0, top));
}

/** 滚动条上的标记：没做完、等主人回答、上次看到这里、查找命中 */
export interface RailMark {
	kind: "stopped" | "waiting" | "seen" | "hit";
	y: number;
}
export interface RailMarkSource {
	/** 正在等主人回答 */
	waiting: boolean;
	/** 上次看到哪一条（序号） */
	seen: number | null;
	/** 查找命中的序号；查找没开为 null */
	hits: readonly number[] | null;
	/** 最后一条的序号 */
	lastSeq: number;
}
/** 同一种标记挨得比这还近就只画一个 */
const MARK_GAP = { stopped: 8, waiting: 0, seen: 0, hit: 4 };

/** 查找时只标命中，其余的让开。 */
export function railMarks(
	turns: readonly RailTurn[],
	layout: RailLayout,
	{ waiting, seen, hits, lastSeq }: RailMarkSource,
): RailMark[] {
	const out: RailMark[] = [];
	const put = (kind: RailMark["kind"], y: number) => {
		const prev = out.findLast((m) => m.kind === kind);
		if (!prev || Math.abs(y - prev.y) >= MARK_GAP[kind]) out.push({ kind, y });
	};
	const seqs = turns.map((x) => x.seq);
	const at = (seq: number) =>
		railY(layout, posOf(seqs, Math.max(lastSeq, seqs.at(-1) ?? 0) + 1, seq));
	if (hits) {
		for (const seq of hits) put("hit", at(seq));
		return out;
	}
	turns.forEach((turn, i) => {
		if (turn.stopped)
			put(
				"stopped",
				((layout.tops[i] as number) + (layout.bottoms[i] as number)) / 2,
			);
	});
	if (seen !== null) put("seen", at(seen + 1));
	if (waiting) put("waiting", layout.height - 6);
	return out;
}
