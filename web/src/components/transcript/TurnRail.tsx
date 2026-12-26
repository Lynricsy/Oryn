/**
 * 高级滚动条（桌面，长对话）：每段是主人的一次提问，滑块仍按实际滚动位置走。规则见 `turn-rail.ts`。
 *
 * - 只换画法，不接管滚动：滚轮、触控板、键盘都还是浏览器在滚转录本身。滚动条画在转录右边缘上面、自己不接指针；
 *   落在那一条里的按下与悬停由转录容器上的监听认出来，所以指针停在上面时滚轮照常。
 * - 悬停出预览、点一段跳到那一问、按住滑块拖动。拖选文字经过时不出预览；触屏不走这里。
 * - 键盘与读屏：整条是一个 slider，只占一个 Tab 位，方向键逐问走。
 * - 滚动途中只直接改滑块的样式，不经 React。
 */
import type { Virtualizer } from "@tanstack/react-virtual";
import {
	type KeyboardEvent,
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
import { plainSnippet } from "../../lib/plain-snippet";
import { splitAttBlocks } from "../../lib/user-tokens";
import type { JsonRecord } from "../../state/message-builder";
import { textOfContent } from "./MessageView";
import {
	layoutRail,
	offsetOf,
	posAt,
	posOf,
	RAIL_LEAD,
	type RailLayout,
	type RailTurn,
	railY,
} from "./turn-rail";

/** 滚动条占的宽度：悬停与按下都算这么宽 */
const ZONE = 18;
const THUMB_MIN = 28;
/** 底边留白，与右下角圆角错开 */
const FOOT = 10;
const CARD_W = 288;
/** 合并的一段里最多列几问 */
const CARD_ROWS = 5;

let barWidth: number | undefined;
/** 本机普通滚动条占的宽度（悬浮式的为 0）。 */
export function scrollbarWidth(): number {
	if (barWidth !== undefined) return barWidth;
	const probe = document.createElement("div");
	probe.style.cssText =
		"position:absolute;visibility:hidden;width:80px;height:80px;overflow-y:scroll";
	document.body.append(probe);
	barWidth = probe.offsetWidth - probe.clientWidth;
	probe.remove();
	return barWidth;
}

export interface RailHandle {
	/** 滚动位置或内容高度变了：下一帧重画滑块 */
	paint(): void;
	/** 主人正按着滑块 */
	dragging: boolean;
}

/** 提问在预览里的一行文字：去掉附件块与排版符号。 */
export function questionText(message: JsonRecord): string {
	const text = splitAttBlocks(textOfContent(message.content))
		.map((b) => (b.kind === "text" ? b.text : ""))
		.join(" ");
	return plainSnippet(text).text.replace(/\s+/g, " ").trim().slice(0, 240);
}

export function TurnRail({
	scrollRef,
	virtualizer,
	turns,
	partial,
	insetTop,
	insetBottom,
	onJump,
	onDrag,
	onDragEnd,
	onEnd,
	handle,
}: {
	scrollRef: RefObject<HTMLDivElement | null>;
	virtualizer: Virtualizer<HTMLDivElement, Element>;
	turns: readonly RailTurn[];
	/** 前面还有没加载的对话：不写「第几问」 */
	partial: boolean;
	insetTop: number;
	insetBottom: number;
	/** 跳到第几段；`keyboard` 时不留「回到刚才」 */
	onJump: (turn: RailTurn, keyboard: boolean) => void;
	/** 拖到这个滚动位置 */
	onDrag: (scrollTop: number) => void;
	onDragEnd: () => void;
	/** 回到最新并跟随 */
	onEnd: () => void;
	handle: RefObject<RailHandle | null>;
}): ReactNode {
	const { t } = useTranslation();
	const railRef = useRef<HTMLDivElement>(null);
	const thumbRef = useRef<HTMLDivElement>(null);
	const [height, setHeight] = useState(0);
	// 段只在提问增减、某一轮写完、滚动条高度变化时重排；流式输出的每一帧都不动它
	const sizeKey = turns.map((x) => Math.round(x.weight)).join();
	const layout = useMemo<RailLayout | null>(
		() =>
			height > 0 && sizeKey
				? layoutRail(sizeKey.split(",").map(Number), height)
				: null,
		[sizeKey, height],
	);
	const [near, setNear] = useState(false);
	const [grabbed, setGrabbed] = useState(false);
	/** 预览哪一问，以及卡片对着滚动条上的哪个高度 */
	const [hover, setHover] = useState<{ turn: number; y: number } | null>(null);

	const latest = {
		turns,
		layout,
		insetTop,
		insetBottom,
		onJump,
		onDrag,
		onDragEnd,
	};
	const live = useRef(latest);
	live.current = latest;
	const drag = useRef<{ grab: number; size: number; y: number } | null>(null);
	const frame = useRef(0);
	const thumb = useRef({ top: 0, size: 0 });

	const geometry = useCallback(() => {
		const el = scrollRef.current;
		const { turns, layout, insetTop, insetBottom } = live.current;
		if (!el || !layout || layout.tops.length !== turns.length) return null;
		const rows = virtualizer.measurementsCache;
		const total = virtualizer.getTotalSize();
		return {
			el,
			layout,
			starts: turns.map((x) => rows[x.row]?.start ?? total),
			end: total - insetBottom,
			max: Math.max(1, el.scrollHeight - el.clientHeight),
			from: el.scrollTop + insetTop,
			to: el.scrollTop + el.clientHeight - insetBottom,
		};
	}, [scrollRef, virtualizer]);

	const paintNow = useCallback(() => {
		const bar = thumbRef.current;
		const g = geometry();
		if (!bar || !g) return;
		const now = posOf(g.starts, g.end, g.from + RAIL_LEAD + 1);
		const from = railY(g.layout, posOf(g.starts, g.end, g.from));
		const to = railY(g.layout, posOf(g.starts, g.end, g.to));
		let size = Math.max(THUMB_MIN, to - from);
		// 保底长度多出来的部分按滚动进度分给上下两头，两端都能贴边
		let top = from - (size - (to - from)) * (g.el.scrollTop / g.max);
		if (drag.current) ({ size, y: top } = drag.current);
		top = Math.min(Math.max(0, top), g.layout.height - size);
		thumb.current = { top, size };
		bar.style.height = `${size}px`;
		bar.style.transform = `translateY(${top}px)`;
		const rail = railRef.current;
		if (!rail || rail.ariaValueNow === String(now.turn + 1)) return;
		rail.ariaValueNow = String(now.turn + 1);
		rail.setAttribute("aria-valuetext", describe.current(now.turn));
	}, [geometry]);
	const paint = useCallback(() => {
		if (frame.current) return;
		frame.current = requestAnimationFrame(() => {
			frame.current = 0;
			paintNow();
		});
	}, [paintNow]);
	const dragging = useRef(false);
	useImperativeHandle(
		handle,
		() => ({
			paint,
			get dragging() {
				return dragging.current;
			},
		}),
		[paint],
	);
	useEffect(
		() => () => {
			cancelAnimationFrame(frame.current);
			frame.current = 0;
		},
		[],
	);

	useLayoutEffect(() => {
		const el = scrollRef.current;
		if (!el) return;
		const measure = () =>
			setHeight(Math.max(0, el.clientHeight - insetTop - FOOT));
		measure();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(measure);
		ro.observe(el);
		return () => ro.disconnect();
	}, [scrollRef, insetTop]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 段重排、转录增减之后重画滑块
	useLayoutEffect(paint, [paint, layout, turns, insetBottom]);

	const questionOf = (i: number): string => {
		const message = turns[i]?.message;
		if (!message) return t("transcript.rail.before");
		return questionText(message) || t("transcript.rail.noText");
	};
	const first = turns[0]?.message ? 0 : 1;
	const describe = useRef<(i: number) => string>(() => "");
	describe.current = (i) =>
		partial || i < first
			? questionOf(i)
			: t("transcript.rail.value", {
					i: i + 1 - first,
					n: turns.length - first,
					text: questionOf(i),
				});

	useEffect(() => {
		const el = scrollRef.current;
		if (!el) return;
		/** 指针在滚动条里时的纵向位置；不在里面为 null */
		const within = (e: PointerEvent | globalThis.MouseEvent) => {
			const { layout, insetTop } = live.current;
			if (!layout) return null;
			const box = el.getBoundingClientRect();
			const y = e.clientY - box.top - insetTop;
			return e.clientX >= box.right - ZONE &&
				e.clientX <= box.right &&
				y >= 0 &&
				y <= layout.height
				? y
				: null;
		};
		const leave = () => {
			if (drag.current) return;
			setNear(false);
			setHover(null);
		};
		const show = (y: number) => {
			const { layout } = live.current;
			if (!layout) return;
			const { turn } = posAt(layout, y);
			setHover((h) => (h?.turn === turn ? h : { turn, y }));
		};
		const onMove = (e: PointerEvent) => {
			if (e.pointerType === "touch") return;
			const held = drag.current;
			if (held) {
				const g = geometry();
				if (!g) return;
				const y = e.clientY - g.el.getBoundingClientRect().top;
				const reach = g.layout.height - held.size;
				held.y = Math.min(
					Math.max(0, y - live.current.insetTop - held.grab),
					reach,
				);
				// 滑块的保底长度见 paintNow：这里反过来，把它的上边换回内容位置
				const span = railSpan(g);
				const at = held.y + (held.size - span) * (held.y / Math.max(1, reach));
				live.current.onDrag(
					held.y <= 0
						? 0
						: held.y >= reach
							? g.max
							: offsetOf(g.starts, g.end, posAt(g.layout, at)) -
								live.current.insetTop,
				);
				paintNow();
				const now = posOf(
					g.starts,
					g.end,
					el.scrollTop + live.current.insetTop,
				);
				setHover({ turn: now.turn, y: held.y + held.size / 2 });
				return;
			}
			const y = e.buttons === 0 ? within(e) : null;
			if (y === null) {
				leave();
				return;
			}
			setNear(true);
			show(y);
		};
		/** 滚动条上的按下不落到底下的行：不选字、不移走焦点 */
		const claim = (e: Event) => {
			e.preventDefault();
			e.stopImmediatePropagation();
		};
		const onDown = (e: PointerEvent) => {
			if (e.pointerType === "touch" || e.button !== 0) return;
			const y = within(e);
			const { layout, turns, onJump } = live.current;
			if (y === null || !layout) return;
			claim(e);
			const { top, size } = thumb.current;
			if (y >= top && y <= top + size) {
				drag.current = { grab: y - top, size, y: top };
				dragging.current = true;
				el.setPointerCapture?.(e.pointerId);
				setGrabbed(true);
				return;
			}
			const turn = turns[posAt(layout, y).turn];
			if (turn) onJump(turn, false);
		};
		const onMouse = (e: globalThis.MouseEvent) => {
			if (e.button === 0 && within(e) !== null) claim(e);
		};
		const onUp = (e: PointerEvent) => {
			if (!drag.current) return;
			drag.current = null;
			dragging.current = false;
			setGrabbed(false);
			live.current.onDragEnd();
			paint();
			if (within(e) === null) leave();
		};
		const capture = { capture: true };
		el.addEventListener("pointermove", onMove);
		el.addEventListener("pointerleave", leave);
		el.addEventListener("pointerdown", onDown, capture);
		el.addEventListener("mousedown", onMouse, capture);
		el.addEventListener("click", onMouse, capture);
		window.addEventListener("pointerup", onUp);
		window.addEventListener("pointercancel", onUp);
		return () => {
			el.removeEventListener("pointermove", onMove);
			el.removeEventListener("pointerleave", leave);
			el.removeEventListener("pointerdown", onDown, capture);
			el.removeEventListener("mousedown", onMouse, capture);
			el.removeEventListener("click", onMouse, capture);
			window.removeEventListener("pointerup", onUp);
			window.removeEventListener("pointercancel", onUp);
		};
	}, [scrollRef, geometry, paint, paintNow]);

	const onKeyDown = (e: KeyboardEvent) => {
		if (e.ctrlKey || e.metaKey || e.altKey) return;
		const g = geometry();
		if (!g) return;
		const now = posOf(g.starts, g.end, g.from + RAIL_LEAD + 1).turn;
		const to = {
			ArrowUp: now - 1,
			ArrowLeft: now - 1,
			ArrowDown: now + 1,
			ArrowRight: now + 1,
			PageUp: now - 5,
			PageDown: now + 5,
			Home: 0,
		}[e.key];
		if (to === undefined && e.key !== "End") return;
		e.preventDefault();
		if (to === undefined) {
			onEnd();
			return;
		}
		const turn = turns[Math.min(Math.max(0, to), turns.length - 1)];
		if (turn) onJump(turn, true);
	};

	const seg =
		hover &&
		layout?.segs.find((s) => hover.turn >= s.from && hover.turn <= s.to);
	return (
		<>
			<div
				ref={railRef}
				role="slider"
				tabIndex={0}
				data-testid="turn-rail"
				data-near={near || grabbed ? "" : undefined}
				data-grabbed={grabbed ? "" : undefined}
				aria-label={t("transcript.rail.label")}
				aria-orientation="vertical"
				aria-valuemin={1}
				aria-valuemax={turns.length}
				aria-valuenow={turns.length}
				onKeyDown={onKeyDown}
				className="turn-rail"
				style={{ top: insetTop, height }}
			>
				{layout?.segs.map((s) => (
					<div
						key={turns[s.from]?.key}
						className="turn-rail-seg"
						data-on={s === seg ? "" : undefined}
						style={{ top: s.top, height: s.height }}
					/>
				))}
				<div ref={thumbRef} className="turn-rail-thumb" />
			</div>
			{hover && seg && (
				<RailCard
					y={hover.y}
					railTop={insetTop}
					railHeight={height}
					rows={cardRows(seg.from, seg.to, hover.turn).map((i) => ({
						key: turns[i]?.key ?? String(i),
						on: i === hover.turn,
						no: partial || i < first ? undefined : i + 1 - first,
						text: questionOf(i),
						at: turns[i]?.message?.timestamp,
					}))}
				/>
			)}
		</>
	);
}

/** 现在这一屏在滚动条上本来有多长（不算保底）。 */
function railSpan(g: {
	layout: RailLayout;
	starts: readonly number[];
	end: number;
	from: number;
	to: number;
}): number {
	return (
		railY(g.layout, posOf(g.starts, g.end, g.to)) -
		railY(g.layout, posOf(g.starts, g.end, g.from))
	);
}

/** 合并的一段里列哪几问：以指着的那一问为中心。 */
function cardRows(from: number, to: number, at: number): number[] {
	const start = Math.max(
		from,
		Math.min(at - (CARD_ROWS >> 1), to - CARD_ROWS + 1),
	);
	const out: number[] = [];
	for (let i = start; i <= to && out.length < CARD_ROWS; i++) out.push(i);
	return out;
}

function RailCard({
	y,
	railTop,
	railHeight,
	rows,
}: {
	y: number;
	railTop: number;
	railHeight: number;
	rows: readonly {
		key: string;
		on: boolean;
		no: number | undefined;
		text: string;
		at: unknown;
	}[];
}): ReactNode {
	const { t } = useTranslation();
	const ref = useRef<HTMLDivElement>(null);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el) return;
		const size = el.offsetHeight;
		const top = Math.min(Math.max(0, y - size / 2), railHeight - size);
		el.style.top = `${railTop + Math.max(0, top)}px`;
	});
	const single = rows.length === 1;
	return (
		<div
			ref={ref}
			aria-hidden
			data-testid="turn-rail-card"
			className="glass pointer-events-none absolute right-7 z-20 flex max-w-[calc(100%-3rem)] flex-col gap-1 rounded-lg p-1.5 text-sm"
			style={{ width: CARD_W }}
		>
			{rows.map((r) => (
				<div
					key={r.key}
					data-on={r.on ? "" : undefined}
					className={`flex min-w-0 flex-col gap-0.5 rounded-md px-2 py-1 ${r.on && !single ? "bg-active" : ""}`}
				>
					{(r.on || single) && (
						<span className="text-2xs text-faint tabular-nums">
							{[
								r.no === undefined ? "" : t("transcript.rail.no", { i: r.no }),
								typeof r.at === "number" ? formatShortDateTime(r.at) : "",
							]
								.filter(Boolean)
								.join(" · ")}
						</span>
					)}
					<span
						className={`break-words text-fg leading-snug ${single ? "line-clamp-3" : r.on ? "line-clamp-2" : "truncate text-muted"}`}
					>
						{r.text}
					</span>
				</div>
			))}
		</div>
	);
}
