/**
 * 右侧栏的页头。只有一条规则：在最上面是大的，往下滚收成一条，滚回最上面又变大。
 *
 * - 高度永远等于「大的高度减去滚过的距离」，内容贴着它走；每一帧的位置由 `headGeometry` 算出，直接写到节点上，不经 React。
 * - 栏太矮（`LOW`，如手机横屏）只留一条；内容少到滚不动时一直是大的。换分页保持当前的收放，内容从头开始。
 * - 减少动态效果时只有「大」和「一条」两种，直接切换。
 */
import {
	type ReactNode,
	type RefObject,
	useCallback,
	useEffect,
	useLayoutEffect,
	useRef,
} from "react";
import { reducedMotion } from "../../lib/motion";
import {
	BAR_AVATAR,
	BAR_AVATAR_MANY,
	BAR_LEFT,
	BAR_LEFT_COMPACT,
	HEAD_BAR,
	HEAD_TEXT,
	headGeometry,
} from "./head-geometry";

export const HEAD_TABS = 56;
/** 台面最多占栏高的 28%；栏高不到 420 时只留一条：大头像加分页会占掉一半以上，下面放不下三行。 */
const SHARE = 0.28;
const LOW = 420;
/** 松手后停在半路多久才自己收完或展开。 */
const REST_MS = 160;
/** 换分页的判断：收过一半算「一条」。 */
const HALF = 0.5;

/** 台面不受栏高限制时的高度，形象在那时的高。 */
function baseOf(count: number, compact: boolean) {
	return count > 1
		? { stage: 168, figure: 93 }
		: { stage: compact ? 210 : 236, figure: compact ? 160 : 204 };
}

export interface RailHeadProps {
	scroller: RefObject<HTMLDivElement | null>;
	/** 分页内容的外框：最小高度由这里控制，被页头盖住的部分裁掉 */
	body: RefObject<HTMLDivElement | null>;
	count: number;
	compact: boolean;
	/** 当前分页；变了就把内容带回开头 */
	tab: string;
	stage: ReactNode;
	/** 收起后的小头像 */
	face: ReactNode;
	title: ReactNode;
	line: ReactNode;
	tabs: ReactNode;
	expandLabel: string;
	/** 收成一条或展开了（播放中的角色据此停下） */
	onFolded: (folded: boolean) => void;
}

