/**
 * 把一行滚进 `box` 的可视范围，已经看得到就不动，让出上下的 scroll-padding。
 * 只滚这一个滚动区：`scrollIntoView` 会连带滚动外壳。
 */
export function revealRow(box: Element, row: Element): void {
	const b = box.getBoundingClientRect();
	const r = row.getBoundingClientRect();
	const s = getComputedStyle(box);
	const top = b.top + (Number.parseFloat(s.scrollPaddingTop) || 0);
	const bottom = b.bottom - (Number.parseFloat(s.scrollPaddingBottom) || 0);
	if (r.top < top) box.scrollTop -= top - r.top;
	else if (r.bottom > bottom) box.scrollTop += r.bottom - bottom;
}
