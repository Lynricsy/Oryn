/** 手机上浮着的弹窗的手感：往下拖着收，收起时从手指松开的地方滑出去。 */
import { type RefObject, useEffect, useLayoutEffect, useRef } from "react";
import { motionAllowed } from "../../lib/motion";

/** 拖过这么远（或面板高度的三成，取小）就收 */
const FAR = 120;
/** 甩得比这快（px/ms）也收 */
const FAST = 0.6;
const EASE = "cubic-bezier(0.2, 0.8, 0.2, 1)";

/** 弹窗现在贴着底浮着（手机竖屏），不是居中 */
export const atBottom = (): boolean =>
	window.matchMedia?.("(max-width: 639.98px)").matches ?? false;

/** 正在写的那个框、选着的字：光标和选区的拖动归系统 */
function writing(target: EventTarget | null, panel: HTMLElement): boolean {
	const el = document.activeElement;
	if (
		el instanceof HTMLElement &&
		(el.matches("input, textarea") || el.isContentEditable) &&
		target instanceof Node &&
		el.contains(target)
	)
		return true;
	const picked = document.getSelection();
	return !!picked && !picked.isCollapsed && panel.contains(picked.anchorNode);
}

/**
 * 从手指落点到面板之间都在顶上，往下拖才是收弹窗；滚了一半的列表、滑块、画布、里面开着的菜单自己用这个手势，
 * 终端也是：它的滚动层和字是并排的两层，从落点往上找不到。
 */
function free(target: EventTarget | null, panel: HTMLElement): boolean {
	for (
		let el = target instanceof Element ? target : null;
		el;
		el = el.parentElement
	) {
		if (el === panel) return !writing(target, panel);
		if (
			el.scrollTop > 0 ||
			el.matches(
				"input[type=range], [data-floating], [draggable=true], .xterm",
			) ||
			getComputedStyle(el).touchAction === "none"
		)
			return false;
	}
	return false;
}

/**
 * 往下拖着收：内容滚到顶再往下拖才接手，没拖够就弹回去。`close` 和右上角关闭走同一条路：要先问的（没保存）留在原地。
 * 正在打字（键盘开着）时第一下只收键盘，不关弹窗。
 */
export function useDragClose(
	panel: RefObject<HTMLElement | null>,
	close: () => void,
	on: boolean,
): void {
	const closeRef = useRef(close);
	closeRef.current = close;
	useEffect(() => {
		const el = panel.current;
		if (!on || !el) return;
		let from: { x: number; y: number; at: number } | null = null;
		let dragging = false;
		let dy = 0;
		const back = () => {
			if (!el.isConnected) return;
			el.style.transition = motionAllowed() ? `transform 0.24s ${EASE}` : "";
			el.style.transform = "";
		};
		const start = (e: TouchEvent) => {
			const t = e.touches[0];
			dragging = false;
			dy = 0;
			from =
				t && e.touches.length === 1 && atBottom() && free(e.target, el)
					? { x: t.clientX, y: t.clientY, at: e.timeStamp }
					: null;
		};
		const move = (e: TouchEvent) => {
			const t = e.touches[0];
			if (!from || !t) return;
			const down = t.clientY - from.y;
			if (!dragging) {
				// 第一下就要定：再晚 Safari 已经当成滚动，拦不住了
				if (down === 0 && t.clientX === from.x) return;
				// 长按选中了字再拖，是在拖选区
				if (
					down <= 0 ||
					Math.abs(t.clientX - from.x) > down ||
					!e.cancelable ||
					writing(e.target, el)
				) {
					from = null;
					return;
				}
				dragging = true;
				el.style.animation = "none";
				el.style.transition = "none";
			}
			e.preventDefault();
			dy = Math.max(0, down);
			el.style.transform = `translateY(${dy}px)`;
		};
		const end = (e: TouchEvent) => {
			if (!from || !dragging) return;
			const speed = dy / Math.max(1, e.timeStamp - from.at);
			from = null;
			dragging = false;
			const far = Math.min(FAR, el.offsetHeight * 0.3);
			if (e.type === "touchcancel" || !(dy > far || (speed > FAST && dy > 24)))
				return back();
			const typing = document.activeElement;
			if (
				document.documentElement.hasAttribute("data-kb") &&
				typing instanceof HTMLElement &&
				el.contains(typing)
			) {
				typing.blur();
				return back();
			}
			closeRef.current();
			// 还开着就是要先问，或调用方没让关：弹回去
			requestAnimationFrame(back);
		};
		el.addEventListener("touchstart", start, { passive: true });
		el.addEventListener("touchmove", move, { passive: false });
		el.addEventListener("touchend", end);
		el.addEventListener("touchcancel", end);
		return () => {
			el.removeEventListener("touchstart", start);
			el.removeEventListener("touchmove", move);
			el.removeEventListener("touchend", end);
			el.removeEventListener("touchcancel", end);
		};
	}, [on, panel]);
}

