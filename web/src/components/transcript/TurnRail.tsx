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
import { parseAttachmentBlock } from "../../lib/attachments";
import { parseDraftEditsBlock } from "../../lib/draft-edits";
import { formatShortDateTime, formatTook } from "../../lib/format";
import { plainSnippet } from "../../lib/plain-snippet";
import { splitAttBlocks, userSource } from "../../lib/user-tokens";
import type { JsonRecord } from "../../state/message-builder";
import {
	AskDoing,
	AskFiles,
	type AskSource,
	AskStopped,
	useAskOutline,
} from "./asks";
import { textOfContent } from "./MessageView";
import {
	dragOffset,
	isQuestion,
	layoutRail,
	type OutlineTurn,
	posAt,
	posOf,
	RAIL_LEAD,
	type RailLayout,
	type RailMarkSource,
	type RailTurn,
	railFocus,
	railMarks,
	railY,
	thumbTop,
	turnAt,
} from "./turn-rail";

/** 滚动条占的宽度：悬停与按下都算这么宽 */
const ZONE = 18;
const THUMB_MIN = 28;
/** 底边留白，与右下角圆角错开 */
const FOOT = 10;
const CARD_W = 288;
/** 合并的一段里最多列几问 */
const CARD_ROWS = 5;
/** 这些之后画面可能被别处带走 */
const TAKEOVER = ["wheel", "pointerdown", "keydown"] as const;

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
	/** 正看到哪一问（序号） */
	seq(): number | null;
	/** 往上 / 往下走几问（`TurnRail`） */
	step?(delta: number): void;
	/** 主人正按着滑块 */
	dragging: boolean;
}

/** 提问在预览里的一行文字：去掉附件块与排版符号。 */
export function questionText(message: JsonRecord): string {
	// 与气泡同一口径：去掉给 agent 读的附件块与改稿块，包成块的粘贴不当正文
	const source = userSource(message.richText, textOfContent(message.content));
	const { text: body } = parseDraftEditsBlock(
		parseAttachmentBlock(source.text).text,
	);
	const text = splitAttBlocks(body)
		.map((b) => (b.kind === "text" ? b.text : ""))
		.join(" ");
	return plainSnippet(text).text.replace(/\s+/g, " ").trim().slice(0, 240);
}

