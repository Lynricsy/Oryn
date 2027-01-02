/**
 * 通知放在哪儿：平时在右上。开着弹窗、会盖住里面看得见又能点的东西时换到右下；两处都盖就先收着，关掉弹窗再出。
 * 占满整屏的层（放大编辑、看图、手机上的抽屉）不收着：人会在里面待很久，照常出，挑压得最少的一处，先让开顶上那排按钮。
 * 按实际位置判断，不认是哪个弹窗、哪种屏幕。
 */
import { type RefObject, useLayoutEffect, useState } from "react";
import { modalHosts, watchModals } from "../../lib/modal";
import { keyboardInset } from "../../lib/viewport";
import { DRAG_ATTR } from "../../lib/window-chrome";

/** `under`：页头下面。 */
export type ToastPlace = "top" | "under" | "bottom" | "held";
type Spot = Exclude<ToastPlace, "held">;

interface Box {
	left: number;
	top: number;
	right: number;
	bottom: number;
}

const CONTROLS =
	'a[href], button, input, textarea, select, label, [role="button"], [role="menuitem"], [role="option"], [contenteditable="true"]';
/** 挨着边、只露一条线的不算 */
const EDGE = 4;
/** 写字的大框压到一角不碍事；盖住超过这么多才算 */
const BLOCKED = 1 / 3;
/** 占到视口这么多算整屏 */
const FULL = 0.9;
/** 和最上面那个控件顶边差这么多以内的算同一排：返回、关闭都在这一排 */
const HEAD_ROW = 40;

/** 和页头隔开这么多 */
const GAP = 8;

const area = (b: Box) =>
	Math.max(0, b.right - b.left) * Math.max(0, b.bottom - b.top);

const meet = (a: Box, b: Box): Box => ({
	left: Math.max(a.left, b.left),
	top: Math.max(a.top, b.top),
	right: Math.min(a.right, b.right),
	bottom: Math.min(a.bottom, b.bottom),
});

const shows = (b: Box) => b.right - b.left > EDGE && b.bottom - b.top > EDGE;

/** `host` 里露在外面的控件各占哪儿：滚出去的、被裁掉的不算。 */
function controlsIn(host: Element, screen: Box): Box[] {
	const clips = new Map<Element, Box>();
	const clipOf = (el: Element): Box => {
		const known = clips.get(el);
		if (known) return known;
		const up =
			el === host || !el.parentElement ? screen : clipOf(el.parentElement);
		const open = getComputedStyle(el).overflow === "visible";
		const own = open ? up : meet(up, el.getBoundingClientRect());
		clips.set(el, own);
		return own;
	};
	const out: Box[] = [];
	for (const el of host.querySelectorAll(CONTROLS)) {
		if (!el.parentElement || getComputedStyle(el).visibility !== "visible")
			continue;
		const seen = meet(clipOf(el.parentElement), el.getBoundingClientRect());
		// 铺满整屏的是遮罩
		if (shows(seen) && area(seen) < area(screen) * FULL) out.push(seen);
	}
	return out;
}

/** 弹窗里的，和右下角可能正有的操作提示。 */
function look(screen: Box): { controls: Box[]; full: boolean } {
	const host = modalHosts().at(-1);
	const tips = document.getElementById("toast-layer-actions");
	const panel = host?.matches('[aria-modal="true"]')
		? host
		: host?.querySelector('[aria-modal="true"]');
	return {
		controls: [host, tips].flatMap((x) => (x ? controlsIn(x, screen) : [])),
		full:
			!!panel &&
			area(meet(screen, panel.getBoundingClientRect())) >= area(screen) * FULL,
	};
}

/**
 * 页头真实的底边：标题栏连同里面能点的（Bot 的名字胶囊伸出标题栏下沿），只算和通知同一段宽度里的。最上面那一层自己
 * 没有标题栏时按底下的页面算，开关弹窗时通知不跳。
 */
function headBottom({ left, right }: Box): number | undefined {
	const beside = (b: Box) =>
		b.bottom > b.top && b.right > left && b.left < right;
	for (const root of [modalHosts().at(-1), document]) {
		const ends = [...(root?.querySelectorAll(`[${DRAG_ATTR}=""]`) ?? [])]
			.filter((bar) => {
				const box = bar.getBoundingClientRect();
				return beside(box) && box.top < HEAD_ROW && box.bottom > 0;
			})
			.flatMap((bar) => [bar, ...bar.querySelectorAll(CONTROLS)])
			.map((el) => el.getBoundingClientRect())
			.filter(beside)
			.map((box) => box.bottom);
		if (ends.length > 0) return Math.max(...ends);
	}
	return undefined;
}