/** 键盘弹出、收起时弹窗要挪一大截：位置一步到位，看着是滑过去的。只动画位移，不逐帧排版。 */
export function useKeyboardGlide(
	panel: RefObject<HTMLElement | null>,
	on: boolean,
): void {
	useEffect(() => {
		const view = window.visualViewport;
		const el = panel.current;
		if (!on || !el || !view) return;
		const bottom = () => el.offsetTop + el.offsetHeight;
		let last = bottom();
		// 让位的高度（`--kb-inset`）由更早装上的 lib/viewport.ts 在同一个事件里写好
		const glide = () => {
			const from = last - bottom();
			last -= from;
			if (Math.abs(from) < 40 || !atBottom() || !motionAllowed()) return;
			el.animate?.(
				[{ transform: `translateY(${from}px)` }, { transform: "none" }],
				{ duration: 240, easing: EASE },
			);
		};
		view.addEventListener("resize", glide);
		return () => view.removeEventListener("resize", glide);
	}, [on, panel]);
}

/**
 * 收起的过渡：弹窗卸下时留一张不能点的影子滑出去，焦点和状态不用等它。
 * 放在弹窗最前面：它的清理先于后面的内容，这时画面还完整（终端、画布还没拆，滚动位置也还量得到）。
 */
export function SlideAway({
	host,
	always,
}: {
	/** 弹窗的最外层；由调用方在挂好后写入，卸下时仍在 */
	host: RefObject<HTMLElement | null>;
	/** 不贴底的时候也要 */
	always: boolean;
}): null {
	useLayoutEffect(
		() => () => {
			const el = host.current;
			const bottom = atBottom();
			if (!el || !(bottom || always)) return;
			const slide = shadow(el, bottom);
			// 等这次提交完：真摘下了才滑走（原地重新挂载的不算）
			queueMicrotask(() => {
				if (!el.isConnected) slide?.();
			});
		},
		[host, always],
	);
	return null;
}

function shadow(host: HTMLElement, bottom: boolean): (() => void) | null {
	if (!motionAllowed() || typeof host.animate !== "function") return null;
	const ghost = host.cloneNode(true) as HTMLElement;
	const panel = ghost.querySelector<HTMLElement>("[role=dialog]");
	if (!panel) return null;
	const live = [host, ...host.querySelectorAll<HTMLElement>("*")];
	const copies = [ghost, ...ghost.querySelectorAll<HTMLElement>("*")];
	const tops: [HTMLElement, number][] = [];
	/** 克隆的画布是空的；克隆的图片要重新加载，地址可能已经随弹窗作废。摘下后把原来的搬过来 */
	const pictures: [HTMLElement, HTMLElement][] = [];
	for (const [i, el] of live.entries()) {
		const copy = copies[i] as HTMLElement;
		if (el.scrollTop > 0) tops.push([copy, el.scrollTop]);
		if (el instanceof HTMLCanvasElement || el instanceof HTMLImageElement)
			pictures.push([copy, el]);
		// 框里后来写的字不在标签上
		else if (
			el instanceof HTMLTextAreaElement ||
			(el instanceof HTMLInputElement && el.type !== "file")
		)
			(copy as HTMLTextAreaElement).value = el.value;
		copy.removeAttribute("data-testid");
		copy.removeAttribute("id");
		// 重新放进页面会再播一遍入场
		copy.style.animation = "none";
		copy.style.transition = "none";
	}
	// 重新放进页面会从头加载
	for (const el of ghost.querySelectorAll("iframe, video, audio")) el.remove();
	panel.removeAttribute("role");
	// 下面那层这时就该回到原位，页底也露出来
	ghost.removeAttribute("data-dialog");
	ghost.classList.remove("float-host");
	ghost.inert = true;
	ghost.ariaHidden = "true";
	return () => {
		// 底下还有一层时，遮罩从第二层那种浅的开始退，不先闪黑一下
		ghost.dataset.ghost = document.querySelector("[data-dialog]") ? "over" : "";
		for (const [copy, el] of pictures) {
			el.removeAttribute("data-testid");
			copy.replaceWith(el);
		}
		document.body.append(ghost);
		for (const [copy, top] of tops) copy.scrollTop = top;
		const from = panel.style.transform || "none";
		// 拖着松手的接着往下走，点掉的只退一小段
		const y = bottom ? (new DOMMatrix(from).m42 || 0) + 64 : 12;
		panel.animate(
			[
				{ transform: from, opacity: 1 },
				{ transform: `translateY(${y}px)`, opacity: 0 },
			],
			{ duration: 180, easing: "ease-in", fill: "forwards" },
		);
		ghost.firstElementChild?.animate([{ opacity: 0 }], {
			duration: 180,
			fill: "forwards",
		});
		setTimeout(() => ghost.remove(), 190);
	};
}
