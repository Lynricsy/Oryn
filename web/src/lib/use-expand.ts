/**
 * 开合过渡（工具卡、思考块、读文件的大纸）。动画期间只动合成层属性：主线程不重排、不重渲染、不重绘下方的行。
 * - 排版一次到位：打开时立即按完整高度排版；收起时排版保持到动画结束，再卸载展开体。
 * - 视觉用 FLIP 补回差值：记尚未露出的高度为 s（打开 Δ→0，收起 0→Δ，Δ 是外框开、合两种高度的差），
 *   外框（frame，默认是展开体本身）用 clip-path 从底边裁掉 s，外框之后的内容（滚动容器以内逐层的后续兄弟，
 *   包括虚拟列表的后续行）平移 -s，展开体透明度随之渐变。
 * - Δ 按外框两种样子实测：合着时才有的内容（报错那一句）、外边距都算在内，卸载那一刻没有剩下的差值要跳。
 * - 点的那一行始终不动。收起后下面不够补满时，先向滚动容器要留白（`ROOM_EVENT`，转录会接）；没人接的容器
 *   仍按浏览器夹回的量 k 走：外框及其之前的内容下移 k·s/Δ，之后的内容只上移其余部分。
 * 以前直接对 height 做动画：每帧都要重排、触发虚拟列表测高与整段转录重渲染、重绘下方所有行，长转录里明显掉帧。
 * 首次挂载就是打开的不做动画（由外层入场负责）；外框不在可视区内（屏幕外的卡片自动收起）、减少动效或没有
 * matchMedia 时直接切换。中途反向从当前的 s 接着走。
 */
import { type RefObject, useLayoutEffect, useRef, useState } from "react";
import { motionAllowed } from "./motion";

export const OPEN_MS = 300;
export const CLOSE_MS = 220;
export const FOLD_EASE = "cubic-bezier(0.32, 0.72, 0.12, 1)";

/** 动画从第一帧就走开：点下去马上看得见在动，不先停一帧。 */
export const HEAD_START = 16;

/** 收起前向滚动容器要留白；接手的容器调 `preventDefault()`。`delta` 是将要变矮多少。 */
export const ROOM_EVENT = "oryn:fold-room";
/** 收起的排版已经到位（或中途又点开、不收了）。 */
export const ROOM_DONE_EVENT = "oryn:fold-done";
export type RoomEvent = CustomEvent<{ delta: number; frame: HTMLElement }>;

/** 要到了就返回「收完」时该调的函数，没人接返回 null。 */
function askRoom(frame: HTMLElement, delta: number): (() => void) | null {
	const scroller = scrollerOf(frame);
	if (!scroller || delta <= 0) return null;
	const detail = { delta, frame };
	const taken = !scroller.dispatchEvent(
		new CustomEvent(ROOM_EVENT, { detail, cancelable: true }),
	);
	if (!taken) return null;
	let done = false;
	return () => {
		if (done) return;
		done = true;
		scroller.dispatchEvent(new CustomEvent(ROOM_DONE_EVENT, { detail }));
	};
}

/** 不做动画、内容一下变矮 `delta` 时：同样先要到留白，点的那一行不跟着动。 */
export function keepRoom(frame: HTMLElement, delta: number): void {
	const release = askRoom(frame, delta);
	if (release) requestAnimationFrame(release);
}

export interface FoldRun {
	anims: Animation[];
	/** 读当前进度用的动画。 */
	driver: Animation;
	from: number;
	to: number;
	release: (() => void) | null;
}

export function cancelFold(run: { current: FoldRun | null }): void {
	for (const a of run.current?.anims ?? []) a.cancel();
	run.current?.release?.();
	run.current = null;
}

/** 当前尚未露出的高度：进度已含缓动（getComputedTiming 的 progress 是缓动后的值）。 */
export function hiddenNow(run: FoldRun): number {
	const p = run.driver.effect?.getComputedTiming().progress;
	return p == null ? run.to : run.from + (run.to - run.from) * p;
}

/** 最近的纵向滚动区 */
export function scrollerOf(el: HTMLElement): HTMLElement | null {
	for (let p = el.parentElement; p; p = p.parentElement) {
		const y = getComputedStyle(p).overflowY;
		if (y === "auto" || y === "scroll") return p;
	}
	return null;
}

/**
 * 外框之前 / 之后的内容：从外框逐层向上直到滚动容器（没有则到 body），每层的前后兄弟。
 * 只取可视区附近（上下各留 margin）的：屏幕外的跟着排版直接到位，不必提升成合成层。
 */