export function RailHead({
	scroller,
	body,
	count,
	compact,
	tab,
	stage,
	face,
	title,
	line,
	tabs,
	expandLabel,
	onFolded,
}: RailHeadProps): ReactNode {
	const head = useRef<HTMLDivElement>(null);
	const gap = useRef<HTMLDivElement>(null);
	const small = useRef<HTMLDivElement>(null);
	const titleRef = useRef<HTMLDivElement>(null);
	const lineRef = useRef<HTMLDivElement>(null);
	const bar = useRef<HTMLButtonElement>(null);
	const folded = useRef(onFolded);
	folded.current = onFolded;
	const m = useRef({
		p: 0,
		/** 从大到一条要滚过的距离 */
		run: 0,
		stage: 0,
		only: false,
		titleWidth: 0,
		lineWidth: 0,
		dir: 1,
		last: 0,
		hold: false,
		moved: false,
	});

	/** `settled`：只是滚动，尺寸和内容都没变 */
	const draw = useCallback(
		(settled = false) => {
			const el = scroller.current;
			const h = head.current;
			const f = small.current;
			const t = titleRef.current;
			const l = lineRef.current;
			const b = body.current;
			const st = h?.querySelector<HTMLElement>(".rail-stage");
			const cast = h?.querySelector<HTMLElement>(".rail-cast");
			if (!el || !h || !f || !t || !l || !b || !st || !cast) return;
			const { run, only } = m.current;
			const base = baseOf(count, compact);
			const solo = count === 1;
			const width = el.clientWidth;
			const s = only ? 0 : Math.min(run, Math.max(0, el.scrollTop));
			const reduce = reducedMotion();
			let p = only ? 1 : run ? s / run : 0;
			let at = s;
			if (reduce && !only) {
				p = p < 0.8 ? 0 : 1;
				at = p * run;
			}
			const clip = `inset(${Math.max(0, el.scrollTop - run)}px 0 0 0)`;
			// 已经收成一条：再往下滚只有内容的裁切在变
			if (settled && p === 1 && m.current.p === 1) {
				b.style.clipPath = clip;
				return;
			}
			m.current.p = p;
			const g = headGeometry({
				width,
				stage: only ? base.stage : m.current.stage,
				scrolled: only ? Number.POSITIVE_INFINITY : at,
				count,
				figure: only
					? base.figure
					: base.figure * (m.current.stage / base.stage),
				barLeft: compact ? BAR_LEFT_COMPACT : BAR_LEFT,
				halfRatio: solo ? 0.44 : 0.52 * count,
				titleWidth: m.current.titleWidth,
				lineWidth: m.current.lineWidth,
			});
			// 减少动态效果且还没收起时整块跟着内容往上走，不变形
			const shift = reduce && !only && p === 0 ? s : 0;
			h.style.height = `${g.height - shift + HEAD_TABS}px`;
			h.style.setProperty("--shift", `${-shift}px`);
			h.style.setProperty("--sky", String(g.sky));
			h.style.setProperty("--shelf", String(g.shelf));
			st.style.height = `${g.ledge}px`;
			const box = count > 1 ? 93 : 204;
			cast.style.transform = `translate(${g.centerX - width / 2}px, ${g.bottom - g.ledge}px) scale(${(g.size / box).toFixed(4)})`;
			cast.style.opacity = String(1 - g.small);
			f.style.transform = `translate(${g.centerX}px, ${g.bottom - g.size / 2}px) translate(-50%, -50%) scale(${Math.max(1, g.size / (solo ? BAR_AVATAR : BAR_AVATAR_MANY)).toFixed(4)})`;
			f.style.opacity = String(g.small);
			// 右上角的按钮在收起后和名字同一行
			const room = (x: number, scale: number) =>
				`${Math.max(60, (width - x - (g.bar > 0 ? 88 : 12)) / scale)}px`;
			t.style.maxWidth = room(g.title.x, g.title.scale);
			l.style.maxWidth = room(g.line.x, g.line.scale);
			t.style.transform = `translate(${g.title.x}px, ${g.title.y}px) scale(${g.title.scale})`;
			l.style.transform = `translate(${g.line.x}px, ${g.line.y}px) scale(${g.line.scale})`;
			h.dataset.at = p <= 0 ? "big" : p >= 0.985 ? "bar" : "mid";
			h.closest<HTMLElement>(".rail")?.style.setProperty("--p", String(p));
			b.style.clipPath = only || el.scrollTop > run ? clip : "";
			const moved = p > 0;
			if (moved !== m.current.moved) {
				m.current.moved = moved;
				folded.current(moved);
			}
			const btn = bar.current;
			if (btn) btn.hidden = !(p >= 0.985 && !only);
		},
		[scroller, body, count, compact],
	);

	/** 量高度。滚动中不改内容的最小高度，免得画面自己跳。 */
	const measure = useCallback(() => {
		const el = scroller.current;
		const b = body.current;
		if (!el || !b || !gap.current) return;
		const view = el.clientHeight;
		if (view === 0) return;
		const only = view < LOW;
		const stageH = only
			? 0
			: Math.round(Math.min(baseOf(count, compact).stage, view * SHARE));
		const full = only ? HEAD_BAR + HEAD_TABS : stageH + HEAD_TEXT + HEAD_TABS;
		const run = only ? 0 : full - HEAD_BAR - HEAD_TABS;
		const was =
			m.current.run > 0 &&
			el.scrollTop > 0 &&
			el.scrollTop >= m.current.run - 1;
		// 名字和状态没被截断时的宽只在这里量，滚动时不再读布局
		const t = titleRef.current;
		const l = lineRef.current;
		if (t && l) t.style.maxWidth = l.style.maxWidth = "none";
		Object.assign(m.current, {
			stage: stageH,
			run,
			only,
			titleWidth: t?.offsetWidth ?? 0,
			lineWidth: l?.offsetWidth ?? 0,
		});
		gap.current.style.height = `${full}px`;
		const content = (b.firstElementChild as HTMLElement | null)?.offsetHeight;
		const tall = `${view - HEAD_BAR - HEAD_TABS}px`;
		if (el.scrollTop <= 0)
			b.style.minHeight =
				!only && (content ?? 0) + 28 > view - full ? tall : "";
		else if (!only) b.style.minHeight = tall;
		if (was && el.scrollTop < run) el.scrollTop = run;
		draw();
	}, [scroller, body, count, compact, draw]);

	// biome-ignore lint/correctness/useExhaustiveDependencies: 换分页后内容节点不同，重新量并改看新的节点
	useLayoutEffect(() => {
		measure();
		if (typeof ResizeObserver === "undefined") return;
		const o = new ResizeObserver(measure);
		for (const e of [
			scroller.current,
			body.current?.firstElementChild,
			titleRef.current,
			lineRef.current,
		])
			if (e) o.observe(e);
		return () => o.disconnect();
	}, [measure, tab]);

	const first = useRef(true);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在换分页时把内容带回开头
	useLayoutEffect(() => {
		if (first.current) {
			first.current = false;
			return;
		}
		const el = scroller.current;
		const b = body.current;
		if (!el || !b) return;
		const { run, only, p } = m.current;
		if (only || p < HALF) {
			el.scrollTop = 0;
			measure();
			return;
		}
		const view = el.clientHeight;
		const content =
			(b.firstElementChild as HTMLElement | null)?.offsetHeight ?? 0;
		b.style.minHeight = `${view - HEAD_BAR - HEAD_TABS}px`;
		el.scrollTop = run;
		draw();
		// 新的一页滚不动：回到大的
		if (content + 28 <= view - (run + HEAD_BAR + HEAD_TABS))
			el.scrollTo({ top: 0, behavior: reducedMotion() ? "auto" : "smooth" });
	}, [tab]);

	useEffect(() => {
		const el = scroller.current;
		if (!el) return;
		let timer = 0;
		const rest = () => {
			const { run, p, hold, dir } = m.current;
			if (reducedMotion() || hold || !run || p <= 0 || el.scrollTop >= run)
				return;
			el.scrollTo({ top: dir > 0 ? run : 0, behavior: "smooth" });
		};
		const later = () => {
			clearTimeout(timer);
			timer = window.setTimeout(rest, REST_MS);
		};
		const onScroll = () => {
			const y = el.scrollTop;
			if (y !== m.current.last) m.current.dir = y > m.current.last ? 1 : -1;
			m.current.last = y;
			if (y <= 0) measure();
			else draw(true);
			later();
		};
		const down = () => {
			m.current.hold = true;
		};
		const up = () => {
			if (!m.current.hold) return;
			m.current.hold = false;
			later();
		};
		const ends = ["pointerup", "pointercancel", "touchend", "touchcancel"];
		el.addEventListener("scroll", onScroll, { passive: true });
		el.addEventListener("pointerdown", down);
		el.addEventListener("touchstart", down, { passive: true });
		for (const e of ends) window.addEventListener(e, up);
		return () => {
			clearTimeout(timer);
			el.removeEventListener("scroll", onScroll);
			el.removeEventListener("pointerdown", down);
			el.removeEventListener("touchstart", down);
			for (const e of ends) window.removeEventListener(e, up);
		};
	}, [scroller, draw, measure]);

	return (
		<>
			<div className="rail-head-pin" data-window-drag="">
				<div ref={head} className="rail-head" data-testid="rail-head">
					<div className="rail-head-in">
						{stage}
						<div ref={small} className="rail-head-face" aria-hidden>
							{face}
						</div>
						<div ref={titleRef} className="rail-head-title">
							{title}
						</div>
						<div ref={lineRef} className="rail-head-line">
							{line}
						</div>
					</div>
					<button
						ref={bar}
						type="button"
						hidden
						className="rail-head-bar"
						data-testid="rail-expand"
						aria-label={expandLabel}
						title={expandLabel}
						onClick={() =>
							scroller.current?.scrollTo({
								top: 0,
								behavior: reducedMotion() ? "auto" : "smooth",
							})
						}
					/>
					<div className="rail-head-tabs">{tabs}</div>
				</div>
			</div>
			<div ref={gap} aria-hidden />
		</>
	);
}
