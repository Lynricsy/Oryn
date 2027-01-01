/**
 * 通知放在哪儿：平时在右上。开着弹窗、会盖住里面能点的东西时换到右下；两处都盖就先收着，关掉弹窗再出。
 * 按实际位置判断，不认是哪个弹窗、哪种屏幕。
 */
import { type RefObject, useLayoutEffect, useState } from "react";
import { modalHosts, watchModals } from "../../lib/modal";

export type ToastPlace = "top" | "bottom" | "held";

const CONTROLS =
	'a[href], button, input, textarea, select, label, [role="button"], [role="menuitem"], [role="option"], [contenteditable="true"]';
/** 盖住一个东西超过这么多，就不好点了；整屏的遮罩、大输入框压到一角不算 */
const BLOCKED = 1 / 3;

/** `box` 会不会让 `el` 点不到。 */
function blocks(box: DOMRect, el: Element): boolean {
	const r = el.getBoundingClientRect();
	const w = Math.min(box.right, r.right) - Math.max(box.left, r.left);
	const h = Math.min(box.bottom, r.bottom) - Math.max(box.top, r.top);
	return w > 0 && h > 0 && w * h > r.width * r.height * BLOCKED;
}

/** 弹窗里的，和右下角可能正有的操作提示。 */
function controls(): Element[] {
	const top = modalHosts().at(-1);
	const hosts = [top, document.getElementById("toast-layer-actions")];
	return hosts.flatMap((host) => [...(host?.querySelectorAll(CONTROLS) ?? [])]);
}

/** `layer` 的样式按 `data-at` 定位；`shown` 是此刻有几条（有增减就重新放）。 */
export function useToastPlace(
	layer: RefObject<HTMLElement | null>,
	shown: readonly unknown[],
): ToastPlace {
	const [place, setPlace] = useState<ToastPlace>("top");
	const any = shown.length > 0;
	// biome-ignore lint/correctness/useExhaustiveDependencies: `shown` 变了高度就变了
	useLayoutEffect(() => {
		const el = layer.current;
		if (!any || !el) return setPlace("top");
		const settle = () => {
			let to: ToastPlace = "top";
			if (modalHosts().length > 0) {
				const all = controls();
				const fits = (at: ToastPlace) => {
					el.dataset.at = at;
					const box = el.getBoundingClientRect();
					return !all.some((x) => blocks(box, x));
				};
				to = fits("top") ? "top" : fits("bottom") ? "bottom" : "held";
			}
			el.dataset.at = to;
			setPlace(to);
		};
		settle();
		const unwatch = watchModals(settle);
		// 弹窗滑进来、换一件长高以后，位置才定
		window.addEventListener("resize", settle);
		document.addEventListener("animationend", settle);
		document.addEventListener("transitionend", settle);
		return () => {
			unwatch();
			window.removeEventListener("resize", settle);
			document.removeEventListener("animationend", settle);
			document.removeEventListener("transitionend", settle);
		};
	}, [layer, any, shown]);
	return place;
}
