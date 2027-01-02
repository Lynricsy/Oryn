/**
 * 收件箱里用上下键换卡：焦点移到那张卡上，读屏念它的名字。
 * 正在打字、选着字、开着弹窗或菜单时不接管；卡片比屏幕高时先让页面照常滚，看到头了再换。
 */
import { type RefObject, useEffect } from "react";
import { hasOpenLayer } from "../../lib/modal";
import { scrollerOf } from "./Held";

/** 自己要用方向键的 */
const OWN_ARROWS =
	'input, textarea, select, [contenteditable="true"], [role="slider"], [role="tree"]';
/** 换过去的卡和屏幕边缘留的空 */
const GAP = 12;

/** 没有焦点时从露在屏幕上的第一张开始；焦点在清单下面的内容里时不管。 */
function startFrom(cards: HTMLElement[], at: Element | null, top: number) {
	const first = cards[0];
	if (!first) return undefined;
	if (
		at &&
		at !== document.body &&
		!(at.compareDocumentPosition(first) & Node.DOCUMENT_POSITION_FOLLOWING)
	)
		return undefined;
	return cards.find((c) => c.getBoundingClientRect().bottom > top + GAP);
}

function move(list: HTMLElement, pane: Element, step: 1 | -1): boolean {
	const at = document.activeElement;
	const cards = [
		...list.querySelectorAll<HTMLElement>("li:not([inert]) article"),
	];
	const view = pane.getBoundingClientRect();
	const now = cards.findIndex((c) => c.contains(at));
	let to: HTMLElement | undefined;
	if (now < 0) {
		if (step < 0) return false;
		to = startFrom(cards, at, view.top);
	} else {
		const here = cards[now]?.getBoundingClientRect();
		if (here && step > 0 && here.bottom > view.bottom + 1) return false;
		if (here && step < 0 && here.top < view.top - 1) return false;
		to = cards[now + step];
	}
	if (!to) return false;
	const card = to;
	// 只在用键盘走到时能聚焦：平时点空白处焦点照旧，Safari 点按钮也不会落到卡上
	card.tabIndex = -1;
	card.addEventListener("blur", () => card.removeAttribute("tabindex"), {
		once: true,
	});
	card.focus({ preventScroll: true });
	const box = card.getBoundingClientRect();
	const over = box.bottom + GAP - view.bottom;
	const under = box.top - GAP - view.top;
	if (under < 0 || box.height + GAP * 2 > view.height)
		pane.scrollBy({ top: under, behavior: "instant" });
	else if (over > 0) pane.scrollBy({ top: over, behavior: "instant" });
	return true;
}

export function useAskKeys(
	list: RefObject<HTMLElement | null>,
	on: boolean,
): void {
	useEffect(() => {
		if (!on) return;
		const onKey = (e: KeyboardEvent) => {
			if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
			if (e.defaultPrevented || e.isComposing) return;
			if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
			const el = list.current;
			const pane = el && scrollerOf(el);
			if (!el || !pane || hasOpenLayer()) return;
			const at = document.activeElement;
			if (at && at !== document.body && !pane.contains(at)) return;
			if (at?.closest(OWN_ARROWS) || !getSelection()?.isCollapsed) return;
			if (move(el, pane, e.key === "ArrowDown" ? 1 : -1)) e.preventDefault();
		};
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, [list, on]);
}
