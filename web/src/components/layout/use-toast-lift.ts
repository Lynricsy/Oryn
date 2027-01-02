/**
 * 手机上底部提示让开输入框：提示显示时量一次屏幕底部的输入托盘，提示停在它上面 {@link GAP}。
 * 键盘弹出、输入框展开收起、侧栏开合、换页时重新量；托盘不在屏幕底部（没有输入框的页面、被侧栏推到屏幕外）时照常贴底。
 */
import { useLayoutEffect, useState } from "react";

const GAP = 8;

/** 提示的下边缘离布局视口底边多远；不用让时 undefined。 */
function liftOf(): number | undefined {
	const width = document.documentElement.clientWidth;
	const height = window.innerHeight;
	let top = Number.POSITIVE_INFINITY;
	for (const tray of document.querySelectorAll(".glass-dock")) {
		const r = tray.getBoundingClientRect();
		// 横着露出来的不到一半：在侧栏后面
		const seen = Math.min(r.right, width) - Math.max(r.left, 0);
		if (r.height === 0 || seen < r.width / 2) continue;
		// 首页的输入框在页面中间，下面放得下提示
		if (r.top < height && r.bottom > height - 72 - GAP)
			top = Math.min(top, r.top);
	}
	return top < height ? Math.round(height - top + GAP) : undefined;
}

export function useToastLift(
	active: boolean,
	page: string,
): number | undefined {
	const [lift, setLift] = useState<number>();
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换了页面，托盘是另一个
	useLayoutEffect(() => {
		if (!active) return;
		const measure = () => setLift(liftOf());
		measure();
		const ro =
			typeof ResizeObserver === "undefined"
				? undefined
				: new ResizeObserver(measure);
		for (const tray of document.querySelectorAll(".glass-dock"))
			ro?.observe(tray);
		const view = window.visualViewport;
		window.addEventListener("resize", measure);
		view?.addEventListener("resize", measure);
		document.addEventListener("transitionend", measure, true);
		return () => {
			ro?.disconnect();
			window.removeEventListener("resize", measure);
			view?.removeEventListener("resize", measure);
			document.removeEventListener("transitionend", measure, true);
		};
	}, [active, page]);
	return active ? lift : undefined;
}