function neighbours(
	frame: HTMLElement,
	scroller: HTMLElement | null,
	view: { top: number; bottom: number },
	margin: number,
): { before: HTMLElement[]; after: HTMLElement[] } {
	const before: HTMLElement[] = [];
	const after: HTMLElement[] = [];
	const near = (el: Element): el is HTMLElement => {
		if (!(el instanceof HTMLElement)) return false;
		const r = el.getBoundingClientRect();
		return r.bottom > view.top - margin && r.top < view.bottom + margin;
	};
	for (
		let node: HTMLElement = frame;
		node.parentElement &&
		node.parentElement !== scroller &&
		node !== document.body;
		node = node.parentElement
	) {
		for (let s = node.previousElementSibling; s; s = s.previousElementSibling)
			if (near(s)) before.push(s);
		for (let s = node.nextElementSibling; s; s = s.nextElementSibling)
			if (near(s)) after.push(s);
	}
	return { before, after };
}

/**
 * 外框的排版高度已经定好，把「尚未露出的高度」从 `from` 走到 `to`：裁外框、平移后面的内容。
 * 两个都可以为负：换成更矮的内容时排版先变矮，后面的从下方滑上来。收起走完停在终点，由调用方在卸载的同一帧撤掉。
 */
export function playFold({
	frame,
	body,
	closing,
	from,
	to,
	bleed,
	clip = true,
	onDone,
}: {
	closing: boolean;
	frame: HTMLElement;
	/** 随开合渐变的那一块 */
	body?: HTMLElement | undefined;
	from: number;
	to: number;
	/** 外框没有自己的底和圆角：四周留出阴影，底边多留几像素给连到下一行的线 */
	bleed?: number | undefined;
	clip?: boolean;
	onDone: () => void;
}): FoldRun {
	const scroller = scrollerOf(frame);
	const view = scroller?.getBoundingClientRect() ?? {
		top: 0,
		bottom: window.innerHeight,
	};
	const shrink = Math.max(0, to, -from);
	const release = askRoom(frame, shrink);
	// 收起后浏览器夹回的滚动量（只有收起会让内容变矮；内容本来就不满一屏时不夹）
	let k = 0;
	if (to > 0 && scroller && !release) {
		const max = scroller.scrollHeight - scroller.clientHeight;
		k = Math.min(to, Math.max(0, scroller.scrollTop - Math.max(0, max - to)));
	}
	const lift = (s: number) => (to > 0 ? (k * s) / to : 0);
	const sink = (s: number) => s - lift(s);
	const timing: KeyframeAnimationOptions = {
		duration: closing ? CLOSE_MS : OPEN_MS,
		easing: FOLD_EASE,
		fill: closing ? "forwards" : "none",
	};
	// 平移叠加在元素原有的 translate 上（入场动画、虚拟行定位都不受影响）
	const shift = (el: HTMLElement, a: number, b: number) =>
		el.animate([{ translate: `0 ${a}px` }, { translate: `0 ${b}px` }], {
			...timing,
			composite: "add",
		});
	const { before, after } = neighbours(
		frame,
		scroller,
		view,
		Math.max(Math.abs(from), Math.abs(to)),
	);
	let driver: Animation;
	if (clip) {
		const radius = getComputedStyle(frame).borderRadius || "0px";
		const cut = (s: number) =>
			bleed === undefined
				? `inset(0 0 ${Math.max(0, s)}px 0 round ${radius})`
				: `inset(-40px -40px ${s - bleed}px -40px)`;
		driver = frame.animate(
			[{ clipPath: cut(from) }, { clipPath: cut(to) }],
			timing,
		);
	} else {
		// 外框不裁（大纸的影子要露着），只把左边那根线截到后面内容跟前
		const cut = (s: number) => `inset(0 0 ${Math.max(0, s)}px 0)`;
		driver = frame.animate([{ clipPath: cut(from) }, { clipPath: cut(to) }], {
			...timing,
			pseudoElement: "::after",
		});
	}
	const anims = [driver];
	const span = Math.max(1, from, to);
	if (body)
		anims.push(
			body.animate(
				[
					{ opacity: 1 - Math.max(0, from) / span },
					{ opacity: closing ? 0 : 1 },
				],
				timing,
			),
		);
	if (k > 0) {
		anims.push(shift(frame, lift(from), lift(to)));
		for (const el of before) anims.push(shift(el, lift(from), lift(to)));
	}
	if (k === 0 || k < to)
		for (const el of after) anims.push(shift(el, -sink(from), -sink(to)));
	for (const a of anims) {
		// 几张一起收时，同一行上叠着几段位移；先播完的那段不许被浏览器当成「已被盖住」清掉，否则这一行会弹回去一帧
		a.persist?.();
		a.currentTime = HEAD_START;
	}
	driver.onfinish = onDone;
	return { anims, driver, from, to, release };
}