/** `layer` 的样式按 `data-at` 定位；`shown` 是此刻有几条（有增减就重新放）；`home` 是没有弹窗时放哪儿。 */
export function useToastPlace(
	layer: RefObject<HTMLElement | null>,
	shown: readonly unknown[],
	home: "top" | "under" = "top",
): ToastPlace {
	const [place, setPlace] = useState<ToastPlace>("top");
	const any = shown.length > 0;
	// biome-ignore lint/correctness/useExhaustiveDependencies: `shown` 变了高度就变了
	useLayoutEffect(() => {
		const el = layer.current;
		if (!any || !el) return setPlace("top");
		let frame = 0;
		let headFrame = 0;
		const boxAt = (at: Spot): Box => {
			el.dataset.at = at;
			return el.getBoundingClientRect();
		};
		const choose = (): ToastPlace => {
			if (modalHosts().length === 0) return home;
			const now = el.dataset.at;
			const screen = {
				left: 0,
				top: 0,
				right: window.innerWidth,
				bottom: window.innerHeight - keyboardInset(window),
			};
			const { controls, full } = look(screen);
			if (full) {
				const row = Math.min(...controls.map((c) => c.top)) + HEAD_ROW;
				const cost = (at: Spot) => {
					const box = boxAt(at);
					let sum = 0;
					for (const c of controls) {
						const hit = meet(box, c);
						if (!shows(hit)) continue;
						// 顶上那排一个都不压，剩下的比谁压得少
						sum += c.top < row ? 1000 : area(hit) / area(c);
					}
					return sum;
				};
				const spots: Spot[] = ["top", "under", "bottom"];
				const costs = spots.map(cost);
				return spots[costs.indexOf(Math.min(...costs))] ?? "top";
			}
			const fits = (at: Spot) => {
				const box = boxAt(at);
				return !controls.some((c) => {
					const hit = meet(box, c);
					if (!shows(hit)) return false;
					return area(c) < area(box) * 2 || area(hit) > area(c) * BLOCKED;
				});
			};
			// 已经在右下、还放得下就不挪
			const spots: Spot[] =
				now === "bottom" ? ["bottom", home] : [home, "bottom"];
			return spots.find(fits) ?? "held";
		};
		const measure = () => {
			headFrame = 0;
			const head = headBottom(el.getBoundingClientRect());
			if (head === undefined) el.style.removeProperty("--under");
			// 安全区由 `pt-safe` 留，标题栏的底边里已经算过
			else
				el.style.setProperty(
					"--under",
					`calc(${head + GAP}px - var(--safe-top))`,
				);
		};
		const settle = () => {
			frame = 0;
			measure();
			const to = choose();
			el.dataset.at = to;
			setPlace(to);
		};
		const later = () => {
			frame ||= requestAnimationFrame(settle);
		};
		// 弹窗滑进来、换一件长高以后，位置才定；按钮自己的悬停过渡不算
		const moved = (e: Event) => {
			if (!(e.target instanceof Element && e.target.closest(CONTROLS))) later();
		};
		settle();
		// 露着的时候换了页，页头高低可能不同
		const pages = new MutationObserver(() => {
			headFrame ||= requestAnimationFrame(measure);
		});
		pages.observe(document.body, { childList: true, subtree: true });
		const unwatch = watchModals(later);
		const view = window.visualViewport;
		window.addEventListener("resize", later);
		// iOS 弹出键盘只动 `visualViewport`
		view?.addEventListener("resize", later);
		document.addEventListener("animationend", moved);
		document.addEventListener("transitionend", moved);
		return () => {
			cancelAnimationFrame(frame);
			cancelAnimationFrame(headFrame);
			pages.disconnect();
			unwatch();
			window.removeEventListener("resize", later);
			view?.removeEventListener("resize", later);
			document.removeEventListener("animationend", moved);
			document.removeEventListener("transitionend", moved);
		};
	}, [layer, any, shown, home]);
	return place;
}
