/** 菜单、弹层选项、标签页与单选组共用的方向键。 */
import type { KeyboardEvent } from "react";

const STEP: Record<string, number> = {
	ArrowDown: 1,
	ArrowRight: 1,
	ArrowUp: -1,
	ArrowLeft: -1,
};

/**
 * 按方向键（`vertical` 时只认上下）、Home、End 在 `root` 里可用的 `selector` 之间移动焦点，首尾相接；
 * 返回新得到焦点的元素，没有处理则为 null。焦点还不在其中时，↓ / Home 到第一项，↑ / End 到最后一项。
 */
export function moveFocus(
	e: KeyboardEvent,
	root: HTMLElement,
	selector: string,
	vertical = false,
): HTMLElement | null {
	const step = vertical && /Left|Right/.test(e.key) ? undefined : STEP[e.key];
	if (step === undefined && e.key !== "Home" && e.key !== "End") return null;
	const list = [...root.querySelectorAll<HTMLElement>(selector)].filter(
		(el) => !el.matches(":disabled, [aria-disabled=true]"),
	);
	const n = list.length;
	if (n === 0) return null;
	const cur = list.indexOf(document.activeElement as HTMLElement);
	const next =
		e.key === "Home"
			? 0
			: e.key === "End"
				? n - 1
				: cur < 0
					? step === 1
						? 0
						: n - 1
					: (cur + (step ?? 0) + n) % n;
	e.preventDefault();
	e.stopPropagation();
	list[next]?.focus();
	return list[next] ?? null;
}

/** 标签页（`role=tab`）与按钮外观的单选组（`role=radio`）的 `onKeyDown`：移动到哪项就选中哪项。 */
export function rovingKeys(e: KeyboardEvent<HTMLElement>): void {
	const items = '[role="radio"], [role="tab"]';
	if (!(e.target as Element).matches(items)) return;
	moveFocus(e, e.currentTarget, items)?.click();
}