export function TurnRail({
	scrollRef,
	virtualizer,
	turns,
	partial,
	marks: markSource,
	insetTop,
	insetBottom,
	trayTop,
	onJump,
	onDrag,
	onDragEnd,
	onEnd,
	onList,
	asks,
	handle,
}: {
	scrollRef: RefObject<HTMLDivElement | null>;
	virtualizer: Virtualizer<HTMLDivElement, Element>;
	turns: readonly RailTurn[];
	/** 前面还有没加载的对话：不写「第几问」 */
	partial: boolean;
	marks: RailMarkSource;
	insetTop: number;
	insetBottom: number;
	/** 输入框上沿离底多远 */
	trayTop: number;
	/** 跳到第几段；`keyboard` 时不留「回到刚才」 */
	onJump: (turn: RailTurn, keyboard: boolean) => void;
	/** 拖到这个滚动位置 */
	onDrag: (scrollTop: number) => void;
	/** 松手；`movedUp` 往上拖过（中断的拖动不算） */
	onDragEnd: (movedUp: boolean) => void;
	/** 回到最新并跟随 */
	onEnd: () => void;
	/** 从哪取每一问的结果；没有时（分享页）小卡只写提问 */
	asks?: AskSource;
	/** 打开「我的提问」 */
	onList?: () => void;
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
	const marks = useMemo(
		() =>
			layout && layout.tops.length === turns.length
				? railMarks(turns, layout, markSource)
				: [],
		[turns, layout, markSource],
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
	const drag = useRef<{
		grab: number;
		size: number;
		y: number;
		from: number;
		/** 按下时的提问与刻度：拖到一半目录才到、多出上百问，指针下的刻度也不变 */
		turns: readonly RailTurn[];
		layout: RailLayout;
		/** 预览着的那一问的序号；还没动过为 null */
		seq: number | null;
		/** 那一问还没加载：松手要跳过去 */
		ahead: boolean;
	} | null>(null);
	/** 键盘上次走到的那一问：最后几问挤在一屏里时，按视口位置认不出走到了哪 */
	const picked = useRef<string | null>(null);
	const spoken = useRef("");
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
			// 没加载的都压在开头：滚到最顶上时停在窗口开头那一问
			starts: turns.map((x) => (x.row < 0 ? 0 : (rows[x.row]?.start ?? total))),
			end: total - insetBottom,
			max: Math.max(1, el.scrollHeight - el.clientHeight),
			from: el.scrollTop + insetTop,
			to: el.scrollTop + el.clientHeight - insetBottom,
			top: el.scrollTop,
		};
	}, [scrollRef, virtualizer]);

	const current = useCallback(
		(g: { starts: number[]; end: number; from: number }) => {
			const i =
				picked.current === null
					? -1
					: live.current.turns.findIndex((x) => x.key === picked.current);
			return i >= 0 ? i : posOf(g.starts, g.end, g.from + RAIL_LEAD + 1).turn;
		},
		[],
	);
	const paintNow = useCallback(() => {
		const bar = thumbRef.current;
		const g = geometry();
		if (!bar || !g) return;
		const from = railY(g.layout, posOf(g.starts, g.end, g.from));
		const to = railY(g.layout, posOf(g.starts, g.end, g.to));
		let size = Math.min(g.layout.height, Math.max(THUMB_MIN, to - from));
		let top = thumbTop(g, size);
		if (drag.current) ({ size, y: top } = drag.current);
		thumb.current = { top, size };
		bar.style.height = `${size}px`;
		bar.style.transform = `translateY(${top}px)`;
		const rail = railRef.current;
		if (!rail) return;
		const now = current(g);
		const say = describe.current(now);
		if (spoken.current === `${now} ${say}`) return;
		spoken.current = `${now} ${say}`;
		rail.setAttribute("aria-valuenow", String(now + 1));
		rail.setAttribute("aria-valuetext", say);
	}, [geometry, current]);
	const paint = useCallback(() => {
		if (frame.current) return;
		frame.current = requestAnimationFrame(() => {
			frame.current = 0;
			paintNow();
		});
	}, [paintNow]);
	const dragging = useRef(false);
	const stepRef = useRef((_delta: number) => {});
	useImperativeHandle(
		handle,
		() => ({
			paint,
			seq: () => {
				const g = geometry();
				return g ? (live.current.turns[current(g)]?.seq ?? null) : null;
			},
			step: (delta) => stepRef.current(delta),
			get dragging() {
				return dragging.current;
			},
		}),
		[paint, geometry, current],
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
	// 来了新的提问：不再停在键盘走到的那一问
	const lastKey = turns.at(-1)?.key;
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只看最后一问有没有换
	useLayoutEffect(() => {
		picked.current = null;
	}, [lastKey]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 段重排、转录增减之后重画滑块
	useLayoutEffect(paint, [paint, layout, turns, insetBottom]);
	// 拖着时目录到了、更早的一页并进来了：下标全变，预览重新认出那一问
	useLayoutEffect(() => {
		const seq = drag.current?.seq ?? null;
		if (seq === null) return;
		const turn = turnAt(turns, seq);
		setHover((h) => (h && h.turn !== turn ? { ...h, turn } : h));
	}, [turns]);

	// 靠近时就取，小卡出来时多半已经有了
	const { data: outline, doing } = useAskOutline(asks, near);
	const results = useMemo(
		() => new Map(outline?.turns.map((x) => [x.seq, x])),
		[outline],
	);
	const questionOf = (i: number): string => {
		const turn = turns[i];
		if (!turn || !isQuestion(turn)) return t("transcript.rail.before");
		return (
			(turn.message ? questionText(turn.message) : turn.outline?.text) ||
			t("transcript.rail.noText")
		);
	};
	const first = isQuestion(turns[0]) ? 0 : 1;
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
			// 选字后的「引用回复」会伸到这里：按钮归按钮
			if (!layout || (e.target as Element).closest?.("button, a")) return null;
			const box = el.getBoundingClientRect();
			const y = e.clientY - box.top - insetTop;
			return e.clientX >= box.right - ZONE &&
				e.clientX <= box.right &&
				y >= 0 &&
				y <= layout.height
				? y
				: null;
		};
		/** 滑块拖到了还没加载的哪一问；在已加载的部分为 null */
		const aheadAt = (held: NonNullable<typeof drag.current>): number | null => {
			const { turns } = live.current;
			const at =
				held.turns[posAt(held.layout, railFocus(held.layout, held)).turn];
			// 按下时就在已加载的那一截里：目录后来到了也不算
			if (!at || at.row >= 0) return null;
			const turn = turnAt(turns, at.seq);
			if ((turns[turn]?.row ?? 0) >= 0) return null;
			// 窗口从某一轮的半截开始时，那一问的后半是已加载的：还滚得动就照常滚
			return (turns[turn + 1]?.row ?? 1) <= 0 || el.scrollTop <= 1
				? turn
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
				const reach = held.layout.height - held.size;
				const now = live.current.turns;
				const view = {
					...g,
					layout: held.layout,
					// 多半没变，不用每动一下都逐问重找
					starts:
						held.turns === now
							? g.starts
							: held.turns.map((x) => g.starts[turnAt(now, x.seq)] as number),
				};
				held.y = Math.min(
					Math.max(0, y - live.current.insetTop - held.grab),
					reach,
				);
				live.current.onDrag(
					held.y <= 0 ? 0 : held.y >= reach ? g.max : dragOffset(view, held),
				);
				paintNow();
				const ahead = aheadAt(held);
				const turn =
					ahead ??
					posOf(g.starts, g.end, el.scrollTop + live.current.insetTop).turn;
				held.seq = now[turn]?.seq ?? null;
				held.ahead = ahead !== null;
				setHover({ turn, y: held.y + held.size / 2 });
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
		let claimed = false;
		const claim = (e: Event) => {
			e.preventDefault();
			e.stopImmediatePropagation();
		};
		const onDown = (e: PointerEvent) => {
			if (e.pointerType === "touch" || e.button !== 0) return;
			const y = within(e);
			const { layout, turns, onJump } = live.current;
			claimed = y !== null;
			if (y === null || !layout) return;
			claim(e);
			const { top, size } = thumb.current;
			if (y >= top && y <= top + size) {
				drag.current = {
					grab: y - top,
					size,
					y: top,
					from: top,
					turns,
					layout,
					seq: null,
					ahead: false,
				};
				dragging.current = true;
				el.setPointerCapture?.(e.pointerId);
				setGrabbed(true);
				return;
			}
			const turn = turns[posAt(layout, y).turn];
			if (turn) onJump(turn, false);
		};
		const onMouse = (e: globalThis.MouseEvent) => {
			// 键盘激活按钮也派发 click（detail 为 0），不归滚动条
			if (e.button !== 0 || !claimed || (e.type === "click" && !e.detail))
				return;
			claim(e);
			if (e.type === "click") claimed = false;
		};
		const onUp = (e: PointerEvent) => {
			const held = drag.current;
			if (!held) return;
			drag.current = null;
			dragging.current = false;
			setGrabbed(false);
			const { turns, onJump, onDragEnd } = live.current;
			const done = e.type === "pointerup" && held.y < held.from;
			const goal =
				done && held.ahead && held.seq !== null
					? turns[turnAt(turns, held.seq)]
					: undefined;
			onDragEnd(done && !goal);
			if (goal) onJump(goal, false);
			paint();
			if (within(e) === null) leave();
		};
		/** 主人自己滚了：键盘接着从看到的地方走 */
		const release = (e: Event) => {
			// Alt+↑ / ↓ 也是逐问走（`step`）
			if (e instanceof KeyboardEvent && (e.altKey || e.key === "Alt")) return;
			if (e.target !== railRef.current) picked.current = null;
		};
		const capture = { capture: true };
		const observe = { capture: true, passive: true };
		for (const type of TAKEOVER)
			window.addEventListener(type, release, observe);
		el.addEventListener("pointermove", onMove);
		el.addEventListener("pointerleave", leave);
		el.addEventListener("pointerdown", onDown, capture);
		el.addEventListener("mousedown", onMouse, capture);
		el.addEventListener("click", onMouse, capture);
		window.addEventListener("pointerup", onUp);
		window.addEventListener("pointercancel", onUp);
		return () => {
			for (const type of TAKEOVER)
				window.removeEventListener(type, release, observe);
			el.removeEventListener("pointermove", onMove);
			el.removeEventListener("pointerleave", leave);
			el.removeEventListener("pointerdown", onDown, capture);
			el.removeEventListener("mousedown", onMouse, capture);
			el.removeEventListener("click", onMouse, capture);
			window.removeEventListener("pointerup", onUp);
			window.removeEventListener("pointercancel", onUp);
		};
	}, [scrollRef, geometry, paint, paintNow]);

	const goTo = (i: number) => {
		const turn = turns[Math.min(Math.max(0, i), turns.length - 1)];
		if (!turn) return;
		picked.current = turn.key;
		// 目标与现在同在最后一屏时不会滚动，读屏值由这里更新
		paint();
		onJump(turn, true);
	};
	stepRef.current = (delta) => {
		const g = geometry();
		if (g) goTo(current(g) + delta);
	};
	const onKeyDown = (e: KeyboardEvent) => {
		if (e.ctrlKey || e.metaKey || e.altKey) return;
		const g = geometry();
		if (!g) return;
		if (e.key === "Enter" && onList) {
			e.preventDefault();
			onList();
			return;
		}
		const now = current(g);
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
			picked.current = turns.at(-1)?.key ?? null;
			paint();
			onEnd();
			return;
		}
		goTo(to);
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
						data-ahead={(turns[s.to]?.row ?? 0) < 0 ? "" : undefined}
						style={{ top: s.top, height: s.height }}
					/>
				))}
				<div ref={thumbRef} className="turn-rail-thumb" />
				{marks.map((m) => (
					<div
						key={`${m.kind}${m.y}`}
						className="turn-rail-mark"
						data-kind={m.kind}
						style={{ top: m.y }}
					/>
				))}
			</div>
			{hover && seg && (
				<RailCard
					threadId={asks?.threadId ?? ""}
					y={hover.y}
					railTop={insetTop}
					railHeight={height}
					trayTop={trayTop}
					rows={cardRows(seg.from, seg.to, hover.turn).map((i) => ({
						key: turns[i]?.key ?? String(i),
						on: i === hover.turn,
						no: partial || i < first ? undefined : i + 1 - first,
						text: questionOf(i),
						at: turns[i]?.message?.timestamp ?? turns[i]?.outline?.at,
						stopped: turns[i]?.stopped === true,
						doing: turns[i] !== undefined && turns[i]?.seq === doing,
						ask: results.get(turns[i]?.seq ?? -1),
					}))}
				/>
			)}
		</>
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
	threadId,
	y,
	railTop,
	railHeight,
	trayTop,
	rows,
}: {
	threadId: string;
	y: number;
	railTop: number;
	railHeight: number;
	trayTop: number;
	rows: readonly {
		key: string;
		on: boolean;
		no: number | undefined;
		text: string;
		at: unknown;
		stopped: boolean;
		doing: boolean;
		ask: OutlineTurn | undefined;
	}[];
}): ReactNode {
	const { t, i18n } = useTranslation();
	const ref = useRef<HTMLDivElement>(null);
	useLayoutEffect(() => {
		const el = ref.current;
		if (!el) return;
		const size = el.offsetHeight;
		// 滚动条一直通到底，小卡不压到输入框底下
		const room = Math.min(
			railHeight,
			(el.parentElement?.clientHeight ?? 0) - trayTop - 8 - railTop,
		);
		const top = Math.min(Math.max(0, y - size / 2), room - size);
		el.style.top = `${railTop + Math.max(0, top)}px`;
	});
	const single = rows.length === 1;
	return (
		<div
			ref={ref}
			aria-hidden
			data-testid="turn-rail-card"
			className="glass glass-solid pointer-events-none absolute right-7 z-20 flex max-w-[calc(100%-3rem)] flex-col gap-1 rounded-lg p-1.5 text-sm"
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
								r.doing || r.ask?.tookMs === undefined
									? ""
									: formatTook(r.ask.tookMs, i18n.language),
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
					{(r.on || single) && r.doing && (
						<span className="pt-1">
							<AskDoing />
						</span>
					)}
					{(r.on || single) && !r.doing && (r.stopped || r.ask?.edited) && (
						<span className="flex flex-col gap-1 pt-1">
							{r.stopped && <AskStopped why={r.ask?.stopped} />}
							{r.ask?.edited && (
								// 行数只用「我的提问」取过的：不为一次悬停去比内容
								<AskFiles threadId={threadId} turn={r.ask} count={false} />
							)}
						</span>
					)}
				</div>
			))}
		</div>
	);
}
