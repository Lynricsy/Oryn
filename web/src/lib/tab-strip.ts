/**
 * 横向标签条：把选中的标签滚进条内可视范围，只动标签条自己的 scrollLeft。标签和它的关闭按钮包在一起时，整个露出来。
 * 不用 `scrollIntoView`：它会连带滚动所有可滚动的祖先（页面主滚动区、甚至 overflow:hidden 的外壳），
 * 嵌在长页面里的标签条一挂载就把整页拉走。
 */
export function revealSelectedTab(strip: HTMLElement): void {
	const tab = strip.querySelector<HTMLElement>("[aria-selected=true]");
	if (!tab) return;
	const s = strip.getBoundingClientRect();
	const wrap = tab.parentElement;
	const r = (wrap && wrap !== strip ? wrap : tab).getBoundingClientRect();
	if (r.left < s.left) strip.scrollLeft -= s.left - r.left;
	else if (r.right > s.right) strip.scrollLeft += r.right - s.right;
}

/** 两端渐隐的宽度；选中的那个不落在里面。 */
const FADE = 16;
/** 藏起来的那一个至少露出这么多，才看得出还能滑。 */
const PEEK = 28;

/**
 * 横滑的一排胶囊：把 `chip` 整个露出来，两头要是还有，紧挨着的那个也露出一截。能不动就不动，要动挑最近的位置。
 */
export function revealChip(strip: HTMLElement, chip: HTMLElement): void {
	const view = strip.clientWidth;
	const max = strip.scrollWidth - view;
	if (max <= 0) return;
	const now = strip.scrollLeft;
	const spans = Array.from(strip.children, (c) => {
		const { offsetLeft, offsetWidth } = c as HTMLElement;
		return [offsetLeft, offsetLeft + offsetWidth] as const;
	});
	const left = chip.offsetLeft;
	const right = left + chip.offsetWidth;
	const hints = (x: number) => {
		const before = spans.findLast(([a]) => a < x);
		const after = spans.find(([, b]) => b > x + view);
		return (
			(!before || before[1] - x >= PEEK) &&
			(!after || x + view - after[0] >= PEEK)
		);
	};
	const nearest = (edge: number) => {
		let best: number | null = null;
		for (let x = 0; x <= max; x++)
			if (
				(x === 0 || left >= x + edge) &&
				(x === max || right <= x + view - edge) &&
				hints(x) &&
				(best === null || Math.abs(x - now) < Math.abs(best - now))
			)
				best = x;
		return best;
	};
	// 两样顾不全时，宁可选中的边上淡一点，也要看得出还有
	strip.scrollLeft =
		nearest(FADE) ?? nearest(0) ?? left - (view - chip.offsetWidth) / 2;
}
