/**
 * 长内容先露一段：按实际高度限，点一下在原处铺开，卡头吸顶、随时能收。
 *
 * - 内容整份挂着，只是裁掉；读屏、页内查找都找得到，查到没露出来的那一段就铺开停在那里。
 * - 命令露开头，输出露结尾；没成的输出先让报错那几行露出来。
 * - 一步一行的命令（`focus`）露 `data-focus` 那一步和它前后几步，窗口挪动时高度不变。
 * - 铺开时正在看的那几行不动：往下长的按住开头，往上长的按住结尾；收起按住按钮自己。
 */
import {
	createContext,
	type ReactNode,
	startTransition,
	useCallback,
	useContext,
	useEffect,
	useId,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { HoldRowContext } from "../components/transcript/turn-tail";
import { useRevealOpen } from "../lib/reveal-open";
import { keepRoom, OPEN_MS } from "../lib/use-expand";
import { FirstRows, PaintLines, ShowAllLines } from "./all-lines";
import { say } from "./steps/say";

/** 里面自己也有收着的东西（命令里整段的正文）时，跟着一起铺开。 */
export const ClipContext = createContext<{ all: boolean; spread: () => void }>({
	all: true,
	spread: () => {},
});

const PAINT_FIRST = 80;
const CHUNK_FIRST = 50;

/** 命令最多露八行 */
const IN_MAX = 168;
/** 视口再矮也留得下几行 */
const OUT_MIN = 96;
/** 「前面 N 行」那一条，和卡底的留白 */
const BAR = 54;
/** 藏起来的只有一两行时直接全露，不为它摆一个按钮 */
const SPARE_ROWS = 2;
/** 里面不是一行行的文字时，一行按这么高算 */
const LINE = 22;
/** 一条条的输出至少露这么几条：只露一条等于没露 */
const ENTRIES_MIN = 3;

/** 命令约八行；输出最多三分之一屏，连同卡头、命令不超过半屏。 */
function limitOf(box: HTMLElement, kind: "in" | "out"): number {
	const view = window.innerHeight;
	if (kind === "in") return Math.min(IN_MAX, Math.round(view / 5));
	const card = box.closest(".tv-card");
	const above = card
		? box.getBoundingClientRect().top - card.getBoundingClientRect().top
		: 0;
	return Math.round(
		Math.max(OUT_MIN, Math.min(view / 3, view / 2 - above - BAR)),
	);
}

const ROWS = ".tv-pre, .tv-cl-row, .tv-cmd-text, .tv-pseudo-row, .df-pair";

/** 第一行从哪里开始、一行多高；里面不是一行行的文字时为 null。裁切落在行与行之间，不露半行。 */
function gridOf(inner: HTMLElement): { off: number; row: number } | null {
	const rows = inner.querySelectorAll(ROWS);
	const first = rows[0];
	const last = rows[rows.length - 1];
	if (!first || !last) return null;
	const css = getComputedStyle(first);
	const line = Number.parseFloat(css.lineHeight);
	if (!(line > 0)) return null;
	const start =
		first.getBoundingClientRect().top +
		(Number.parseFloat(css.paddingTop) || 0);
	const end =
		last.getBoundingClientRect().bottom -
		(Number.parseFloat(getComputedStyle(last).paddingBottom) || 0);
	// 排版把行高取到 1/64 像素，几千行累下来和样式里写的差出半行：按实际占的高度均分
	const real = (end - start) / Math.max(1, Math.round((end - start) / line));
	return {
		off: start - inner.getBoundingClientRect().top,
		row: Math.abs(real - line) < 0.02 ? real : line,
	};
}

/** 结构化的输出、子 agent 名册：一条一条，每条高度不一。 */
const ENTRIES = ".tv-lens-row, .tv-lens-commit, .tv-lens-item, .tv-subagent";

/** 一条条的输出露哪几条：露开头，或露结尾。一条都放不下时为 null，按里面的行裁。 */
function entriesOf(
	inner: HTMLElement,
	from: "head" | "tail" | "focus",
	full: number,
	limit: number,
): { top: number; bottom: number; above: number; below: number } | null {
	if (from === "focus") return null;
	const at = inner.getBoundingClientRect().top;
	const all = [...inner.querySelectorAll(ENTRIES)].map((el) => {
		const r = el.getBoundingClientRect();
		return { top: r.top - at, bottom: r.bottom - at };
	});
	if (from === "head") {
		const enough = all[ENTRIES_MIN - 1];
		const last = all.findLastIndex(
			(e) =>
				e.bottom <= limit ||
				(enough &&
					e.bottom <= enough.bottom &&
					enough.bottom <= limit + 2 * LINE),
		);
		const end = all[last];
		return end && last < all.length - 1
			? { top: 0, bottom: end.bottom, above: 0, below: all.length - 1 - last }
			: null;
	}
	const first = all.findIndex((e) => e.top >= full - limit);
	const start = all[first];
	return start && first > 0
		? { top: start.top, bottom: full, above: first, below: 0 }
		: null;
}

/** 正文这类不是一行行的内容：离 `y` 最近、又不切开一行字的地方。 */
function lineEdge(inner: HTMLElement, y: number, side: "top" | "bottom") {
	const at = inner.getBoundingClientRect().top;
	const walk = document.createTreeWalker(inner, NodeFilter.SHOW_TEXT);
	const range = document.createRange();
	const step = () =>
		side === "bottom" ? walk.nextNode() : walk.previousNode();
	if (side === "top") while (walk.lastChild());
	let edge = y;
	for (
		let n = side === "bottom" ? walk.nextNode() : walk.currentNode;
		n && n !== inner;
		n = step()
	) {
		range.selectNodeContents(n);
		for (const r of range.getClientRects()) {
			const [top, bottom] = [r.top - at - 2, r.bottom - at + 2];
			if (top < y && bottom > y)
				edge = side === "bottom" ? Math.min(edge, top) : Math.max(edge, bottom);
			else if (side === "bottom" ? top > y : bottom < y) return edge;
		}
	}
	return edge;
}

/** 露 `[top, bottom)` 这一段。 */
function windowOf(
	body: HTMLElement,
	from: "head" | "tail" | "focus",
	full: number,
	limit: number,
	grid: { off: number; row: number } | null,
): { top: number; bottom: number } {
	const fits = grid ? Math.max(1, Math.floor(limit / grid.row)) : 0;
	const mid = (at: number, before: number) => {
		if (!grid) {
			const top = Math.max(0, Math.min(full - limit, at - limit * before));
			return {
				top: lineEdge(body, top, "top"),
				bottom: lineEdge(body, top + limit, "bottom"),
			};
		}
		const end = Math.round((full - grid.off) / grid.row) - fits;
		const mark = Math.round((at - grid.off) / grid.row);
		let first = Math.max(0, Math.min(end, mark - Math.floor(fits * before)));
		// 一头只剩一两行时挪过去露全，高度不变
		if (first <= SPARE_ROWS && mark < fits) first = 0;
		else if (end - first <= SPARE_ROWS && mark >= end) first = end;
		const top = grid.off + first * grid.row;
		return { top, bottom: top + fits * grid.row };
	};
	const topOf = (el: Element) =>
		el.getBoundingClientRect().top - body.getBoundingClientRect().top;
	if (from === "focus") {
		const at = body.querySelector("[data-focus]");
		return mid(at ? topOf(at) : 0, 0.4);
	}
	if (from === "tail") {
		const top = grid
			? grid.off + Math.ceil((full - limit - grid.off) / grid.row) * grid.row
			: lineEdge(body, full - limit, "top");
		const bad = [...body.querySelectorAll('[data-log="err"]')].at(-1);
		if (bad && topOf(bad) < top) return mid(topOf(bad), 0.5);
		return { top, bottom: full };
	}
	return {
		top: 0,
		bottom: grid
			? grid.off + Math.floor((limit - grid.off) / grid.row) * grid.row
			: lineEdge(body, limit, "bottom"),
	};
}

interface Cut {
	/** 上面、下面各藏了多少像素 */
	above: number;
	below: number;
	row: number | null;
	/** 藏了几条：每条高度不一时数出来的 */
	entries?: number | undefined;
	/** 藏的是子 agent */
	agents?: boolean;
}

export function Clip({
	kind,
	from = "head",
	beat,
	folds = false,
	note,
	onWindow,
	children,
}: {
	kind: "in" | "out";
	from?: "head" | "tail" | "focus";
	/** 变了就重新摆窗口：正在执行的换了一步、换了一种看法 */
	beat?: string;
	/** 里面有自己收着的东西：没超出也能铺开、收起 */
	folds?: boolean;
	/** 和「前面、后面 N 步」写在一行的话 */
	note?: string | undefined;
	/** 露出来的是哪一段（相对内容顶边）：每次重新摆窗口时说一声 */
	onWindow?: (body: HTMLElement, top: number, bottom: number) => void;
	children: ReactNode;
}): ReactNode {
	const id = useId();
	const hold = useContext(HoldRowContext);
	const box = useRef<HTMLDivElement>(null);
	const inner = useRef<HTMLDivElement>(null);
	const rest = useRef(0);
	const [all, setAll] = useState(false);
	const [cut, setCut] = useState<Cut | null>(null);
	/** 展开走完了：把刚才没画的补上 */
	const [settled, setSettled] = useState(false);
	useEffect(() => {
		const id = setTimeout(
			() => startTransition(() => setSettled(true)),
			OPEN_MS + 80,
		);
		return () => clearTimeout(id);
	}, []);

	const measure = useCallback(() => {
		const el = box.current;
		const body = inner.current;
		if (!el || !body || all) return;
		const full = body.offsetHeight;
		const limit = limitOf(el, kind);
		const whole = () => {
			el.style.maxHeight = "";
			rest.current = 0;
			setCut(null);
			onWindow?.(body, 0, full);
		};
		if (full <= limit) return whole();
		const entries = entriesOf(body, from, full, limit);
		const grid = entries ? null : gridOf(body);
		const { top, bottom } = entries ?? windowOf(body, from, full, limit, grid);
		const hidden = full - (bottom - top) - (top > 0 ? (grid?.off ?? 0) : 0);
		if (hidden < (SPARE_ROWS + 0.5) * (grid?.row ?? LINE)) return whole();
		el.style.maxHeight = `${bottom - top}px`;
		rest.current = top;
		el.scrollTop = top;
		const next = {
			above: Math.max(0, Math.round(top - (grid?.off ?? 0))),
			below: Math.max(0, Math.round(full - bottom)),
			row: grid?.row ?? null,
			entries: entries ? entries.above + entries.below : undefined,
			agents: !!entries && body.querySelector(".tv-subagent") !== null,
		};
		setCut((was) =>
			was &&
			was.above === next.above &&
			was.below === next.below &&
			was.row === next.row &&
			was.entries === next.entries
				? was
				: next,
		);
		onWindow?.(body, top, bottom);
	}, [all, from, kind, onWindow]);

	useLayoutEffect(() => {
		const el = box.current;
		const body = inner.current;
		void beat;
		if (!el || !body) return;
		if (all) {
			el.style.maxHeight = "";
			onWindow?.(body, 0, body.offsetHeight);
			return;
		}
		measure();
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(measure);
		ro.observe(body);
		// 命令那一段变高变矮，输出能占的也跟着变
		const before = el.closest(".tv-sec")?.previousElementSibling;
		if (kind === "out" && before) ro.observe(before);
		return () => ro.disconnect();
	}, [all, kind, measure, beat, onWindow]);

	// 铺开的卡：卡头吸顶
	useEffect(() => {
		if (!all) return;
		let card = box.current?.closest<HTMLElement>(".tv-card");
		for (
			let up = card;
			up;
			up = up.parentElement?.closest<HTMLElement>(".tv-card")
		)
			card = up;
		if (!card) return;
		const n = Number(card.dataset.whole ?? 0) + 1;
		card.dataset.whole = String(n);
		return () => {
			const left = Number(card.dataset.whole ?? 1) - 1;
			if (left > 0) card.dataset.whole = String(left);
			else delete card.dataset.whole;
		};
	}, [all]);

	useRevealOpen(() => setAll(true));

	/** 铺开前多高：收起时照这个高度要留白 */
	const short = useRef(0);
	const spread = useCallback(
		(side: "above" | "below") => {
			const el = box.current;
			short.current = el?.offsetHeight ?? 0;
			let key = `clip-${side === "above" ? "end" : "top"}:${id}`;
			if (el && from === "focus") {
				// 窗口在中间：按住露着的第一步，前面的往上长、后面的往下长
				const edge = el.getBoundingClientRect().top;
				const first = [...el.querySelectorAll<HTMLElement>(ROWS)].find(
					(r) => r.getBoundingClientRect().top >= edge - 1,
				);
				if (first) {
					key = `clip-at:${id}`;
					first.dataset.foldKey = key;
				}
			}
			hold(key, true);
			setAll(true);
		},
		[from, hold, id],
	);
	const inside = useMemo(
		() => ({ all, spread: () => spread("below") }),
		[all, spread],
	);
	const shut = () => {
		const el = box.current;
		if (el)
			keepRoom(el, el.offsetHeight - (short.current || limitOf(el, kind)));
		hold(`clip-end:${id}`, true);
		setAll(false);
	};
	const word = (side: "above" | "below", px: number) => {
		const unit = from === "focus" ? "steps" : "rows";
		const count =
			cut?.entries ??
			(cut?.row ? Math.max(1, Math.round(px / cut.row)) : undefined);
		if (cut?.agents && count !== undefined)
			return say(side === "above" ? "agentsAbove" : "more", { count });
		return count === undefined
			? say("showAll")
			: say(side === "above" ? `${unit}Above` : `${unit}Below`, { count });
	};
	const more = (side: "above" | "below"): ReactNode =>
		cut && cut[side] > 0 ? (
			<button
				type="button"
				className="cl-more"
				data-side={side}
				onClick={() => spread(side)}
			>
				{word(side, cut[side])}
			</button>
		) : null;

	return (
		<div className="cl" data-all={all ? "" : undefined}>
			{!all && from !== "focus" && more("above")}
			<div data-fold-key={`clip-top:${id}`} />
			<div
				ref={box}
				className="cl-box"
				data-above={!all && cut && cut.above > 0 ? "" : undefined}
				data-below={!all && cut && cut.below > 0 ? "" : undefined}
				onScroll={(e) => {
					if (e.target !== e.currentTarget || all || !cut) return;
					if (Math.abs(e.currentTarget.scrollTop - rest.current) < 2) return;
					// 页内查找滚过来的：按住整段内容现在的位置，铺开后那一行还在眼前
					hold(`clip-in:${id}`, true);
					setAll(true);
				}}
			>
				<div ref={inner} className="cl-in" data-fold-key={`clip-in:${id}`}>
					<ShowAllLines value>
						<PaintLines.Provider
							value={
								all || (settled && !cut)
									? Number.POSITIVE_INFINITY
									: PAINT_FIRST
							}
						>
							<FirstRows.Provider
								value={all || settled ? Number.POSITIVE_INFINITY : CHUNK_FIRST}
							>
								<ClipContext.Provider value={inside}>
									{children}
								</ClipContext.Provider>
							</FirstRows.Provider>
						</PaintLines.Provider>
					</ShowAllLines>
				</div>
			</div>
			<div data-fold-key={`clip-end:${id}`}>
				{!all &&
					(from === "focus"
						? cut && (
								<div className="cl-bar">
									{more("above")}
									{more("below")}
									{note && <span className="cl-note">{note}</span>}
								</div>
							)
						: more("below"))}
				{all && (cut || folds) && (
					<button
						type="button"
						className="cl-more"
						data-side="shut"
						onClick={shut}
					>
						{say("showLess")}
					</button>
				)}
			</div>
		</div>
	);
}