/** 收完以后外框有多高：展开体先脱离排版量一次（`data-settled` 里外框可以把自己的其它部分也让开），马上还原。 */
function settledHeight(frame: HTMLElement, body: HTMLElement): number {
	if (frame === body) return 0;
	frame.setAttribute("data-settled", "");
	// 用负边距把它占的高度抵掉，不让它脱离排版：里面的代码块重排一次，Safari 会少算横向滚动条那十像素
	const { marginBottom } = body.style;
	const top = Number.parseFloat(getComputedStyle(body).marginTop) || 0;
	body.style.setProperty(
		"margin-bottom",
		`${-body.offsetHeight - top}px`,
		"important",
	);
	const height = frame.offsetHeight;
	body.style.marginBottom = marginBottom;
	frame.removeAttribute("data-settled");
	return height;
}

/** 外框占的高度；外框就是展开体时，外边距也会随它一起消失。 */
function fullHeight(frame: HTMLElement, body: HTMLElement): number {
	if (frame !== body) return frame.offsetHeight;
	const style = getComputedStyle(body);
	return (
		body.offsetHeight +
		(Number.parseFloat(style.marginTop) || 0) +
		(Number.parseFloat(style.marginBottom) || 0)
	);
}

export function useExpand<T extends HTMLElement>(
	open: boolean,
	frameRef?: RefObject<HTMLElement | null>,
	bleed?: number,
): { shown: boolean; closing: boolean; ref: RefObject<T | null> } {
	const ref = useRef<T | null>(null);
	const run = useRef<FoldRun | null>(null);
	/** 没有外框时展开体所在的那一格：直接切换时它已经卸载了，靠这格去要留白 */
	const host = useRef<HTMLElement | null>(null);
	const [prevOpen, setPrevOpen] = useState(open);
	// 收起动画进行中：展开体仍挂着，动画结束才卸载
	const [closing, setClosing] = useState(false);
	/** 切换前外框的高度：这次提交还没动到排版 */
	const height = useRef(0);
	/** 上一次算出的开合高度差：中途反向时两种样子都没法再量，沿用它 */
	const last = useRef(0);
	if (open !== prevOpen) {
		height.current = frameRef?.current?.offsetHeight ?? 0;
		if (!open && !frameRef && ref.current) {
			height.current = fullHeight(ref.current, ref.current);
			host.current = ref.current.parentElement;
		}
		setPrevOpen(open);
		setClosing(!open && motionAllowed());
	}
	const shown = open || closing;

	// 收起动画停在终点（fill: forwards）；展开体卸载的这次提交里撤掉，同一帧排版已经到位
	useLayoutEffect(() => {
		if (!shown) cancelFold(run);
	}, [shown]);
	useLayoutEffect(() => () => cancelFold(run), []);

	// 上一次生效的开合态：只在真正切换时动画（首次挂载与 StrictMode 的重复执行都跳过）
	const applied = useRef(open);
	useLayoutEffect(() => {
		if (applied.current === open) return;
		applied.current = open;
		const prev = run.current;
		const resumeFrom = prev ? hiddenNow(prev) : undefined;
		cancelFold(run);
		const body = ref.current;
		const frame = frameRef?.current ?? body;
		const scroller = frame ? scrollerOf(frame) : null;
		const view = scroller?.getBoundingClientRect() ?? {
			top: 0,
			bottom: window.innerHeight,
		};
		const rect = frame?.getBoundingClientRect();
		if (!body || !frame || !rect || !motionAllowed()) {
			// 直接切换：内容这一帧就没了，留白也要在这一帧要到
			const at = frameRef ? frameRef.current : host.current;
			if (at) keepRoom(at, height.current - (frameRef ? at.offsetHeight : 0));
			setClosing(false);
			return;
		}
		if (resumeFrom === undefined) {
			// 先量合着的：量它要临时动一下排版，WebKit 里代码块的横向滚动条会因此变，全高得按动过以后的算
			const shut =
				open && frame !== body ? height.current : settledHeight(frame, body);
			last.current = fullHeight(frame, body) - shut;
		}
		const delta = last.current;
		if (
			Math.abs(delta) < 1 ||
			rect.bottom <= view.top ||
			rect.top >= view.bottom
		) {
			setClosing(false);
			return;
		}
		const current = playFold({
			frame,
			body,
			closing: !open,
			from: resumeFrom ?? (open ? delta : 0),
			to: open ? 0 : delta,
			bleed,
			onDone: () => {
				if (run.current !== current) return;
				if (open) cancelFold(run);
				else setClosing(false);
			},
		});
		run.current = current;
	}, [open, frameRef, bleed]);

	return { shown, closing, ref };
}
