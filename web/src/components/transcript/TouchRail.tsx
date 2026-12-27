/**
 * 手机与触屏上的回翻（对应桌面的 `TurnRail`）：不放常驻的细条，滚动仍由系统来。
 *
 * - 快速滑过去时右侧出现把手，按住上下拖，旁边报第几问；松手停在那一问，停下一会儿自己消失。离屏幕边 26px，让开系统返回手势。
 * - 慢慢翻时顶上写着正在看哪一问，点它打开「我的提问」。把手对读屏隐藏，列表是同一件事的文字版。
 */
import type { VirtualItem, Virtualizer } from "@tanstack/react-virtual";
import {
	type Key,
	type PointerEvent,
	type ReactNode,
	type RefObject,
	useCallback,
	useEffect,
	useImperativeHandle,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { formatShortDateTime } from "../../lib/format";
import { Icon } from "../ui/icons";
import { questionText, type RailHandle } from "./TurnRail";
import {
	isQuestion,
	layoutRail,
	offsetOf,
	posAt,
	posOf,
	type RailLayout,
	type RailPos,
	type RailTurn,
	railY,
} from "./turn-rail";

/** 这么短的时间里翻过这么多屏，算在快速滑 */
const FAST_MS = 450;
const FAST_SCREENS = 0.7;
/** 两次按下之间挪了这么多，就不是手指滑的 */
const JUMPED = 48;
const GRIP_STAY_MS = 1400;
const HERE_STAY_MS = 3200;
/** 松手后这么久没再滚，惯性就算停了 */
const SWIPE_END_MS = 150;
const GRIP_H = 52;
/** 把手的行程：上面给提问条、下面给「回到底部」留的地方 */
const PAD_TOP = 48;
const PAD_BOTTOM = 52;

type Mark = { at: number; key?: Key; index: number; past: number };

/** 记下此刻画面顶上是哪一行、露出到哪里。 */
function mark(rows: readonly VirtualItem[], top: number): Mark {
	let lo = 0;
	let hi = rows.length - 1;
	while (lo < hi) {
		const mid = (lo + hi + 1) >> 1;
		if ((rows[mid] as VirtualItem).start <= top) lo = mid;
		else hi = mid - 1;
	}
	const row = rows[lo];
	return {
		at: performance.now(),
		key: row?.key,
		index: lo,
		past: top - (row?.start ?? 0),
	};
}

/** 从那时起内容在画面里挪了多少：上面补进一页、量准行高会改 scrollTop，但画面没动，不能算。 */
function moved(rows: readonly VirtualItem[], from: Mark, top: number): number {
	const row =
		rows[from.index]?.key === from.key
			? rows[from.index]
			: rows.find((x) => x.key === from.key);
	return row ? Math.abs(top - row.start - from.past) : 0;
}

/** 序号是 `seq` 的那一问排第几。 */
const turnAt = (turns: readonly RailTurn[], seq: number): number =>
	Math.max(
		0,
		turns.findLastIndex((x) => x.seq <= seq),
	);

export function TouchRail({
	scrollRef,
	virtualizer,
	turns,
	partial,
	insetTop,
	insetBottom,
	trayTop,
	onJump,
	onDrag,
	onDragEnd,
	onEnd,
	onList,
	covered,
	handle,
}: {
	scrollRef: RefObject<HTMLDivElement | null>;
	virtualizer: Virtualizer<HTMLDivElement, Element>;
	turns: readonly RailTurn[];
	/** 不知道前面还有几问：不写「第几问」 */
	partial: boolean;
	insetTop: number;
	insetBottom: number;
	/** 输入坞顶边离底部多远 */
	trayTop: number;
	onJump: (turn: RailTurn, keyboard: boolean) => void;
	onDrag: (scrollTop: number) => void;
	onDragEnd: (movedUp: boolean) => void;
	onEnd: () => void;
	/** 打开「我的提问」；没有时（分享页）不显示提问条 */
	onList?: () => void;
	/** 顶上有别的浮层，提问条让开 */
	covered: boolean;
	handle: RefObject<RailHandle | null>;
}): ReactNode {
	const { t } = useTranslation();
	const gripRef = useRef<HTMLDivElement>(null);
	const [grip, setGrip] = useState(false);
	/** 顶上写的是哪一问 */
	const [here, setHere] = useState<number | null>(null);
	/** 拖着时指着哪一问 */
	const [held, setHeld] = useState<number | null>(null);
	const drag = useRef<{
		id: number;
		grab: number;
		/** 按下时的提问与刻度：拖到一半目录才到、多出上百问，手指下的刻度也不变 */
		turns: readonly RailTurn[];
		layout: RailLayout;
		/** 指着的那一问的序号 */
		seq: number;
		pos: RailPos;
		end: boolean;
	} | null>(null);
	const live = useRef({ turns, insetTop, insetBottom, trayTop, onList });
	live.current = { turns, insetTop, insetBottom, trayTop, onList };
	const sizeKey = turns.map((x) => Math.round(x.weight)).join();
	// 行程随输入坞高矮变，段的比例不变：按固定高度排，用时再换算
	const layout = useMemo(
		() => layoutRail(sizeKey.split(",").map(Number), 1000),
		[sizeKey],
	);

	const geometry = useCallback(() => {
		const el = scrollRef.current;
		const { turns, insetTop, insetBottom, trayTop } = live.current;
		if (!el || layout.tops.length !== turns.length) return null;
		const rows = virtualizer.measurementsCache;
		const total = virtualizer.getTotalSize();
		const from = insetTop + PAD_TOP;
		return {
			el,
			rows,
			starts: turns.map((x) => (x.row < 0 ? 0 : (rows[x.row]?.start ?? total))),
			end: total - insetBottom,
			from,
			reach: Math.max(
				1,
				el.clientHeight - trayTop - PAD_BOTTOM - GRIP_H - from,
			),
		};
	}, [scrollRef, virtualizer, layout]);
	const seqNow = useCallback(() => {
		const g = geometry();
		if (!g) return null;
		const at = g.el.scrollTop + live.current.insetTop + 24;
		return live.current.turns[posOf(g.starts, g.end, at).turn]?.seq ?? null;
	}, [geometry]);

	/** 手指滑起来的（含惯性）；跳转、贴底跟随这些不算 */
	const swiping = useRef(false);
	const touching = useRef(false);
	/** 最近 `FAST_MS` 里画面停过的地方，旧的在前 */
	const trail = useRef<Mark[]>([]);
	const lastTop = useRef<Mark>({ at: 0, index: 0, past: 0 });
	const rest = useRef(0);
	const restSwipe = useCallback(() => {
		window.clearTimeout(rest.current);
		rest.current = window.setTimeout(() => {
			swiping.current = false;
		}, SWIPE_END_MS);
	}, []);
	const timers = useRef<{ grip?: number; here?: number }>({});
	const later = useCallback((which: "grip" | "here", ms: number) => {
		window.clearTimeout(timers.current[which]);
		timers.current[which] = window.setTimeout(() => {
			if (drag.current) return;
			if (which === "grip") setGrip(false);
			else setHere(null);
		}, ms);
	}, []);
	const frame = useRef(0);
	const paintNow = useCallback(() => {
		const node = gripRef.current;
		// 没在滑、把手也没露着：流式跟随时每帧都会来，什么也不用算
		if (!swiping.current && node?.dataset.on === undefined) return;
		const g = geometry();
		if (!g || !node || drag.current) return;
		const { turns, insetTop, onList } = live.current;
		const top = g.el.scrollTop;
		const pos = posOf(g.starts, g.end, top + insetTop + 4);
		const y = railY(layout, pos) / layout.height;
		node.style.transform = `translateY(${g.from + y * g.reach}px)`;
		if (!swiping.current) return;
		const atEnd = g.el.scrollHeight - top - g.el.clientHeight < 48;
		// 惯性还在走才续；到底后跟着新内容走的不算
		if (
			!touching.current &&
			!atEnd &&
			moved(g.rows, lastTop.current, top) > 0.5
		)
			restSwipe();
		const last = mark(g.rows, top);
		lastTop.current = last;
		const seen = trail.current;
		seen.push(last);
		while (last.at - (seen[0] as Mark).at > FAST_MS) seen.shift();
		const far = g.el.clientHeight * FAST_SCREENS;
		// 和最远的比：翻过头马上滑回来，前一段不能抵掉后一段
		if (seen.some((from) => moved(g.rows, from, top) > far)) {
			setGrip(true);
			later("grip", GRIP_STAY_MS);
		}
		if (!onList) return;
		const turn = turns[pos.turn];
		// 那句提问自己还露着就不用再写一遍
		const gone =
			turn !== undefined &&
			(turn.row < 0 || (g.rows[turn.row]?.end ?? 0) < top + insetTop);
		const shows = !atEnd && isQuestion(turn);
		// 出来之后一路换字，不因为路过的提问正好露着就闪一下
		setHere((prev) => (shows && (gone || prev !== null) ? pos.turn : null));
		later("here", HERE_STAY_MS);
	}, [geometry, layout, later, restSwipe]);
	const paint = useCallback(() => {
		if (frame.current) return;
		frame.current = requestAnimationFrame(() => {
			frame.current = 0;
			paintNow();
		});
	}, [paintNow]);
	useImperativeHandle(
		handle,
		() => ({
			paint,
			seq: seqNow,
			get dragging() {
				return drag.current !== null;
			},
		}),
		[paint, seqNow],
	);
	useEffect(() => {
		const el = scrollRef.current;
		if (!el) return;
		// 再按下就不算在滑了：之后点「回到底部」这类跳转不会把把手带出来
		const onStart = (e: TouchEvent) => {
			touching.current = e.target instanceof Node && el.contains(e.target);
			swiping.current = false;
		};
		const onMove = () => {
			if (!swiping.current) {
				const rows = virtualizer.measurementsCache;
				// 连着快滑几下接着算；两下之间画面自己跳走了（点了按钮）就从头算
				if (moved(rows, lastTop.current, el.scrollTop) > JUMPED)
					trail.current = [];
				lastTop.current = mark(rows, el.scrollTop);
				trail.current.push(lastTop.current);
			}
			window.clearTimeout(rest.current);
			swiping.current = true;
		};
		const onEnd = (e: TouchEvent) => {
			if (e.touches.length > 0) return;
			touching.current = false;
			if (swiping.current) restSwipe();
		};
		window.addEventListener("touchstart", onStart, { passive: true });
		el.addEventListener("touchmove", onMove, { passive: true });
		window.addEventListener("touchend", onEnd);
		window.addEventListener("touchcancel", onEnd);
		const pending = timers.current;
		return () => {
			window.removeEventListener("touchstart", onStart);
			el.removeEventListener("touchmove", onMove);
			window.removeEventListener("touchend", onEnd);
			window.removeEventListener("touchcancel", onEnd);
			window.clearTimeout(rest.current);
			cancelAnimationFrame(frame.current);
			frame.current = 0;
			window.clearTimeout(pending.grip);
			window.clearTimeout(pending.here);
			el.style.overflowY = "";
		};
	}, [scrollRef, virtualizer, restSwipe]);

	// 拖着时目录到了、更早的一页并进来了：下标全变，重新认出指着的那一问
	useLayoutEffect(() => {
		const now = drag.current;
		if (!now) return;
		const turn = now.end ? turns.length - 1 : turnAt(turns, now.seq);
		if (turn === now.pos.turn) return;
		now.pos = { ...now.pos, turn };
		setHeld(turn);
	}, [turns]);

	const onDown = (e: PointerEvent<HTMLDivElement>) => {
		const g = geometry();
		if (!g || drag.current) return;
		e.preventDefault();
		e.currentTarget.setPointerCapture(e.pointerId);
		const box = e.currentTarget.getBoundingClientRect();
		const pos = posOf(g.starts, g.end, g.el.scrollTop + insetTop + 4);
		drag.current = {
			id: e.pointerId,
			grab: e.clientY - box.top,
			turns,
			layout,
			seq: turns[pos.turn]?.seq ?? 0,
			pos,
			end: false,
		};
		// 惯性还没停时 iOS 会盖掉这里写的位置：先让它停下
		g.el.style.overflowY = "hidden";
		setHere(null);
		setHeld(pos.turn);
	};
	const onMove = (e: PointerEvent<HTMLDivElement>) => {
		const g = geometry();
		const now = drag.current;
		if (!g || now?.id !== e.pointerId) return;
		const y = e.clientY - g.el.getBoundingClientRect().top - now.grab - g.from;
		const part = Math.min(1, Math.max(0, y / g.reach));
		e.currentTarget.style.transform = `translateY(${g.from + part * g.reach}px)`;
		const at = posAt(now.layout, part * now.layout.height);
		now.seq = now.turns[at.turn]?.seq ?? 0;
		now.pos = { turn: turnAt(turns, now.seq), part: at.part };
		now.end = part >= 1;
		// 拖到底就是最新一问，包括拖着时才来的
		if (now.end) now.pos = { turn: turns.length - 1, part: 1 };
		setHeld(now.pos.turn);
		if ((turns[now.pos.turn]?.row ?? -1) >= 0)
			onDrag(offsetOf(g.starts, g.end, now.pos) - insetTop);
	};
	const onUp = (e: PointerEvent<HTMLDivElement>) => {
		const now = drag.current;
		if (now?.id !== e.pointerId) return;
		drag.current = null;
		const el = scrollRef.current;
		if (el) el.style.overflowY = "";
		setHeld(null);
		later("grip", GRIP_STAY_MS);
		onDragEnd(false);
		if (e.type !== "pointerup") return;
		const turn = turns[now.pos.turn];
		if (now.end) onEnd();
		else if (turn) onJump(turn, false);
	};

	const first = isQuestion(turns[0]) ? 0 : 1;
	const textOf = (i: number) => {
		const turn = turns[i];
		if (!turn || !isQuestion(turn)) return t("transcript.rail.before");
		return (
			(turn.message ? questionText(turn.message) : turn.outline?.text) ||
			t("transcript.rail.noText")
		);
	};
	const numberOf = (i: number) =>
		partial || i < first
			? ""
			: t("transcript.rail.count", {
					i: i + 1 - first,
					n: turns.length - first,
				});
	const turn = held === null ? undefined : turns[held];
	const at = turn?.message?.timestamp ?? turn?.outline?.at;
	return (
		<>
			{here !== null && !covered && (
				<button
					type="button"
					data-testid="rail-here"
					aria-label={t("transcript.questions.open", { text: textOf(here) })}
					className="pop-in absolute inset-x-3.5 border border-border bg-panel shadow-md z-20 flex h-9 items-center gap-2 rounded-full px-3.5 text-left text-sm"
					style={{ top: insetTop + 4 }}
					onClick={() => {
						setHere(null);
						onList?.();
					}}
				>
					<span className="shrink-0 text-muted text-xs tabular-nums">
						{numberOf(here)}
					</span>
					<span className="min-w-0 flex-1 truncate">{textOf(here)}</span>
					<Icon
						name="listBullets"
						size={14}
						aria-hidden
						className="shrink-0 text-muted"
					/>
				</button>
			)}
			<div
				ref={gripRef}
				aria-hidden
				data-testid="rail-grip"
				data-on={grip || held !== null ? "" : undefined}
				data-held={held !== null ? "" : undefined}
				className="touch-rail-grip"
				onPointerDown={onDown}
				onPointerMove={onMove}
				onPointerUp={onUp}
				onPointerCancel={onUp}
				onLostPointerCapture={onUp}
			>
				<span className="border border-border bg-panel shadow-md">
					<Icon name="chevronUp" size={12} weight="bold" />
					<Icon name="chevronDown" size={12} weight="bold" />
				</span>
				{held !== null && (
					<div
						data-testid="rail-grip-card"
						className="absolute top-0 right-13 border border-border bg-panel shadow-md flex w-58 flex-col gap-0.5 rounded-xl px-3 py-2 text-sm"
					>
						<span className="text-faint text-xs tabular-nums">
							{[
								numberOf(held),
								typeof at === "number" ? formatShortDateTime(at) : "",
							]
								.filter(Boolean)
								.join(" · ")}
						</span>
						<span className="line-clamp-3 break-words leading-snug">
							{textOf(held)}
						</span>
						{(turn?.row ?? 0) < 0 && (
							<span className="text-faint text-xs">
								{t("transcript.rail.release")}
							</span>
						)}
					</div>
				)}
			</div>
		</>
	);
}
